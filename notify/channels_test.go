package notify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// singleMsg construye un mensaje individual con comillas y saltos de línea. Usa a propósito un título y un resumen con
// `"` y `\n`: son justo las entradas con las que la interpolación de plantillas produce JSON no válido con más
// facilidad.
func singleMsg() Message {
	return Message{
		Items: []Item{{
			FindingID: 42,
			Name:      `Riesgo de "inyección SQL" en el inicio de sesión`,
			VulnClass: "Inyección SQL",
			Severity:  "high",
			Summary:   "El parámetro id\nno se filtra y permite inyección",
			Assets:    []string{"a.example.com", "b.example.com"},
			DetailURL: "https://artex.local/function/findings/detail?id=42",
		}},
	}
}

// batchMsg construye un lote de mensajes de resumen.
func batchMsg(n int) Message {
	m := Message{Batch: true, WindowMinutes: 30, HomeURL: "https://artex.local/function/findings"}
	for i := 0; i < n; i++ {
		m.Items = append(m.Items, Item{
			FindingID: int64(i + 1),
			Name:      "漏洞" + itoa(i+1),
			VulnClass: "XSS",
			Severity:  "medium",
			Summary:   "反射型跨站脚本",
			Assets:    []string{"target.example.com"},
		})
	}
	return m
}

// capturePost levanta un receptor falso y pasa a la función de aserción el cuerpo y los encabezados recibidos.
func capturePost(t *testing.T, respBody string, assert func(t *testing.T, body map[string]any, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("el cuerpo de la solicitud no es JSON válido: %v\ntexto original: %s", err, raw)
			}
		}
		if assert != nil {
			assert(t, body, r)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDingTalkSendsActionCardWhenLinkPresent(t *testing.T) {
	srv := capturePost(t, `{"errcode":0,"errmsg":"ok"}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["msgtype"] != "actionCard" {
			t.Fatalf("con enlace de retorno se debe enviar actionCard, se obtuvo %v", body["msgtype"])
		}
		card, _ := body["actionCard"].(map[string]any)
		if card["singleURL"] != "https://artex.local/function/findings/detail?id=42" {
			t.Errorf("se perdió el enlace de retorno: %v", card["singleURL"])
		}
	})
	if _, err := (dingTalkChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

func TestDingTalkFallsBackToMarkdownForBatch(t *testing.T) {
	srv := capturePost(t, `{"errcode":0,"errmsg":"ok"}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["msgtype"] != "markdown" {
			t.Fatalf("el mensaje de resumen se debe enviar como markdown, se obtuvo %v", body["msgtype"])
		}
		md, _ := body["markdown"].(map[string]any)
		if !strings.Contains(md["text"].(string), "Últimos 30 minutos") {
			t.Errorf("al cuerpo del resumen le falta la ventana de tiempo: %v", md["text"])
		}
	})
	if _, err := (dingTalkChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, batchMsg(3)); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

// TestDingTalkBusinessErrorIsPermanent fija la evaluación de «HTTP 200 pero errcode distinto de 0».
// Si no se revisa errcode, un envío fallido se registra como exitoso: es una trampa común a todas las plataformas
// de mensajería chinas.
func TestDingTalkBusinessErrorIsPermanent(t *testing.T) {
	srv := capturePost(t, `{"errcode":310000,"errmsg":"keywords not in content"}`, nil)
	_, err := (dingTalkChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, singleMsg())
	if err == nil {
		t.Fatal("con errcode distinto de 0 debería haber error")
	}
	if !IsPermanent(err) {
		t.Fatalf("una palabra clave que no coincide es un error de configuración y debe marcarse como fallo permanente, se obtuvo %v", err)
	}
	if !strings.Contains(err.Error(), "310000") {
		t.Errorf("el mensaje de error debe incluir el código de error de la plataforma, se obtuvo %v", err)
	}
}

func TestWeComTruncatesCJKWithinByteLimit(t *testing.T) {
	var contentLen int
	srv := capturePost(t, `{"errcode":0,"errmsg":"ok"}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		md, _ := body["markdown"].(map[string]any)
		content, _ := md["content"].(string)
		contentLen = len(content)
		if !utf8.ValidString(content) {
			t.Fatal("tras truncar no es UTF-8 válido: WeCom rechazaría el mensaje completo")
		}
	})
	// Crea un resumen en chino lo bastante largo para superar sin duda los 4096 bytes.
	m := batchMsg(200)
	if _, err := (weComChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, m); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
	if contentLen > weComMarkdownLimit {
		t.Fatalf("el cuerpo de %d bytes supera el límite de WeCom de %d", contentLen, weComMarkdownLimit)
	}
	if contentLen == 0 {
		t.Fatal("el cuerpo está vacío")
	}
}

func TestWeComRateLimitIsRetryableButKeyErrorIsPermanent(t *testing.T) {
	limited := capturePost(t, `{"errcode":45009,"errmsg":"api freq out of limit"}`, nil)
	_, err := (weComChannel{}).Send(context.Background(), map[string]any{"webhook": limited.URL}, singleMsg())
	if err == nil || IsPermanent(err) {
		t.Fatalf("45009 es un límite de velocidad de ventana deslizante y debe poder reintentarse, se obtuvo %v", err)
	}

	badKey := capturePost(t, `{"errcode":93000,"errmsg":"invalid webhook url"}`, nil)
	_, err = (weComChannel{}).Send(context.Background(), map[string]any{"webhook": badKey.URL}, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("93000 es key no válida, no se arregla solo al reintentar y debe ser fallo permanente, se obtuvo %v", err)
	}
}

func TestFeishuCardStructureAndSign(t *testing.T) {
	const secret = "SECtest123"
	srv := capturePost(t, `{"code":0,"msg":"success"}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["msg_type"] != "interactive" {
			t.Fatalf("se debe enviar una tarjeta interactiva, se obtuvo %v", body["msg_type"])
		}
		card, _ := body["card"].(map[string]any)
		header, _ := card["header"].(map[string]any)
		if header["template"] != "orange" {
			t.Errorf("el nivel high debe usar el color orange, se obtuvo %v", header["template"])
		}
		// Si se configuró secret hay que enviar los parámetros de firma; si no, Feishu rechaza con 19021.
		if body["sign"] == nil || body["timestamp"] == nil {
			t.Fatalf("faltan los parámetros de firma: %v", body)
		}
		// Los elementos de la tarjeta deben incluir un botón cuya url apunte al detalle de la vulnerabilidad.
		elements, _ := card["elements"].([]any)
		foundButton := false
		for _, e := range elements {
			em, _ := e.(map[string]any)
			if em["tag"] != "action" {
				continue
			}
			actions, _ := em["actions"].([]any)
			for _, a := range actions {
				am, _ := a.(map[string]any)
				if am["url"] == "https://artex.local/function/findings/detail?id=42" {
					foundButton = true
				}
			}
		}
		if !foundButton {
			t.Fatal("la tarjeta no tiene un botón que apunte a la página de detalle")
		}
	})
	cfg := map[string]any{"webhook": srv.URL, "secret": secret}
	if _, err := (feishuChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

func TestFeishuWithoutSecretOmitsSign(t *testing.T) {
	srv := capturePost(t, `{"code":0,"msg":"success"}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["sign"] != nil || body["timestamp"] != nil {
			t.Fatalf("sin secret configurado no se deben enviar parámetros de firma: %v", body)
		}
	})
	if _, err := (feishuChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

func TestTelegramEscapesHTMLInUntrustedContent(t *testing.T) {
	var text string
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		text, _ = body["text"].(string)
		if body["parse_mode"] != "HTML" {
			t.Fatalf("se debe usar el modo de análisis HTML, se obtuvo %v", body["parse_mode"])
		}
	})
	m := Message{Items: []Item{{
		Severity: "high",
		// El título y el resumen vienen del objetivo analizado o de la salida del modelo: son contenido no confiable.
		Name:    `<script>alert(1)</script>`,
		Summary: "a & b < c",
	}}}
	if _, err := (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": srv.URL}, m); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
	if strings.Contains(text, "<script>") {
		t.Fatalf("HTML sin escapar, hay inyección: %q", text)
	}
	if !strings.Contains(text, "&lt;script&gt;") {
		t.Fatalf("se esperaba la entidad escapada, se obtuvo %q", text)
	}
	if !strings.Contains(text, "a &amp; b") {
		t.Fatalf("& sin escapar, se obtuvo %q", text)
	}
}

func TestTelegramErrorClassification(t *testing.T) {
	rateLimited := capturePost(t, `{"ok":false,"error_code":429,"description":"Too Many Requests"}`, nil)
	_, err := (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": rateLimited.URL}, singleMsg())
	if err == nil || IsPermanent(err) {
		t.Fatalf("429 debe poder reintentarse, se obtuvo %v", err)
	}

	forbidden := capturePost(t, `{"ok":false,"error_code":403,"description":"bot was blocked by the user"}`, nil)
	_, err = (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": forbidden.URL}, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("403 es un problema de configuración y debe ser fallo permanente, se obtuvo %v", err)
	}
}

func TestWebhookDefaultTemplateProducesValidJSON(t *testing.T) {
	// Esta es la razón de ser de la plantilla predeterminada: cuando el título lleva comillas y saltos de línea, cualquier
	// escritura ingenua como `"title": "{{.Title}}"` produce JSON no válido. Con {{json .}} no ocurre.
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["title"] != `[🟠 Alta] Riesgo de "inyección SQL" en el inicio de sesión` {
			t.Errorf("el título no se recuperó correctamente: %v", body["title"])
		}
		items, _ := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items debe tener 1 elemento, se obtuvo %d", len(items))
		}
		it, _ := items[0].(map[string]any)
		if it["summary"] != "El parámetro id\nno se filtra y permite inyección" {
			t.Errorf("el resumen no se recuperó correctamente: %v", it["summary"])
		}
		// Los números deben ser números JSON y no cadenas (escribir algo como json:"...,string" cae en esta trampa).
		if _, ok := it["finding_id"].(float64); !ok {
			t.Errorf("finding_id debe ser un número, se obtuvo %T", it["finding_id"])
		}
	})
	if _, err := (webhookChannel{}).Send(context.Background(), map[string]any{"url": srv.URL}, singleMsg()); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

func TestWebhookCustomTemplateAndHeaders(t *testing.T) {
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, r *http.Request) {
		if r.Header.Get("X-Token") != "s3cret" {
			t.Errorf("se perdió el encabezado personalizado: %v", r.Header)
		}
		if body["msg"] != "3 条" {
			t.Errorf("la plantilla personalizada se renderizó mal: %v", body["msg"])
		}
		if body["first"] != "漏洞1" {
			t.Errorf("la extracción con range es incorrecta: %v", body["first"])
		}
	})
	cfg := map[string]any{
		"url":           srv.URL,
		"headers":       map[string]any{"X-Token": "s3cret"},
		"body_template": `{"msg": {{json (printf "%d 条" .Count)}}, "first": {{json (index .Items 0).Name}}}`,
	}
	if _, err := (webhookChannel{}).Send(context.Background(), cfg, batchMsg(3)); err != nil {
		t.Fatalf("falló el envío: %v", err)
	}
}

func TestWebhookRejectsNonJSONRenderResult(t *testing.T) {
	cfg := map[string]any{"url": "https://example.com/hook", "body_template": `not json at all`}
	_, err := (webhookChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("si el resultado no es JSON debe ser fallo permanente (la plantilla está mal, reintentar no sirve), se obtuvo %v", err)
	}
}

func TestWebhookValidateCatchesBadConfigEarly(t *testing.T) {
	bad := []map[string]any{
		{},
		{"url": "file:///etc/passwd"},
		{"url": "https://example.com", "method": "DELETE"},
		{"url": "https://example.com", "body_template": `{{.Items.`},
	}
	for i, cfg := range bad {
		if err := (webhookChannel{}).Validate(cfg); err == nil {
			t.Errorf("la configuración n.º %d debería rechazarse: %v", i, cfg)
		}
	}
}

func TestEmailMessageIsWellFormed(t *testing.T) {
	msg, err := buildEmailMessage("artex@example.com", []string{"a@example.com", "b@example.com"}, singleMsg())
	if err != nil {
		t.Fatalf("falló el armado del correo: %v", err)
	}
	if !strings.HasPrefix(msg, "From: artex@example.com\r\n") {
		t.Fatalf("encabezado From incorrecto:\n%s", msg)
	}
	if !strings.Contains(msg, "To: a@example.com, b@example.com\r\n") {
		t.Fatalf("encabezado To incorrecto:\n%s", msg)
	}
	// Un asunto con caracteres no ASCII debe codificarse según RFC 2047; si no, el cliente lo muestra ilegible.
	if !strings.Contains(msg, "Subject: =?utf-8?") {
		t.Fatalf("el asunto no está codificado según RFC 2047:\n%s", msg)
	}
	if dec, err := new(mime.WordDecoder).DecodeHeader(mustExtractHeader(t, msg, "Subject")); err != nil {
		t.Fatalf("no se pudo decodificar el asunto: %v", err)
	} else if !strings.Contains(dec, "inyección SQL") {
		t.Fatalf("el contenido del asunto decodificado es incorrecto: %q", dec)
	}

	// El cuerpo va en base64 y, al decodificarlo, debe ser HTML válido.
	parts := strings.SplitN(msg, "\r\n\r\n", 2)
	if len(parts) != 2 {
		t.Fatal("al correo le falta la separación entre encabezado y cuerpo")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(parts[1]), "\r\n", ""))
	if err != nil {
		t.Fatalf("falló la decodificación base64 del cuerpo: %v", err)
	}
	html := string(decoded)
	if !strings.HasPrefix(html, "<div") {
		t.Fatalf("el cuerpo no es HTML: %.80s", html)
	}
	// El título aparece tal cual en posición de texto: en el contenido de texto HTML las comillas dobles son caracteres
	// válidos y no hace falta escaparlas. Se comprueba que «se conservan tal cual» para evitar que en el futuro alguien
	// agregue por error un escape de comillas y las del título se muestren como &quot;.
	if !strings.Contains(html, `"inyección SQL"`) {
		t.Fatalf("las comillas del título deben conservarse tal cual en posición de texto: %.200s", html)
	}
}

// TestEmailEscapesStructuralInjection cubre la inyección que de verdad hay que prevenir en el cuerpo del correo:
// el título y el resumen vienen del objetivo analizado y de la salida del modelo, y no son confiables. En posición
// de texto hay que escapar & < > (si no, se pueden inyectar etiquetas) y en posición de atributo también las
// comillas (si no, se puede cerrar el href).
func TestEmailEscapesStructuralInjection(t *testing.T) {
	m := Message{
		Items: []Item{{
			Severity:  "high",
			Name:      `<script>alert(1)</script>`,
			Summary:   "a & b > c",
			DetailURL: `https://artex.local/x?a="onmouseover=alert(1)`,
		}},
	}
	html := htmlBody(m, 0)
	if strings.Contains(html, "<script>") {
		t.Fatalf("título sin escapar, se pueden inyectar etiquetas: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("se esperaba la entidad escapada: %s", html)
	}
	if !strings.Contains(html, "a &amp; b &gt; c") {
		t.Fatalf("& y > sin escapar: %s", html)
	}
	// El enlace de retorno es el public_base_url que configura el administrador y es bastante confiable, pero en posición
	// de atributo igual hay que escapar las comillas; si no, una dirección con comillas cerraría el href e inyectaría un
	// manejador de eventos.
	if strings.Contains(html, `onmouseover=alert(1)">`) {
		t.Fatalf("el atributo href no está bien escapado: %s", html)
	}
	if !strings.Contains(html, "&quot;") {
		t.Fatalf("las comillas en posición de atributo deben escaparse: %s", html)
	}
}

func mustExtractHeader(t *testing.T, msg, name string) string {
	t.Helper()
	for _, line := range strings.Split(msg, "\r\n") {
		if strings.HasPrefix(line, name+": ") {
			return strings.TrimPrefix(line, name+": ")
		}
	}
	t.Fatalf("no se encontró el encabezado %s", name)
	return ""
}

func TestChannelValidateReportsMissingFields(t *testing.T) {
	// El error de validación se muestra directamente a quien configura: debe decir con claridad qué falta, y no un vago
	// «configuración no válida».
	cases := []struct {
		kind   string
		cfg    map[string]any
		substr string
	}{
		{KindDingTalk, map[string]any{}, "Webhook"},
		{KindFeishu, map[string]any{}, "Webhook"},
		{KindWeCom, map[string]any{}, "Webhook"},
		{KindTelegram, map[string]any{}, "Bot Token"},
		{KindTelegram, map[string]any{"bot_token": "t"}, "Chat ID"},
		{KindEmail, map[string]any{}, "SMTP"},
		{KindEmail, map[string]any{"host": "h"}, "puerto"},
		{KindEmail, map[string]any{"host": "h", "port": 587, "from": "f"}, "destinatario"},
	}
	for _, tc := range cases {
		ch, ok := Get(tc.kind)
		if !ok {
			t.Fatalf("el canal %s no está registrado", tc.kind)
		}
		err := ch.Validate(tc.cfg)
		if err == nil {
			t.Errorf("%s: la configuración %v debería fallar la validación", tc.kind, tc.cfg)
			continue
		}
		if !strings.Contains(err.Error(), tc.substr) {
			t.Errorf("el mensaje de error de %s debe mencionar %q, se obtuvo %q", tc.kind, tc.substr, err.Error())
		}
	}
}

// TestEmailSMTPErrorClassification fija la distinción semántica entre los 4xx y 5xx de SMTP.
// Si los 4xx también se trataran como fallo permanente, un servidor de correo con lista gris haría que cada aviso
// cayera en failed tras el primer intento, y la lista gris es justo el caso en que más útil es el reintento
// automático.
func TestEmailSMTPErrorClassification(t *testing.T) {
	cases := []struct {
		reply     string
		permanent bool
	}{
		{"450 4.7.1 Greylisting in action, please come back later", false},
		{"451 4.3.0 Temporary system failure", false},
		{"452 4.2.2 Mailbox full", false},
		{"550 5.1.1 User unknown", true},
		{"553 5.1.3 Bad address syntax", true},
		{"554 5.7.1 Relay access denied", true},
		// Si no se obtiene el código de respuesta se trata como «reintentable»: es mejor probar una vez de más que dar por
		// muerto un posible fallo transitorio.
		{"unexpected EOF", false},
		{"", false},
	}
	for _, tc := range cases {
		err := smtpStageError("Se rechazó el destinatario", errors.New(tc.reply))
		if got := IsPermanent(err); got != tc.permanent {
			t.Errorf("respuesta %q: se esperaba permanent=%v, se obtuvo %v", tc.reply, tc.permanent, got)
		}
		// Sea cual sea la clasificación, hay que conservar el texto original para que el usuario pueda diagnosticar.
		if tc.reply != "" && !strings.Contains(err.Error(), tc.reply) {
			t.Errorf("se descartó el texto original de la respuesta %q: %v", tc.reply, err)
		}
	}
}

func TestRegistryCoversAllKinds(t *testing.T) {
	// No puede faltar ninguno de los seis canales: si falta uno, desaparece en silencio del desplegable de la UI.
	want := []string{KindDingTalk, KindEmail, KindFeishu, KindTelegram, KindWebhook, KindWeCom}
	got := Kinds()
	if len(got) != len(want) {
		t.Fatalf("debe haber %d canales, se obtuvieron %d: %v", len(want), len(got), got)
	}
	for _, k := range want {
		if !ValidKind(k) {
			t.Errorf("el canal %s no está registrado", k)
		}
		if ch, ok := Get(k); !ok || ch.Kind() != k {
			t.Errorf("el Kind() del canal %s no coincide con su clave de registro", k)
		}
	}
	if ValidKind("nope") {
		t.Error("un tipo no registrado no debería pasar la validación")
	}
}

func TestPermanentErrorUnwrap(t *testing.T) {
	base := &permanentSentinel{}
	err := Permanent(base)
	if !IsPermanent(err) {
		t.Fatal("debería reconocerse como fallo permanente")
	}
	if !strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("el mensaje de error debe conservar el error subyacente: %v", err)
	}
	if Permanent(nil) != nil {
		t.Fatal("Permanent(nil) debe devolver nil")
	}
	if IsPermanent(nil) {
		t.Fatal("nil no es un fallo permanente")
	}
}

type permanentSentinel struct{}

func (*permanentSentinel) Error() string { return "sentinel" }
