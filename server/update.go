package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/Autumn-27/artex/selfupdate"
)

// Capa HTTP de la actualización con un clic desde la página. La lógica real de descarga/verificación/reemplazo
// está toda en el paquete selfupdate; aquí solo se atienden el límite de autenticación, la exclusión mutua,
// la difusión del progreso y el aviso a main de que «ya hay que salir».
//
// Este proceso no realiza el reinicio: tras dejar preparada la nueva versión sale con selfupdate.ExitRestart
// y el script supervisor (start.sh / start.bat, o el ENTRYPOINT en Docker) lo vuelve a levantar.

// restartCh se cierra cuando la actualización está lista o la reversión terminó; al recibirlo, main sale con ExitRestart.
var (
	restartOnce sync.Once
	restartCh   = make(chan struct{})
)

// RestartRequested devuelve un channel que se cierra cuando se pide «sal y deja que el proceso supervisor me vuelva a levantar».
func RestartRequested() <-chan struct{} { return restartCh }

func requestRestart() { restartOnce.Do(func() { close(restartCh) }) }

// bootState es la conclusión de selfupdate.Bootstrap en este arranque (actualización correcta / recién revertida /
// archivo preparado descartado). La inyecta main para que /api/update/check informe con exactitud a la interfaz cómo terminó la última actualización.
var (
	bootStateMu sync.Mutex
	bootState   selfupdate.State
)

// SetBootUpdateState lo llama main una vez al arrancar.
func SetBootUpdateState(st selfupdate.State) {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	bootState = st
}

func bootUpdateState() selfupdate.State {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	return bootState
}

// releaseCache guarda en caché el resultado de consultar la última versión en GitHub.
//
// El aviso de «nueva versión disponible» de la barra superior consulta una vez por cada carga completa de la
// página, y la API de GitHub sin autenticación permite 60 solicitudes por hora y por IP. Sin caché, abrir
// varias pestañas o recargar unas cuantas veces agotaría la cuota, y después no se podría consultar justo
// cuando se quiera actualizar. Cuando el usuario pulsa «Buscar actualizaciones» se puede saltar la caché con force.
type releaseCache struct {
	mu  sync.Mutex
	rel *selfupdate.Release
	err error
	at  time.Time
	// fetch es la función que obtiene los datos; es un punto de inyección pensado solo para las pruebas. Si es nil, se consulta GitHub de verdad.
	fetch func(context.Context, *http.Client) (*selfupdate.Release, error)
}

const (
	releaseTTL = 30 * time.Minute
	// Los fallos también se guardan en caché un rato; si no, cuando GitHub no está disponible cada carga de página
	// esperaría en vano hasta agotar el tiempo límite. Pero el TTL debe ser corto, para recuperarse pronto al volver la red.
	releaseErrTTL = 2 * time.Minute
	// Tiempo límite de la consulta. Los 30 minutos de NewClient son para descargar el paquete completo; consultar la versión no puede esperar tanto.
	releaseTimeout = 20 * time.Second
)

var relCache = &releaseCache{}

// get devuelve el último Release; si está en caché, no accede a la red.
//
// Mantiene el lock mientras obtiene los datos: las solicitudes concurrentes esperan el resultado de la misma
// consulta en vez de ir cada una a GitHub (justo al cargar la página, varias pestañas consultan a la vez, que
// es el momento en que más fácil se alcanza el límite de velocidad).
func (c *releaseCache) get(ctx context.Context, client *http.Client, force bool) (*selfupdate.Release, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !force {
		ttl := releaseTTL
		if c.err != nil {
			ttl = releaseErrTTL
		}
		if !c.at.IsZero() && time.Since(c.at) < ttl {
			return c.rel, c.err
		}
	}

	fetch := c.fetch
	if fetch == nil {
		fetch = selfupdate.FetchLatest
	}
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	rel, err := fetch(ctx, client)
	// Que se cancele una solicitud (el usuario cerró la pestaña) no significa que GitHub tenga un problema; no se
	// guarda en la caché, o el siguiente visitante recibiría un error de «cancelado» sin explicación.
	if err != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return c.rel, err
	}
	c.rel, c.err, c.at = rel, err, time.Now()
	return rel, err
}

// updateProgress es un mensaje de progreso que se envía a la interfaz.
type updateProgress struct {
	Phase   selfupdate.Phase `json:"phase"`
	Percent int              `json:"percent"` // solo tiene sentido en la fase de descarga; en las demás es -1
	Message string           `json:"message"`
	Version string           `json:"version,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// updateHub mantiene el progreso de una actualización y lo difunde a los suscriptores SSE.
//
// running sirve a la vez de exclusión mutua: otro POST /api/update/apply durante la actualización recibe
// directamente 409, para que dos goroutines no escriban a la vez el mismo artex.new.
type updateHub struct {
	mu      sync.Mutex
	running bool
	cur     updateProgress
	subs    map[chan updateProgress]struct{}
}

var updHub = &updateHub{
	cur:  updateProgress{Phase: selfupdate.PhaseIdle, Percent: -1},
	subs: map[chan updateProgress]struct{}{},
}

// begin toma el derecho a actualizar; devuelve false si ya hay una actualización en curso.
func (h *updateHub) begin(version string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		return false
	}
	h.running = true
	h.cur = updateProgress{Phase: selfupdate.PhaseDownload, Percent: 0, Message: "Preparando…", Version: version}
	h.fanout(h.cur)
	return true
}

// finish da por terminada una actualización. Si err es nil, la versión quedó preparada y se espera el reinicio.
func (h *updateHub) finish(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running = false
	if err != nil {
		h.cur = updateProgress{Phase: selfupdate.PhaseFailed, Percent: -1, Message: "Falló la actualización", Error: err.Error(), Version: h.cur.Version}
	} else {
		h.cur = updateProgress{Phase: selfupdate.PhaseStaged, Percent: 100, Message: "La nueva versión está lista; reiniciando…", Version: h.cur.Version}
	}
	h.fanout(h.cur)
}

func (h *updateHub) publish(ph selfupdate.Phase, pct int, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cur = updateProgress{Phase: ph, Percent: pct, Message: msg, Version: h.cur.Version}
	h.fanout(h.cur)
}

// fanout debe llamarse con h.mu tomado. Los channel de los suscriptores tienen búfer y, si se llenan, el mensaje
// se descarta: el progreso es información momentánea prescindible, y una conexión SSE atascada nunca debe bloquear la actualización.
func (h *updateHub) fanout(p updateProgress) {
	for ch := range h.subs {
		select {
		case ch <- p:
		default:
		}
	}
}

func (h *updateHub) snapshot() (updateProgress, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cur, h.running
}

func (h *updateHub) subscribe() (<-chan updateProgress, func()) {
	ch := make(chan updateProgress, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
			close(ch)
		})
	}
}

// updateCheck consulta en GitHub la última versión estable y la compara con la actual.
//
// La interfaz también se conecta directamente a api.github.com (el CORS de GitHub es *), pero **esta interfaz es
// la referencia**: quien descarga es el backend, así que solo se puede actualizar si el backend llega a GitHub.
// Es muy común que el navegador se conecte y el servidor no (el servidor está en una red interna, o el proxy
// solo está configurado en el navegador); en ese caso la actualización fallaría sin remedio, así que es mejor
// informar el error tal cual ya en este paso de comprobación.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion
	mode := "binary"
	if selfupdate.InDocker() {
		mode = "docker"
	}
	boot := bootUpdateState()
	out := map[string]any{
		"current":     current,
		"mode":        mode,
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"has_backup":  selfupdate.HasBackup(),
		"repo":        selfupdate.Repo,
		"boot_notice": boot.Detail,
		"rolled_back": boot.RolledBack,
	}

	// El aviso de la barra superior usa la caché (por defecto); cuando el usuario pulsa «Buscar actualizaciones» se envía force=1 para consultar de nuevo el origen.
	force := r.URL.Query().Get("force") != ""
	client := selfupdate.NewClient(s.m.GlobalProxy())
	rel, err := relCache.get(r.Context(), client, force)
	if err != nil {
		out["error"] = err.Error()
		writeJSON(w, 200, out)
		return
	}

	latest := rel.TagName
	out["latest"] = latest
	out["notes"] = rel.Body
	out["html_url"] = rel.HTMLURL
	if !rel.PublishedAt.IsZero() {
		out["published_at"] = rel.PublishedAt.Format(time.RFC3339)
	}

	asset := selfupdate.AssetName(latest, runtime.GOOS, runtime.GOARCH)
	out["asset"] = asset
	if a, ok := rel.FindAsset(asset); ok {
		out["asset_available"] = true
		out["size"] = a.Size
	} else {
		out["asset_available"] = false
	}

	cmp, comparable := selfupdate.CompareVersions(current, latest)
	out["comparable"] = comparable
	out["has_update"] = comparable && cmp < 0
	if !comparable {
		// Las compilaciones de desarrollo (dev / git describe con sufijo) no tienen un número de versión comparable.
		// Permitirlo solo serviría para sobrescribir con la versión estable el binario que se depura localmente, así que no se ofrece la actualización.
		out["reason"] = fmt.Sprintf("La versión actual %q no es una versión publicada; la actualización con un clic está deshabilitada", current)
	}
	writeJSON(w, 200, out)
}

// updateApply descarga y deja preparada la nueva versión; al terminar hace salir al proceso para que el script supervisor lo reinicie.
//
// Devuelve 202 de inmediato y el trabajo real corre en una goroutine en segundo plano: descargar el paquete
// completo puede tardar varios minutos y, si dependiera de la solicitud, el proxy inverso lo cortaría por
// tiempo límite. El progreso va por /api/update/stream.
func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion

	// Usa la caché: garantiza que se instale exactamente la versión que el usuario vio y confirmó en la interfaz.
	client := selfupdate.NewClient(s.m.GlobalProxy())
	rel, err := relCache.get(r.Context(), client, false)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	cmp, comparable := selfupdate.CompareVersions(current, rel.TagName)
	if !comparable {
		writeErr(w, 400, fmt.Sprintf("La versión actual %q no es una versión publicada; la actualización con un clic está deshabilitada", current))
		return
	}
	if cmp >= 0 {
		writeErr(w, 400, fmt.Sprintf("Ya tienes la versión más reciente %s", current))
		return
	}
	if !updHub.begin(rel.TagName) {
		writeErr(w, 409, "Ya hay una actualización en curso")
		return
	}

	go func() {
		// Se usa a propósito s.ctx y no el ctx de la solicitud: esta termina en cuanto se devuelve la respuesta HTTP,
		// y una descarga que dependiera de ella se cancelaría al instante.
		err := selfupdate.Stage(s.ctx, client, rel, current, func(ph selfupdate.Phase, pct int, msg string) {
			updHub.publish(ph, pct, msg)
		})
		updHub.finish(err)
		if err != nil {
			log.Printf("[update] falló la actualización: %v", err)
			return
		}
		log.Printf("[update] %s → %s preparada; se cierra para completar el cambio", current, rel.TagName)
		// Deja un poco de tiempo para enviar a la interfaz el último mensaje de progreso antes de provocar la salida.
		time.Sleep(1500 * time.Millisecond)
		requestRestart()
	}()

	writeJSON(w, 202, map[string]any{"ok": true, "target": rel.TagName})
}

// updateRollback vuelve de forma manual a la versión anterior (artex.old, la copia hecha antes del reemplazo).
func (s *Server) updateRollback(w http.ResponseWriter, r *http.Request) {
	if _, running := updHub.snapshot(); running {
		writeErr(w, 409, "Hay una actualización en curso; no se puede revertir")
		return
	}
	if err := selfupdate.Rollback(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	log.Printf("[update] se volvió manualmente a la versión anterior; se cierra para completar el cambio")
	writeJSON(w, 202, map[string]any{"ok": true})
	go func() {
		time.Sleep(500 * time.Millisecond)
		requestRestart()
	}()
}

// updateStream envía el progreso de la actualización por SSE.
func (s *Server) updateStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "La conexión no admite streaming")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := updHub.subscribe()
	defer unsub()

	send := func(p updateProgress) {
		b, _ := json.Marshal(p)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	// Primero envía el estado actual, para que al recargar la página se vea enseguida la actualización en curso.
	cur, _ := updHub.snapshot()
	send(cur)

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-ch:
			if !ok {
				return
			}
			send(p)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
