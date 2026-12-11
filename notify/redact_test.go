package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Este archivo contiene pruebas de un invariante: **ningún** texto de error que salga de una implementación de canal puede
// llevar credenciales.
//
// Por qué un archivo aparte: los primeros casos de los canales solo cubrían la ruta exitosa y los errores de negocio de
// la plataforma, sin mirar los fallos de la capa de transporte. Y son justo los errores de transporte (conexión
// rechazada/fallo de DNS/tiempo agotado) los más peligrosos: el *url.Error que devuelve http.Client.Do imprime la
// **URL completa** en el texto de error, y las credenciales de las plataformas de esta función están en la URL. Por
// esa cadena llegaban a cuatro salidas:
//
//	notification_deliveries.last_error         → se guarda en texto plano en la base
//	respuesta de GET /api/notify/deliveries    → elude el enmascarado de la configuración y llega al navegador
//	registros del servidor                     → a menudo se envían fuera y se conservan
//	respuesta 502 de la API de envío de prueba → se muestra directamente en el frontend
//
// Por eso aquí no se prueba una sola función, sino que se hace con cada canal una solicitud real que falla con certeza y
// se comprueba que en el texto de error no aparezca la credencial.

// credentialCases cubre todas las formas de canal con «la credencial en la URL»: DingTalk/WeCom en la query,
// Feishu al final de la ruta y Telegram en el tramo medio de la ruta.
var credentialCases = []struct {
	name   string
	ch     Channel
	cfg    map[string]any
	secret string
}{
	{
		name:   "access_token de DingTalk en la query",
		ch:     dingTalkChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/robot/send?access_token=" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "key de WeCom en la query",
		ch:     weComChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/cgi-bin/webhook/send?key=" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "hook id de Feishu al final de la ruta",
		ch:     feishuChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/open-apis/bot/v2/hook/" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "bot token de Telegram en el tramo medio de la ruta",
		ch:     telegramChannel{},
		cfg:    map[string]any{"bot_token": leakProbeToken, "chat_id": "1", "base_url": "http://127.0.0.1:1"},
		secret: leakProbeToken,
	},
	{
		name:   "secreto de firma de DingTalk",
		ch:     dingTalkChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/robot/send", "secret": leakProbeToken},
		secret: leakProbeToken,
	},
}

// leakProbeToken es un valor centinela que nunca podría ser una credencial real; se usa para buscarlo en los textos de
// error.
const leakProbeToken = "LEAKPROBE0123456789abcdef"

// TestChannelErrorsNeverLeakCredentials es el invariante central.
func TestChannelErrorsNeverLeakCredentials(t *testing.T) {
	for _, tc := range credentialCases {
		t.Run(tc.name, func(t *testing.T) {
			// Destino que falla con certeza: en 127.0.0.1:1 no escucha nadie y se recorre la ruta de conexión rechazada.
			_, err := tc.ch.Send(context.Background(), tc.cfg, Message{
				Items: []Item{{FindingID: 1, Severity: "high", Name: "Sonda de fuga"}},
			})
			if err == nil {
				t.Fatal("con una dirección inalcanzable debería haber error")
			}
			assertNoSecret(t, err.Error(), tc.secret)
		})
	}
}

// TestChannelErrorsNeverLeakCredentialsInPermanentPath cubre la rama de fallo permanente: los fallos de validación de la
// URL, los errores de negocio de la plataforma, etc. también propagan texto de error, que tampoco puede llevar
// credenciales.
func TestChannelErrorsNeverLeakCredentialsInPermanentPath(t *testing.T) {
	cases := []struct {
		name string
		ch   Channel
		cfg  map[string]any
	}{
		// La dirección lleva la credencial pero su formato no es válido → activa las ramas de validateHTTPURL / url.Parse.
		{"dirección de DingTalk no válida", dingTalkChannel{}, map[string]any{"webhook": "file:///" + leakProbeToken}},
		{"dirección de WeCom no válida", weComChannel{}, map[string]any{"webhook": "gopher://" + leakProbeToken}},
		{"dirección de Feishu no válida", feishuChannel{}, map[string]any{"webhook": "ftp://" + leakProbeToken + "/hook"}},
		{"dirección de la API de Telegram no válida", telegramChannel{}, map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": "file://" + leakProbeToken}},
		{"dirección del Webhook genérico no válida", webhookChannel{}, map[string]any{"url": "javascript:" + leakProbeToken}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.ch.Send(context.Background(), tc.cfg, Message{Items: []Item{{Severity: "high"}}})
			if err == nil {
				t.Fatal("una configuración no válida debería dar error")
			}
			assertNoSecret(t, err.Error(), leakProbeToken)
		})
	}
}

func assertNoSecret(t *testing.T, text, secret string) {
	t.Helper()
	if strings.Contains(text, secret) {
		t.Fatalf("el texto de error filtró la credencial %q:\n    %s", secret, text)
	}
}

func TestRedactRequestTargetKeepsOnlySchemeAndHost(t *testing.T) {
	cases := map[string]string{
		"https://oapi.dingtalk.com/robot/send?access_token=S1":    "https://oapi.dingtalk.com/…",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=S2": "https://qyapi.weixin.qq.com/…",
		"https://open.feishu.cn/open-apis/bot/v2/hook/S3":         "https://open.feishu.cn/…",
		"https://api.telegram.org/botS4/sendMessage":              "https://api.telegram.org/…",
		"http://10.0.0.5:8080/hook":                               "http://10.0.0.5:8080/…",
	}
	for in, want := range cases {
		got := redactRequestTarget(in)
		if got != want {
			t.Errorf("redactRequestTarget(%q) = %q, se esperaba %q", in, got, want)
		}
		// El resultado ya ocultado no puede contener ningún fragmento de ruta/query de la dirección original.
		if parts := strings.SplitN(in, "://", 2); len(parts) == 2 {
			if hostAndRest := strings.SplitN(parts[1], "/", 2); len(hostAndRest) == 2 && hostAndRest[1] != "" {
				if strings.Contains(got, hostAndRest[1]) {
					t.Errorf("tras ocultar los datos aún queda el fragmento de ruta/query %q: %q", hostAndRest[1], got)
				}
			}
		}
	}
	// Con una entrada que no se puede interpretar, nunca se devuelve la cadena original.
	for _, bad := range []string{"", "://", "not a url", "http://"} {
		if got := redactRequestTarget(bad); strings.Contains(got, bad) && bad != "" {
			t.Errorf("la entrada no interpretable %q se devolvió como %q", bad, got)
		}
	}
}

// TestRedactTransportErrorStripsURL apunta directamente al tipo concreto *url.Error: es el que devuelve http.Client.Do y
// también el primer punto donde se produce la fuga.
func TestRedactTransportErrorStripsURL(t *testing.T) {
	inner := errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	uerr := &url.Error{
		Op:  "Post",
		URL: "https://api.telegram.org/bot" + leakProbeToken + "/sendMessage",
		Err: inner,
	}
	got := redactTransportError(uerr)
	assertNoSecret(t, got, leakProbeToken)
	if !strings.Contains(got, "api.telegram.org") {
		t.Errorf("se debe conservar el host para el diagnóstico, se obtuvo %q", got)
	}
	if !strings.Contains(got, "connection refused") {
		t.Errorf("se debe conservar la causa subyacente para el diagnóstico, se obtuvo %q", got)
	}
	// Op también se conserva (saber si era POST o GET ayuda al diagnóstico).
	if !strings.Contains(got, "Post") {
		t.Errorf("se debe conservar el nombre de la operación, se obtuvo %q", got)
	}
}

// TestRedactURLsInTextHandlesFallback cubre la ruta de respaldo: las direcciones en errores propios que no son *url.Error
// (como los que devuelve la política de redirección) también deben eliminarse.
func TestRedactURLsInTextHandlesFallback(t *testing.T) {
	in := fmt.Sprintf("Se rechaza la redirección a otro host (a.example → http://b.example/bot%s/send)", leakProbeToken)
	got := redactURLsInText(in)
	assertNoSecret(t, got, leakProbeToken)
	if !strings.Contains(got, "http://b.example/…") {
		t.Errorf("se debe reemplazar la dirección por su forma oculta, se obtuvo %q", got)
	}
	// El texto sin direcciones se conserva tal cual.
	if plain := "dial tcp: connection refused"; redactURLsInText(plain) != plain {
		t.Error("un texto sin direcciones no debe modificarse")
	}
}

// TestCrossHostRedirectRefused cubre «credencial en la URL + seguir un salto a otro host = entregar la credencial».
// Los dos servicios httptest escuchan en puertos distintos de 127.0.0.1; con puerto distinto el Host es distinto,
// lo que forma justamente un salto a otro host.
func TestCrossHostRedirectRefused(t *testing.T) {
	var hit bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/robot/send?access_token="+leakProbeToken, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": redirector.URL + "/robot/send?access_token=" + leakProbeToken},
		Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("la redirección a otro host debería rechazarse")
	}
	if hit {
		t.Fatal("se accedió al destino del salto: la credencial ya se filtró con la redirección")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestSameHostRedirectAllowed es el caso inverso: los saltos dentro del mismo host (p. ej., agregar la barra final) deben
// seguir funcionando; si no, se bloquearían también flujos de trabajo normales.
func TestSameHostRedirectAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robot/send" {
			// Salto dentro del mismo host y el mismo puerto.
			http.Redirect(w, r, "/robot/send/", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	if _, err := (dingTalkChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"},
		Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("la redirección dentro del mismo host no debe rechazarse: %v", err)
	}
}
