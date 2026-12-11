package notify

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// Este archivo cubre dos refuerzos relacionados:
//   ① la dirección de envío no puede usar el servidor como trampolín hacia la red interna / metadatos de la nube (SSRF)
//   ② el mensaje de error de la validación de direcciones no puede revelar las credenciales que contiene la dirección
//
// Sobre el entorno de pruebas: muchos casos de este paquete usan receptores httptest falsos en 127.0.0.1, que la
// protección bloquea por defecto. Por eso TestMain activa AllowLocalTargetsEnv para todos, y cada caso de SSRF de
// abajo lo limpia de forma explícita para comprobar el comportamiento de **rechazo por defecto**.

func TestMain(m *testing.M) {
	// Permite que los casos normales conecten con el receptor falso local; los casos de SSRF lo limpian temporalmente por su
	// cuenta.
	_ = os.Setenv(AllowLocalTargetsEnv, "1")
	os.Exit(m.Run())
}

// TestDialGuardRejectsLoopbackByDefault es la aserción central de la protección contra SSRF:
// con la configuración predeterminada, un envío a una dirección de loopback debe rechazarse en la **capa de conexión**.
func TestDialGuardRejectsLoopbackByDefault(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "") // cierra la salida de escape = comportamiento predeterminado
	_, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("por defecto no se debe permitir el envío a direcciones de loopback")
	}
	if hit {
		t.Fatal("la solicitud llegó al servicio local: la protección no funcionó")
	}
	// El mensaje de error debe indicar al usuario cómo permitirlo (un relay SMTP local es una configuración legítima).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("el mensaje de rechazo debe explicar cómo permitirlo de forma explícita: %v", err)
	}
}

// TestDialGuardAllowsLoopbackWhenOptedIn es el caso inverso: si se activa de forma explícita debe funcionar; si no,
// quedarían inutilizados de golpe despliegues legítimos como un postfix local o un relay de red interna.
func TestDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("tras permitirlo de forma explícita se debería poder enviar: %v", err)
	}
}

func TestIsBlockedDialIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1",
		"169.254.169.254", // endpoint de metadatos de la nube: la razón principal de que exista esta función
		"169.254.1.1", "fe80::1",
		"0.0.0.0", "::",
		"224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", // la forma IPv4-mapped debe convertirse antes de evaluarla; si no, es una vía para eludirla
		"",
	}
	for _, s := range blocked {
		if !isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s debería rechazarse", s)
		}
	}
	// Las redes privadas RFC1918 se **permiten a propósito**: un Mattermost o relay SMTP autoalojado en la red interna es un
	// uso legítimo habitual. Esta aserción deja fija la decisión: si en el futuro alguien agrega de pasada la revisión de
	// redes privadas, fallará aquí y obligará a tomar una decisión consciente (en lugar de inutilizar en silencio una
	// parte de los despliegues).
	allowed := []string{"10.0.0.5", "172.16.3.4", "192.168.1.10", "8.8.8.8", "2606:4700::1111"}
	for _, s := range allowed {
		if isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s debería permitirse (una red privada es un destino de envío legítimo y habitual)", s)
		}
	}
}

// TestValidateHTTPURLRejectsLiteralPrivateTargets cubre el aviso anticipado de la fase de configuración: una IP literal
// debe rechazarse al guardar, sin esperar al primer envío fallido.
func TestValidateHTTPURLRejectsLiteralPrivateTargets(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	for _, raw := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
	} {
		if err := validateHTTPURL(raw); err == nil {
			t.Errorf("%s debería rechazarse en la fase de configuración", raw)
		}
	}
	// Las direcciones públicas y las privadas pasan con normalidad (las privadas se dejan para la fase de conexión, que no
	// las bloquea).
	for _, raw := range []string{"https://oapi.dingtalk.com/robot/send", "http://10.0.0.9/hook"} {
		if err := validateHTTPURL(raw); err != nil {
			t.Errorf("%s debería pasar la validación: %v", raw, err)
		}
	}
}

// TestValidateHTTPURLErrorNeverLeaksCredentials es la rama que, según señaló la auditoría, se me pasó en la ronda anterior.
//
// Cuando url.Parse **falla** devuelve un *url.Error, cuyo Error() contiene la dirección original completa. En la ronda
// anterior solo limpié los datos sensibles del error que devuelve http.Client.Do y se me escapó este punto; y los
// casos de «ruta de fallo permanente» que agregué entonces (file://, gopher://, ftp://) en realidad url.Parse los
// interpreta sin problema y van por la rama del scheme, así que tener todo en verde no demostraba que esta ruta
// fuera segura: era una garantía falsa.
func TestValidateHTTPURLErrorNeverLeaksCredentials(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/%zz?access_token=" + leakProbeToken,         // escape de porcentaje no válido
		"https://a.example.com:port/x?access_token=" + leakProbeToken, // puerto no numérico
		"http://[::1?access_token=" + leakProbeToken,                  // corchetes sin cerrar
	}
	for _, raw := range cases {
		// Primero se confirma que esta entrada **de verdad** hace fallar url.Parse. Sin este paso, el caso podría irse por otra
		// rama sin que nadie lo notara (así surgió la garantía falsa de la ronda anterior).
		if _, err := url.Parse(raw); err == nil {
			t.Errorf("%q debería fallar al interpretarse; si no, este caso no cubre la rama buscada", raw)
			continue
		}
		err := validateHTTPURL(raw)
		if err == nil {
			t.Errorf("%q debería fallar la validación", raw)
			continue
		}
		assertNoSecret(t, err.Error(), leakProbeToken)
	}
	// Confirma que el error envuelto en la capa del canal tampoco revela la dirección.
	t.Setenv(AllowLocalTargetsEnv, "")
	err := (dingTalkChannel{}).Validate(map[string]any{"webhook": cases[0]})
	if err == nil {
		t.Fatal("una dirección no válida debería fallar la validación")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestEmailDialGuardRejectsLoopbackByDefault cubre la protección de conexión del canal SMTP.
//
// Antes el canal de correo usaba un net.Dialer a secas y era el único hueco de toda la protección contra SSRF: con host
// 169.254.169.254 o 127.0.0.1 se conectaba sin más, y cuando falla el handshake, smtp.NewClient mete en el error la
// línea devuelta por el otro extremo, que a través de last_error la API del historial de envíos devuelve: justo la
// primitiva de lectura semiciega que los demás canales ya habían cerrado. La diferencia de tiempo entre «conexión
// rechazada» y «tiempo agotado» también serviría para sondear puertos.
//
// El TestMain de este paquete activa AllowLocalTargetsEnv de forma global (muchos casos usan receptores falsos en
// 127.0.0.1), así que este caso debe limpiarlo por su cuenta; si no, pasaría con o sin la protección, que es
// justamente la razón por la que en su momento ninguna prueba descubrió el hueco.
func TestEmailDialGuardRejectsLoopbackByDefault(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "") // cierra la salida de escape = comportamiento predeterminado
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Fatal("por defecto no se debe permitir el envío de correo a direcciones de loopback")
	}
	// La conexión ni siquiera debe establecerse: la protección la detiene en el hook Control y EHLO nunca llega a enviarse.
	if f.sawCommand("EHLO") || f.sawCommand("HELO") {
		t.Fatal("la sesión SMTP ya se estableció: la protección no funcionó")
	}
	// El mensaje de error debe indicar al usuario cómo permitirlo (un relay postfix local es una configuración legítima).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("el mensaje de rechazo debe explicar cómo permitirlo de forma explícita: %v", err)
	}
}

// TestEmailDialGuardAllowsLoopbackWhenOptedIn es el caso inverso complementario: si se activa de forma explícita, el envío
// debe funcionar con normalidad. Un SMTP autoalojado en la red interna o un relay local son despliegues muy comunes, y
// la protección no puede bloquearlos de forma indiscriminada.
func TestEmailDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("tras permitirlo de forma explícita, el SMTP local debería poder enviar: %v", err)
	}
	if !f.sawCommand("EHLO") {
		t.Fatal("no se vio EHLO: la sesión no llegó a establecerse")
	}
}
