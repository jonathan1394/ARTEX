package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Autumn-27/artex/notify"
)

// Este archivo es la capa de configuración de canales y de eventos de las notificaciones por IM. La
// toma de tareas de entrega y las transiciones de estado están en db/notification_delivery.go.
//
// Dos invariantes que hay que mantener sin falta al modificar este archivo:
//
//  1. La transacción que escribe la vulnerabilidad (RecordFindingTx) solo llama a
//     InsertNotificationEventTx para hacer una inserción ciega; no lee ninguna tabla relacionada
//     con notificaciones ni evalúa filtros. Cualquier lectura que se introduzca aquí podría
//     contaminar o incluso abortar la transacción de escritura de la vulnerabilidad por una
//     condición de filtro mal configurada por el usuario.
//  2. La evaluación de filtros nunca devuelve error: toda configuración malformada se trata como
//     «coincide» (ver notify.Match). Es preferible notificar de más que omitir avisos.

// ErrNotificationChannelNotFound indica que el canal no existe.
var ErrNotificationChannelNotFound = errors.New("El canal de notificación no existe")

// Estados de entrega.
const (
	NotifyStatePending = "pending" // pendiente de envío
	NotifyStateSending = "sending" // ya la tomó un dispatcher y su arrendamiento no ha vencido
	NotifyStateSent    = "sent"    // entregada
	NotifyStateFailed  = "failed"  // reintentos agotados o fallo permanente; se puede reenviar manualmente
	NotifyStateSkipped = "skipped" // canal deshabilitado, ya no se envía
)

// Modos de notificación.
const (
	NotifyModeRealtime = "realtime"
	NotifyModeDigest   = "digest"
)

// ValidNotifyMode valida el modo de notificación con una lista de valores permitidos (por la misma
// razón que findings.status: no se usa un CHECK de la BD para facilitar futuras ampliaciones).
func ValidNotifyMode(m string) bool {
	return m == NotifyModeRealtime || m == NotifyModeDigest
}

// NotificationChannel es la configuración de una instancia de canal. Config y Filter conservan el
// JSON original; interpretarlo le corresponde al paquete notify: la capa db no conoce el
// significado de esos campos.
type NotificationChannel struct {
	ID     int64           `json:"id"`
	Name   string          `json:"name"`
	Kind   string          `json:"kind"`
	Mode   string          `json:"mode"`
	Config json.RawMessage `json:"config"`
	Filter json.RawMessage `json:"filter"`
	// Enabled usa un puntero para distinguir entre «no se envió este campo» y «se envió false
	// explícitamente»: el interruptor del frontend solo envía los campos modificados.
	Enabled    *bool     `json:"enabled,omitempty"`
	RatePerMin int       `json:"rate_per_min"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// IsEnabled indica si el canal está habilitado; cuando Enabled es nil (no cargado) se trata como
// habilitado.
func (c *NotificationChannel) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// NotificationEvent es el registro de un hecho: un evento ocurrido.
type NotificationEvent struct {
	ID        int64           `json:"id"`
	Kind      string          `json:"kind"`
	FindingID int64           `json:"finding_id"`
	Snapshot  json.RawMessage `json:"snapshot"`
	CreatedAt time.Time       `json:"created_at"`
}

const notificationChannelCols = `id, name, kind, enabled, config, mode, filter, rate_per_min, created_at, updated_at`

func scanNotificationChannel(sc interface{ Scan(...any) error }) (*NotificationChannel, error) {
	var c NotificationChannel
	var enabled bool
	if err := sc.Scan(&c.ID, &c.Name, &c.Kind, &enabled, &c.Config, &c.Mode, &c.Filter, &c.RatePerMin, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.Enabled = &enabled
	return &c, nil
}

// ListNotificationChannels devuelve todas las instancias de canal: primero las habilitadas y,
// dentro de cada grupo, por id.
// El orden se define en SQL para que la UI y el dispatcher vean el mismo orden estable.
func (d *DB) ListNotificationChannels(ctx context.Context) ([]*NotificationChannel, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+notificationChannelCols+` FROM notification_channels
ORDER BY enabled DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationChannel{}
	for rows.Next() {
		c, err := scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// NotificationChannelByID obtiene un solo canal.
func (d *DB) NotificationChannelByID(ctx context.Context, id int64) (*NotificationChannel, error) {
	row := d.QueryRowContext(ctx, `SELECT `+notificationChannelCols+` FROM notification_channels WHERE id=$1`, id)
	c, err := scanNotificationChannel(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotificationChannelNotFound
	}
	return c, err
}

// SaveNotificationChannel crea o actualiza un canal.
//
// Al actualizar solo se sobrescriben los campos que quien llama entrega explícitamente (no nil / no
// vacíos). Así el frontend puede enviar un formulario lateral con cambios parciales sin devolver
// los campos de config que no muestra; devolverlos, al contrario, provocaría el incidente de «el
// valor enmascarado sobrescribe la clave real».
func (d *DB) SaveNotificationChannel(ctx context.Context, c *NotificationChannel) (int64, error) {
	if c.Mode == "" {
		c.Mode = NotifyModeRealtime
	}
	// Aquí, a propósito, **no** se altera el 0 de ninguna forma: 0 es una configuración válida y
	// significa «sin límite de velocidad».
	//
	// Antes decía `if c.RatePerMin <= 0 { c.RatePerMin = valor predeterminado }`, con la intención de
	// «dar un valor seguro cuando no se especifica», pero eso también se tragaba el «0 puesto
	// explícitamente»: la documentación, los textos de la UI y takeTokens interpretan 0 como sin
	// límite, y solo aquí se cambiaba en silencio a 20 (DingTalk/WeCom/Telegram) o 100 (Feishu); el
	// operador creía haber quitado el límite y en realidad seguía frenado en 20/minuto sin ningún
	// aviso.
	//
	// Solo quien llama conoce la diferencia entre «sin especificar» y «0 explícito» (campo ausente en
	// el cuerpo de la solicitud vs. 0 enviado expresamente), así que el valor predeterminado lo pone la
	// capa server cuando falta el campo; ver notifyCreateChannel.
	if c.RatePerMin < 0 {
		return 0, errors.New("El límite de envío no puede ser negativo")
	}
	if c.Config == nil {
		c.Config = json.RawMessage(`{}`)
	}
	if c.Filter == nil {
		c.Filter = json.RawMessage(`{}`)
	}
	enabled := c.IsEnabled()

	if c.ID == 0 {
		var id int64
		err := d.QueryRowContext(ctx, `INSERT INTO notification_channels(name,kind,enabled,config,mode,filter,rate_per_min)
VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
			c.Name, c.Kind, enabled, string(c.Config), c.Mode, string(c.Filter), c.RatePerMin).Scan(&id)
		return id, err
	}
	res, err := d.ExecContext(ctx, `UPDATE notification_channels
SET name=$2, kind=$3, enabled=$4, config=$5, mode=$6, filter=$7, rate_per_min=$8
WHERE id=$1`,
		c.ID, c.Name, c.Kind, enabled, string(c.Config), c.Mode, string(c.Filter), c.RatePerMin)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrNotificationChannelNotFound
	}
	return c.ID, nil
}

// SetNotificationChannelEnabled habilita o deshabilita un canal.
//
// Al deshabilitar un canal, también marca como skipped sus entregas aún no enviadas: de lo
// contrario, al volver a habilitarlo llegaría de golpe un lote de vulnerabilidades viejas
// «acumuladas mientras estaba deshabilitado», que ya perdieron vigencia y se confundirían
// fácilmente con nuevas.
func (d *DB) SetNotificationChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	return d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE notification_channels SET enabled=$2 WHERE id=$1`, id, enabled)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotificationChannelNotFound
		}
		if !enabled {
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=$2, last_error=$3
WHERE channel_id=$1 AND state IN ($4,$5)`,
				id, NotifyStateSkipped, "El canal está deshabilitado", NotifyStatePending, NotifyStateSending); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteNotificationChannel elimina un canal. Su historial de entregas se borra en cascada por la
// clave foránea (si ya no existe la configuración del canal, no hay forma de interpretar el
// historial).
func (d *DB) DeleteNotificationChannel(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `DELETE FROM notification_channels WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotificationChannelNotFound
	}
	return nil
}

// RecordNotificationEventTx escribe un evento de notificación **en la medida de lo posible** dentro
// de la transacción de quien llama.
//
// Este es el único cambio relacionado con notificaciones en la ruta de escritura de
// vulnerabilidades: un INSERT, sin leer ninguna tabla, sin conocer los canales y sin ejecutar
// filtros. El commit de la transacción garantiza la consistencia atómica entre «vulnerabilidad
// persistida» y «tarea de notificación existente», sin una ventana en la que el commit tenga éxito
// pero no se encole y el mensaje se pierda para siempre.
//
// Dos decisiones de diseño clave, ninguna escrita a la ligera:
//
//  1. **Por qué se usa SAVEPOINT**: en PostgreSQL, si cualquier sentencia de una transacción falla,
//     toda la transacción pasa al estado aborted y, a partir de ahí, fallan todas las sentencias
//     (incluido COMMIT). Por eso «ignorar el error de este INSERT y dejar que quien llama siga con
//     el commit» es imposible en PG, salvo que un punto de guardado aísle el error en esta única
//     sentencia. Sin punto de guardado, la única opción que queda es «revertir todo».
//
//  2. **Por qué revertir todo es incorrecto**: la notificación es una función de conveniencia; el
//     registro de la vulnerabilidad es el producto en sí. Un problema en una tabla de
//     notificaciones (base antigua sin migrar, fallo momentáneo del disco) no debe impedir que una
//     vulnerabilidad de alta severidad se guarde. Por eso aquí se aísla el error, se registra en el
//     log y se devuelve false, dejando que la escritura de la vulnerabilidad haga commit
//     normalmente; el costo es perder esta notificación.
//     Devolver bool y no error es deliberado: quien llama no debe tratarlo como un error que afecte
//     el éxito de la escritura.
func RecordNotificationEventTx(ctx context.Context, tx *sql.Tx, kind string, findingID int64, snap notify.Snapshot) bool {
	raw, err := json.Marshal(snap)
	if err != nil {
		log.Printf("[notify] falló la serialización del evento finding=%d: %v", findingID, err)
		return false
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT notify_event`); err != nil {
		log.Printf("[notify] falló la creación del punto de guardado finding=%d: %v", findingID, err)
		return false
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_events(kind,finding_id,snapshot) VALUES($1,$2,$3)`,
		kind, findingID, string(raw)); err != nil {
		log.Printf("[notify] falló la escritura del evento finding=%d (el registro de la vulnerabilidad no se ve afectado): %v", findingID, err)
		// Revierte al punto de guardado para rescatar la transacción del estado aborted.
		if _, rbErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT notify_event`); rbErr != nil {
			log.Printf("[notify] falló la vuelta al punto de guardado finding=%d: %v", findingID, rbErr)
		}
		return false
	}
	// Libera el punto de guardado para no acumular puntos inútiles en una transacción larga.
	_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT notify_event`)
	return true
}

// AddNotificationEvent es la versión con transacción propia de InsertNotificationEventTx, para
// puntos de llamada que no están dentro de una transacción existente (como «Enviar mensaje de
// prueba» de un canal, que no tiene un finding real).
func (d *DB) AddNotificationEvent(ctx context.Context, kind string, findingID int64, snap notify.Snapshot) (int64, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return 0, fmt.Errorf("falló la serialización de la copia del evento de notificación: %w", err)
	}
	var id int64
	err = d.QueryRowContext(ctx, `INSERT INTO notification_events(kind,finding_id,snapshot) VALUES($1,$2,$3) RETURNING id`,
		kind, findingID, string(raw)).Scan(&id)
	return id, err
}

// FanOutPendingEvents expande los eventos de vulnerabilidad aún no distribuidos en tareas de
// entrega según los canales habilitados en ese momento, y devuelve la cantidad de eventos
// procesados y de entregas creadas en esta ronda.
//
// Toda la ronda ocurre en una sola transacción: los eventos se toman con FOR UPDATE SKIP LOCKED,
// así que varios procesos que corran a la vez toman filas distintas (la cola de archivado del
// proyecto usa la misma técnica; ver completeNextArchiveJob en db/task_archives.go).
//
// La evaluación de filtros se hace a propósito en Go y no en SQL: las condiciones de filtro de un
// canal son un JSONB con un grupo de campos opcionales, y expresar en SQL las seis combinaciones
// haría difícil mantener la consulta; además, los canales son «unos cuantos configurados a mano»,
// así que cargarlos todos y compararlos uno por uno en memoria es más rápido y más fácil de probar.
//
// Los eventos que no coinciden con ningún canal también se marcan como fanned_out; de lo contrario,
// quedarían para siempre en el conjunto pendiente de distribución y se volverían a recorrer en cada
// tick.
func (d *DB) FanOutPendingEvents(ctx context.Context, limit int) (eventCount, deliveryCount int, err error) {
	if limit <= 0 {
		limit = 200
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback() //nolint:errcheck // tras confirmar la transacción no hace nada

	channels, err := listEnabledNotificationChannelsTx(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, finding_id, snapshot FROM notification_events
WHERE NOT fanned_out ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $1`, limit)
	if err != nil {
		return 0, 0, err
	}
	var (
		events      []NotificationEvent
		parsedSnaps []notify.Snapshot
	)
	for rows.Next() {
		var ev NotificationEvent
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.FindingID, &ev.Snapshot); err != nil {
			rows.Close()
			return 0, 0, err
		}
		var snap notify.Snapshot
		// La instantánea la escribimos nosotros, así que en teoría siempre se puede interpretar; un fallo
		// al hacerlo no bloquea el flujo de entrega, pero ese evento, con todos los campos vacíos, lo
		// omitirán todos los canales que tengan condiciones de filtro: es preferible perder una
		// notificación a que una fila dañada trabe toda la cola.
		_ = json.Unmarshal(ev.Snapshot, &snap)
		// Para kind manda el valor de la fila: el de la instantánea es una copia para el renderizado y pudo
		// haberla escrito una versión anterior.
		snap.Kind = ev.Kind
		events = append(events, ev)
		parsedSnaps = append(parsedSnaps, snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(events) == 0 {
		return 0, 0, tx.Commit()
	}

	type pending struct {
		eventID   int64
		channelID int64
	}
	var toInsert []pending
	for i, snap := range parsedSnaps {
		for _, ch := range channels {
			if !notify.Match(notify.ParseFilter(ch.Filter), snap) {
				continue
			}
			toInsert = append(toInsert, pending{eventID: events[i].ID, channelID: ch.ID})
		}
	}
	if len(toInsert) > 0 {
		var (
			vals []string
			args []any
		)
		for _, p := range toInsert {
			vals = append(vals, fmt.Sprintf("($%d,$%d)", len(args)+1, len(args)+2))
			args = append(args, p.eventID, p.channelID)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_deliveries(event_id,channel_id) VALUES `+strings.Join(vals, ","), args...); err != nil {
			return 0, 0, err
		}
	}

	// Marca como distribuidos los eventos de esta ronda. También los que no coincidieron con ningún
	// canal (ver el comentario de la función).
	ids := make([]string, 0, len(events))
	markArgs := make([]any, 0, len(events))
	for _, ev := range events {
		markArgs = append(markArgs, ev.ID)
		ids = append(ids, fmt.Sprintf("$%d", len(markArgs)))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notification_events SET fanned_out=true WHERE id IN (`+strings.Join(ids, ",")+`)`, markArgs...); err != nil {
		return 0, 0, err
	}
	return len(events), len(toInsert), tx.Commit()
}

// listEnabledNotificationChannelsTx obtiene dentro de la transacción los canales habilitados. Son
// pocos, así que no se pagina ni se agrega caché: una caché introduciría un problema temporal
// adicional, el de «cuándo surte efecto un cambio de configuración».
func listEnabledNotificationChannelsTx(ctx context.Context, tx *sql.Tx) ([]*NotificationChannel, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, kind, config, mode, filter, rate_per_min
FROM notification_channels WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationChannel{}
	for rows.Next() {
		var c NotificationChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Config, &c.Mode, &c.Filter, &c.RatePerMin); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// NotificationAssetNames convierte los id de activos en nombres breves para mostrar en los mensajes
// de notificación.
//
// El orden devuelto coincide con el de entrada y la longitud puede ser menor (los id inexistentes
// se omiten). Se conserva el orden de entrada para que los activos de una misma vulnerabilidad
// aparezcan en orden estable entre varias entregas; de lo contrario, si el mensaje recibido tras un
// reintento trajera los activos en otro orden, se interpretaría por error como que «los activos
// cambiaron».
func (d *DB) NotificationAssetNames(ctx context.Context, ids []int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph, args := placeholders(1, ids)
	rows, err := d.QueryContext(ctx, `SELECT id, type, domain, ip, url, app_name, bundle_id FROM assets WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := map[int64]string{}
	for rows.Next() {
		var (
			id                int64
			typ               string
			domain, ip, url   sql.NullString
			appName, bundleID sql.NullString
		)
		if err := rows.Scan(&id, &typ, &domain, &ip, &url, &appName, &bundleID); err != nil {
			return nil, err
		}
		labels[id] = assetDisplayName(typ, domain.String, ip.String, url.String, appName.String, bundleID.String)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if label, ok := labels[id]; ok && label != "" {
			out = append(out, label)
		}
	}
	return out, nil
}

// assetDisplayName elige, según el tipo de activo, el identificador más reconocible.
// Como último recurso devuelve una cadena vacía y deja que quien llama decida cómo presentar «un
// activo cuyo nombre no se pudo obtener»: esta función no inventa marcadores, porque un ruido como
// «activo#42» se colaría en el mensaje de notificación y el lector creería que es un dominio real.
func assetDisplayName(typ, domain, ip, url, appName, bundleID string) string {
	pick := func(vals ...string) string {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	switch typ {
	case "root_domain", "subdomain":
		return domain
	case "ip":
		return ip
	case "app":
		return pick(appName, bundleID)
	case "service", "endpoint":
		return pick(url, domain, ip)
	default:
		return pick(domain, ip, url, appName)
	}
}

// SetFindingStatusWithNotify actualiza el estado de tratamiento de una vulnerabilidad y registra,
// en la misma transacción, un evento de notificación por cambio de estado.
//
// Devuelve from = estado anterior al cambio; found = si la vulnerabilidad existe; notified = si el
// evento se registró con éxito.
//
// Tres comportamientos deliberados:
//   - Si el estado no cambió realmente, no se registra ningún evento. Ni el envío repetido del
//     mismo valor desde el panel lateral del frontend ni la repetición idempotente de un script de
//     automatización deben generar ruido de notificaciones.
//   - Si la vulnerabilidad no existe, devuelve found=false sin escribir nada, y quien llama lo
//     traduce a un 404.
//   - Un fallo al registrar el evento no afecta la actualización del estado (ver la explicación del
//     punto de guardado en RecordNotificationEventTx), así que cuando notified=false el estado ya
//     se cambió con éxito y quien llama no debe informar un error por eso.
func (d *DB) SetFindingStatusWithNotify(ctx context.Context, id int64, status string) (from string, found bool, notified bool, err error) {
	err = d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		from, found, _, notified, txErr = SetFindingStatusTx(ctx, tx, id, status)
		return txErr
	})
	return from, found, notified, err
}

// SetFindingStatusTx actualiza el estado de la vulnerabilidad y registra el evento de notificación
// por cambio de estado dentro de la **transacción de quien llama**.
//
// Se extrajo como función a nivel de transacción para que todas las rutas que cambian el estado
// compartan la misma semántica: antes solo patchFinding usaba la versión con notificación, mientras
// que **cuando la revalidación concluía «Corregida»** (ese `UPDATE findings SET status=...` de
// finding_retests) se escribía directamente en la base, y los canales con `on_status_change`
// configurado no recibían ningún aviso de esa transición: el estado cambiaba en silencio en la
// interfaz y operaciones solo lo descubría al abrir la plataforma.
//
// Devuelve from = estado anterior al cambio, found = si la vulnerabilidad existe, changed = si el
// estado realmente cambió, notified = si el evento se registró con éxito (un fallo al registrarlo
// no afecta la actualización del estado; ver RecordNotificationEventTx).
func SetFindingStatusTx(ctx context.Context, tx *sql.Tx, id int64, status string) (from string, found bool, changed bool, notified bool, err error) {
	var (
		vulnclass, name, severity, summary string
		taskID                             sql.NullInt64
		assetIDs                           []byte
	)
	scanErr := tx.QueryRowContext(ctx, `SELECT vulnclass, name, severity, summary, task_id, asset_ids, status
FROM findings WHERE id=$1 FOR UPDATE`, id).
		Scan(&vulnclass, &name, &severity, &summary, &taskID, &assetIDs, &from)
	if scanErr == sql.ErrNoRows {
		return "", false, false, false, nil
	}
	if scanErr != nil {
		return "", false, false, false, scanErr
	}
	found = true
	if from == status {
		// Si el estado no cambió de verdad, no se registra el evento: ni el envío repetido del mismo valor
		// ni la repetición idempotente deben generar ruido de notificaciones.
		return from, true, false, false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE findings SET status=$2 WHERE id=$1`, id, status); err != nil {
		return from, true, false, false, err
	}
	var assets []int64
	_ = json.Unmarshal(assetIDs, &assets)
	notified = RecordNotificationEventTx(ctx, tx, notify.EventFindingStatusChanged, id, notify.Snapshot{
		Kind:       notify.EventFindingStatusChanged,
		FindingID:  id,
		TaskID:     taskID.Int64,
		VulnClass:  vulnclass,
		Name:       name,
		Severity:   severity,
		Summary:    summary,
		AssetIDs:   assets,
		FromStatus: from,
		ToStatus:   status,
	})
	return from, true, true, notified, nil
}

// NotificationStats son los conteos de resumen de la parte superior de la página de notificaciones.
type NotificationStats struct {
	Channels     int   `json:"channels"`
	ChannelsOn   int   `json:"channels_on"`
	Pending      int   `json:"pending"`
	Failed       int   `json:"failed"`
	SentToday    int   `json:"sent_today"`
	BacklogAgeMS int64 `json:"backlog_age_ms"` // milisegundos transcurridos desde la entrega pendiente más antigua
}

// NotificationStatsSnapshot resume la salud del sistema de notificaciones.
// BacklogAgeMS es el indicador más directo de «si las notificaciones están trabadas»: es mucho más
// útil que el conteo de pending, porque la diferencia entre 3 acumuladas y otras 3 acumuladas puede
// ir de 3 segundos a 3 horas.
func (d *DB) NotificationStatsSnapshot(ctx context.Context) (*NotificationStats, error) {
	var s NotificationStats
	if err := d.QueryRowContext(ctx, `SELECT
    (SELECT count(*) FROM notification_channels),
    (SELECT count(*) FROM notification_channels WHERE enabled),
    (SELECT count(*) FROM notification_deliveries WHERE state IN ($1,$2)),
    (SELECT count(*) FROM notification_deliveries WHERE state=$3),
    (SELECT count(*) FROM notification_deliveries WHERE state=$4 AND sent_at >= date_trunc('day', now())),
    COALESCE((SELECT EXTRACT(EPOCH FROM (now() - min(created_at))) * 1000 FROM notification_deliveries WHERE state=$1), 0)::bigint`,
		NotifyStatePending, NotifyStateSending, NotifyStateFailed, NotifyStateSent).
		Scan(&s.Channels, &s.ChannelsOn, &s.Pending, &s.Failed, &s.SentToday, &s.BacklogAgeMS); err != nil {
		return nil, err
	}
	return &s, nil
}
