package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/notify"
)

// Claves de configuración global (viven en la tabla clave-valor settings; no hace falta crear otra tabla).
const (
	// settingNotifyEnabled es el interruptor general de las notificaciones. Está activado de forma predeterminada:
	// sirve para cortarlas con un clic durante un mantenimiento, no como condición para habilitar la función; la
	// verdadera condición es «si hay algún canal configurado».
	settingNotifyEnabled = "notify_enabled"
	// settingNotifyPublicBaseURL es la dirección de acceso externo con la que se genera el enlace de regreso al
	// detalle de la vulnerabilidad (p. ej., https://artex.example.com). Si queda vacía, el mensaje no lleva el
	// botón con el enlace.
	// El proyecto no tiene una configuración de dirección externa reutilizable, así que aquí se agrega una.
	settingNotifyPublicBaseURL = "notify_public_base_url"
	// settingNotifyDigestMinutes es el período del modo resumen (en minutos).
	settingNotifyDigestMinutes = "notify_digest_interval_min"
)

const (
	// notifyTick es el intervalo de consulta del motor de entrega. 3 segundos es el límite de inmediatez de ese
	// motor y también la principal fuente de demora entre «la vulnerabilidad se guarda en la BD» y «el mensaje
	// llega al IM».
	notifyTick = 3 * time.Second
	// notifyLease es la duración de la reserva (lease) al tomar una entrega. Debe ser bastante mayor que el peor
	// tiempo de una entrega individual (el tiempo límite del cliente HTTP del paquete notify es de 15 segundos);
	// de lo contrario, dos dispatcher podrían entregar la misma fila al mismo tiempo.
	notifyLease = 3 * time.Minute
	// notifyFanOutPerTick limita la cantidad de eventos que se reparten por ronda, para evitar que al habilitar un
	// canal por primera vez se despliegue de golpe todo el historial acumulado como tareas de entrega.
	notifyFanOutPerTick = 200
	// notifyDefaultDigestMinutes es el valor predeterminado del período de resumen.
	notifyDefaultDigestMinutes = 30
	// notifyUnlimitedBurstPerTick es el máximo de entregas por ronda cuando el canal no tiene límite de velocidad.
	// Existe para evitar que «un canal configurado sin límite + más de mil vulnerabilidades detectadas de una vez»
	// convierta una sola ronda del ciclo en un bloqueo prolongado.
	notifyUnlimitedBurstPerTick = 50
	// notifyMaxSendsPerChannelPerTick es la cantidad máxima de entregas por canal en cada ronda.
	//
	// Este máximo se deduce de la **duración de la reserva**: al tomar las filas se les pone una reserva
	// (notifyLease = 3 minutos); si en una ronda se entregan en serie tantas que el peor tiempo total supera la
	// reserva, esta vence antes de terminar de enviar las últimas. Dentro de un solo proceso no importa (Run es una
	// única goroutine que corre en serie y el tick no es reentrante), pero con **dos procesos conectados a la misma
	// BD**, el otro volvería a tomar las filas con la reserva vencida y las enviaría repetidas; además, attempts se
	// incrementaría por duplicado y se daría la entrega por fallida mientras el proceso original todavía la envía.
	//
	// Valor: 3 minutos de reserva / 30 segundos de tiempo límite por envío = 6 **usa justo toda la reserva**, sin
	// margen, así que no sirve; con 5, el peor caso es de 150 segundos y quedan 30 segundos de margen. Esta
	// relación la fija TestNotifyTickBudgetFitsWithinLease: cambiar notifyLease, notifySendTimeout o este valor
	// hará fallar esa aserción.
	notifyMaxSendsPerChannelPerTick = 5
	// notifySendTimeout es el tiempo límite de una entrega individual. También determina el valor de la constante
	// anterior: el producto de las dos no puede superar notifyLease; ver TestNotifyTickBudgetFitsWithinLease.
	notifySendTimeout = 30 * time.Second
)

// notifyBackoff es la secuencia de espera progresiva de los reintentos por fallo; el índice es la cantidad de
// intentos ya hechos. Las 3 oportunidades (incluida la primera) corresponden a db.MaxNotifyAttempts: los dos
// valores deben cambiarse juntos.
var notifyBackoff = []time.Duration{
	time.Second,
	5 * time.Second,
	30 * time.Second,
}

// Notifier es el motor de entrega de las notificaciones de vulnerabilidades.
//
// Va en paralelo con Scheduler y corre en su propia goroutine (ver server.New). No se reutiliza el tick de
// Scheduler a propósito: la inmediatez que requieren las notificaciones (3 segundos) no coincide con el ritmo
// de negocio de los disparadores, y los fallos de uno no arrastran al otro: que una notificación se atasque no
// debe afectar el disparo de los agentes.
type Notifier struct {
	s  *Server
	pg *db.DB

	// mu protege buckets. Hay pocos canales y poca contención, así que basta un mutex; no vale la pena introducir
	// una estructura más granular.
	mu      sync.Mutex
	buckets map[int64]*notifyBucket
}

// notifyBucket es el token bucket de un canal.
//
// Se usa un token bucket y no una ventana del tipo «contar por minuto y poner en cero» porque esta última se
// comporta muy mal en los bordes: si se envían 20 mensajes al final de una ventana y otros 20 un instante
// después, para la plataforma son 40 en un segundo y aplica su límite de velocidad; el token bucket se repone
// a velocidad constante y evita de forma natural esas ráfagas.
type notifyBucket struct {
	tokens   float64
	lastFill time.Time
}

func newNotifier(s *Server) *Notifier {
	return &Notifier{s: s, pg: s.m.pg, buckets: map[int64]*notifyBucket{}}
}

// Run hace el ciclo hasta que termina ctx. server.New la inicia una sola vez.
func (n *Notifier) Run(ctx context.Context) {
	if n.pg == nil {
		return
	}
	t := time.NewTicker(notifyTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.step(ctx)
		}
	}
}

// step corre una ronda: primero reparte los eventos nuevos y luego entrega las tareas vencidas.
//
// Si falla cualquier paso, solo se registra en el log y el ciclo no se interrumpe: una falla del sistema de
// notificaciones nunca debe escalar a un problema de todo el proceso. Cada tick es independiente y la ronda
// siguiente reintenta de forma natural.
func (n *Notifier) step(ctx context.Context) {
	if !n.enabled() {
		return
	}
	if _, _, err := n.pg.FanOutPendingEvents(ctx, notifyFanOutPerTick); err != nil {
		log.Printf("[notify] falló la distribución de eventos: %v", err)
		return
	}
	channels, err := n.pg.ListNotificationChannels(ctx)
	if err != nil {
		log.Printf("[notify] falló la lectura de los canales: %v", err)
		return
	}
	baseURL := n.publicBaseURL()
	for _, ch := range channels {
		if !ch.IsEnabled() {
			continue
		}
		// La unidad de medida del token bucket es la **cantidad de mensajes** (equivale a la cantidad de solicitudes
		// HTTP), no la de vulnerabilidades. En modo de tiempo real son iguales (un mensaje por vulnerabilidad); en modo
		// resumen, un lote completo de vulnerabilidades se junta en un solo mensaje, por lo que consume un solo token.
		//
		// En los dos modos primero se consulta el token bucket y después se toman entregas según el cupo; el orden no
		// puede invertirse, porque las entregas frenadas por el límite de velocidad ya habrían gastado un reintento.
		now := time.Now()
		if ch.Mode == db.NotifyModeDigest {
			tokens, claimLimit := digestTickPlan()
			if n.takeTokens(ch.ID, ch.RatePerMin, tokens, now) <= 0 {
				continue
			}
			n.stepDigest(ctx, ch, claimLimit, baseURL)
			continue
		}
		allow := n.takeTokens(ch.ID, ch.RatePerMin, notifyMaxSendsPerChannelPerTick, now)
		if allow <= 0 {
			continue
		}
		n.stepRealtime(ctx, ch, allow, baseURL)
	}
}

// digestTickPlan devuelve el consumo de tokens y el tope del tamaño de lote de esta ronda para un canal en modo resumen.
//
// Los dos valores devueltos son **dos magnitudes distintas**, y esa es justamente la razón de que sea una
// función aparte:
//
//   - tokens es la cantidad de mensajes. Un lote de vulnerabilidades se junta en un mensaje y se envía con una
//     solicitud HTTP, así que siempre es 1. Por eso rate_per_min sigue valiendo para digest (como máximo esa
//     cantidad de mensajes de resumen por minuto).
//   - claimLimit es cuántas vulnerabilidades caben como máximo en este lote. Solo lo acota el límite de
//     memoria y no tiene relación con el presupuesto de solicitudes.
//
// En su momento, para que rate_per_min valiera en digest, se pasaba directamente como tamaño de lote el
// presupuesto de solicitudes por ronda (notifyMaxSendsPerChannelPerTick, deducido de la reserva). La
// consecuencia era que un canal con rate_per_min=20 solo reponía 1 token en el tick de 3 segundos, y entonces
// cada mensaje de resumen llevaba 1 sola vulnerabilidad: digest degeneraba en «notificación en tiempo real con
// texto de resumen», el lector recibía una serie de «Últimos 30 minutos: 1 vulnerabilidad nueva» y
// db.MaxDigestBatchSize nunca era alcanzable.
//
// Este síntoma no es fácil de detectar en las pruebas de extremo a extremo (los casos existentes pasan a mano
// a stepDigest un limit suficientemente grande y se saltan el cálculo del cupo en step), así que la decisión se
// concentra aquí y la fija directamente TestDigestTickPlanDecouplesBatchSizeFromSendBudget.
func digestTickPlan() (tokens, claimLimit int) {
	return 1, db.MaxDigestBatchSize
}

// stepRealtime toma y entrega las tareas en tiempo real de un canal, un mensaje por vulnerabilidad.
func (n *Notifier) stepRealtime(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	deliveries, err := n.pg.ClaimRealtimeDeliveries(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] falló al tomar las entregas en tiempo real channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("El tipo de canal %q no está registrado", ch.Kind))
		return
	}
	for _, dl := range deliveries {
		msg, err := n.renderSingle(ctx, dl, baseURL)
		if err != nil {
			// Un fallo al renderizar es un problema de los datos locales; reintentar no lo mejora.
			_ = n.pg.FailDeliveries(ctx, []int64{dl.ID}, err.Error())
			continue
		}
		n.send(ctx, channel, cfg, msg, []*db.NotificationDelivery{dl})
	}
}

// stepDigest agrega en un solo mensaje las entregas pendientes de un canal y lo envía cuando vence el lote.
func (n *Notifier) stepDigest(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	window := n.digestInterval()
	due, err := n.pg.DigestBatchDue(ctx, ch.ID, window)
	if err != nil {
		log.Printf("[notify] falló al evaluar el lote de resumen channel=%d: %v", ch.ID, err)
		return
	}
	if !due {
		return
	}
	deliveries, err := n.pg.ClaimDigestBatch(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] falló al tomar el lote de resumen channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("El tipo de canal %q no está registrado", ch.Kind))
		return
	}
	msg, included, err := n.renderBatch(ctx, deliveries, baseURL, int(window.Minutes()))
	if err != nil {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), err.Error())
		return
	}
	// Las entregas cuyo snapshot está dañado y no pudieron entrar en el mensaje deben marcarse explícitamente como
	// fallidas. De lo contrario quedarían fuera de included, sin entrar ni en el mensaje ni en la lista de fallos:
	// si el envío tiene éxito, el marcado por lote posterior se las saltaría y quedarían para siempre en sending,
	// hasta que venciera la reserva y se volvieran a tomar una y otra vez.
	if skipped := excludeDeliveries(deliveries, included); len(skipped) > 0 {
		reason := "No se pudo interpretar la copia del evento; esta vulnerabilidad no se puede convertir en mensaje"
		if fErr := n.pg.FailDeliveries(ctx, deliveryIDs(skipped), reason); fErr != nil {
			log.Printf("[notify] falló al marcar la entrega con copia dañada channel=%s ids=%v: %v", ch.Kind, deliveryIDs(skipped), fErr)
		}
		log.Printf("[notify] se omitieron %d entregas cuya copia no se pudo interpretar channel=%d", len(skipped), ch.ID)
	}
	// Entrega a send solo las que entraron en el mensaje: included[i] corresponde estrictamente a msg.Items[i], y
	// send depende de esa correspondencia para llevar «el canal informa que cupieron las primeras K» a las filas
	// de entrega correctas.
	n.send(ctx, channel, cfg, msg, included)
}

// send entrega y hace la transición de estados según el resultado.
//
// Un mismo lote de entregas (en modo resumen pueden ser decenas) comparte un único resultado de envío: o se
// entrega, o se reintenta el lote completo. No se reintenta una por una: el resumen es un solo mensaje, y
// reenviar una parte rompería la semántica del lote.
//
// La única excepción es la **división causada por el límite de longitud del canal**: si el canal informa que en
// realidad solo cupieron las primeras K, entonces desde la K+1 deben quedar para el lote siguiente, en lugar de
// marcarse como exitosas junto con las demás. De lo contrario, las vulnerabilidades recortadas no estarían ni en
// el mensaje ni en la lista de fallos: desaparecerían por completo.
func (n *Notifier) send(ctx context.Context, channel notify.Channel, cfg map[string]any, msg notify.Message, deliveries []*db.NotificationDelivery) {
	// Pone un límite a cada entrega, para evitar que un canal atascado frene a todos los demás canales de esta ronda.
	sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
	defer cancel()
	delivered, err := channel.Send(sendCtx, cfg, msg)
	if err == nil && delivered > 0 {
		if delivered > len(deliveries) {
			// La cantidad que informa el canal no puede superar la de entregas; si de verdad ocurre, es que la capa de
			// renderizado calculó mal: se trata como todo entregado y se registra el problema, que es mejor que dejar los
			// registros desordenados.
			log.Printf("[notify] el canal informó %d entregados, más que los %d enviados channel=%s; se tratan todos como entregados",
				delivered, len(deliveries), channel.Kind())
			delivered = len(deliveries)
		}
		sent, rest := deliveries[:delivered], deliveries[delivered:]
		if err := n.pg.MarkDeliveriesSent(ctx, deliveryIDs(sent)); err != nil {
			log.Printf("[notify] falló al marcar como entregado channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(sent), err)
		}
		if len(rest) > 0 {
			// Este mensaje ya alcanzó el límite de longitud del canal: lo restante vuelve de inmediato a la cola y lo sigue
			// enviando el próximo tick. Se usa DeferDeliveries y no RescheduleDeliveries: esto no es un fallo y no debe
			// gastar el presupuesto de reintentos (al tomarlas ya se sumó +1 de forma optimista; allí se vuelve a restar).
			if err := n.pg.DeferDeliveries(ctx, deliveryIDs(rest),
				fmt.Sprintf("El mensaje llegó al límite de longitud del canal; solo se entregaron los %d primeros y el resto queda para el siguiente lote", delivered)); err != nil {
				log.Printf("[notify] falló al poner en cola el envío por partes channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(rest), err)
			}
		}
		return
	}
	if err == nil {
		// El canal no informó un error ni tampoco cuántas entregó. Se trata como fallo (con espera progresiva), para que
		// esta entrega no se tome una y otra vez sin poder marcarse nunca como resuelta.
		err = fmt.Errorf("El canal no informó cuántos se entregaron (delivered=%d)", delivered)
	}

	// El tratamiento del fallo se decide **una por una**, no con el máximo de intentos de todo el lote.
	//
	// Antes se daba por perdido el lote completo con `if maxAttempts(deliveries) >= MaxNotifyAttempts`, pero dentro
	// de un lote la cantidad de intentos no es la misma: una entrega vieja que ya se reintentó dos veces (attempts=2)
	// arrastraba a failed a las entregas totalmente nuevas del mismo lote (attempts=1): las vulnerabilidades nuevas
	// se perdían para siempre sin haber usado ni un reintento, justo lo contrario de la intención original de «no
	// dejar que las filas viejas hundan a las nuevas».
	permanent := notify.IsPermanent(err)
	var failIDs, exhaustedIDs []int64
	byDelay := map[time.Duration][]int64{}
	for _, dl := range deliveries {
		switch {
		case permanent:
			failIDs = append(failIDs, dl.ID)
		case dl.Attempts >= db.MaxNotifyAttempts:
			exhaustedIDs = append(exhaustedIDs, dl.ID)
		default:
			delay := notifyBackoff[min(dl.Attempts, len(notifyBackoff)-1)]
			byDelay[delay] = append(byDelay[delay], dl.ID)
		}
	}

	if len(failIDs) > 0 {
		if fErr := n.pg.FailDeliveries(ctx, failIDs, err.Error()); fErr != nil {
			log.Printf("[notify] error al marcar el estado fallido channel=%s ids=%v: %v", channel.Kind(), failIDs, fErr)
		}
	}
	if len(exhaustedIDs) > 0 {
		reason := fmt.Sprintf("siguió fallando después de %d reintentos: %s", db.MaxNotifyAttempts, err)
		if fErr := n.pg.FailDeliveries(ctx, exhaustedIDs, reason); fErr != nil {
			log.Printf("[notify] error al marcar el estado fallido channel=%s ids=%v: %v", channel.Kind(), exhaustedIDs, fErr)
		}
	}
	// Reprograma agrupando por demora: solo hay 3 niveles de espera progresiva, así que la cantidad de grupos es
	// pequeña por naturaleza y no hace falta un UPDATE por cada entrega (eso haría que un lote de 500 generara 500
	// idas y vueltas).
	for delay, group := range byDelay {
		if rErr := n.pg.RescheduleDeliveries(ctx, group, delay, err.Error()); rErr != nil {
			log.Printf("[notify] falló al reprogramar la entrega channel=%s ids=%v: %v", channel.Kind(), group, rErr)
		}
	}
	if len(failIDs)+len(exhaustedIDs) > 0 {
		log.Printf("[notify] falló la entrega channel=%d kind=%s fallos definitivos=%d reintentos agotados=%d por reintentar=%d: %s",
			deliveries[0].ChannelID, channel.Kind(), len(failIDs), len(exhaustedIDs), len(byDelay), err)
	}
}

// excludeDeliveries devuelve las de all que no están en keep (comparación por identidad de puntero).
// Sirve para encontrar las entregas que «no lograron entrar en el mensaje»: deben tratarse explícitamente y no
// pueden quedar en una zona gris.
func excludeDeliveries(all, keep []*db.NotificationDelivery) []*db.NotificationDelivery {
	inKeep := make(map[*db.NotificationDelivery]bool, len(keep))
	for _, dl := range keep {
		inKeep[dl] = true
	}
	var out []*db.NotificationDelivery
	for _, dl := range all {
		if !inKeep[dl] {
			out = append(out, dl)
		}
	}
	return out
}

// adapt obtiene la implementación del canal y analiza su configuración.
// Devolver ok=false significa que el tipo no está registrado; la entrega debe darse directamente por fallida en
// lugar de reintentarse sin fin.
func (n *Notifier) adapt(ch *db.NotificationChannel) (notify.Channel, map[string]any, bool) {
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return nil, nil, false
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		// Si falla el análisis de la configuración, se entrega un map vacío: el propio Validate del canal informará
		// «qué campo falta», y ese error orienta mejor al usuario para corregirlo que un error de análisis de JSON.
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return channel, cfg, true
}

// renderSingle renderiza el mensaje de una sola vulnerabilidad.
func (n *Notifier) renderSingle(ctx context.Context, dl *db.NotificationDelivery, baseURL string) (notify.Message, error) {
	snap, err := parseSnapshot(dl)
	if err != nil {
		return notify.Message{}, err
	}
	item, err := n.itemFor(ctx, snap, baseURL)
	if err != nil {
		return notify.Message{}, err
	}
	return notify.Message{Items: []notify.Item{item}, HomeURL: baseURL}, nil
}

// renderBatch renderiza el mensaje de resumen. Analiza los snapshots uno por uno: si uno está dañado, se salta
// solo ese y no se pierde todo el resumen.
//
// El valor devuelto included corresponde a msg.Items **estrictamente uno a uno** (la entrega i ↔ el elemento i).
// Esa correspondencia es un requisito firme: quien llama decide qué primeras K entregas marcar como entregadas
// según «el canal informa que cupieron las primeras K». Si aquí se omitiera un snapshot dañado sin quitar de
// included la entrega omitida, los índices se desfasarían: un elemento dañado que debería fallar quedaría marcado
// como entregado y uno bueno se daría por no entregado.
// Quien llama marca explícitamente las dañadas como fallidas; ver stepDigest.
func (n *Notifier) renderBatch(ctx context.Context, deliveries []*db.NotificationDelivery, baseURL string, windowMinutes int) (notify.Message, []*db.NotificationDelivery, error) {
	items := make([]notify.Item, 0, len(deliveries))
	included := make([]*db.NotificationDelivery, 0, len(deliveries))
	for _, dl := range deliveries {
		snap, err := parseSnapshot(dl)
		if err != nil {
			// Un snapshot dañado no entra en el mensaje ni en included: de tratarlo se encarga quien llama (lo marca
			// explícitamente como fallido, en lugar de dejar que se cuele entre los «entregados»).
			log.Printf("[notify] en el lote de resumen se omitió una copia que no se pudo interpretar delivery=%d: %v", dl.ID, err)
			continue
		}
		item, err := n.itemFor(ctx, snap, baseURL)
		if err != nil {
			return notify.Message{}, nil, err
		}
		items = append(items, item)
		included = append(included, dl)
	}
	if len(items) == 0 {
		return notify.Message{}, nil, fmt.Errorf("No se pudo interpretar ninguna de las %d entregas del lote de resumen", len(deliveries))
	}
	return notify.Message{
		Items:         items,
		Batch:         true,
		WindowMinutes: windowMinutes,
		HomeURL:       baseURL,
	}, included, nil
}

// itemFor convierte el snapshot del evento en un elemento por notificar y, de paso, resuelve el nombre del activo
// y el enlace de regreso al detalle.
func (n *Notifier) itemFor(ctx context.Context, snap notify.Snapshot, baseURL string) (notify.Item, error) {
	assets, err := n.pg.NotificationAssetNames(ctx, snap.AssetIDs)
	if err != nil {
		// Un fallo al resolver el nombre del activo no debe impedir la notificación: no poder leer el nombre es mucho
		// menos grave que no recibir el aviso; solo falta una línea de activo en el mensaje.
		log.Printf("[notify] falló la resolución del nombre del activo finding=%d: %v", snap.FindingID, err)
	}
	item := notify.Item{
		FindingID:  snap.FindingID,
		Name:       snap.Name,
		VulnClass:  snap.VulnClass,
		Severity:   snap.Severity,
		Summary:    snap.Summary,
		Assets:     assets,
		FromStatus: snap.FromStatus,
		ToStatus:   snap.ToStatus,
	}
	if baseURL != "" {
		// Para la ruta de la página de detalle, ver web/src/app/(main)/function/findings/detail/page.tsx, que lee el id
		// de la vulnerabilidad del parámetro id del query.
		item.DetailURL = fmt.Sprintf("%s/function/findings/detail?id=%d", baseURL, snap.FindingID)
	}
	return item, nil
}

// takeTokens saca del token bucket del canal **como máximo want** tokens y devuelve la cantidad realmente obtenida.
//
// Un token = un mensaje (una solicitud HTTP). En modo de tiempo real, quien llama pasa tantos como mensajes
// necesite; en modo resumen, un lote completo de vulnerabilidades se envía en un solo mensaje, así que pasa 1.
//
// La capacidad del bucket es el máximo por minuto de ese canal y se repone a velocidad constante. ratePerMin<=0
// significa sin límite de velocidad: devuelve un valor finito pero suficientemente grande, para evitar que una
// acumulación sin fin frene una sola ronda del ciclo.
//
// El tope want es imprescindible: sin él solo se podría vaciar el bucket entero, y como quien llama tiene además
// su propio máximo por ronda, los tokens tomados de más no se usarían y desaparecerían antes de la siguiente
// reposición: la capacidad de ráfaga acumulada nunca sería alcanzable, e incluso «una ronda sin ninguna entrega
// pendiente» descontaría igual.
func (n *Notifier) takeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 {
		return 0
	}
	if ratePerMin <= 0 {
		return min(want, notifyUnlimitedBurstPerTick)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.buckets[channelID]
	if b == nil {
		b = &notifyBucket{tokens: float64(ratePerMin), lastFill: now}
		n.buckets[channelID] = b
	}
	// Repone según el tiempo real transcurrido; la velocidad es ratePerMin/60 por segundo.
	if elapsed := now.Sub(b.lastFill).Seconds(); elapsed > 0 {
		b.tokens = minF(float64(ratePerMin), b.tokens+elapsed*float64(ratePerMin)/60)
		b.lastFill = now
	}
	// Suma un epsilon mínimo antes de truncar: la cantidad de tokens se acumula en punto flotante, y al llenarse en
	// dos veces 0.5 + 0.5 puede dar 0.9999999999, que un int() directo recortaría a 0: un bucket matemáticamente
	// lleno del que no se podría sacar ningún token. 1e-9 es muchísimo menor que un token, así que no deja pasar un
	// faltante real.
	take := min(int(b.tokens+1e-9), want)
	if take <= 0 {
		return 0
	}
	b.tokens -= float64(take)
	return take
}

// enabled lee el interruptor general.
func (n *Notifier) enabled() bool {
	return n.pg.GetBool(settingNotifyEnabled, true)
}

// publicBaseURL devuelve la dirección externa que se usa en los enlaces de regreso, sin la barra final.
func (n *Notifier) publicBaseURL() string {
	v, ok, err := n.pg.GetSetting(settingNotifyPublicBaseURL)
	if err != nil || !ok {
		return ""
	}
	return trimTrailingSlash(v)
}

// digestInterval devuelve el período de resumen; si no es válido o no está configurado, vuelve al valor predeterminado.
func (n *Notifier) digestInterval() time.Duration {
	v, ok, err := n.pg.GetSetting(settingNotifyDigestMinutes)
	if err != nil || !ok {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	m := 0
	if _, err := fmt.Sscanf(v, "%d", &m); err != nil || m <= 0 {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	return time.Duration(m) * time.Minute
}

// parseSnapshot analiza el snapshot del evento que corresponde a la entrega.
func parseSnapshot(dl *db.NotificationDelivery) (notify.Snapshot, error) {
	var snap notify.Snapshot
	if len(dl.Snapshot) == 0 {
		return snap, fmt.Errorf("La copia del evento de la entrega %d está vacía", dl.ID)
	}
	if err := json.Unmarshal(dl.Snapshot, &snap); err != nil {
		return snap, fmt.Errorf("falló la interpretación de la copia del evento de la entrega %d: %w", dl.ID, err)
	}
	if snap.Kind == "" {
		// El tipo de evento válido es el de la fila del evento; el que está en el snapshot pudo haberlo escrito una
		// versión anterior.
		snap.Kind = dl.EventKind
	}
	return snap, nil
}

func deliveryIDs(deliveries []*db.NotificationDelivery) []int64 {
	out := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		out = append(out, dl.ID)
	}
	return out
}

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
