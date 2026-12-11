package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// emailDialTimeout / emailSessionTimeout limitan, respectivamente, la conexión y la sesión SMTP completa.
// net/smtp no tiene ningún mecanismo propio de tiempo límite; sin estos dos, un extremo trabado dejaría la
// goroutine de envío colgada para siempre, y como el dispatcher procesa en serie con una sola goroutine,
// equivaldría a detener todo el sistema de notificaciones.
const (
	emailDialTimeout    = 10 * time.Second
	emailSessionTimeout = 45 * time.Second
)

// emailChannel implementa el envío de correo por SMTP.
type emailChannel struct{}

func (emailChannel) Kind() string { return KindEmail }

// El correo no tiene límite de velocidad de plataforma, pero no conviene usarlo para inundar; se pone un
// valor predeterminado holgado.
func (emailChannel) DefaultRatePerMin() int { return 60 }

// Solo se enmascara la contraseña. El host SMTP, la cuenta y los destinatarios no son secretos; enmascararlos
// solo complicaría la edición.
func (emailChannel) SecretKeys() []string { return []string{"password"} }

// host/port deciden a qué servidor se entrega la contraseña; tls decide si el transporte va cifrado. Si cambia
// cualquiera de los tres, hay que volver a indicar la contraseña; de paso, «desactivar TLS» obliga a incluir
// la credencial de forma explícita y deja de ser un cambio hecho de pasada.
func (emailChannel) DestinationKeys() []string { return []string{"host", "port", "tls"} }

func (emailChannel) Validate(cfg map[string]any) error {
	if cfgString(cfg, "host") == "" {
		return errors.New("Falta la dirección del servidor SMTP")
	}
	port := cfgInt(cfg, "port")
	if port <= 0 || port > 65535 {
		return errors.New("El puerto SMTP no es válido (debe estar entre 1 y 65535)")
	}
	if cfgString(cfg, "from") == "" {
		return errors.New("Falta la dirección del remitente")
	}
	if len(cfgStrings(cfg, "to")) == 0 {
		return errors.New("Se necesita al menos una dirección de destinatario")
	}
	return nil
}

func (c emailChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	host := cfgString(cfg, "host")
	port := cfgInt(cfg, "port")
	from := cfgString(cfg, "from")
	to := cfgStrings(cfg, "to")
	username := cfgString(cfg, "username")
	password := cfgString(cfg, "password")
	implicitTLS := cfgBool(cfg, "tls")

	msg, err := buildEmailMessage(from, to, m)
	if err != nil {
		return 0, Permanent(err)
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	client, err := emailDial(ctx, addr, host, implicitTLS)
	if err != nil {
		return 0, err
	}
	defer client.Close()

	// STARTTLS: se sube a cifrado si el otro extremo lo admite. En una sesión en texto plano no se pueden enviar
	// credenciales (ver la explicación de auth más abajo).
	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return 0, fmt.Errorf("falló STARTTLS: %w", err)
			}
		}
	}
	if username != "" {
		if err := client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
			// smtp.PlainAuth se niega a enviar credenciales por una conexión sin cifrar (salvo que el destino sea localhost).
			// Es un comportamiento de seguridad **correcto** y no se debe eludir, pero hay que explicar bien el motivo;
			// si no, el usuario solo verá «unencrypted connection» sin saber qué hacer.
			if strings.Contains(err.Error(), "unencrypted connection") {
				return 0, Permanent(fmt.Errorf("no se envían las credenciales porque la conexión no está cifrada; habilita TLS, usa el puerto 465 (TLS implícito) o marca «Habilitar TLS» (%w)", err))
			}
			return 0, Permanent(fmt.Errorf("falló la autenticación SMTP: %w", err))
		}
	}
	if err := client.Mail(from); err != nil {
		return 0, smtpStageError(fmt.Sprintf("Se rechazó el remitente %s", from), err)
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return 0, smtpStageError(fmt.Sprintf("Se rechazó el destinatario %s", rcpt), err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return 0, fmt.Errorf("falló SMTP DATA: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return 0, fmt.Errorf("falló la escritura del cuerpo del correo: %w", err)
	}
	if err := w.Close(); err != nil {
		return 0, fmt.Errorf("falló el envío del correo: %w", err)
	}
	// Que falle Quit no cambia el hecho de que «el servidor ya aceptó el correo», así que se ignora su error.
	_ = client.Quit()
	// El correo no se trunca por longitud (se envía todo el cuerpo HTML), así que el lote completo cuenta como entregado.
	return len(m.Items), nil
}

// emailDial establece la conexión SMTP.
//
// implicitTLS=true usa el modo «TLS desde que se conecta», como en el 465; con false se conecta en texto plano
// por 25/587 y luego hace STARTTLS. No se pueden mezclar: enviar un greeting en texto plano al puerto 465 hace
// que el otro extremo corte la conexión de inmediato.
//
// El plazo de la sesión se fija **al conectar** (y no después), porque el Client de net/smtp guarda la conexión
// subyacente en un campo no exportado y desde fuera no se puede obtener; una vez entregada la conexión, solo
// queda como respaldo el deadline fijado de antemano. De paso, esto también cubre los bloqueos durante el
// handshake.
// Control usa blockInternalDial, la misma protección que comparten los canales HTTP. Sin ella, SMTP sería el
// hueco de toda la protección contra SSRF: con host 169.254.169.254 o 127.0.0.1 se conectaría sin más, y
// cuando falla el handshake, smtp.NewClient mete en el error la línea devuelta por el otro extremo, que a
// través de last_error la API del historial de envíos devuelve: una primitiva de lectura semiciega. La
// diferencia de tiempo entre «conexión rechazada» y «tiempo agotado» también serviría para sondear puertos. La
// fase de conexión es donde realmente se aplica, y también cubre el DNS rebinding.
func emailDial(ctx context.Context, addr, host string, implicitTLS bool) (*smtp.Client, error) {
	d := &net.Dialer{Timeout: emailDialTimeout, Control: blockInternalDial}
	var conn net.Conn
	var err error
	if implicitTLS {
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("falló la conexión con el servidor SMTP: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(emailSessionTimeout))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("falló la negociación SMTP: %w", err)
	}
	return client, nil
}

// smtpStageError clasifica el fallo de una etapa como «reintentable» o «permanente» según el código de
// respuesta SMTP.
//
// Por qué hay que distinguirlos: en SMTP, 4xx y 5xx significan cosas totalmente distintas:
//   - 4xx (450 lista gris, 451 error local, 452 almacenamiento insuficiente) es un rechazo **temporal** y lo
//     correcto es reintentar más tarde; sobre todo la lista gris, que aparece en casi todo primer envío.
//   - 5xx (550 usuario inexistente, 553 dirección no válida) es un rechazo permanente; reintentar no sirve.
//
// Si todo se tratara como fallo permanente, un servidor de correo con lista gris haría que **cada** aviso
// cayera en failed tras el primer intento, y ese es justo el caso en que más útil es el reintento automático.
// El código de respuesta son los tres primeros dígitos del texto de error; si no se puede obtener, se trata
// como reintentable (es mejor probar una vez de más que dar por muerto un posible fallo transitorio por no
// poder interpretarlo).
func smtpStageError(what string, err error) error {
	code := smtpReplyCode(err.Error())
	if code >= 500 && code < 600 {
		return Permanent(fmt.Errorf("%s: %w", what, err))
	}
	return fmt.Errorf("%s: %w", what, err)
}

// smtpReplyCode obtiene el código de respuesta de tres dígitos al inicio del texto de error SMTP; si no lo
// encuentra devuelve 0. net/smtp no exporta un campo con el código, solo se puede sacar del texto; el formato
// es «450 4.7.1 ...».
func smtpReplyCode(text string) int {
	if len(text) < 3 {
		return 0
	}
	n, err := strconv.Atoi(text[:3])
	if err != nil {
		return 0
	}
	return n
}

// buildEmailMessage arma el correo completo según RFC 5322.
//
// El cuerpo se codifica en base64 por dos razones: primero, SMTP exige que cada línea no pase de 1000 bytes, y
// en un cuerpo HTML (sobre todo en los correos de resumen) es fácil que haya líneas larguísimas; segundo, en
// base64 nunca aparece una línea que empiece con ".", lo que evita tener que escapar puntos en SMTP.
func buildEmailMessage(from string, to []string, m Message) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	// Los asuntos en chino deben codificarse según RFC 2047; si no, el cliente los muestra como texto ilegible.
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", htmlTitle(m)))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	// El correo no tiene un límite estricto de longitud, por eso no se trunca el cuerpo.
	b.WriteString("\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(htmlBody(m, 0)))
	// El base64 se parte en líneas de 76 caracteres, conforme a RFC 2045.
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded + "\r\n")
	return b.String(), nil
}
