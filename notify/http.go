package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// allowLocalTargets decide si se permite enviar mensajes a direcciones de loopback o de enlace local.
//
// Por defecto se rechaza. Un bot de mensajería o un servidor de correo público nunca están en esos rangos, y en
// cambio lo que se alcanza desde ahí es muy sensible: el puerto de administración de otro servicio de la misma
// máquina y el endpoint de metadatos de la nube (169.254.169.254, del que se pueden leer credenciales de la
// instancia). La dirección de envío la configura un administrador, pero una sesión de administración
// aprovechada por XSS/CSRF, o una segunda persona que comparta el mismo JWT, podría cambiar la configuración y
// leer el contenido de la respuesta: doJSON escribe en last_error los primeros 200 bytes del cuerpo de las
// respuestas 4xx/5xx y la API del historial de envíos lo devuelve, lo que es una primitiva de lectura semiciega.
//
// Pero un «relay SMTP local» (postfix en 127.0.0.1:25) es una configuración habitual en correo autoalojado y
// un bloqueo absoluto dejaría a esa gente atascada. Por eso hay una salida explícita en vez de permitirlo
// en el código: con ARTEX_NOTIFY_ALLOW_LOCAL=1 queda permitido.
//
// Se exporta como AllowLocalTargetsEnv para que las pruebas puedan activarlo de forma explícita: las de este
// paquete y las del paquete server usan muchísimo receptores httptest falsos en 127.0.0.1, y sin activarlo la
// protección los bloquearía todos.
const AllowLocalTargetsEnv = "ARTEX_NOTIFY_ALLOW_LOCAL"

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// isBlockedDialIP informa si la IP de destino pertenece a un rango «no permitido por defecto para envíos».
//
// Solo rechaza loopback, enlace local (incluidos los metadatos de la nube 169.254.169.254), no especificadas y
// multicast. **No rechaza** las redes privadas RFC1918: un Mattermost o relay SMTP autoalojado en la red interna
// es un uso legítimo muy común, y bloquearlo también haría la función inservible en entornos reales. Es una
// decisión deliberada: la protección debe frenar los destinos realmente sensibles sin arruinar de paso los
// despliegues normales.
func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Las IPv6 con IPv4 mapeada (::ffff:127.0.0.1) deben convertirse a IPv4 antes de evaluarlas; si no, se elude la
	// revisión.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockInternalDial es el hook Control del dialer de http.Transport y revisa la dirección de destino **al
// establecer la conexión**.
//
// Por qué va en la fase de conexión y no solo en la validación al guardar: aquí es donde realmente se aplica.
// Cubre a la vez dos formas de eludir la validación de la configuración: el DNS rebinding (al validar resuelve a
// una IP pública y al conectar, a la red interna) y las redirecciones (aunque ya rechazamos los saltos a otro
// host, un salto dentro del mismo host aún puede apuntar la ruta a otro lugar).
func blockInternalDial(_, address string, _ syscall.RawConn) error {
	if allowLocalTargets() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("No se pudo interpretar la dirección de destino %q", host)
	}
	if isBlockedDialIP(ip) {
		return fmt.Errorf("Se rechaza el envío a la dirección local o de enlace local %s (si de verdad necesitas enviar a un servicio local, define %s=1)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// notifyTransport solo agrega una protección de conexión sobre el Transport predeterminado.
// Usa Clone para conservar todos los ajustes predeterminados (pool de conexiones, HTTP/2, tiempos límite,
// proxy, etc.) y no alterar otro comportamiento por agregar una revisión.
var notifyTransport = func() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{}
	}
	clone := t.Clone()
	clone.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: blockInternalDial}).DialContext
	return clone
}()

// httpClient es el cliente compartido por los envíos de todos los canales.
//
// A propósito **no** reutiliza el proxy de salida global del proyecto (GlobalProxy, del lado de server): ese
// proxy es para el tráfico hacia los objetivos de pentesting, suele ser un túnel inestable, y la
// disponibilidad de las notificaciones no debe quedar atada a los vaivenes de la red del objetivo. Los avisos
// de mensajería van por conexión directa. El tiempo límite es de 15 segundos: un extremo más lento que eso ya
// está, en la práctica, averiado.
//
// Rechaza redirecciones a otro host: las direcciones de envío de esta función tienen la forma de «un endpoint
// fijo» y normalmente no redirigen a otro host; además, las credenciales de estas plataformas (access_token de
// DingTalk, key de WeCom, bot token de Telegram) **están en la URL**, así que seguir un salto a otro host
// equivale a entregarlas al destino de la redirección. Los saltos dentro del mismo host (p. ej., agregar la
// barra final) siguen permitidos.
var httpClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: notifyTransport,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("Demasiadas redirecciones")
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("Se rechaza la redirección a otro host (%s → %s)", via[0].URL.Host, req.URL.Host)
		}
		return nil
	},
}

// respBodyLimit limita cuánto se lee del cuerpo de la respuesta. Un extremo con problemas puede devolver contenido
// enorme, y solo necesitamos el código de error y una descripción corta para mostrar en el historial de envíos.
const respBodyLimit = 8 << 10

// doJSON envía una solicitud y devuelve el cuerpo de la respuesta (con la longitud ya limitada).
//
// Si payload es nil envía un body vacío (para GET o cuando la plataforma no exige body).
// Los pares de headers se agregan tal cual, para los encabezados personalizados del Webhook genérico.
//
// Clasificar los errores es la responsabilidad central de esta función: los fallos de red y los 5xx/408/429 son
// «reintentables», y los demás 4xx son «fallo permanente»; reintentar un 403 solo repite el mismo error 3
// veces en el registro.
func doJSON(ctx context.Context, method, url string, headers map[string]string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			// Un fallo de serialización es un bug local (tipo incorrecto en un campo de la configuración); reintentar no lo
			// mejora.
			return nil, Permanent(fmt.Errorf("falló la preparación del cuerpo de la solicitud: %w", err))
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		// URL no válida: casi siempre el usuario escribió mal la dirección; es un fallo permanente.
		// Aquí tampoco se puede propagar err: el texto de error de url.Parse contiene la dirección completa.
		return nil, Permanent(fmt.Errorf("Dirección de solicitud no válida: %s", redactRequestTarget(url)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// Conexión rechazada, fallo de DNS, tiempo agotado: suelen ser fallos transitorios y se dejan al reintento con
		// espera progresiva.
		//
		// El texto del error debe limpiarse de datos sensibles antes de salir. Motivo: http.Client.Do devuelve un
		// *url.Error, cuyo Error() es `Op "URL completa": error subyacente`, y en las plataformas de esta función la
		// credencial **está en la URL** (access_token de DingTalk, key de WeCom, hook id de Feishu, /bot<token>/ de
		// Telegram). Sin esa limpieza, la credencial viajaría con esta cadena de error a cuatro lugares: el last_error de
		// notification_deliveries (guardado en texto plano), la respuesta de la API del historial de envíos (**eludiendo
		// el enmascarado de la configuración del canal**), los registros del servidor y el texto 502 que la API de
		// envío de prueba devuelve al frontend.
		return nil, fmt.Errorf("Falló la solicitud: %s", redactTransportError(err))
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, respBodyLimit))
	if readErr != nil {
		return nil, fmt.Errorf("falló la lectura de la respuesta: %w", readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	// 429 (límite de velocidad) y 408 (tiempo agotado) merecen reintento; los demás 4xx son problemas de
	// configuración o de permisos y reintentar no tiene sentido.
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("El destino limitó las solicitudes o agotó el tiempo (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("El servicio de destino tuvo un error (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	return nil, Permanent(fmt.Errorf("El destino rechazó la solicitud (HTTP %d): %s", resp.StatusCode, snippet(raw)))
}

// snippet comprime el cuerpo de la respuesta en un texto corto de una línea, para los mensajes de error. La
// respuesta puede traer saltos de línea y muchos espacios, y meterla tal cual en last_error descompondría la
// página del historial de envíos.
func snippet(raw []byte) string {
	return OneLine(string(raw), 200)
}

// redactRequestTarget reduce la dirección de envío a «scheme://host/…», para los mensajes de error.
//
// Es el único criterio de este paquete para ocultar direcciones y es **deliberadamente tosco**: salvo scheme y
// host, descarta todo lo demás. El motivo es que no hay una forma «general y segura» de saber qué tramo de una
// URL es la credencial:
//
//	DingTalk  credencial en query                          /robot/send?access_token=xxx
//	WeCom     credencial en query                          /cgi-bin/webhook/send?key=xxx
//	Feishu    credencial al **final de la ruta**           /open-apis/bot/v2/hook/<hook_id>
//	Telegram  credencial en el **tramo medio de la ruta**  /bot<token>/sendMessage
//
// Para «conservar solo lo útil» habría que poner parches por canal, y olvidar uno solo sería una fuga de
// credenciales. Conservar el host ya basta para diagnosticar (permite ubicar fallos de DNS, de conexión y de
// certificado); qué bot es se reconoce por los últimos caracteres que muestra la máscara de la
// configuración del canal.
//
// Si no se puede interpretar, devuelve un texto fijo; nunca se devuelve la cadena original.
func redactRequestTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(dirección no interpretable)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactTransportError quita la dirección de un error de la capa de transporte y conserva solo la causa de fondo.
//
// La estructura de *url.Error es {Op, URL, Err}, y Error() imprime también la URL.
// Aquí se toma de forma explícita el campo Err para esquivar su Error(); es más confiable que reemplazar texto
// después, porque el reemplazo tendría que acertar con todas las variantes de la URL codificada/escapada y
// es fácil que se escape alguna.
func redactTransportError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := ""
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			host = u.Host
		}
		if uerr.Err != nil {
			return fmt.Sprintf("%s %s: %s", uerr.Op, host, uerr.Err)
		}
		return fmt.Sprintf("%s %s: error desconocido", uerr.Op, host)
	}
	// Los errores que no son *url.Error (como los que devuelve la política de redirección) también pueden llevar
	// direcciones; todos pasan por la misma limpieza.
	return redactURLsInText(err.Error())
}

// redactURLsInText reemplaza las direcciones http(s) que aparezcan en un texto por su forma oculta.
//
// Sirve de respaldo para los errores de los que no se obtienen campos estructurados (errores de la política de
// redirección, errores propios de bibliotecas de terceros). Solo reconoce los prefijos http/https y corta en
// espacios y comillas, ya que una dirección no contiene ninguna de esas dos clases de caracteres.
func redactURLsInText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			end := len(rest)
			if j := strings.IndexAny(rest, " \t\n\"'"); j >= 0 {
				end = j
			}
			b.WriteString(redactRequestTarget(rest[:end]))
			i += end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
