package notify

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Channel es el adaptador de un canal de notificación. La implementación debe ser **sin estado**: una
// misma instancia se reutiliza de forma concurrente con varias configuraciones de canal, y las
// credenciales siempre llegan por el parámetro cfg.
type Channel interface {
	// Kind devuelve el identificador del tipo de canal; debe coincidir con la clave del registro.
	Kind() string
	// Validate se llama al guardar la configuración y valida los campos obligatorios y su formato. El error
	// devuelto se muestra directamente a quien configura, así que el texto debe decir «qué campo falta» y no
	// un vago «configuración no válida».
	Validate(cfg map[string]any) error
	// Send entrega un mensaje una vez y devuelve la **cantidad de elementos entregados de verdad** y el error.
	//
	// Por qué hay que devolver la cantidad: cada plataforma limita la longitud del mensaje, y un mensaje de
	// resumen se trunca cuando no cabe el lote completo. Si el llamador marcara todo el lote como entregado
	// sin condiciones, los elementos recortados desaparecerían: no se ven en el mensaje y el historial de
	// envíos también muestra éxito, así que no habría forma de descubrir que una vulnerabilidad nunca se
	// envió. Al devolver kept, el llamador solo marca los primeros kept y deja el resto para el siguiente lote.
	//
	// Un error indica que el envío falló; si es *PermanentError, no se debe reintentar.
	// Cuando falla, kept no tiene significado y el llamador debe ignorarlo.
	Send(ctx context.Context, cfg map[string]any, m Message) (int, error)
	// DefaultRatePerMin devuelve el máximo de envíos por minuto que recomienda oficialmente el canal; se usa
	// como límite de velocidad predeterminado al crear una instancia. 0 significa que no hay límite conocido.
	DefaultRatePerMin() int
	// SecretKeys devuelve los nombres de las claves de la configuración del canal que son credenciales. Sus
	// valores se enmascaran cuando la API los devuelve y, si una actualización trae el valor enmascarado, se
	// conserva el valor original de la base. Solo la implementación sabe qué campos son credenciales (en WeCom
	// lo es la dirección completa del Webhook; en DingTalk, solo el secret que la acompaña), así que este
	// dato debe aportarlo el canal y la capa superior no puede adivinarlo.
	SecretKeys() []string
	// DestinationKeys devuelve los nombres de las claves de la configuración que deciden «a dónde va el mensaje».
	//
	// Igual que SecretKeys, es algo relacionado con la seguridad: la dirección de destino y las credenciales son
	// dos grupos de campos independientes. Si se permitiera «cambiar solo la dirección y dejar las credenciales
	// como están», cualquiera que pueda modificar el canal podría enviar las credenciales reales de la base a un
	// servidor bajo su control, y enmascarar la configuración perdería todo sentido.
	// Detalles en PrepareConfigUpdate.
	DestinationKeys() []string
}

// registry es el registro de canales. Se usa a propósito un literal explícito en lugar del autorregistro con
// init(): así «qué canales hay» se ve completo en un solo lugar, y al agregar un canal las omisiones salen a
// la luz en tiempo de compilación en vez de depender de efectos secundarios en ejecución.
var registry = map[string]Channel{
	KindDingTalk: dingTalkChannel{},
	KindFeishu:   feishuChannel{},
	KindWeCom:    weComChannel{},
	KindWebhook:  webhookChannel{},
	KindTelegram: telegramChannel{},
	KindEmail:    emailChannel{},
}

// Get obtiene la implementación del canal según su tipo.
func Get(kind string) (Channel, bool) {
	c, ok := registry[kind]
	return c, ok
}

// ValidKind informa si kind es un tipo de canal admitido.
func ValidKind(kind string) bool {
	_, ok := registry[kind]
	return ok
}

// Kinds devuelve todos los tipos de canal admitidos en orden alfabético (para que el desplegable de la UI
// sea estable).
func Kinds() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PermanentError marca un fallo de envío que no se debe reintentar: credenciales incorrectas, rechazo del
// destino, cuerpo de solicitud no válido, etc. Reintentar solo tiene sentido ante fallos transitorios
// (inestabilidad de red, límite de velocidad, 5xx del otro extremo); insistir con espera progresiva ante un
// fallo permanente no va a funcionar y además entierra el error real entre los registros de reintentos.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent marca err como fallo permanente. Si err es nil devuelve nil,
// para poder escribir `return Permanent(someCheck())`.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent informa si la cadena de err lleva la marca de fallo permanente.
func IsPermanent(err error) bool {
	var pe *PermanentError
	return errors.As(err, &pe)
}

// ---- helpers de lectura de configuración ----
//
// La configuración del canal viene de una columna JSONB de la base; tras deserializarla con encoding/json es
// un map[string]any en el que todos los números son float64 y los arreglos son []any. Los siguientes helpers
// unifican esa conversión y toleran las desviaciones de tipo que aparecen cuando el usuario deja campos
// vacíos en la UI (p. ej., escribir el puerto como cadena).

// cfgString obtiene un valor de tipo cadena y siempre recorta los espacios de los extremos: es muy fácil
// arrastrarlos al copiar y pegar desde un formulario web.
func cfgString(cfg map[string]any, key string) string {
	v, ok := cfg[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// cfgInt obtiene un valor entero; acepta tanto float64 (lo normal en JSON) como cadena.
func cfgInt(cfg map[string]any, key string) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// cfgBool obtiene un valor booleano; también acepta las cadenas "true"/"1".
func cfgBool(cfg map[string]any, key string) bool {
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

// cfgStrings obtiene un arreglo de cadenas; recorta los espacios y descarta las cadenas vacías.
func cfgStrings(cfg map[string]any, key string) []string {
	raw, ok := cfg[key].([]any)
	if !ok {
		// También acepta una sola cadena, para facilitar el envío del formulario cuando hay un único valor.
		if s := cfgString(cfg, key); s != "" {
			return []string{s}
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cfgMap obtiene un mapa de cadenas (p. ej., encabezados HTTP personalizados); recorta los espacios de claves
// y valores y descarta las claves vacías.
func cfgMap(cfg map[string]any, key string) map[string]string {
	raw, ok := cfg[key].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		out[k] = s
	}
	return out
}
