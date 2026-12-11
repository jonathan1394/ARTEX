package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/notify"
)

// Este archivo cubre el comportamiento de extremo a extremo de las notificaciones: vulnerabilidad guardada → evento → distribución → envío HTTP real.
//
// Una precaución de seguridad: estos casos **no llaman al Notifier.step() global**, solo ejecutan
// stepRealtime/stepDigest sobre los canales que ellos mismos crean. El motivo es que step() recorre todos los
// canales habilitados de la base de datos: al correr las pruebas en una base de desarrollo con bots reales de
// DingTalk/WeCom configurados, el step global enviaría de verdad a esos grupos las vulnerabilidades generadas
// durante la prueba. Llamar canal por canal limita estrictamente el alcance a los receptores falsos de la prueba.
//
// Limpieza: al terminar cada caso se eliminan los eventos que generó (con borrado en cascada de las entregas)
// y sus canales, para no dejar pendientes a los canales reales.
//
// Criterio de las aserciones: stepRealtime/stepDigest no devuelven valores y registran internamente, así que
// aquí se comprueba el **comportamiento externo observable** (qué recibió el receptor falso, en qué estado
// quedó la fila de entrega) y no el valor de retorno de la función, lo que se acerca más a la vía de llamada
// real que simular valores de retorno.

// notifyFixture es el entorno común de los casos de este archivo.
type notifyFixture struct {
	s       *Server
	pg      *db.DB
	request func(method, path, body string) *httptest.ResponseRecorder
	n       *Notifier
	// task/exploration propios: los casos registran aquí las vulnerabilidades, aisladas de los datos de otros casos.
	taskID int64
	expID  int64
	// Los eventos generados después de cleanupMark se eliminan juntos durante la limpieza.
	cleanupMark int64
}

func newNotifyFixture(t *testing.T) *notifyFixture {
	t.Helper()
	// Todos los receptores falsos de este archivo corren en 127.0.0.1, y las entregas rechazan por defecto las
	// direcciones de loopback (para evitar SSRF contra servicios de la misma máquina y metadatos de la nube). La
	// prueba activa este permiso de forma explícita; el «rechazo por defecto» lo cubre ssrf_test.go del paquete notify.
	t.Setenv(notify.AllowLocalTargetsEnv, "1")
	s, _, request := trafficEvidenceServer(t)
	pg := s.m.pg

	// Crea su propia task: la que genera el entorno compartido trafficEvidenceServer no permite obtener el exploration id,
	// y es obligatorio para registrar una vulnerabilidad.
	task, err := s.m.CreateTask("Prueba de notificaciones", "Verificación del comportamiento de los envíos", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Exec(`DELETE FROM tasks WHERE id=$1`, taskID) })

	var mark int64
	if err := pg.QueryRow(`SELECT COALESCE(max(id),0) FROM notification_events`).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	// Hace que el entorno sea autosuficiente: marca de una vez como distribuidos los eventos que existían antes de crear el fixture.
	//
	// Por qué es necesario: FanOutPendingEvents es **global** y despliega todos los eventos sin distribuir de la base
	// de datos en todos los canales coincidentes. Además, el propio entorno compartido trafficEvidenceServer registra
	// una vulnerabilidad (justamente el finding inicial que devuelve), y otros casos también pueden dejar residuos. Sin
	// este aislamiento, esos eventos sueltos se distribuirían al canal de este caso y las aserciones del tipo «debe
	// haber N entregas» acertarían a veces y otras no; además, el modo de fallar dependería del orden de ejecución
	// de los casos, algo más difícil de investigar que un fallo directo.
	if _, err := pg.Exec(`UPDATE notification_events SET fanned_out = true WHERE id <= $1 AND NOT fanned_out`, mark); err != nil {
		t.Fatal(err)
	}

	f := &notifyFixture{s: s, pg: pg, request: request, n: newNotifier(s), taskID: taskID, expID: task.ExpID, cleanupMark: mark}
	t.Cleanup(func() {
		if _, err := pg.Exec(`DELETE FROM notification_events WHERE id > $1`, f.cleanupMark); err != nil {
			t.Logf("no se pudieron limpiar los eventos de notificación: %v", err)
		}
	})
	// El interruptor general debe estar activado (otros casos pudieron desactivarlo).
	if err := pg.SetBool(settingNotifyEnabled, true); err != nil {
		t.Fatal(err)
	}
	return f
}

// record guarda una vulnerabilidad por la vía real de escritura de evidencia y devuelve el finding id.
// Esa vía registra el evento de notificación en la **misma transacción**: justo el punto de enganche de esta función.
func (f *notifyFixture) record(t *testing.T, vulnclass, severity string) int64 {
	t.Helper()
	out, err := f.s.evidenceStore().Record(context.Background(), db.RecordFindingInput{
		TaskID:        f.taskID,
		ExplorationID: f.expID,
		Worker:        "test",
		VulnClass:     vulnclass,
		Name:          vulnclass,
		Severity:      severity,
		Summary:       vulnclass + ": síntesis del caso",
		Evidence:      "poc",
	}, nil)
	if err != nil {
		t.Fatalf("no se pudo registrar la vulnerabilidad: %v", err)
	}
	return out.FindingID
}

// channel vuelve a leer la configuración del canal (para llamar a stepX canal por canal).
func (f *notifyFixture) channel(t *testing.T, id int64) *db.NotificationChannel {
	t.Helper()
	ch, err := f.pg.NotificationChannelByID(context.Background(), id)
	if err != nil {
		t.Fatalf("no se pudo leer el canal: %v", err)
	}
	return ch
}

// deliver distribuye los eventos y ejecuta una ronda de entregas solo en el canal indicado.
func (f *notifyFixture) deliver(t *testing.T, chID int64, baseURL string) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatalf("falló la distribución: %v", err)
	}
	f.n.stepRealtime(ctx, f.channel(t, chID), 50, baseURL)
}

// createChannel crea el canal con la API HTTP y, de paso, cubre la validación de la propia API.
func (f *notifyFixture) createChannel(t *testing.T, payload map[string]any) int64 {
	t.Helper()
	raw, _ := json.Marshal(payload)
	r := f.request("POST", "/api/notify/channels", string(raw))
	if r.Code != 200 {
		t.Fatalf("no se pudo crear el canal %d: %s", r.Code, r.Body)
	}
	var res struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &res); err != nil || res.ID == 0 {
		t.Fatalf("respuesta anómala al crear el canal: %s (%v)", r.Body, err)
	}
	t.Cleanup(func() { f.pg.Exec(`DELETE FROM notification_channels WHERE id=$1`, res.ID) })
	return res.ID
}

// fakeWebhook es un receptor falso que registra los cuerpos de las solicitudes recibidas.
type fakeWebhook struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newFakeWebhook(t *testing.T) *fakeWebhook {
	t.Helper()
	f := &fakeWebhook{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeWebhook) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

func (f *fakeWebhook) body(t *testing.T, i int) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.bodies) {
		t.Fatalf("el receptor falso solo recibió %d solicitudes; no existe la número %d", len(f.bodies), i)
	}
	return f.bodies[i]
}

func (f *fakeWebhook) last(t *testing.T) map[string]any {
	t.Helper()
	if f.count() == 0 {
		t.Fatal("el receptor falso no recibió ninguna solicitud")
	}
	return f.body(t, f.count()-1)
}

// markdownText extrae el texto del cuerpo de la solicitud y tolera las diferencias de nombres de campo entre proveedores:
// en DingTalk, markdown usa `text` y ActionCard usa `text`; en WeCom, markdown usa `content`.
func markdownText(t *testing.T, body map[string]any) string {
	t.Helper()
	for _, key := range []string{"markdown", "actionCard"} {
		section, ok := body[key].(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"text", "content"} {
			if s, ok := section[field].(string); ok && s != "" {
				return s
			}
		}
	}
	t.Fatalf("el cuerpo de la solicitud no tiene un texto reconocible: %v", body)
	return ""
}

// agePendingBatch envejece las entregas pendientes del canal, para probar el vencimiento de un lote del resumen.
func (f *notifyFixture) agePendingBatch(t *testing.T, chID int64) {
	t.Helper()
	if _, err := f.pg.Exec(`UPDATE notification_deliveries SET created_at = now() - interval '2 hours'
WHERE channel_id=$1 AND state=$2`, chID, db.NotifyStatePending); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyEndToEndRealtimeDelivery(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Envío en tiempo real",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
	})
	f.record(t, "Inyección SQL", "high")
	f.deliver(t, chID, "")

	if hook.count() != 1 {
		t.Fatalf("debería enviarse 1 mensaje, se enviaron %d", hook.count())
	}
	text := markdownText(t, hook.last(t))
	for _, want := range []string{"Inyección SQL", "Alta", "síntesis del caso"} {
		if !strings.Contains(text, want) {
			t.Fatalf("al texto del mensaje le falta %q:\n%s", want, text)
		}
	}
	// La entrega debe pasar a sent.
	var pending int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1 AND state <> $2`,
		chID, db.NotifyStateSent).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("después de la entrega quedan %d sin marcar como sent", pending)
	}
}

func TestNotifyChannelAPIMasksSecretsAndPreservesOnUpdate(t *testing.T) {
	f := newNotifyFixture(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Caso de enmascaramiento",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": "https://oapi.dingtalk.com/robot/send?access_token=abc123456", "secret": "SECabcdef123456"},
	})

	r := f.request("GET", "/api/notify/channels", "")
	if r.Code != 200 {
		t.Fatalf("no se pudieron listar los canales %d: %s", r.Code, r.Body)
	}
	if strings.Contains(r.Body.String(), "abc123456") || strings.Contains(r.Body.String(), "SECabcdef123456") {
		t.Fatalf("la respuesta de la API expuso credenciales: %s", r.Body)
	}
	var listed struct {
		Channels []struct {
			ID         int64          `json:"id"`
			Config     map[string]any `json:"config"`
			SecretKeys []string       `json:"secret_keys"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	var mine *struct {
		ID         int64          `json:"id"`
		Config     map[string]any `json:"config"`
		SecretKeys []string       `json:"secret_keys"`
	}
	for i := range listed.Channels {
		if listed.Channels[i].ID == chID {
			mine = &listed.Channels[i]
		}
	}
	if mine == nil {
		t.Fatal("el canal recién creado no aparece en la lista")
	}
	if !notify.IsMasked(fmt.Sprint(mine.Config["webhook"])) || !notify.IsMasked(fmt.Sprint(mine.Config["secret"])) {
		t.Fatalf("los campos de credenciales deberían estar enmascarados: %v", mine.Config)
	}
	if len(mine.SecretKeys) == 0 {
		t.Fatal("la API debería informar a la interfaz qué campos son credenciales")
	}

	// PATCH solo cambia el nombre + devuelve las credenciales enmascaradas: las credenciales reales deben conservarse intactas.
	body, _ := json.Marshal(map[string]any{
		"name":   "Nombre cambiado",
		"config": map[string]any{"webhook": fmt.Sprint(mine.Config["webhook"]), "secret": fmt.Sprint(mine.Config["secret"])},
	})
	if r := f.request("PATCH", fmt.Sprintf("/api/notify/channels/%d", chID), string(body)); r.Code != 200 {
		t.Fatalf("falló la actualización %d: %s", r.Code, r.Body)
	}
	cfg := f.channelConfig(t, chID)
	if cfg["webhook"] != "https://oapi.dingtalk.com/robot/send?access_token=abc123456" {
		t.Fatalf("el valor enmascarado sobrescribió la credencial real: %v", cfg["webhook"])
	}
	if cfg["secret"] != "SECabcdef123456" {
		t.Fatalf("el valor enmascarado sobrescribió secret: %v", cfg["secret"])
	}
	if f.channel(t, chID).Name != "Nombre cambiado" {
		t.Fatal("el nombre no se actualizó")
	}

	// Vaciar secret de forma explícita debe surtir efecto (a diferencia de «devolver el valor enmascarado = no cambiar»).
	body, _ = json.Marshal(map[string]any{"config": map[string]any{"secret": ""}})
	if r := f.request("PATCH", fmt.Sprintf("/api/notify/channels/%d", chID), string(body)); r.Code != 200 {
		t.Fatalf("no se pudo vaciar secret %d: %s", r.Code, r.Body)
	}
	if _, still := f.channelConfig(t, chID)["secret"]; still {
		t.Fatal("una cadena vacía debería vaciar secret")
	}
}

func (f *notifyFixture) channelConfig(t *testing.T, id int64) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal(f.channel(t, id).Config, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestNotifyChannelAPICreateValidation(t *testing.T) {
	f := newNotifyFixture(t)
	cases := []struct {
		name    string
		payload map[string]any
		wantSub string
	}{
		{"tipo no válido", map[string]any{"name": "x", "kind": "nope", "config": map[string]any{}}, "El tipo de canal no es válido"},
		{"falta el nombre", map[string]any{"kind": notify.KindDingTalk, "config": map[string]any{"webhook": "https://e.com/h"}}, "Falta el nombre del canal"},
		{"falta webhook", map[string]any{"name": "x", "kind": notify.KindDingTalk, "config": map[string]any{}}, "Webhook"},
		{"protocolo de webhook no válido", map[string]any{"name": "x", "kind": notify.KindDingTalk, "config": map[string]any{"webhook": "file:///etc/passwd"}}, "dirección del Webhook no válida"},
		{"modo no válido", map[string]any{"name": "x", "kind": notify.KindDingTalk, "mode": "sometimes", "config": map[string]any{"webhook": "https://e.com/h"}}, "modo de envío no es válido"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.payload)
			r := f.request("POST", "/api/notify/channels", string(raw))
			if r.Code != 400 {
				t.Fatalf("debería devolver 400, se obtuvo %d: %s", r.Code, r.Body)
			}
			if !strings.Contains(r.Body.String(), tc.wantSub) {
				t.Fatalf("el mensaje de error debería mencionar %q, se obtuvo %s", tc.wantSub, r.Body)
			}
		})
	}
	if r := f.request("DELETE", "/api/notify/channels/99999999", ""); r.Code != 404 {
		t.Fatalf("eliminar un canal inexistente debería dar 404, se obtuvo %d", r.Code)
	}
}

func TestNotifyFilterBlocksBelowThreshold(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Solo críticas",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
		"filter": map[string]any{"min_severity": "critical"},
	})
	f.record(t, "Problema de riesgo bajo", "low")
	if _, _, err := f.pg.FanOutPendingEvents(context.Background(), 500); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1`, chID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("una vulnerabilidad por debajo del umbral no debería generar entregas, se obtuvieron %d", n)
	}
	f.n.stepRealtime(context.Background(), f.channel(t, chID), 50, "")
	if hook.count() != 0 {
		t.Fatal("una vulnerabilidad filtrada no debería enviar mensajes")
	}
}

func TestNotifyDigestBatchesMultipleFindingsIntoOneMessage(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Envío de resumen",
		"kind":   notify.KindDingTalk,
		"mode":   db.NotifyModeDigest,
		"config": map[string]any{"webhook": hook.URL},
	})
	for i := 0; i < 3; i++ {
		f.record(t, fmt.Sprintf("Vulnerabilidad del resumen %d", i+1), "high")
	}
	ctx := context.Background()
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	ch := f.channel(t, chID)

	// Aún no vence: no se envía.
	f.n.stepDigest(ctx, ch, 50, "")
	if hook.count() != 0 {
		t.Fatal("el lote del resumen se envió antes de vencer")
	}

	// Después de envejecer el lote: las tres se combinan en un mensaje.
	f.agePendingBatch(t, chID)
	f.n.stepDigest(ctx, ch, 50, "")
	if got := hook.count(); got != 1 {
		t.Fatalf("las tres deberían resumirse en un mensaje, se enviaron %d", got)
	}
	text := markdownText(t, hook.last(t))
	if !strings.Contains(text, "Últimos") || !strings.Contains(text, "3 vulnerabilidades") {
		t.Fatalf("al mensaje de resumen le falta el texto de cantidad/ventana de tiempo:\n%s", text)
	}
	for i := 1; i <= 3; i++ {
		if !strings.Contains(text, fmt.Sprintf("Vulnerabilidad del resumen %d", i)) {
			t.Fatalf("al mensaje de resumen le falta la número %d:\n%s", i, text)
		}
	}
	// Un mismo lote debe compartir batch_id.
	var distinct, total int
	if err := f.pg.QueryRow(`SELECT count(DISTINCT batch_id), count(*) FROM notification_deliveries WHERE channel_id=$1`, chID).Scan(&distinct, &total); err != nil {
		t.Fatal(err)
	}
	if total != 3 || distinct != 1 {
		t.Fatalf("las tres entregas deberían compartir un batch_id, se obtuvo distinct=%d total=%d", distinct, total)
	}
}

func TestNotifyDisabledChannelDoesNotSend(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":    "Canal deshabilitado",
		"kind":    notify.KindDingTalk,
		"enabled": false,
		"config":  map[string]any{"webhook": hook.URL},
	})
	f.record(t, "Vulnerabilidad con el canal deshabilitado", "critical")
	if _, _, err := f.pg.FanOutPendingEvents(context.Background(), 500); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1`, chID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("un canal deshabilitado no debería generar entregas, se obtuvieron %d", n)
	}
}

func TestNotifyStatusChangeDelivery(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Suscripción a cambios de estado",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
		"filter": map[string]any{"on_status_change": true},
	})
	finding := f.record(t, "Caso con estado modificado", "high")
	r := f.request("PATCH", fmt.Sprintf("/api/exploration/findings/%d", finding), `{"status":"fixed"}`)
	if r.Code != 200 {
		t.Fatalf("no se pudo cambiar el estado %d: %s", r.Code, r.Body)
	}
	f.deliver(t, chID, "")

	// Debe haber dos: la de fixed es el cambio de estado; la de finding_created también puede enviarse en la misma ronda.
	// La del cambio de estado se crea en realidad más tarde, pero no se depende del orden: se busca entre todas.
	found := false
	for i := 0; i < hook.count(); i++ {
		text := markdownText(t, hook.body(t, i))
		if strings.Contains(text, "Cambio de estado") && strings.Contains(text, "Corregida") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no se recibió ningún mensaje con «Cambio de estado → Corregida» (%d en total)", hook.count())
	}
}

func TestNotifyStatusChangeSuppressedByDefault(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Sin suscripción a cambios de estado",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
	})
	finding := f.record(t, "Sin suscripción a cambios", "high")
	if r := f.request("PATCH", fmt.Sprintf("/api/exploration/findings/%d", finding), `{"status":"false_positive"}`); r.Code != 200 {
		t.Fatalf("no se pudo cambiar el estado %d: %s", r.Code, r.Body)
	}
	if _, _, err := f.pg.FanOutPendingEvents(context.Background(), 500); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id
WHERE d.channel_id=$1 AND e.kind=$2`, chID, notify.EventFindingStatusChanged).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("un canal sin suscripción a cambios de estado no debería recibir esas entregas, se obtuvieron %d", n)
	}
}

func TestNotifyTestMessageEndpoint(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Verificación de envío",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
	})
	if r := f.request("POST", fmt.Sprintf("/api/notify/channels/%d/test", chID), ""); r.Code != 200 {
		t.Fatalf("falló el envío de prueba %d: %s", r.Code, r.Body)
	}
	if hook.count() != 1 {
		t.Fatalf("el receptor falso debería recibir 1 mensaje de prueba, se obtuvieron %d", hook.count())
	}
	// Debe notarse a simple vista que el mensaje es de prueba, para que nadie lo tome por una vulnerabilidad real.
	if text := markdownText(t, hook.last(t)); !strings.Contains(text, "prueba") {
		t.Fatalf("el mensaje de prueba debería indicar que es una prueba: %s", text)
	}
	// Si la configuración está dañada, se debe devolver al usuario el error original del canal tal cual.
	badID := f.createChannel(t, map[string]any{
		"name":   "Dirección incorrecta",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": "http://127.0.0.1:1/hook"},
	})
	if r := f.request("POST", fmt.Sprintf("/api/notify/channels/%d/test", badID), ""); r.Code != 502 {
		t.Fatalf("una entrega fallida debería devolver 502, se obtuvo %d: %s", r.Code, r.Body)
	}
}

func TestNotifyDeliveriesHistoryAndRetry(t *testing.T) {
	f := newNotifyFixture(t)
	// Apunta a una dirección que falla siempre, para generar una entrega failed.
	chID := f.createChannel(t, map[string]any{
		"name":   "Reintento de fallos",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": "http://127.0.0.1:1/hook"},
	})
	f.record(t, "Notificación que fallará", "high")
	ctx := context.Background()
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	ch := f.channel(t, chID)
	// Entrega varias veces seguidas hasta agotar el presupuesto de reintentos.
	for i := 0; i < db.MaxNotifyAttempts; i++ {
		f.n.stepRealtime(ctx, ch, 50, "")
		if _, err := f.pg.Exec(`UPDATE notification_deliveries SET next_attempt_at = now() - interval '1 minute' WHERE channel_id=$1`, chID); err != nil {
			t.Fatal(err)
		}
	}
	var state string
	if err := f.pg.QueryRow(`SELECT state FROM notification_deliveries WHERE channel_id=$1`, chID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != db.NotifyStateFailed {
		t.Fatalf("tras agotar los reintentos debería quedar failed, se obtuvo %s", state)
	}

	r := f.request("GET", fmt.Sprintf("/api/notify/deliveries?channel_id=%d&state=failed", chID), "")
	if r.Code != 200 {
		t.Fatalf("no se pudo consultar el historial %d: %s", r.Code, r.Body)
	}
	var hist struct {
		Deliveries []struct {
			ID        int64  `json:"id"`
			State     string `json:"state"`
			LastError string `json:"last_error"`
			Attempts  int    `json:"attempts"`
			Title     string `json:"title"`
		} `json:"deliveries"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Total != 1 || len(hist.Deliveries) != 1 {
		t.Fatalf("debería encontrarse 1 entrega fallida, se obtuvo total=%d len=%d", hist.Total, len(hist.Deliveries))
	}
	if hist.Deliveries[0].LastError == "" {
		t.Fatal("el historial debería incluir el motivo del fallo; sin él, el usuario no puede investigar")
	}
	if hist.Deliveries[0].Attempts < db.MaxNotifyAttempts {
		t.Fatalf("debería registrarse el número de intentos, se obtuvo %d", hist.Deliveries[0].Attempts)
	}
	if hist.Deliveries[0].Title != "Notificación que fallará" {
		t.Fatalf("el historial debería mostrar el título de la vulnerabilidad, se obtuvo %q", hist.Deliveries[0].Title)
	}

	// Reenvío manual: debe volver a pending y poner el contador en cero.
	if r := f.request("POST", fmt.Sprintf("/api/notify/deliveries/%d/retry", hist.Deliveries[0].ID), ""); r.Code != 200 {
		t.Fatalf("falló el reenvío %d: %s", r.Code, r.Body)
	}
	var attempts int
	if err := f.pg.QueryRow(`SELECT state, attempts FROM notification_deliveries WHERE id=$1`, hist.Deliveries[0].ID).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != db.NotifyStatePending || attempts != 0 {
		t.Fatalf("tras reenviar debería quedar pending con attempts=0, se obtuvo %s/%d", state, attempts)
	}
}

func TestNotifyMetaAndSettingsRoundTrip(t *testing.T) {
	f := newNotifyFixture(t)
	r := f.request("GET", "/api/notify/meta", "")
	if r.Code != 200 {
		t.Fatalf("falló meta: %s", r.Body)
	}
	var meta struct {
		Kinds []struct {
			Kind       string   `json:"kind"`
			SecretKeys []string `json:"secret_keys"`
		} `json:"kinds"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.Kinds) != len(notify.Kinds()) {
		t.Fatalf("meta debería listar los %d canales, se obtuvieron %d", len(notify.Kinds()), len(meta.Kinds))
	}
	for _, k := range meta.Kinds {
		if len(k.SecretKeys) == 0 {
			t.Errorf("el canal %s no informó los campos de credenciales", k.Kind)
		}
	}

	// Ida y vuelta de los tres ajustes globales. La barra final debe normalizarse; si no, el enlace de retorno quedaría como "//function/...".
	if r := f.request("PUT", "/api/settings", `{"notify_public_base_url":"https://artex.example.com/","notify_digest_interval_min":15,"notify_enabled":true}`); r.Code != 200 {
		t.Fatalf("no se pudieron guardar los ajustes %d: %s", r.Code, r.Body)
	}
	t.Cleanup(func() {
		f.pg.Exec(`DELETE FROM settings WHERE key IN ($1,$2)`, settingNotifyPublicBaseURL, settingNotifyDigestMinutes)
	})
	payload := f.s.settingsPayload()
	if payload["notify_public_base_url"] != "https://artex.example.com" {
		t.Fatalf("la dirección del enlace de retorno no se normalizó: %v", payload["notify_public_base_url"])
	}
	if payload["notify_digest_interval_min"] != 15 {
		t.Fatalf("el periodo del resumen no surtió efecto: %v", payload["notify_digest_interval_min"])
	}

	// Los valores no válidos deben rechazarse.
	for _, body := range []string{
		`{"notify_public_base_url":"ftp://x"}`,
		`{"notify_digest_interval_min":0}`,
		`{"notify_digest_interval_min":99999}`,
	} {
		if r := f.request("PUT", "/api/settings", body); r.Code != 400 {
			t.Errorf("%s debería devolver 400, se obtuvo %d", body, r.Code)
		}
	}
}

// TestNotifyDeepLinkUsesPublicBaseURL cubre la construcción del enlace de retorno: con public_base_url configurado,
// un mensaje individual debe usar un ActionCard con botón cuyo enlace apunte a la página de detalle de la vulnerabilidad.
func TestNotifyDeepLinkUsesPublicBaseURL(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Enlace de retorno",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
	})
	finding := f.record(t, "Vulnerabilidad con enlace de retorno", "high")
	f.deliver(t, chID, "https://artex.example.com")

	body := hook.last(t)
	card, _ := body["actionCard"].(map[string]any)
	if card == nil {
		t.Fatalf("con enlace de retorno debería usarse ActionCard, se obtuvo msgtype=%v", body["msgtype"])
	}
	want := fmt.Sprintf("https://artex.example.com/function/findings/detail?id=%d", finding)
	if card["singleURL"] != want {
		t.Fatalf("enlace de retorno incorrecto\nse esperaba %s\nse obtuvo %v", want, card["singleURL"])
	}
}

// TestNotifyNoDeepLinkWithoutBaseURL cubre el caso contrario: sin una dirección externa configurada no deben
// generarse enlaces rotos (por ejemplo, a localhost o a una ruta relativa), sino volver a markdown simple.
func TestNotifyNoDeepLinkWithoutBaseURL(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	chID := f.createChannel(t, map[string]any{
		"name":   "Sin enlace de retorno",
		"kind":   notify.KindDingTalk,
		"config": map[string]any{"webhook": hook.URL},
	})
	f.record(t, "Vulnerabilidad sin enlace de retorno", "high")
	f.deliver(t, chID, "")

	body := hook.last(t)
	if body["msgtype"] != "markdown" {
		t.Fatalf("sin dirección externa configurada debería enviarse markdown, se obtuvo %v", body["msgtype"])
	}
	if text := markdownText(t, body); strings.Contains(text, "Ver detalle") {
		t.Fatalf("sin dirección externa configurada no debería aparecer el enlace al detalle:\n%s", text)
	}
}

// TestNotifyDigestSegmentsAndDefersRemainder es la prueba de extremo a extremo de que se corrigió la «pérdida silenciosa».
//
// El mensaje de resumen está sujeto al límite de longitud del canal (4096 bytes en WeCom); cuando un lote no cabe,
// se debe dividir **por elementos completos**: los incluidos en este mensaje se marcan como entregados y los demás
// vuelven a la cola para el siguiente. La implementación anterior marcaba todo el lote como correcto: lo recortado
// no estaba ni en el mensaje ni en la lista de fallos, y el historial de entregas mostraba éxito, así que las
// vulnerabilidades simplemente desaparecían.
//
// Comprueba cuatro cosas: ① solo se marcan los elementos que realmente cupieron ② el resto sigue pendiente ③ los
// elementos aplazados **no consumen reintentos** ④ otra ronda puede enviar lo que falta (no se queda atascado).
func TestNotifyDigestSegmentsAndDefersRemainder(t *testing.T) {
	f := newNotifyFixture(t)
	hook := newFakeWebhook(t)
	// Usa WeCom: su límite de markdown de 4096 bytes es el más ajustado de los seis canales.
	chID := f.createChannel(t, map[string]any{
		"name":   "Resumen por partes",
		"kind":   notify.KindWeCom,
		"mode":   db.NotifyModeDigest,
		"config": map[string]any{"webhook": hook.URL},
	})
	const total = 60
	// El título es algo largo para que los 60 elementos superen con creces los 4096 bytes y haya que dividirlos.
	longName := strings.Repeat("超长漏洞名称", 6)
	for i := 0; i < total; i++ {
		f.record(t, longName+strconv.Itoa(i+1), "high")
	}
	ctx := context.Background()
	if _, _, err := f.pg.FanOutPendingEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	f.agePendingBatch(t, chID)
	ch := f.channel(t, chID)

	f.n.stepDigest(ctx, ch, 50, "")
	if hook.count() != 1 {
		t.Fatalf("debería enviarse un solo mensaje, se obtuvieron %d", hook.count())
	}

	var sent, pending int
	if err := f.pg.QueryRow(`SELECT
    count(*) FILTER (WHERE state=$2),
    count(*) FILTER (WHERE state=$3)
  FROM notification_deliveries WHERE channel_id=$1`, chID, db.NotifyStateSent, db.NotifyStatePending).
		Scan(&sent, &pending); err != nil {
		t.Fatal(err)
	}
	if sent == 0 {
		t.Fatal("debería haber elementos marcados como entregados")
	}
	if pending == 0 {
		t.Fatalf("un lote de %d no puede caber entero en 4096 bytes; deberían quedar pendientes; sent=%d", total, sent)
	}
	if sent+pending != total {
		t.Fatalf("la cantidad de elementos no cuadra: sent=%d pending=%d total=%d (ni entregado ni pendiente = perdido)", sent, pending, total)
	}
	// El texto del mensaje debe indicar con exactitud cuántos elementos no se incluyeron en él.
	if text := markdownText(t, hook.last(t)); !strings.Contains(text, "restantes") {
		t.Fatalf("el mensaje debería indicar que quedan elementos sin incluir:\n%.400s", text)
	}

	// Los elementos aplazados no deben consumir el presupuesto de reintentos: al reclamarlos, attempts ya se incrementó en 1 de forma optimista, y al aplazarlos hay que restarlo.
	var maxAttempts int
	if err := f.pg.QueryRow(`SELECT COALESCE(max(attempts),0) FROM notification_deliveries
WHERE channel_id=$1 AND state=$2`, chID, db.NotifyStatePending).Scan(&maxAttempts); err != nil {
		t.Fatal(err)
	}
	if maxAttempts > 0 {
		t.Fatalf("los elementos aplazados no deberían consumir reintentos (si no, tras unos cuantos se darían por fallidos), se obtuvo attempts=%d", maxAttempts)
	}

	// Repite hasta converger. Se comprueba que **al final se entregue todo** y que realmente hicieran falta varias rondas.
	// Es más estricto que «se termina en la segunda ronda»: demuestra que la división no se atasca ni pierde los elementos restantes.
	rounds := 0
	for {
		var undelivered int
		if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries
WHERE channel_id=$1 AND state <> $2 AND state <> $3`, chID, db.NotifyStateSent, db.NotifyStateFailed).
			Scan(&undelivered); err != nil {
			t.Fatal(err)
		}
		if undelivered == 0 {
			break
		}
		rounds++
		if rounds > total+5 {
			t.Fatalf("la entrega por partes no converge: tras %d rondas siguen sin resolverse %d", rounds, undelivered)
		}
		before := hook.count()
		f.n.stepDigest(ctx, ch, 50, "")
		if hook.count() == before {
			t.Fatalf("la ronda %d no avanzó nada; los %d restantes quedarían atascados para siempre", rounds, undelivered)
		}
	}
	if rounds < 2 {
		t.Fatalf("un mensaje de 4096 bytes no puede contener %d vulnerabilidades de título largo; deberían enviarse en varias rondas, pero solo se usaron %d", total, rounds)
	}
	// Cada ronda posterior a la primera debe ser una **simple continuación del envío**, sin elementos rechazados por el canal.
	var failed int
	if err := f.pg.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1 AND state=$2`,
		chID, db.NotifyStateFailed).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if failed != 0 {
		t.Fatalf("el receptor falso siempre responde con éxito; no debería haber elementos fallidos, se obtuvieron %d", failed)
	}
}

// TestNotifyBackoffTableMatchesAttemptBudget es una aserción para evitar desajustes.
//
// El presupuesto de reintentos (db.MaxNotifyAttempts) y la tabla de esperas (notifyBackoff) están en dos paquetes:
// el primero es la política de la máquina de estados y el segundo, el ritmo de ejecución del motor. Si se cambia
// solo uno (por ejemplo, se sube el presupuesto a 5 intentos y se olvida agregar escalones de espera), el código
// no da error: los reintentos 4 y 5 simplemente siguen usando el último intervalo, y se percibe como que «el ritmo
// de reintentos se volvió lento sin motivo», algo que al investigar cuesta relacionar con este punto.
// Comprobar que ambas longitudes coinciden hace que ese desajuste se descubra ya en CI.
func TestNotifyBackoffTableMatchesAttemptBudget(t *testing.T) {
	if len(notifyBackoff) != db.MaxNotifyAttempts {
		t.Fatalf("la cantidad de escalones de espera (%d) no coincide con el máximo de intentos (%d); si cambias uno, debes cambiar el otro",
			len(notifyBackoff), db.MaxNotifyAttempts)
	}
	// Los intervalos de espera nunca deben decrecer; si no, los reintentos serían cada vez más apremiantes y agravarían el límite de velocidad.
	for i := 1; i < len(notifyBackoff); i++ {
		if notifyBackoff[i] < notifyBackoff[i-1] {
			t.Fatalf("los intervalos de espera nunca deben decrecer: escalón %d %v < escalón %d %v",
				i, notifyBackoff[i], i-1, notifyBackoff[i-1])
		}
	}
}

// TestNotifyRateLimitDoesNotConsumeRetryBudget fija el orden «primero tomar tokens y después reclamar».
// Al revés (reclamar y luego soltar), las entregas detenidas por el límite de velocidad ya habrían contado un attempts,
// el presupuesto se agotaría solo por esperar y terminarían en failed.
func TestNotifyRateLimitDoesNotConsumeRetryBudget(t *testing.T) {
	// Solo se prueba la cubeta de tokens en sí; no hace falta un Server (ni conviene crear uno para esto).
	n := &Notifier{buckets: map[int64]*notifyBucket{}}
	now := time.Now()
	// 1 por minuto: con la cubeta llena, 1 como máximo.
	if got := n.takeTokens(1, 1, notifyMaxSendsPerChannelPerTick, now); got != 1 {
		t.Fatalf("con la cubeta llena y 1 por minuto debería tomarse 1 token, se obtuvieron %d", got)
	}
	if got := n.takeTokens(1, 1, notifyMaxSendsPerChannelPerTick, now.Add(time.Millisecond)); got != 0 {
		t.Fatalf("con los tokens agotados debería devolver 0 de inmediato, se obtuvo %d", got)
	}
	if got := n.takeTokens(1, 1, notifyMaxSendsPerChannelPerTick, now.Add(30*time.Second)); got != 0 {
		t.Fatalf("a mitad del periodo no debería reponerse un token completo, se obtuvo %d", got)
	}
	if got := n.takeTokens(1, 1, notifyMaxSendsPerChannelPerTick, now.Add(time.Minute)); got != 1 {
		t.Fatalf("al cumplirse el periodo debería reponerse 1 token, se obtuvieron %d", got)
	}
	// Los canales sin límite de velocidad usan un tope finito, para que una ronda no quede atrapada por pendientes ilimitados.
	if got := n.takeTokens(2, 0, notifyUnlimitedBurstPerTick+10, now); got != notifyUnlimitedBurstPerTick {
		t.Fatalf("sin límite de velocidad debería devolver el tope por ronda %d, se obtuvo %d", notifyUnlimitedBurstPerTick, got)
	}
	// Las cubetas de tokens de los distintos canales son independientes entre sí.
	if got := n.takeTokens(1, 1, notifyMaxSendsPerChannelPerTick, now.Add(time.Millisecond)); got != 0 {
		t.Fatalf("la cubeta del canal 1 debería seguir vacía, se obtuvo %d", got)
	}
}

// TestNotifyTakeTokensKeepsUnusedTokens fija la semántica de «tomar solo want».
//
// La implementación anterior vaciaba toda la cubeta y dejaba el recorte a quien la llamaba: un canal con
// rate=100/min llenaba la cubeta, usaba solo 5 en una ronda y los 95 tokens restantes se descartaban sin más;
// también se descontaban cuando el canal no tenía entregas pendientes en esa ronda. Como resultado, lo que
// afirmaba el comentario, «con entregas acumuladas se pueden enviar de golpe rate_per_min», no se cumplía nunca.
func TestNotifyTakeTokensKeepsUnusedTokens(t *testing.T) {
	n := &Notifier{buckets: map[int64]*notifyBucket{}}
	now := time.Now()
	// La cubeta empieza llena (100) y en esta ronda solo se piden 5.
	if got := n.takeTokens(1, 100, 5, now); got != 5 {
		t.Fatalf("con want=5 deberían tomarse exactamente 5 tokens, se obtuvieron %d", got)
	}
	// Aserción clave: los 95 restantes deben seguir en la cubeta, en vez de vaciarse y descartarse.
	// No se avanza el tiempo, para asegurar que lo obtenido solo pueda venir de lo que había y no de una reposición.
	if got := n.takeTokens(1, 100, 95, now); got != 95 {
		t.Fatalf("los tokens restantes deberían seguir disponibles (se esperaban 95), se obtuvieron %d: la ronda vació toda la cubeta", got)
	}
	if got := n.takeTokens(1, 100, 1, now); got != 0 {
		t.Fatalf("la cubeta ya está vacía y debería devolver 0, se obtuvo %d", got)
	}
	// want<=0 no debe descontar ningún token (una ronda vacía no se cobra).
	n2 := &Notifier{buckets: map[int64]*notifyBucket{}}
	if got := n2.takeTokens(1, 20, 0, now); got != 0 {
		t.Fatalf("want=0 debería devolver 0, se obtuvo %d", got)
	}
	if got := n2.takeTokens(1, 20, 20, now); got != 20 {
		t.Fatalf("la llamada con want=0 no debería consumir tokens; deberían poder tomarse los 20, se obtuvieron %d", got)
	}
}

// TestDigestTickPlanDecouplesBatchSizeFromSendBudget fija las dos magnitudes distintas del modo resumen.
//
// Si el tamaño del lote del resumen depende del presupuesto de solicitudes por ronda, un canal con
// rate_per_min=20 solo repone 1 token en cada tick de 3 segundos, y cada mensaje de resumen lleva 1 sola
// vulnerabilidad: en la práctica equivale a no tener resumen, aunque el encabezado del mensaje siga diciendo
// «Últimos 30 minutos: 1 vulnerabilidades nuevas». Esta degradación no da error y los casos de extremo a extremo
// actuales tampoco la detectan (pasan a mano a stepDigest un limit suficientemente grande y evitan así el cálculo
// del cupo en step), por lo que aquí se comprueba directamente la decisión.
func TestDigestTickPlanDecouplesBatchSizeFromSendBudget(t *testing.T) {
	tokens, claimLimit := digestTickPlan()
	// Un lote = un mensaje = una solicitud = un token. La unidad del token es el mensaje, no la vulnerabilidad.
	if tokens != 1 {
		t.Fatalf("un lote de resumen envía un solo mensaje y debería consumir exactamente 1 token, se obtuvieron %d", tokens)
	}
	if claimLimit != db.MaxDigestBatchSize {
		t.Fatalf("el tamaño del lote del resumen debería ser el tope en memoria db.MaxDigestBatchSize=%d, se obtuvo %d",
			db.MaxDigestBatchSize, claimLimit)
	}
	// Relación clave: el tamaño del lote debe ser mucho mayor que el presupuesto de solicitudes por ronda. Si ambos
	// son del mismo orden, se volvió a confundir en un solo número «cuántos mensajes se envían» y «cuántas vulnerabilidades lleva un lote».
	if claimLimit <= notifyMaxSendsPerChannelPerTick {
		t.Fatalf("el tamaño del lote del resumen %d no debería depender del presupuesto de solicitudes por ronda %d: "+
			"el presupuesto es «cuántas solicitudes se envían», deducido de la concesión, y «cuántas vulnerabilidades lleva un lote» es otra magnitud",
			claimLimit, notifyMaxSendsPerChannelPerTick)
	}
}

// TestNotifyTickBudgetFitsWithinLease es otra aserción para evitar desajustes.
//
// El tope de entregas por canal y ronda (notifyMaxSendsPerChannelPerTick) se deduce de la duración de la concesión:
// el peor tiempo de las entregas en serie de una ronda debe ser < la concesión; si no, esta vence antes de enviar las
// últimas y, en un despliegue con varias instancias, otra las reclamaría y las enviaría por duplicado. Estas tres
// constantes están en lugares distintos y cambiar cualquiera puede romper la relación sin dar ningún error, así que
// se fija aquí.
func TestNotifyTickBudgetFitsWithinLease(t *testing.T) {
	worst := time.Duration(notifyMaxSendsPerChannelPerTick) * notifySendTimeout
	if worst >= notifyLease {
		t.Fatalf("el peor tiempo de una ronda de un solo canal %v no debería alcanzar ni superar la concesión %v "+
			"(notifyMaxSendsPerChannelPerTick=%d × notifySendTimeout=%v): "+
			"al cambiar cualquiera de estas tres constantes hay que revisar también las otras dos",
			worst, notifyLease, notifyMaxSendsPerChannelPerTick, notifySendTimeout)
	}
}
