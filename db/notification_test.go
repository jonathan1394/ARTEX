package db

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Autumn-27/artex/notify"
)

// Todos los casos de este archivo se conectan realmente a PostgreSQL (se omiten si no hay base). Estas
// sentencias SQL usan FOR UPDATE SKIP LOCKED, make_interval, JSONB y marcadores de posición concatenados
// para IN(...) de varias filas: son formas que «compilan pero pueden fallar en tiempo de ejecución» y solo se
// consideran verificadas si se ejecutan de verdad.

func notifyTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// newTestChannel crea un canal, que se elimina automáticamente al terminar la prueba.
func newTestChannel(t *testing.T, d *DB, kind, mode string, filter string) *NotificationChannel {
	t.Helper()
	if filter == "" {
		filter = `{}`
	}
	ch := &NotificationChannel{
		Name:       "canal de prueba-" + t.Name(),
		Kind:       kind,
		Mode:       mode,
		Config:     json.RawMessage(`{"webhook":"https://example.com/hook"}`),
		Filter:     json.RawMessage(filter),
		RatePerMin: 100,
	}
	id, err := d.SaveNotificationChannel(context.Background(), ch)
	if err != nil {
		t.Fatalf("falló la creación del canal: %v", err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_channels WHERE id=$1`, id) })
	ch.ID = id
	return ch
}

// addTestEvent escribe un evento directamente (sin pasar por finding), para probar la distribución y la
// entrega.
func addTestEvent(t *testing.T, d *DB, kind string, findingID int64, snap notify.Snapshot) int64 {
	t.Helper()
	snap.Kind = kind
	snap.FindingID = findingID
	id, err := d.AddNotificationEvent(context.Background(), kind, findingID, snap)
	if err != nil {
		t.Fatalf("falló la escritura del evento: %v", err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_events WHERE id=$1`, id) })
	return id
}

func TestNotificationAssetNamesResolvesAndPreservesOrder(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	// Cada uno de los tres tipos de activo se muestra según su propio criterio: dominio, IP, URL.
	insertAsset := func(query, value string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(query, value).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	domID := insertAsset(`INSERT INTO assets(type, domain) VALUES('subdomain',$1) RETURNING id`, "a.example.com")
	ipID := insertAsset(`INSERT INTO assets(type, ip) VALUES('ip',$1) RETURNING id`, "10.1.2.3")
	svcID := insertAsset(`INSERT INTO assets(type, url) VALUES('service',$1) RETURNING id`, "https://a.example.com/admin")
	t.Cleanup(func() {
		d.Exec(`DELETE FROM assets WHERE id IN ($1,$2,$3)`, domID, ipID, svcID)
	})

	// El orden de entrada está desordenado a propósito e incluye un id inexistente.
	got, err := d.NotificationAssetNames(ctx, []int64{svcID, 999999999, domID, ipID, svcID})
	if err != nil {
		t.Fatalf("falló la resolución de los nombres de activos: %v", err)
	}
	want := []string{"https://a.example.com/admin", "a.example.com", "10.1.2.3"}
	if len(got) != len(want) {
		t.Fatalf("la cantidad de nombres de activos no coincide; se esperaba %v, se obtuvo %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("el orden o los valores no coinciden; se esperaba %v, se obtuvo %v", want, got)
		}
	}
}

// TestRecordNotificationEventTxUnwindsOnFailure es el caso central del mecanismo de savepoint:
// dentro de una transacción se hace fallar primero, de forma segura, la escritura en notification_events
// (agregando temporalmente una restricción siempre false) y se verifica que ① la función informa false y
// ② la transacción no entró en estado aborted y las sentencias siguientes todavía pueden ejecutarse.
//
// Sin el savepoint, PostgreSQL invalidaría toda la transacción y cualquier sentencia posterior fallaría con
// "current transaction is aborted": esa es justo la ruta de fallo en la que «un problema de una tabla de
// notificaciones impide guardar la vulnerabilidad en la base».
//
// Aquí se termina a propósito con **ROLLBACK y no con COMMIT**: ALTER TABLE es transaccional en PG y, una
// vez confirmado, esa restricción temporal quedaría para siempre en el schema y haría fallar todos los
// casos posteriores. La reversión deshace el DDL automáticamente, sin limpieza manual. La aserción solo
// necesita que «la transacción siga viva»; no hace falta confirmarla de verdad.
func TestRecordNotificationEventTxUnwindsOnFailure(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	// Limpieza defensiva: si una ejecución anterior dejó esta restricción, quitarla primero.
	if _, err := d.Exec(`ALTER TABLE notification_events DROP CONSTRAINT IF EXISTS notify_test_never`); err != nil {
		t.Fatal(err)
	}

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // deshace la restricción temporal; ver el comentario de la función

	// NOT VALID: restringe solo las filas escritas de aquí en adelante y no valida los eventos históricos que ya
	// están en la base (de lo contrario, las filas existentes la incumplirían y no se podría agregar).
	if _, err := tx.ExecContext(ctx, `ALTER TABLE notification_events ADD CONSTRAINT notify_test_never CHECK (false) NOT VALID`); err != nil {
		t.Fatalf("falló al agregar la restricción temporal: %v", err)
	}
	if RecordNotificationEventTx(ctx, tx, notify.EventFindingCreated, 1, notify.Snapshot{Severity: "high"}) {
		t.Fatal("informó una escritura correcta pese a una restricción que la hace fallar siempre")
	}
	// Aserción clave: la transacción sigue siendo utilizable.
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		t.Fatalf("la transacción quedó contaminada (el savepoint no surtió efecto): %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("falló la reversión: %v", err)
	}
	// Confirmar que el DDL se deshizo con la reversión, para no dejar trampas a los casos posteriores.
	var exists bool
	if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conname='notify_test_never')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("la reversión no deshizo la restricción temporal; contaminará los casos posteriores")
	}
}

func TestFanOutRoutesEventsByFilter(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	all := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	onlyCritical := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{"min_severity":"critical"}`)
	sqlOnly := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{"vulnclass_include":["SQL"]}`)

	highSQL := addTestEvent(t, d, notify.EventFindingCreated, 1001, notify.Snapshot{Severity: "high", VulnClass: "Inyección SQL"})
	lowXSS := addTestEvent(t, d, notify.EventFindingCreated, 1002, notify.Snapshot{Severity: "low", VulnClass: "XSS"})
	criticalXSS := addTestEvent(t, d, notify.EventFindingCreated, 1003, notify.Snapshot{Severity: "critical", VulnClass: "XSS"})

	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatalf("falló la distribución: %v", err)
	}

	cases := []struct {
		name    string
		eventID int64
		channel int64
		want    bool
	}{
		{"el canal que recibe todo recibe high", highSQL, all.ID, true},
		{"el canal que recibe todo recibe low", lowXSS, all.ID, true},
		{"el canal de solo críticas omite high", highSQL, onlyCritical.ID, false},
		{"el canal de solo críticas recibe critical", criticalXSS, onlyCritical.ID, true},
		{"el canal de solo SQL recibe SQL", highSQL, sqlOnly.ID, true},
		{"el canal de solo SQL omite XSS", lowXSS, sqlOnly.ID, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var exists bool
			if err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries WHERE event_id=$1 AND channel_id=$2)`,
				tc.eventID, tc.channel).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if exists != tc.want {
				t.Fatalf("existencia de la entrega: se esperaba %v, se obtuvo %v", tc.want, exists)
			}
		})
	}

	// Distribuir otra vez no debe producir entregas duplicadas (fanned_out es idempotente).
	events, deliveries, err := d.FanOutPendingEvents(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if events != 0 || deliveries != 0 {
		t.Fatalf("los eventos ya distribuidos no deben procesarse de nuevo; se obtuvo events=%d deliveries=%d", events, deliveries)
	}
}

// TestFanOutMarksEventsWithNoMatchingChannel cubre el caso en que «el evento no coincide con ningún
// canal». Estos eventos igual deben marcarse como distribuidos; si no, quedarían para siempre en el
// conjunto pendiente de distribución y se volverían a recorrer en cada tick.
func TestFanOutMarksEventsWithNoMatchingChannel(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	pick := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{"vulnclass_include":["tipo que nunca coincide"]}`)
	_ = pick

	ev := addTestEvent(t, d, notify.EventFindingCreated, 2001, notify.Snapshot{Severity: "high", VulnClass: "XSS"})
	_, deliveries, err := d.FanOutPendingEvents(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if deliveries != 0 {
		t.Fatalf("no debía producirse ninguna entrega; se obtuvo %d", deliveries)
	}
	var fanned bool
	if err := d.QueryRowContext(ctx, `SELECT fanned_out FROM notification_events WHERE id=$1`, ev).Scan(&fanned); err != nil {
		t.Fatal(err)
	}
	if !fanned {
		t.Fatal("un evento que no coincide con ningún canal también debe marcarse como distribuido, o se recorrerá sin fin")
	}
}

func TestClaimRealtimeDeliveriesHonorsLeaseAndMode(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	realtime := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	digest := newTestChannel(t, d, notify.KindDingTalk, NotifyModeDigest, `{}`)

	addTestEvent(t, d, notify.EventFindingCreated, 3001, notify.Snapshot{Severity: "high", VulnClass: "XSS"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}

	// La toma en tiempo real solo debe obtener la entrega del canal realtime, sin tocar la del canal digest.
	got, err := d.ClaimRealtimeDeliveries(ctx, realtime.ID, 10, time.Minute)
	if err != nil {
		t.Fatalf("falló la toma: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("debía tomarse 1 entrega; se obtuvo %d", len(got))
	}
	if got[0].State != NotifyStateSending || got[0].Attempts != 1 {
		t.Fatalf("tras la toma debía quedar en sending con attempts=1; se obtuvo state=%s attempts=%d", got[0].State, got[0].Attempts)
	}
	// El contexto de renderizado cargado por asociación debe estar completo (configuración del canal +
	// instantánea del evento + finding id).
	if got[0].Channel == nil || len(got[0].Channel.Config) == 0 {
		t.Fatal("al resultado de la toma le falta la configuración del canal; el renderizado fallará")
	}
	if got[0].FindingID != 3001 {
		t.Fatalf("el finding id no se trajo desde el evento; se obtuvo %d", got[0].FindingID)
	}

	// El arrendamiento no ha vencido, así que la segunda toma debe quedar vacía: esta es la garantía de que «una
	// misma fila no la entregan dos dispatchers a la vez».
	again, err := d.ClaimRealtimeDeliveries(ctx, realtime.ID, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("no debe repetirse la toma mientras dura el arrendamiento; se obtuvieron %d", len(again))
	}

	// La toma en tiempo real no debe tocar las entregas del canal digest.
	left, err := d.ClaimRealtimeDeliveries(ctx, digest.ID, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("la toma en tiempo real no debe obtener entregas del canal digest; se obtuvieron %d", len(left))
	}
}

// TestClaimExpiredLeaseRecovers cubre la autorrecuperación tras una caída: si el proceso muere durante una
// entrega queda una fila en sending, que debe poder volver a tomarse al vencer el arrendamiento; de lo
// contrario, esa entrega quedaría atascada para siempre.
func TestClaimExpiredLeaseRecovers(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	addTestEvent(t, d, notify.EventFindingCreated, 4001, notify.Snapshot{Severity: "high"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	first, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 10, time.Minute)
	if err != nil || len(first) != 1 {
		t.Fatalf("falló la primera toma: %v (%d entregas)", err, len(first))
	}
	// Mover manualmente el arrendamiento al pasado para simular que «el arrendamiento ya venció».
	if _, err := d.Exec(`UPDATE notification_deliveries SET next_attempt_at = now() - interval '1 minute' WHERE id=$1`, first[0].ID); err != nil {
		t.Fatal(err)
	}
	second, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 {
		t.Fatalf("una fila en sending con el arrendamiento vencido debe poder tomarse de nuevo; se obtuvieron %d", len(second))
	}
	if second[0].Attempts != 2 {
		t.Fatalf("la nueva toma debe incrementar el número de intentos; se obtuvo %d", second[0].Attempts)
	}
}

func TestClaimSkipsDisabledChannel(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	addTestEvent(t, d, notify.EventFindingCreated, 5001, notify.Snapshot{Severity: "high"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	// Desactivar marca también como skipped las entregas pendientes acumuladas.
	if err := d.SetNotificationChannelEnabled(ctx, ch.ID, false); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := d.QueryRow(`SELECT state FROM notification_deliveries WHERE channel_id=$1`, ch.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != NotifyStateSkipped {
		t.Fatalf("las entregas pendientes acumuladas de un canal desactivado deben marcarse como skipped; se obtuvo %s", state)
	}
	got, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("un canal desactivado no debe admitir tomas; se obtuvieron %d", len(got))
	}
}

func TestDigestBatchDueAndStableBatchID(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeDigest, `{}`)
	for i := 0; i < 3; i++ {
		addTestEvent(t, d, notify.EventFindingCreated, int64(6000+i), notify.Snapshot{Severity: "high"})
	}
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}

	// El lote se acaba de crear y su antigüedad es 0; con un período de 30 minutos no debería haber vencido.
	due, err := d.DigestBatchDue(ctx, ch.ID, 30*time.Minute)
	if err != nil {
		t.Fatalf("falló al determinar si el lote venció: %v", err)
	}
	if due {
		t.Fatal("un lote recién creado no debe vencer de inmediato")
	}

	// Envejecer juntas las horas de creación de las tres entregas para simular un lote que completó el período.
	if _, err := d.Exec(`UPDATE notification_deliveries SET created_at = now() - interval '40 minutes' WHERE channel_id=$1`, ch.ID); err != nil {
		t.Fatal(err)
	}
	due, err = d.DigestBatchDue(ctx, ch.ID, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !due {
		t.Fatal("un lote que superó el período debe considerarse vencido")
	}

	batch, err := d.ClaimDigestBatch(ctx, ch.ID, MaxDigestBatchSize, time.Minute)
	if err != nil {
		t.Fatalf("falló la toma del lote de resumen: %v", err)
	}
	if len(batch) != 3 {
		t.Fatalf("el resumen debía tomar las 3 entregas de una vez; se obtuvieron %d", len(batch))
	}
	if batch[0].BatchID == nil {
		t.Fatal("el lote de resumen debe escribir batch_id; si no, en el historial no se ve que esas entregas se enviaron juntas")
	}
	firstBatchID := *batch[0].BatchID
	for _, dl := range batch {
		if dl.BatchID == nil || *dl.BatchID != firstBatchID {
			t.Fatalf("un mismo lote debe compartir batch_id; se obtuvo %v vs %d", dl.BatchID, firstBatchID)
		}
	}

	// Hacer que este lote falle **completo**, se reprograme y se vuelva a tomar; batch_id debe conservar su
	// valor original (para eso está COALESCE): de lo contrario, un solo reintento borraría el hecho de que
	// «este lote se envió junto».
	//
	// Hay que reprogramar el lote completo y no una sola entrega: así procede el motor de entregas al enviar
	// mensajes de resumen (un mensaje representa todo el lote, que triunfa o fracasa en conjunto). Si solo se
	// reprogramara una, las demás seguirían dentro de su arrendamiento y la nueva toma obtendría solo esa.
	allIDs := make([]int64, 0, len(batch))
	for _, dl := range batch {
		allIDs = append(allIDs, dl.ID)
	}
	if err := d.RescheduleDeliveries(ctx, allIDs, time.Second, "fallo simulado"); err != nil {
		t.Fatal(err)
	}
	// Mover el arrendamiento al pasado para simular que ya se cumplió el tiempo de espera progresiva.
	if _, err := d.Exec(`UPDATE notification_deliveries SET next_attempt_at = now() - interval '1 minute' WHERE channel_id=$1`, ch.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := d.ClaimDigestBatch(ctx, ch.ID, MaxDigestBatchSize, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 3 {
		t.Fatalf("la nueva toma debía obtener las 3 entregas; se obtuvieron %d", len(reclaimed))
	}
	if reclaimed[0].BatchID == nil || *reclaimed[0].BatchID != firstBatchID {
		t.Fatalf("tras el reintento batch_id debe conservar su valor original %d; se obtuvo %v", firstBatchID, reclaimed[0].BatchID)
	}
}

func TestDeliveryStateTransitions(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	addTestEvent(t, d, notify.EventFindingCreated, 7001, notify.Snapshot{Severity: "high"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	got, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 10, time.Minute)
	if err != nil || len(got) != 1 {
		t.Fatalf("falló la toma: %v (%d)", err, len(got))
	}
	id := got[0].ID

	if err := d.RescheduleDeliveries(ctx, []int64{id}, time.Second, "inestabilidad de la red"); err != nil {
		t.Fatal(err)
	}
	var state, lastErr string
	if err := d.QueryRow(`SELECT state, last_error FROM notification_deliveries WHERE id=$1`, id).Scan(&state, &lastErr); err != nil {
		t.Fatal(err)
	}
	if state != NotifyStatePending || lastErr != "inestabilidad de la red" {
		t.Fatalf("tras reprogramar debía quedar en pending con el motivo registrado; se obtuvo state=%s err=%q", state, lastErr)
	}

	if err := d.FailDeliveries(ctx, []int64{id}, "reintentos agotados"); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT state FROM notification_deliveries WHERE id=$1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != NotifyStateFailed {
		t.Fatalf("debía quedar en failed; se obtuvo %s", state)
	}

	// El reenvío manual debe poner en cero el contador de reintentos y vencer de inmediato; si no, heredaría el
	// presupuesto de fallos anterior.
	if err := d.RetryNotificationDelivery(ctx, id); err != nil {
		t.Fatalf("falló el reenvío: %v", err)
	}
	var attempts int
	var next time.Time
	if err := d.QueryRow(`SELECT state, attempts, next_attempt_at FROM notification_deliveries WHERE id=$1`, id).Scan(&state, &attempts, &next); err != nil {
		t.Fatal(err)
	}
	if state != NotifyStatePending || attempts != 0 {
		t.Fatalf("tras el reenvío debía quedar en pending con attempts=0; se obtuvo state=%s attempts=%d", state, attempts)
	}
	if next.After(time.Now().Add(time.Second)) {
		t.Fatal("el reenvío debe poder tomarse de inmediato")
	}

	// Una entrega ya entregada no debe poder reenviarse.
	if err := d.MarkDeliveriesSent(ctx, []int64{id}); err != nil {
		t.Fatal(err)
	}
	if err := d.RetryNotificationDelivery(ctx, id); err == nil {
		t.Fatal("no debe permitirse reenviar una entrega ya entregada")
	}
}

func TestListNotificationDeliveriesPagingAndFilter(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	for i := 0; i < 5; i++ {
		addTestEvent(t, d, notify.EventFindingCreated, int64(8000+i), notify.Snapshot{Severity: "high", Name: "prueba de paginación"})
	}
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ClaimRealtimeDeliveries(ctx, ch.ID, 10, time.Minute); err != nil {
		t.Fatal(err)
	}

	page1, total, err := d.ListNotificationDeliveries(ctx, NotificationDeliveryFilter{ChannelID: ch.ID, State: NotifyStateSending}, 1, 2)
	if err != nil {
		t.Fatalf("falló la consulta: %v", err)
	}
	if total != 5 {
		t.Fatalf("el total debía ser 5; se obtuvo %d", total)
	}
	if len(page1) != 2 {
		t.Fatalf("debía haber 2 por página; se obtuvo %d", len(page1))
	}
	// Lo más nuevo primero: el id del primer elemento de la página 1 debe ser mayor que el del primero de la 2.
	page2, _, err := d.ListNotificationDeliveries(ctx, NotificationDeliveryFilter{ChannelID: ch.ID, State: NotifyStateSending}, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || page2[0].ID >= page1[0].ID {
		t.Fatalf("la paginación debe mostrar lo más nuevo primero; se obtuvo page1[0]=%d page2[0]=%d", page1[0].ID, page2[0].ID)
	}
	// El contexto de renderizado debe volver junto con el historial; si no, la lista no podría mostrar «qué se
	// envió».
	if page1[0].ChannelName == "" || page1[0].FindingID == 0 {
		t.Fatalf("a la entrada del historial le faltan campos para mostrar: %+v", page1[0])
	}

	// Filtrar por estado: no hay ninguna en pending.
	pending, totalPending, err := d.ListNotificationDeliveries(ctx, NotificationDeliveryFilter{ChannelID: ch.ID, State: NotifyStatePending}, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if totalPending != 0 || len(pending) != 0 {
		t.Fatalf("no debía haber entregas en pending; se obtuvieron %d (total=%d)", len(pending), totalPending)
	}
}

func TestSetFindingStatusWithNotifyOnlyEmitsOnRealChange(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	tk, err := d.CreateTask("prueba de notificación de cambio de estado", "objetivo", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(tk.ID)
	es := d.Exploration(tk.ExplorationID)
	f, err := es.RecordFinding(ctx, RecordFindingInput{
		TaskID: tk.ID, Worker: "test", VulnClass: "Inyección SQL", Name: "caso de cambio de estado",
		Severity: "high", Summary: "resumen",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_events WHERE finding_id=$1`, f.FindingID) })

	// Al guardar en la base ya se registró un evento finding_created; contarlo primero como línea de base.
	var base int
	if err := d.QueryRow(`SELECT count(*) FROM notification_events WHERE finding_id=$1`, f.FindingID).Scan(&base); err != nil {
		t.Fatal(err)
	}
	if base < 1 {
		t.Fatal("guardar la vulnerabilidad debe registrar un evento de notificación en la misma transacción")
	}

	// Cambiar al mismo estado: no debe producir eventos (evita el ruido de notificaciones por envíos repetidos).
	from, found, notified, err := d.SetFindingStatusWithNotify(ctx, f.FindingID, "pending")
	if err != nil || !found {
		t.Fatalf("falló el cambio de estado: found=%v err=%v", found, err)
	}
	if notified {
		t.Fatal("no debe registrarse un evento de notificación cuando el estado no cambia")
	}
	if from != "pending" {
		t.Fatalf("debía devolver el estado previo al cambio, pending; se obtuvo %q", from)
	}

	// Cambio real: debe registrar el evento y guardar from/to.
	from, found, notified, err = d.SetFindingStatusWithNotify(ctx, f.FindingID, "fixed")
	if err != nil || !found {
		t.Fatalf("falló el cambio de estado: found=%v err=%v", found, err)
	}
	if !notified {
		t.Fatal("debe registrarse un evento de notificación cuando el estado cambia realmente")
	}
	if from != "pending" {
		t.Fatalf("from debía ser pending; se obtuvo %q", from)
	}
	var snapshot []byte
	if err := d.QueryRow(`SELECT snapshot FROM notification_events WHERE finding_id=$1 AND kind=$2`,
		f.FindingID, notify.EventFindingStatusChanged).Scan(&snapshot); err != nil {
		t.Fatalf("no se encontró el evento de cambio de estado: %v", err)
	}
	var snap notify.Snapshot
	if err := json.Unmarshal(snapshot, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.FromStatus != "pending" || snap.ToStatus != "fixed" {
		t.Fatalf("la transición de estado en la instantánea es incorrecta: %s → %s", snap.FromStatus, snap.ToStatus)
	}
	// La instantánea debe llevar los campos necesarios para el renderizado; si no, el mensaje de cambio de estado
	// sería un cascarón vacío.
	if snap.VulnClass != "Inyección SQL" || snap.Severity != "high" || snap.Name != "caso de cambio de estado" {
		t.Fatalf("a la instantánea le faltan campos para el renderizado: %+v", snap)
	}
	var status string
	if err := d.QueryRow(`SELECT status FROM findings WHERE id=$1`, f.FindingID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "fixed" {
		t.Fatalf("el estado debía haberse actualizado a fixed; se obtuvo %s", status)
	}

	// Vulnerabilidad inexistente: found=false, sin error.
	if _, found, _, err := d.SetFindingStatusWithNotify(ctx, 999999999, "fixed"); err != nil || found {
		t.Fatalf("una vulnerabilidad inexistente debe devolver found=false sin error; se obtuvo found=%v err=%v", found, err)
	}
}

func TestNotificationStatsSnapshot(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	addTestEvent(t, d, notify.EventFindingCreated, 9001, notify.Snapshot{Severity: "high"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	stats, err := d.NotificationStatsSnapshot(ctx)
	if err != nil {
		t.Fatalf("fallaron las estadísticas: %v", err)
	}
	if stats.Channels < 1 || stats.ChannelsOn < 1 {
		t.Fatalf("el conteo de canales es incorrecto: %+v", stats)
	}
	if stats.Pending < 1 {
		t.Fatalf("las estadísticas debían incluir entregas pendientes: %+v", stats)
	}
	// La antigüedad acumulada de una entrega recién creada debe ser cercana a 0, no negativa ni enorme.
	if stats.BacklogAgeMS < 0 || stats.BacklogAgeMS > int64(time.Hour/time.Millisecond) {
		t.Fatalf("antigüedad acumulada no válida: %d ms", stats.BacklogAgeMS)
	}
	_ = ch
}

func TestNotificationChannelCRUDRoundTrip(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	ch := &NotificationChannel{
		Name:       "CRUD de ida y vuelta",
		Kind:       notify.KindEmail,
		Mode:       NotifyModeDigest,
		Config:     json.RawMessage(`{"host":"smtp.example.com","port":587,"from":"a@b.c","to":["x@y.z"]}`),
		Filter:     json.RawMessage(`{"min_severity":"medium","on_status_change":true}`),
		RatePerMin: 42,
	}
	id, err := d.SaveNotificationChannel(ctx, ch)
	if err != nil {
		t.Fatalf("falló la creación: %v", err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_channels WHERE id=$1`, id) })

	got, err := d.NotificationChannelByID(ctx, id)
	if err != nil {
		t.Fatalf("falló la lectura: %v", err)
	}
	if got.Mode != NotifyModeDigest || got.RatePerMin != 42 || got.Name != "CRUD de ida y vuelta" {
		t.Fatalf("los campos no coinciden tras la ida y vuelta: %+v", got)
	}
	if !got.IsEnabled() {
		t.Fatal("debía estar habilitado por defecto")
	}
	var cfg map[string]any
	if err := json.Unmarshal(got.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["host"] != "smtp.example.com" {
		t.Fatalf("la configuración no se guardó correctamente en la base: %v", cfg)
	}
	var filter notify.Filter
	if err := json.Unmarshal(got.Filter, &filter); err != nil {
		t.Fatal(err)
	}
	if filter.MinSeverity != "medium" || !filter.OnStatusChange {
		t.Fatalf("las condiciones de filtrado no se guardaron correctamente en la base: %+v", filter)
	}

	// Volver a leer después de actualizar.
	got.Name = "nombre cambiado"
	off := false
	got.Enabled = &off
	if _, err := d.SaveNotificationChannel(ctx, got); err != nil {
		t.Fatal(err)
	}
	after, err := d.NotificationChannelByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != "nombre cambiado" || after.IsEnabled() {
		t.Fatalf("la actualización no surtió efecto: %+v", after)
	}

	// Después de eliminar debe informar «no existe» en lugar de tener éxito en silencio.
	if err := d.DeleteNotificationChannel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.NotificationChannelByID(ctx, id); err != ErrNotificationChannelNotFound {
		t.Fatalf("se esperaba ErrNotificationChannelNotFound; se obtuvo %v", err)
	}
	if err := d.DeleteNotificationChannel(ctx, id); err != ErrNotificationChannelNotFound {
		t.Fatalf("eliminar de nuevo debe informar que no existe; se obtuvo %v", err)
	}
}

// TestSaveNotificationChannelKeepsExplicitZeroRate protege un punto que una vez se escribió mal:
// **0 es una configuración válida que significa «sin límite de velocidad»; la capa db no puede tomarlo por
// «sin especificar» y sobrescribirlo con el valor predeterminado**.
//
// Bug histórico: SaveNotificationChannel tenía `if RatePerMin <= 0 { tomar el valor predeterminado }`. La
// documentación, las indicaciones de la interfaz y takeTokens interpretaban «0=sin límite», pero justo la
// capa que escribe en la base lo cambiaba en silencio a 20 (DingTalk/WeCom/Telegram) o 100 (Feishu): el
// operador creía haber quitado el límite y en realidad seguía frenado, sin ningún aviso. La diferencia
// entre «sin especificar» y «0 explícito» solo puede expresarla el cuerpo de la solicitud, por eso el
// valor predeterminado se completa en la capa server (ver notifyCreateChannel) y la capa db solo se
// encarga de guardar.
func TestSaveNotificationChannelKeepsExplicitZeroRate(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	// 0 explícito (sin límite de velocidad): debe guardarse tal cual.
	unlimited := &NotificationChannel{
		Name: "sin límite de velocidad", Kind: notify.KindDingTalk, RatePerMin: 0,
		Config: json.RawMessage(`{"webhook":"https://example.com/h"}`),
	}
	id, err := d.SaveNotificationChannel(ctx, unlimited)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_channels WHERE id=$1`, id) })
	got, err := d.NotificationChannelByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.RatePerMin != 0 {
		t.Fatalf("un 0 explícito significa sin límite de velocidad y debe guardarse tal cual; se obtuvo %d", got.RatePerMin)
	}
	if got.Mode != NotifyModeRealtime {
		t.Fatalf("el modo predeterminado debía ser realtime; se obtuvo %s", got.Mode)
	}

	// Un valor negativo es una entrada no válida: debe rechazarse, no cambiarse en silencio por otro valor.
	bad := &NotificationChannel{
		Name: "límite de velocidad negativo", Kind: notify.KindDingTalk, RatePerMin: -1,
		Config: json.RawMessage(`{"webhook":"https://example.com/h"}`),
	}
	if _, err := d.SaveNotificationChannel(ctx, bad); err == nil {
		t.Fatal("un límite de velocidad negativo debe rechazarse")
	}
}

// TestDeleteChannelCascadesDeliveries protege el comportamiento de la clave foránea: al eliminar un canal
// desaparece también su historial de entregas (sin la configuración, el historial no se puede interpretar),
// pero el evento en sí debe quedarse, porque otros canales pueden seguir haciendo referencia a él.
func TestDeleteChannelCascadesDeliveries(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, `{}`)
	ev := addTestEvent(t, d, notify.EventFindingCreated, 9101, notify.Snapshot{Severity: "high"})
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := d.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1`, ch.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before == 0 {
		t.Fatal("no se cumple la condición previa: no se produjo ninguna entrega")
	}
	if err := d.DeleteNotificationChannel(ctx, ch.ID); err != nil {
		t.Fatal(err)
	}
	var after int
	if err := d.QueryRow(`SELECT count(*) FROM notification_deliveries WHERE channel_id=$1`, ch.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != 0 {
		t.Fatalf("al eliminar el canal sus entregas deben eliminarse en cascada; aún quedan %d", after)
	}
	var evExists bool
	if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM notification_events WHERE id=$1)`, ev).Scan(&evExists); err != nil {
		t.Fatal(err)
	}
	if !evExists {
		t.Fatal("eliminar el canal no debe eliminar también el evento en sí")
	}
}

// TestClaimDigestBatchHonorsCallerLimit cubre una brecha señalada en la auditoría: los canales de resumen
// antes eludían por completo el token bucket: takeTokens descontaba allow pero nadie lo usaba, y
// rate_per_min no tenía ningún efecto en el modo digest. Ahora limit también participa en la restricción.
func TestClaimDigestBatchHonorsCallerLimit(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeDigest, `{}`)
	for i := 0; i < 10; i++ {
		addTestEvent(t, d, notify.EventFindingCreated, int64(7000+i), notify.Snapshot{Severity: "high"})
	}
	if _, _, err := d.FanOutPendingEvents(ctx, 100); err != nil {
		t.Fatal(err)
	}
	// Con limit=3 solo se pueden tomar 3 entregas; el resto queda en la base.
	got, err := d.ClaimDigestBatch(ctx, ch.ID, 3, time.Minute)
	if err != nil {
		t.Fatalf("falló la toma: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("debían tomarse solo 3 entregas según el cupo de velocidad de quien llama; se obtuvieron %d", len(got))
	}
	// limit=0 significa que el cupo de esta ronda se agotó: no debe tomarse ninguna, y tampoco debe dar error.
	if got, err := d.ClaimDigestBatch(ctx, ch.ID, 0, time.Minute); err != nil || len(got) != 0 {
		t.Fatalf("con cupo 0 debían tomarse 0 entregas sin error; se obtuvieron %d err=%v", len(got), err)
	}
}

// TestFinishFindingRetestEmitsStatusChange cubre una falta de integridad señalada en la auditoría: cuando
// la revalidación concluye «corregida», el estado cambia de verdad, pero ese UPDATE escribía directamente
// en la base y eludía la versión con notificación; por eso los canales con on_status_change configurado no
// recibían ninguna notificación por esa transición: el estado cambiaba en silencio en la interfaz y el
// equipo de operaciones tenía que abrir la plataforma para enterarse.
//
// Este caso protege que «toda ruta que cambie el estado debe registrar un evento de cambio de estado».
func TestFinishFindingRetestEmitsStatusChange(t *testing.T) {
	d := notifyTestDB(t)
	ctx := context.Background()

	tk, err := d.CreateTask("prueba de envío de la revalidación", "objetivo", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(tk.ID)
	es := d.Exploration(tk.ExplorationID)
	f, err := es.RecordFinding(ctx, RecordFindingInput{
		TaskID: tk.ID, Worker: "test", VulnClass: "Inyección SQL", Name: "objetivo de la revalidación",
		Severity: "high", Summary: "resumen",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM notification_events WHERE finding_id=$1`, f.FindingID) })

	// Crear un registro de revalidación y llevarlo directamente al estado completado.
	rt, _, _, err := d.CreateFindingRetest(ctx, f.FindingID, "verificación")
	if err != nil {
		t.Fatal(err)
	}
	if rt.ConversationID == nil {
		t.Fatal("la revalidación debe asociarse a una conversación")
	}
	// La revalidación debe entrar primero en running para poder registrar una conclusión (igual que en el
	// flujo real).
	if ok, err := d.StartFindingRetest(ctx, rt.ID); err != nil || !ok {
		t.Fatalf("falló el inicio de la revalidación: ok=%v err=%v", ok, err)
	}
	if err := d.RecordFindingRetestResult(ctx, *rt.ConversationID, "fixed", "Corregida", "evidencia"); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishFindingRetest(rt.ID, "completed", ""); err != nil {
		t.Fatalf("falló al finalizar la revalidación: %v", err)
	}

	var status string
	if err := d.QueryRow(`SELECT status FROM findings WHERE id=$1`, f.FindingID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != FindingFixed {
		t.Fatalf("cuando la revalidación concluye corregida, el estado debe ser fixed; se obtuvo %s", status)
	}

	// Aserción clave: debe existir un evento de cambio de estado, con from/to correctos.
	var snapshot []byte
	err = d.QueryRow(`SELECT snapshot FROM notification_events WHERE finding_id=$1 AND kind=$2 ORDER BY id DESC LIMIT 1`,
		f.FindingID, notify.EventFindingStatusChanged).Scan(&snapshot)
	if err != nil {
		t.Fatalf("una revalidación que concluye corregida debe registrar un evento de notificación de cambio de estado (si no, los canales con on_status_change no lo reciben): %v", err)
	}
	var snap notify.Snapshot
	if err := json.Unmarshal(snapshot, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.FromStatus != "pending" || snap.ToStatus != FindingFixed {
		t.Fatalf("la transición de estado de la instantánea es incorrecta: %s → %s", snap.FromStatus, snap.ToStatus)
	}
	// La instantánea debe llevar los campos necesarios para el renderizado; si no, lo enviado sería un
	// cascarón vacío.
	if snap.Name != "objetivo de la revalidación" || snap.Severity != "high" {
		t.Fatalf("a la instantánea le faltan campos para el renderizado: %+v", snap)
	}
}
