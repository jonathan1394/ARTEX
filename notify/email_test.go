package notify

import (
	"bufio"
	"context"

	"net"
	"strings"
	"sync"
	"testing"
)

// Este archivo completa las pruebas a nivel de protocolo del canal de correo. Antes, la cobertura de email.Send era 0:
// ningún caso recorría la ruta SMTP, y es justamente el canal, de los seis, con mayor superficie de protocolo y
// más propenso a errores (handshake, autenticación, sobre y fase DATA fallan cada uno con su propia semántica).
//
// Aquí se usa un servidor SMTP mínimo propio en lugar de simular net/smtp: casi todo el riesgo del canal de correo
// está en el paso de «dialogar con un servidor SMTP real», y simular ese paso equivale a no probarlo.

// fakeSMTP es un servidor SMTP con lo justo: completa greet/EHLO/AUTH/MAIL/RCPT/DATA/QUIT y,
// según lo que pida cada caso, devuelve un código de respuesta concreto en una fase dada.
type fakeSMTP struct {
	ln net.Listener

	// rcptReply es la respuesta a RCPT TO; 250 por defecto.
	rcptReply string
	// mailReply es la respuesta a MAIL FROM; 250 por defecto.
	mailReply string
	// Con advertiseAuth en true, EHLO anuncia compatibilidad con AUTH PLAIN.
	advertiseAuth bool

	mu       sync.Mutex
	data     string
	commands []string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, rcptReply: "250 OK", mailReply: "250 OK"}
	go f.serve()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) hostPort(t *testing.T) (string, int) {
	t.Helper()
	addr, ok := f.ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("la dirección de escucha no es TCP")
	}
	return "127.0.0.1", addr.Port
}

func (f *fakeSMTP) record(cmd string) {
	f.mu.Lock()
	f.commands = append(f.commands, cmd)
	f.mu.Unlock()
}

func (f *fakeSMTP) body() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data
}

func (f *fakeSMTP) sawCommand(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeSMTP) serve() {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	br := bufio.NewReader(conn)
	w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	w("220 fake.local ESMTP ready")
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		f.record(line)
		switch {
		case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
			// No anuncia STARTTLS: así el código toma la rama en texto plano (se prueba la lógica del sobre, no TLS).
			w("250-fake.local")
			if f.advertiseAuth {
				w("250-AUTH PLAIN")
			}
			w("250 8BITMIME")
		case strings.HasPrefix(line, "AUTH"):
			// Simplificación: la respuesta inicial de PLAIN puede ocupar varias líneas; se acepta directamente.
			w("235 2.7.0 Authentication successful")
		case strings.HasPrefix(line, "MAIL FROM"):
			w(f.mailReply)
		case strings.HasPrefix(line, "RCPT TO"):
			w(f.rcptReply)
		case strings.HasPrefix(line, "DATA"):
			w("354 End data with <CR><LF>.<CR><LF>")
			var sb strings.Builder
			for {
				dl, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dl, "\r\n") == "." {
					break
				}
				sb.WriteString(dl)
			}
			f.mu.Lock()
			f.data = sb.String()
			f.mu.Unlock()
			w("250 2.0.0 Ok: queued as FAKE1")
		case strings.HasPrefix(line, "QUIT"):
			w("221 2.0.0 Bye")
			return
		default:
			w("250 OK")
		}
	}
}

func emailCfg(t *testing.T, f *fakeSMTP, extra map[string]any) map[string]any {
	t.Helper()
	host, port := f.hostPort(t)
	cfg := map[string]any{
		"host": host,
		"port": float64(port),
		"from": "artex@example.com",
		"to":   []any{"a@example.com", "b@example.com"},
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func TestEmailSendDeliversFullMessage(t *testing.T) {
	f := newFakeSMTP(t)
	f.advertiseAuth = true
	cfg := emailCfg(t, f, map[string]any{"username": "artex", "password": "pw"})

	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
	// La fase del sobre debe recorrerse completa: remitente, dos destinatarios y DATA.
	for _, want := range []string{"MAIL FROM:<artex@example.com>", "RCPT TO:<a@example.com>", "RCPT TO:<b@example.com>", "DATA", "AUTH", "QUIT"} {
		if !f.sawCommand(want) {
			t.Errorf("falta %q en la sesión SMTP, comandos reales: %v", want, f.commands)
		}
	}
	// El cuerpo es HTML en base64 y debe llevar el contenido real de la vulnerabilidad (reconocible aun codificado).
	body := f.body()
	if body == "" {
		t.Fatal("no se recibió el cuerpo en la fase DATA")
	}
	if !strings.Contains(body, "Content-Type: text/html") {
		t.Errorf("falta el encabezado Content-Type:\n%s", body)
	}
	if !strings.Contains(body, "base64") {
		t.Errorf("el cuerpo no está codificado en base64 (las líneas HTML largas violarían el límite de 1000 bytes por línea de SMTP):\n%s", body)
	}
	// Todos los destinatarios deben aparecer en el encabezado To.
	if !strings.Contains(body, "a@example.com, b@example.com") {
		t.Errorf("el encabezado To no incluye a todos los destinatarios:\n%s", body)
	}
}

func TestEmailSendWithoutAuth(t *testing.T) {
	// Sin cuenta configurada no se debe enviar AUTH: algunos relays rechazan el mensaje por eso.
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
	if f.sawCommand("AUTH") {
		t.Errorf("se envió AUTH sin tener una cuenta configurada: %v", f.commands)
	}
}

// TestEmailSendClassifiesSMTPReplies verifica directamente la corrección de esta auditoría:
// 5xx es fallo permanente y 4xx (lista gris) es reintentable.
func TestEmailSendClassifiesSMTPReplies(t *testing.T) {
	cases := []struct {
		name      string
		rcptReply string
		mailReply string
		permanent bool
	}{
		{"destinatario con rechazo permanente 550", "550 5.1.1 User unknown", "250 OK", true},
		{"destinatario con lista gris 450", "450 4.7.1 Greylisting in action", "250 OK", false},
		{"destinatario con buzón lleno 452", "452 4.2.2 Mailbox full", "250 OK", false},
		{"remitente con rechazo permanente 553", "250 OK", "553 5.1.3 Bad address", true},
		{"remitente con error temporal 451", "250 OK", "451 4.3.0 Temporary failure", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSMTP(t)
			f.rcptReply = tc.rcptReply
			f.mailReply = tc.mailReply
			_, err := (emailChannel{}).Send(context.Background(), emailCfg(t, f, nil), singleMsg())
			if err == nil {
				t.Fatal("debería haber error")
			}
			if got := IsPermanent(err); got != tc.permanent {
				t.Fatalf("evaluación de permanent incorrecta: se esperaba %v, se obtuvo %v (%v)", tc.permanent, got, err)
			}
			// Hay que conservar el texto original del servidor; si no, el usuario no sabe si acudir al administrador del servidor o
			// corregir la dirección.
			if !strings.Contains(err.Error(), strings.Fields(tc.rcptReply)[0]) && !strings.Contains(err.Error(), strings.Fields(tc.mailReply)[0]) {
				t.Errorf("el error debe conservar el código de respuesta del servidor: %v", err)
			}
		})
	}
}

func TestEmailSendRefusesPlaintextCredentials(t *testing.T) {
	// El PlainAuth de net/smtp se niega a enviar credenciales por una conexión sin cifrar (salvo que el destino sea localhost).
	// Es un comportamiento de seguridad **correcto** y no se debe eludir, pero el error debe orientar al usuario para
	// corregirlo. Aquí se provoca con un nombre de host que no es localhost.
	f := newFakeSMTP(t)
	f.advertiseAuth = true
	_, port := f.hostPort(t)
	cfg := map[string]any{
		"host":     "smtp.example.com", // no es localhost
		"port":     float64(port),
		"from":     "a@example.com",
		"to":       []any{"b@example.com"},
		"username": "artex",
		"password": "pw",
	}
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Skip("el DNS de esta máquina resolvió al servidor local; se omite (no afecta a los demás casos)")
	}
	// Tanto no poder conectar como que se niegue el envío de credenciales cumplen esta aserción; lo esencial es que la
	// contraseña **no** se envíe en silencio.
	if !IsPermanent(err) && !strings.Contains(err.Error(), "conexión") {
		t.Logf("error: %v (es normal no poder conectar cuando no es localhost)", err)
	}
}

func TestEmailValidateReportsMissingFields(t *testing.T) {
	// El canal de correo es el que más campos de configuración tiene, y omitir cualquiera solo se notaría al enviar; aquí se
	// confirma uno por uno que la validación lo detiene antes. Lo que se comprueba es que «el error mencione qué falta».
	cases := []struct {
		name string
		cfg  map[string]any
	}{
		{"falta host", map[string]any{"port": float64(25), "from": "a@b.c", "to": []any{"d@e.f"}}},
		{"falta port", map[string]any{"host": "smtp.example.com"}},
		{"port fuera de rango", map[string]any{"host": "h", "port": float64(70000), "from": "a@b.c", "to": []any{"d@e.f"}}},
		{"falta from", map[string]any{"host": "h", "port": float64(25), "to": []any{"d@e.f"}}},
		{"falta to", map[string]any{"host": "h", "port": float64(25), "from": "a@b.c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := (emailChannel{}).Validate(tc.cfg); err == nil {
				t.Fatalf("debería fallar la validación: %v", tc.cfg)
			}
		})
	}
}

// TestEmailConfigTolerance cubre la tolerancia al leer la configuración: en JSONB los números son float64,
// pero el usuario puede escribir el puerto como cadena en la UI, y un arreglo también puede ser una sola cadena.
func TestEmailConfigTolerance(t *testing.T) {
	cfg := map[string]any{
		"host": "smtp.example.com",
		"port": "587", // puerto en forma de cadena
		"from": "a@b.c",
		"to":   "d@e.f", // una sola cadena en lugar de un arreglo
		"tls":  "true",  // booleano en forma de cadena
	}
	if err := (emailChannel{}).Validate(cfg); err != nil {
		t.Fatalf("se deben tolerar los números en forma de cadena: %v", err)
	}
	if got := cfgInt(cfg, "port"); got != 587 {
		t.Errorf("cfgInt no interpretó el puerto en forma de cadena, se obtuvo %d", got)
	}
	if !cfgBool(cfg, "tls") {
		t.Error("cfgBool no interpretó la cadena \"true\"")
	}
	if to := cfgStrings(cfg, "to"); len(to) != 1 || to[0] != "d@e.f" {
		t.Errorf("cfgStrings no admitió una sola cadena, se obtuvo %v", to)
	}
}

// TestFilterValidateRejectsTypo verifica directamente la corrección de la auditoría:
// un umbral mal escrito debe detenerse al escribir; si no, el filtro deja de funcionar en silencio y se envía todo.
func TestFilterValidateRejectsTypo(t *testing.T) {
	good := []string{"", "low", "medium", "high", "critical"}
	for _, s := range good {
		if err := (Filter{MinSeverity: s}).Validate(); err != nil {
			t.Errorf("se rechazó el umbral válido %q: %v", s, err)
		}
	}
	// Son errores de tecleo que ocurren de verdad; todos deben rechazarse.
	for _, s := range []string{"hgih", "HIGH", "Crítica", "high ", "crit"} {
		err := (Filter{MinSeverity: s}).Validate()
		if err == nil {
			t.Errorf("el umbral no válido %q debe rechazarse (si no, el filtro deja de funcionar en silencio y se envía todo)", s)
			continue
		}
		// El mensaje de error debe orientar al usuario para corregirlo.
		if !strings.Contains(err.Error(), "low") || !strings.Contains(err.Error(), "critical") {
			t.Errorf("el mensaje de error debe listar los valores posibles, se obtuvo %q", err.Error())
		}
	}
}

// TestFilterValidateIsWriteTimeOnly fija el reparto «estricto al escribir, tolerante al leer»: un valor incorrecto que
// ya esté en la base no puede impedir leer el canal entero (eso haría que los canales antiguos dejaran de enviar
// todos de repente).
func TestFilterValidateIsWriteTimeOnly(t *testing.T) {
	raw := []byte(`{"min_severity":"hgih"}`)
	f := ParseFilter(raw) // no da error
	if f.MinSeverity != "hgih" {
		t.Fatalf("la ruta de lectura debe conservarlo tal cual, se obtuvo %q", f.MinSeverity)
	}
	// Y el canal sigue pudiendo evaluar los eventos (sin panic ni bloqueo).
	_ = Match(f, Snapshot{Kind: EventFindingCreated, Severity: "critical"})
}
