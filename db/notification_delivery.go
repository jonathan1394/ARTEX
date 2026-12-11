package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Este archivo contiene la toma de tareas de entrega y las transiciones de estado.
//
// La toma usa un «arrendamiento» en lugar de una transacción larga: se pone la fila en sending y se
// mueve next_attempt_at al futuro como hora de vencimiento del arrendamiento; tras el commit de la
// transacción se hace la entrega por red. Así no se retienen bloqueos de la base de datos durante
// la entrega: una solicitud de red puede tardar varios segundos (tiempo límite del cliente de 15
// segundos) y retener el bloqueo de fila frenaría otras escrituras en la misma base.
//
// El costo es que, si el proceso se cae en plena entrega, la fila queda detenida en sending. Esto
// es **autorreparable**: cuando vence el arrendamiento, next_attempt_at queda en el pasado y la
// siguiente ronda vuelve a recoger la misma fila (ver state IN ('pending','sending') en la
// condición de toma). El conteo de reintentos ya se incrementa en 1 al tomarla, así que una caída
// no provoca reintentos infinitos: tras agotar las MaxNotifyAttempts oportunidades, pasa a failed y
// espera atención manual.

// MaxNotifyAttempts es la cantidad máxima de intentos de una entrega (incluido el primero).
// Se define aquí y no en el motor de entrega: es una política propia de la máquina de estados y el
// motor solo la ejecuta.
const MaxNotifyAttempts = 3

// MaxDigestBatchSize es la cantidad máxima de entregas que se combinan de una vez en un solo lote
// de resumen.
//
// Existe por una razón de recursos: si en un ciclo de resumen se detectan decenas de miles de
// vulnerabilidades (totalmente posible: basta un escaneo completo), sin un límite superior la toma
// cargaría todas las filas en memoria, las renderizaría como un único mensaje larguísimo y luego el
// límite de longitud del canal cortaría más de la mitad: además de desperdiciar memoria, se
// **perderían en silencio** las vulnerabilidades recortadas.
// Con el límite, lo que excede se queda en la base como el siguiente lote y sale de forma natural
// en el próximo ciclo, sin perderse.
//
// Por qué 500: es la magnitud que, ya renderizada como mensaje, todavía deja "contenido legible"
// dentro del límite de 4096 bytes de WeCom; un valor mayor solo haría que el recorte ocurriera más
// adelante.
const MaxDigestBatchSize = 500

// NotificationDelivery es una tarea de entrega, con la configuración del canal y la instantánea del
// evento necesarias para el renderizado.
type NotificationDelivery struct {
	ID            int64           `json:"id"`
	EventID       int64           `json:"event_id"`
	ChannelID     int64           `json:"channel_id"`
	State         string          `json:"state"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	LastError     string          `json:"last_error"`
	BatchID       *int64          `json:"batch_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	SentAt        *time.Time      `json:"sent_at,omitempty"`
	Snapshot      json.RawMessage `json:"snapshot,omitempty"`
	// Contexto de renderizado cargado mediante join; no va en el JSON (la capa server arma el DTO).
	Channel *NotificationChannel `json:"-"`
	// FindingID/EventKind se toman del evento para que la lista del historial pueda ir directamente al
	// detalle de la vulnerabilidad.
	FindingID int64  `json:"finding_id,string"`
	EventKind string `json:"event_kind"`
	// ChannelName/ChannelKind son campos redundantes para mostrar en la lista; le ahorran al frontend
	// una segunda consulta.
	ChannelName string `json:"channel_name"`
	ChannelKind string `json:"channel_kind"`
}

const notificationDeliveryCols = `d.id, d.event_id, d.channel_id, d.state, d.attempts, d.next_attempt_at,
       d.last_error, d.batch_id, d.created_at, d.sent_at`

// joinedDeliveryQuery es la forma unificada de leer una fila de entrega: entrega + instantánea del
// evento + configuración del canal.
// Para renderizar un mensaje hacen falta las tres; consultarlas por separado implicaría tres viajes
// de ida y vuelta.
const joinedDeliveryQuery = `SELECT ` + notificationDeliveryCols + `,
       e.snapshot, e.kind, e.finding_id,
       c.id, c.name, c.kind, c.enabled, c.config, c.mode, c.filter, c.rate_per_min
FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id
JOIN notification_channels c ON c.id = d.channel_id`

func scanNotificationDelivery(sc interface{ Scan(...any) error }) (*NotificationDelivery, error) {
	var (
		dl        NotificationDelivery
		lastErr   sql.NullString
		batchID   sql.NullInt64
		sentAt    sql.NullTime
		snapshot  []byte
		eventKind string
		channel   NotificationChannel
		chEnabled bool
	)
	if err := sc.Scan(&dl.ID, &dl.EventID, &dl.ChannelID, &dl.State, &dl.Attempts, &dl.NextAttemptAt,
		&lastErr, &batchID, &dl.CreatedAt, &sentAt,
		&snapshot, &eventKind, &dl.FindingID,
		&channel.ID, &channel.Name, &channel.Kind, &chEnabled, &channel.Config, &channel.Mode, &channel.Filter, &channel.RatePerMin); err != nil {
		return nil, err
	}
	dl.LastError = lastErr.String
	if batchID.Valid {
		dl.BatchID = &batchID.Int64
	}
	if sentAt.Valid {
		dl.SentAt = &sentAt.Time
	}
	dl.Snapshot = json.RawMessage(snapshot)
	dl.EventKind = eventKind
	dl.ChannelName = channel.Name
	dl.ChannelKind = channel.Kind
	channel.Enabled = &chEnabled
	dl.Channel = &channel
	return &dl, nil
}

// claimQuery describe una toma: primero selecciona candidatas según sel y las bloquea; luego las
// pone en sending y extiende el arrendamiento. Quien llama marca con $n la posición de lease en sel
// y pasa el argumento por su cuenta.
type claimQuery struct {
	sql  string
	args []any
}

// ClaimRealtimeDeliveries toma un lote de entregas en tiempo real vencidas de un canal, hasta
// limit.
//
// A propósito se toma por **canal individual** y no «un lote global del que luego se elige qué
// enviar»: el control del límite de velocidad se mantiene por canal en el motor de entrega, y solo
// sabiendo primero cuántas puede enviar aún ese canal en esta ronda, y tomando después esa misma
// cantidad de filas, el límite de velocidad no consume reintentos. Si se hiciera al revés, tomar
// primero y descartar después, las filas frenadas por el límite ya tendrían contado un attempts y
// el presupuesto de 3 veces se agotaría por pura espera, hasta terminar en failed.
//
// La condición incluye «sending con arrendamiento vencido»: ahí es donde actúa la autorreparación
// tras una caída. lease debe ser notablemente mayor que la duración en el peor caso de una entrega
// (tiempo límite del cliente HTTP del canal: 15 segundos); si no, dos dispatcher entregarían la
// misma fila a la vez. También se excluyen los canales deshabilitados: al deshabilitar, las
// entregas existentes ya se marcaron como skipped, y aquí se agrega otra barrera para evitar que
// alguna se escape cuando la deshabilitación y la toma coinciden.
func (d *DB) ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	return d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now()
  AND c.enabled AND c.mode = $4
ORDER BY dd.next_attempt_at, dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $5`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, NotifyModeRealtime, limit},
	}, nil)
}

// DigestBatchDue informa si el canal ya acumuló un lote vencido: hay entregas pendientes y la
// antigüedad de **la más vieja** alcanzó el ciclo de resumen.
//
// El criterio es la antigüedad de la entrega más vieja y no el reloj de pared: así un canal recién
// creado no emite de inmediato un «resumen» de un solo elemento por alinearse a la hora en punto, y
// un lote acumulado desde hace mucho no espera en vano otra ronda.
//
// Está separada de ClaimDigestBatch porque la semántica es distinta: esta función solo responde «si
// toca enviar», mientras que la toma debe llevarse **todas** las filas pendientes del canal
// (incluidas las que aún no cumplen la antigüedad); de lo contrario, un ciclo se partiría en varios
// mensajes y el resumen perdería el sentido.
func (d *DB) DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error) {
	var due bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM notification_deliveries d
  JOIN notification_channels c ON c.id = d.channel_id
  WHERE d.channel_id = $1 AND d.state IN ($2,$3) AND c.enabled
  GROUP BY d.channel_id
  HAVING min(d.created_at) <= now() - make_interval(secs => $4)
)`, channelID, NotifyStatePending, NotifyStateSending, int64(minAge.Seconds())).Scan(&due)
	return due, err
}

// ClaimDigestBatch toma las entregas pendientes y vencidas de un canal como un lote de resumen, con
// un máximo de MaxDigestBatchSize por lote.
//
// Todas las entregas de un mismo lote comparten batch_id; como número de lote se usa el id mínimo
// del conjunto (estable, legible y sin necesidad de otra secuencia). Al reintentar, COALESCE
// conserva el número de lote original, para que «estas N se enviaron juntas» siga siendo cierto
// tras varios reintentos.
//
// Se toman las primeras N por id ascendente y no al azar: las entregas generadas antes salen
// primero, y cuando hay acumulación no se produce la inanición de «las vulnerabilidades nuevas
// salen primero y las viejas quedan siempre atrás».
func (d *DB) ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	// limit es un **tope de memoria**; quien llama pasa MaxDigestBatchSize, y aquí se acota una vez más
	// por si se pasara un valor mayor.
	//
	// A propósito no se acepta la «cuota del límite de velocidad» como tamaño de lote: la unidad del
	// límite es la cantidad de mensajes (un lote envía un solo mensaje y consume un token, que
	// descuenta takeTokens en la capa server) y es una magnitud distinta de «cuántas vulnerabilidades
	// caben en un lote». En cierto momento, para que rate_per_min surtiera efecto en digest, se pasó el
	// presupuesto de solicitudes de cada ronda como tamaño de lote; el resultado fue que un canal con
	// rate=20/min metía solo 1 vulnerabilidad por lote y digest se degradaba a notificaciones en tiempo
	// real con texto de resumen. Para cambiar el límite de velocidad, modifica el want de takeTokens y
	// no toques esto.
	if limit > MaxDigestBatchSize {
		limit = MaxDigestBatchSize
	}
	out, err := d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now() AND c.enabled
ORDER BY dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $4`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, limit},
	}, func(tx *sql.Tx, ids []int64) error {
		batchID := ids[0]
		for _, id := range ids {
			if id < batchID {
				batchID = id
			}
		}
		ph, idArgs := placeholders(2, ids)
		_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET batch_id = COALESCE(batch_id, $1)
WHERE id IN (`+ph+`)`, append([]any{batchID}, idArgs...)...)
		return err
	})
	return out, err
}

// claimDeliveries ejecuta «seleccionar + poner en sending y extender el arrendamiento + leer las
// filas completas», todo en una sola transacción.
// postClaim es un paso adicional opcional (el lote de resumen lo usa para escribir batch_id).
func (d *DB) claimDeliveries(ctx context.Context, lease time.Duration, cq claimQuery, postClaim func(*sql.Tx, []int64) error) ([]*NotificationDelivery, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // tras confirmar la transacción no hace nada

	ids, err := selectForClaim(ctx, tx, cq.sql, cq.args...)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, tx.Commit()
	}
	// Pone la fila en sending y mueve next_attempt_at al futuro: ese momento futuro es la hora de
	// vencimiento del arrendamiento, de modo que «arrendamiento no vencido» y «aún no es hora de
	// reintentar» comparten la misma condición y no hace falta una columna nueva.
	ph, idArgs := placeholders(3, ids)
	if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, attempts=attempts+1, next_attempt_at=now()+make_interval(secs => $2)
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStateSending, lease.Seconds()}, idArgs...)...); err != nil {
		return nil, err
	}
	if postClaim != nil {
		if err := postClaim(tx, ids); err != nil {
			return nil, err
		}
	}
	out, err := loadDeliveriesTx(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func selectForClaim(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func loadDeliveriesTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]*NotificationDelivery, error) {
	ph, args := placeholders(1, ids)
	rows, err := tx.QueryContext(ctx, joinedDeliveryQuery+` WHERE d.id IN (`+ph+`) ORDER BY d.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dl)
	}
	return out, rows.Err()
}

// MarkDeliveriesSent marca un lote de entregas como entregadas.
func (d *DB) MarkDeliveriesSent(ctx context.Context, ids []int64) error {
	ph, args := placeholders(2, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, sent_at=now(), last_error='' WHERE id IN (`+ph+`)`, append([]any{NotifyStateSent}, args...)...)
	return err
}

// RescheduleDeliveries devuelve un lote de entregas a pending y pospone la hora del reintento.
//
// Se devuelven a pending en lugar de introducir un nuevo estado intermedio para que «cuántas
// oportunidades quedan» se exprese en un solo lugar (MaxNotifyAttempts) y las ramas de la máquina
// de estados no crezcan con la política de reintentos.
func (d *DB) RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error {
	ph, args := placeholders(4, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, next_attempt_at=now()+make_interval(secs => $2), last_error=$3
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStatePending, delay.Seconds(), truncateNotifyError(errMsg)}, args...)...)
	return err
}

// DeferDeliveries devuelve un lote de entregas a pending, disponibles de inmediato para volver a
// tomarse, y **anula el intento que se contó al tomarlas**.
//
// Tiene un solo uso: cuando un mensaje de resumen se envía por partes según el límite de longitud
// del canal, los elementos que no cupieron en este mensaje quedan para el siguiente lote. Eso no es
// un fallo, así que no debe consumir el presupuesto de reintentos: al tomarlas, attempts ya se
// incrementó en 1 de forma optimista y aquí hay que restarlo. De lo contrario, una acumulación de
// 500 se cortaría en 25 partes de 20 elementos, y MaxNotifyAttempts daría por failed los elementos
// del final ya en la 3.ª parte, aunque nunca hubieran tenido ningún error.
//
// GREATEST(...,0) cubre el caso de que «alguien reenvió manualmente, attempts quedó en cero y luego
// se llegó aquí», para que el conteo no se vuelva negativo.
func (d *DB) DeferDeliveries(ctx context.Context, ids []int64, reason string) error {
	ph, args := placeholders(3, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, attempts=GREATEST(attempts-1, 0), next_attempt_at=now(), last_error=$2
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStatePending, truncateNotifyError(reason)}, args...)...)
	return err
}

// FailDeliveries marca un lote de entregas como fallo definitivo, a la espera de que alguien las
// reenvíe desde el historial de entregas.
func (d *DB) FailDeliveries(ctx context.Context, ids []int64, errMsg string) error {
	// Los marcadores empiezan en $3: $1 es state y $2 es last_error.
	ph, args := placeholders(3, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries SET state=$1, last_error=$2 WHERE id IN (`+ph+`)`,
		append([]any{NotifyStateFailed, truncateNotifyError(errMsg)}, args...)...)
	return err
}

// RetryNotificationDelivery reenvía manualmente una entrega: la restablece a pending, pone en cero
// el conteo de reintentos y la hace vencer de inmediato. Poner el conteo en cero es deliberado: que
// una persona pulse «Reenviar» significa que ya se resolvió la causa de los fallos anteriores, y no
// tiene sentido limitarla con el conteo viejo.
func (d *DB) RetryNotificationDelivery(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$2, attempts=0, next_attempt_at=now(), last_error=''
WHERE id=$1 AND state IN ($3,$4)`, id, NotifyStatePending, NotifyStateFailed, NotifyStateSkipped)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("La entrega %d no existe o su estado actual no permite reenviarla", id)
	}
	return nil
}

// NotificationDeliveryFilter son las condiciones de consulta del historial de entregas.
type NotificationDeliveryFilter struct {
	ChannelID int64
	State     string
	EventKind string
}

func (f NotificationDeliveryFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.ChannelID > 0 {
		args = append(args, f.ChannelID)
		conds = append(conds, fmt.Sprintf("d.channel_id=$%d", len(args)))
	}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, fmt.Sprintf("d.state=$%d", len(args)))
	}
	if f.EventKind != "" {
		args = append(args, f.EventKind)
		conds = append(conds, fmt.Sprintf("e.kind=$%d", len(args)))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListNotificationDeliveries devuelve el historial de entregas paginado, lo más nuevo primero.
func (d *DB) ListNotificationDeliveries(ctx context.Context, f NotificationDeliveryFilter, page, pageSize int) ([]*NotificationDelivery, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	where, args := f.where()

	var total int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := fmt.Sprintf("%s%s ORDER BY d.id DESC LIMIT $%d OFFSET $%d",
		joinedDeliveryQuery, where, len(args)+1, len(args)+2)
	rows, err := d.QueryContext(ctx, q, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, dl)
	}
	return out, total, rows.Err()
}

// truncateNotifyError recorta el mensaje de error a una longitud aceptable para la columna. El
// cuerpo de respuesta que devuelve el canal puede ser muy largo (sobre todo cuando un Webhook
// genérico apunta a un servicio propio), y sin recortarlo inflaría la carga de la lista del
// historial.
func truncateNotifyError(msg string) string {
	const max = 500
	if len(msg) <= max {
		return msg
	}
	// Retrocede hasta un límite de carácter para no dejar medio carácter UTF-8 que el frontend
	// mostraría como texto ilegible.
	cut := max
	for cut > 0 && !isUTF8Start(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

func isUTF8Start(b byte) bool { return b&0xC0 != 0x80 }

// placeholders genera la cadena de marcadores $n a partir de start y sus argumentos
// correspondientes, para usarla en IN (...).
// Por ejemplo, start=3, ids=[7,8] → "$3,$4", [7,8].
func placeholders(start int, ids []int64) (string, []any) {
	ph := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		ph = append(ph, fmt.Sprintf("$%d", start+i))
		args = append(args, id)
	}
	return strings.Join(ph, ","), args
}
