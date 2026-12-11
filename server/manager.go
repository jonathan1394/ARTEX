package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/enrich"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/traffic"
	actool "github.com/Autumn-27/norma/tool"
)

// Task es un encargo: una descripción + un objetivo + su propio almacén de exploración, y comparte el almacén
// de activos de todo el proceso. ID es el id de la tarea en PG como string; ExpID es la exploración que
// pertenece a la tarea.
type Task struct {
	ID           string `json:"id"`
	ExpID        int64  `json:"exploration_id"`
	Name         string `json:"name"` // nombre opcional de la tarea; vacío = sin nombre
	CategoryID   *int64 `json:"category_id,omitempty"`
	CategoryName string `json:"category_name,omitempty"`
	PinnedAt     int64  `json:"pinned_at,omitempty"`
	Description  string `json:"description"`
	Goal         string `json:"goal"`
	CreatedAt    int64  `json:"created_at"`
	CompletedAt  int64  `json:"completed_at,omitempty"` // segundos unix en que entró en estado final; 0 = sin terminar
	Paused       bool   `json:"paused"`
	Queued       bool   `json:"queued"` // retenida por el límite de concurrencia, a la espera de un lugar para iniciar sola; true = aún no arrancó
	// QueuedAt es una clave interna de orden en nanosegundos Unix. Es más fina que CreatedAt a propósito, para
	// que varias tareas encoladas en el mismo segundo conserven su orden FIFO real.
	QueuedAt           int64   `json:"queued_at,omitempty"`
	QueueMode          string  `json:"queue_mode,omitempty"`
	ParentRef          string  `json:"parent_ref,omitempty"`     // id de la tarea padre (registro del spawn de la orquestación)
	LLMProfileID       *int64  `json:"llm_profile_id,omitempty"` // configuración de LLM que ejecuta el planner/worker de esta tarea; nil = usa la configuración activa global
	LLMProfileIDs      []int64 `json:"llm_profile_ids,omitempty"`
	ActiveLLMProfileID *int64  `json:"active_llm_profile_id,omitempty"`
	LLMChainRevision   int64   `json:"-"`
	LLMFailoverState   string  `json:"llm_failover_state,omitempty"`
	LLMFailoverReason  string  `json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []int64 `json:"source_task_ids,omitempty"`
	CompanyIDs         []int64 `json:"company_ids,omitempty"`
	Status             string  `json:"status"` // estado persistido del ciclo de vida (done/failed/timeout son finales; vacío u otro se deriva del estado de ejecución)
	// Tiempo límite a nivel de tarea. DeadlineAt/FirstRunAt son segundos unix;
	// 0 = sin definir / sin ejecutar.
	TimeoutSeconds       int                    `json:"timeout_seconds"`
	PlanHeartbeatSeconds int                    `json:"plan_heartbeat_seconds"` // intervalo de activación del heartbeat del planner (segundos)
	CoverageEnabled      bool                   `json:"coverage_enabled"`       // interruptor de la función de cobertura de activos (se fija al crear; activado de forma predeterminada)
	FirstRunAt           int64                  `json:"first_run_at,omitempty"`
	DeadlineAt           int64                  `json:"deadline_at,omitempty"`
	Store                *pgdb.ExplorationStore `json:"-"`
	Guard                *guard.Guard           `json:"-"`
	notify               chan struct{}
	lifecycleMu          sync.RWMutex
	llmMu                sync.RWMutex

	// pendingTriggers acumula los cambios concretos (worker terminado / hallazgo) que dispararon rondas de
	// planificación desde que la última los consumió. El debounce agrupa una ráfaga en una sola ronda, así que
	// pueden juntarse varios antes de que drainTriggers() los limpie.
	trigMu          sync.Mutex
	pendingTriggers []agent.TriggerEvent
}

// taskLifecycleState es una vista internamente coherente del ciclo de vida mutable de la tarea y del contexto
// de alcance heredado. Quien llama debe usar lifecycleSnapshot y updateLifecycle en lugar de leer o escribir
// directamente los campos correspondientes de Task una vez que Manager publicó la tarea.
type taskLifecycleState struct {
	Name          string
	PinnedAt      int64
	Status        string
	Paused        bool
	Queued        bool
	QueuedAt      int64
	QueueMode     string
	CompletedAt   int64
	FirstRunAt    int64
	DeadlineAt    int64
	SourceTaskIDs []int64
	CompanyIDs    []int64
	CategoryID    *int64
	CategoryName  string
}

func (t *Task) lifecycleSnapshot() taskLifecycleState {
	if t == nil {
		return taskLifecycleState{}
	}
	t.lifecycleMu.RLock()
	defer t.lifecycleMu.RUnlock()
	return t.lifecycleSnapshotLocked()
}

func (t *Task) lifecycleSnapshotLocked() taskLifecycleState {
	return taskLifecycleState{
		Name:          t.Name,
		PinnedAt:      t.PinnedAt,
		Status:        t.Status,
		Paused:        t.Paused,
		Queued:        t.Queued,
		QueuedAt:      t.QueuedAt,
		QueueMode:     t.QueueMode,
		CompletedAt:   t.CompletedAt,
		FirstRunAt:    t.FirstRunAt,
		DeadlineAt:    t.DeadlineAt,
		SourceTaskIDs: append([]int64(nil), t.SourceTaskIDs...),
		CompanyIDs:    append([]int64(nil), t.CompanyIDs...),
		CategoryID:    cloneInt64Ptr(t.CategoryID),
		CategoryName:  t.CategoryName,
	}
}

func (t *Task) updateLifecycle(update func(*taskLifecycleState)) {
	if t == nil || update == nil {
		return
	}
	t.lifecycleMu.Lock()
	state := t.lifecycleSnapshotLocked()
	update(&state)
	t.Name = state.Name
	t.PinnedAt = state.PinnedAt
	t.Status = state.Status
	t.Paused = state.Paused
	t.Queued = state.Queued
	t.QueuedAt = state.QueuedAt
	t.QueueMode = state.QueueMode
	t.CompletedAt = state.CompletedAt
	t.FirstRunAt = state.FirstRunAt
	t.DeadlineAt = state.DeadlineAt
	t.SourceTaskIDs = append(t.SourceTaskIDs[:0], state.SourceTaskIDs...)
	t.CompanyIDs = append(t.CompanyIDs[:0], state.CompanyIDs...)
	t.CategoryID = cloneInt64Ptr(state.CategoryID)
	t.CategoryName = state.CategoryName
	t.lifecycleMu.Unlock()
}

type taskLLMState struct {
	ProfileID      *int64
	ProfileIDs     []int64
	ActiveID       *int64
	ChainRevision  int64
	FailoverState  string
	FailoverReason string
}

func cloneInt64Ptr(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (t *Task) llmStateSnapshot() taskLLMState {
	t.llmMu.RLock()
	defer t.llmMu.RUnlock()
	return taskLLMState{
		ProfileID:      cloneInt64Ptr(t.LLMProfileID),
		ProfileIDs:     append(make([]int64, 0, len(t.LLMProfileIDs)), t.LLMProfileIDs...),
		ActiveID:       cloneInt64Ptr(t.ActiveLLMProfileID),
		ChainRevision:  t.LLMChainRevision,
		FailoverState:  t.LLMFailoverState,
		FailoverReason: t.LLMFailoverReason,
	}
}

func (t *Task) setLLMState(profileID, activeID *int64, profileIDs []int64, revision int64, state, reason string) bool {
	t.llmMu.Lock()
	defer t.llmMu.Unlock()
	if revision < t.LLMChainRevision {
		return false
	}
	t.LLMProfileID = cloneInt64Ptr(profileID)
	t.ActiveLLMProfileID = cloneInt64Ptr(activeID)
	t.LLMProfileIDs = append(t.LLMProfileIDs[:0], profileIDs...)
	t.LLMChainRevision = revision
	t.LLMFailoverState = state
	t.LLMFailoverReason = reason
	return true
}

// DeleteTaskOptions controla la limpieza de los datos guardados fuera del grafo de exploración propio de la
// tarea. Todas las opciones son false de forma predeterminada por compatibilidad con versiones anteriores.
type DeleteTaskOptions struct {
	DeleteAssets     bool `json:"delete_assets"`
	DeleteTraffic    bool `json:"delete_traffic"`
	DeleteFiles      bool `json:"delete_files"`
	DeleteFindings   bool `json:"delete_findings"`
	DeleteLLMRecords bool `json:"delete_llm_records"`
}

// DeleteTaskResult hace que la limpieza destructiva sea auditable para quien llama a la API.
type DeleteTaskResult struct {
	Deleted           string `json:"deleted"`
	AssetsDeleted     int64  `json:"assets_deleted"`
	AssetsDetached    int64  `json:"assets_detached"`
	TrafficDeleted    int64  `json:"traffic_deleted"`
	FilesDeleted      bool   `json:"files_deleted"`
	FindingsDeleted   int64  `json:"findings_deleted"`
	LLMRecordsDeleted int64  `json:"llm_records_deleted"`
	CleanupWarning    string `json:"cleanup_warning,omitempty"`
}

// Manager es dueño de la fuente de datos PostgreSQL (grafo de activos + grafo de exploración de cada tarea +
// configuración) y del conjunto en memoria de referencias a tareas.
type Manager struct {
	dir         string
	pg          *pgdb.DB
	assets      *pgdb.AssetStore
	traffic     *traffic.Traffic       // proxy de grabación de todo el proceso (puede ser nil)
	enrich      *enrich.Engine         // autocompletado de activos del lado del motor (DNS/HTTP)
	interceptor *intercept.Interceptor // reglas de intercepción de llamadas a herramientas configuradas por el usuario

	companyMu sync.Mutex // serializa los commits de alcance tarea/empresa con el registro de referencias vivas
	// taskStateMu conserva el orden de commit entre las escrituras del ciclo de vida en PostgreSQL y sus réplicas
	// en memoria. lifecycleMu deja los snapshots libres de condiciones de carrera, pero sin este lock de escritura
	// externo una solicitud más antigua podría confirmar primero y publicar al final.
	taskStateMu sync.Mutex
	mu          sync.RWMutex
	tasks       map[string]*Task
	active      string
	trafficOn   bool // interruptor de captura de tráfico (desactivado de forma predeterminada; settings.traffic_capture)
	llmRecOn    bool // interruptor de grabación del LLM (desactivado de forma predeterminada; settings.llm_record)
	// Interruptor y fuente de la búsqueda web (desactivada de forma predeterminada; settings.web_search_*).
	// brave-free necesita braveKey; tavily necesita tavilyKey.
	// webSearchProxy es un proxy de salida independiente (http/https/socks5), sin relación con el proxy MITM que
	// graba el tráfico.
	webSearchOn      bool
	webSearchBackend string
	braveKey         string
	tavilyKey        string
	webSearchProxy   string
	// globalProxy es el proxy de salida por el que pasa todo el tráfico hacia los objetivos (http/https/socks5,
	// user:pass opcional). Vacío = directo. Con la captura de tráfico activada se convierte en el upstream del
	// MITM; con la captura desactivada se inyecta directamente en el entorno de bash de los agentes / WebFetch.
	// Ver ProxyAddr.
	globalProxy string
}

// Claves de settings que la interfaz alterna en tiempo de ejecución.
const (
	settingTrafficCapture      = "traffic_capture"
	settingAgentTrafficBinding = "agent_traffic_binding"
	settingWebSearchOn         = "web_search_enabled"
	settingWebSearchBackend    = "web_search_backend"
	settingBraveKey            = "brave_search_api_key"
	settingTavilyKey           = "tavily_search_api_key"
	settingWebSearchProxy      = "web_search_proxy"
	// settingGlobalProxy es el proxy de salida global para todo el tráfico hacia los objetivos
	// (http/https/socks5). Vacío = directo. Es distinto de web_search_proxy (que solo enruta el backend de
	// búsqueda) y del proxy de LLM de cada perfil.
	settingGlobalProxy = "global_proxy"
	settingWorkers     = "workers"
	settingLLMRecord   = "llm_record"
	// Rotación de LLM (conmutación por error). Desactivada de forma predeterminada; al activarla, los agentes que
	// usan la «configuración activa global» pasan automáticamente a la siguiente cuando la actual no está
	// disponible (saldo insuficiente / key inválida / límite de velocidad / fallo del servicio).
	// settingLLMPoolBindFallback solo tiene sentido con la rotación activada: desactivado de forma predeterminada,
	// es decir, si un agente o una tarea vinculó explícitamente una configuración, usa solo esa y, si falla,
	// falla; al activarlo, el fallo de la configuración vinculada también recurre a la cadena de rotación.
	settingLLMPoolOn           = "llm_pool_enabled"
	settingLLMPoolBindFallback = "llm_pool_bind_fallback"
	// Límite de tareas concurrentes: interruptor + cantidad máxima. Desactivado de forma predeterminada; al
	// activarlo, el límite predeterminado es 5 (ver defaultConcurrencyLimit).
	settingConcurrencyOn    = "task_concurrency_enabled"
	settingConcurrencyLimit = "task_concurrency_limit"
	// Función experimental: compactación de contexto dirigida por el modelo noa (norma v0.4.0). Desactivada de
	// forma predeterminada; al activarla, noa se encarga de compactar el contexto de los cuatro tipos de agente
	// integrados en la plataforma (planner/worker/agente principal/conversación), en lugar de la compaction integrada.
	// Se lee una vez por run, así que el cambio solo afecta a las run que se inicien después.
	settingNoaCompaction = "noa_compaction"
	// defaultWebSearchBackend se usa cuando la búsqueda web está activada pero no se eligió ningún backend.
	defaultWebSearchBackend = "ddgs"
	// deepSeekWebSearchBackend toma prestado el perfil de LLM activo en lugar de tener su propia key, así que
	// solo funciona con un perfil de formato anthropic que apunte a DeepSeek.
	deepSeekWebSearchBackend = "deepseek"
	// defaultWorkers es la cantidad de agentes de trabajo concurrentes cuando el ajuste no está definido.
	defaultWorkers = 3
	// defaultConcurrencyLimit es el máximo de tareas en ejecución simultánea cuando la función está activada
	// pero no se guardó un límite explícito.
	defaultConcurrencyLimit = 5
)

// ConcurrencyLimit devuelve si está activado el máximo de tareas en ejecución simultánea y cuál es su límite
// (5 de forma predeterminada si está activado pero sin definir). limit siempre es >=1 cuando está activado.
func (m *Manager) ConcurrencyLimit() (enabled bool, limit int) {
	on, _, _ := m.pg.GetSetting(settingConcurrencyOn)
	if strings.TrimSpace(on) != "true" {
		return false, 0
	}
	limit = defaultConcurrencyLimit
	if v, ok, _ := m.pg.GetSetting(settingConcurrencyLimit); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 {
			limit = n
		}
	}
	return true, limit
}

// SetConcurrency guarda el máximo de tareas en ejecución concurrente. limit<1 se ajusta a 1.
func (m *Manager) SetConcurrency(enabled bool, limit int) error {
	if limit < 1 {
		limit = defaultConcurrencyLimit
	}
	if err := m.pg.SetSetting(settingConcurrencyLimit, strconv.Itoa(limit)); err != nil {
		return err
	}
	return m.pg.SetSetting(settingConcurrencyOn, strconv.FormatBool(enabled))
}

// Workers devuelve la cantidad configurada de agentes de trabajo concurrentes (3 de forma predeterminada). Se
// lee por tarea en engine.Run, así que un cambio se aplica a las tareas iniciadas después.
func (m *Manager) Workers() int {
	v, ok, err := m.pg.GetSetting(settingWorkers)
	if err != nil || !ok {
		return defaultWorkers
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return defaultWorkers
	}
	return n
}

// SetWorkers guarda la cantidad de agentes de trabajo concurrentes. Los valores <=0 se rechazan.
func (m *Manager) SetWorkers(n int) error {
	if n <= 0 {
		return fmt.Errorf("workers debe ser mayor que 0")
	}
	return m.pg.SetSetting(settingWorkers, strconv.Itoa(n))
}

// Enrich devuelve el motor de autocompletado de activos (puede ser nil si falló la inicialización).
func (m *Manager) Enrich() *enrich.Engine { return m.enrich }

// NewManager se conecta a PostgreSQL y, si proxyAddr no está vacío, inicia el proxy de grabación de tráfico.
// PostgreSQL es obligatorio (es la única fuente de datos).
func NewManager(dir, proxyAddr string) (*Manager, error) {
	// Resuelve de entrada el directorio de datos a una ruta ABSOLUTA. De él derivan todas las rutas de datos, en
	// particular el certificado de la CA del MITM, cuya ruta se inyecta en los shells de los workers
	// (SSL_CERT_FILE/CURL_CA_BUNDLE) y que lee WebFetch. Una ruta relativa (el valor predeterminado es "./data"
	// con `go run`) solo se resuelve cuando el directorio de trabajo actual coincide por casualidad, así que
	// curl/WebFetch en otro CWD no logran cargar la CA → se rompe el TLS hacia el proxy (curl 000 / EOF). Una
	// ruta absoluta lo hace inmune al CWD.
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dsn, source, err := pgdb.DSN()
	if err != nil {
		return nil, err
	}
	log.Printf("[pg] Origen de la configuración de la base de datos: %s", source)
	pg, err := pgdb.Open(dsn)
	if err != nil {
		return nil, err
	}
	if err := pg.RecoverFindingRetests(); err != nil {
		pg.Close()
		return nil, fmt.Errorf("recover finding retests: %w", err)
	}
	if err := pg.EnsureLLMRecordsTable(); err != nil {
		log.Printf("[llmrec] create table: %v", err)
	}
	if err := pg.EnsureLLMUsageTable(); err != nil {
		log.Printf("[llmusage] create table: %v", err)
	}
	m := &Manager{dir: dir, pg: pg, assets: pg.Assets(), tasks: map[string]*Task{}, interceptor: intercept.New(pg)}
	if proxyAddr != "" {
		tr, err := traffic.Open(filepath.Join(dir, "traffic"), proxyAddr)
		if err != nil {
			log.Printf("[traffic] disabled: %v", err)
		} else {
			err = tr.RecoverHostDeleteStages(func(_ int64, taskID int64) (bool, error) {
				if taskID <= 0 {
					return false, errors.New("Falta el ID de la tarea en el registro temporal del tráfico archivado")
				}
				task, taskErr := pg.GetTask(taskID)
				if taskErr != nil {
					return false, taskErr
				}
				// Las tareas archivadas o borradas de forma permanente quedan ocultas para GetTask. Una tarea restaurada es
				// visible y necesita que se devuelva a su lugar el tráfico apartado.
				return task == nil, nil
			})
			if err != nil {
				_ = tr.Close()
				_ = pg.Close()
				return nil, fmt.Errorf("recover traffic delete staging: %w", err)
			}
		}
		if tr != nil {
			m.traffic = tr
			go func() {
				log.Printf("[traffic] recording proxy on %s (set HTTP_PROXY=%s + trust _ca CA)", proxyAddr, tr.ProxyAddr())
				if err := tr.Start(); err != nil {
					log.Printf("[traffic] proxy stopped: %v", err)
				}
			}()
		}
	}
	// Motor de autocompletado de activos (§5): las sondas HTTP pasan por el proxy de grabación (a través de
	// m.ProxyAddr, que respeta el interruptor de captura de tráfico).
	m.trafficOn = pg.GetBool(settingTrafficCapture, false)
	// Interruptor de grabación del LLM (desactivado de forma predeterminada). El grabador lee esta marca en cada llamada.
	m.llmRecOn = pg.GetBool(settingLLMRecord, false)
	// Carga la configuración guardada de la búsqueda web (predeterminado: desactivada, ddgs).
	m.webSearchOn = pg.GetBool(settingWebSearchOn, false)
	if v, ok, _ := pg.GetSetting(settingWebSearchBackend); ok && v != "" {
		m.webSearchBackend = v
	} else {
		m.webSearchBackend = defaultWebSearchBackend
	}
	if v, ok, _ := pg.GetSetting(settingBraveKey); ok {
		m.braveKey = v
	}
	if v, ok, _ := pg.GetSetting(settingTavilyKey); ok {
		m.tavilyKey = v
	}
	if v, ok, _ := pg.GetSetting(settingWebSearchProxy); ok {
		m.webSearchProxy = v
	}
	// Proxy de salida global (predeterminado: directo). Con la captura activada, se entrega al MITM como su
	// upstream para que el tráfico grabado salga por él; con la captura desactivada, ProxyAddr se lo da
	// directamente a los agentes (entorno de bash / WebFetch).
	if v, ok, _ := pg.GetSetting(settingGlobalProxy); ok {
		m.globalProxy = strings.TrimSpace(v)
	}
	if m.traffic != nil {
		if err := m.traffic.SetUpstreamProxy(m.globalProxy); err != nil {
			log.Printf("[proxy] el proxy global %q no es válido y se ignoró: %v", m.globalProxy, err)
		}
	}
	m.enrich = enrich.New(m.assets, m.ProxyAddr, 4)
	// Concilia el MCP de navegador sembrado con el estado de captura guardado, para que un reinicio con la
	// captura ya activada mantenga a Playwright enrutado por el proxy.
	m.syncBrowserMCPProxy()
	return m, nil
}

// TrafficEnabled informa si la captura de tráfico está activada (desactivada de forma predeterminada). Si está
// desactivada, no se inyecta en los agentes ningún proxy, herramienta de tráfico ni prompt (no se graba nada).
func (m *Manager) TrafficEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trafficOn
}

// SetTrafficEnabled guarda y aplica el interruptor de captura de tráfico. Quien llama debe reconstruir los
// agentes (applyLLM) después, para que el proxy, las herramientas y el prompt nuevos tengan efecto.
func (m *Manager) SetTrafficEnabled(on bool) error {
	if err := m.pg.SetBool(settingTrafficCapture, on); err != nil {
		return err
	}
	m.mu.Lock()
	m.trafficOn = on
	m.mu.Unlock()
	// Inyecta (activada) o quita (desactivada) el proxy de grabación + la CA en el MCP de navegador para que
	// Playwright pase por el MITM. Debe correr después del cambio de marca de arriba, ya que ProxyAddr/ProxyCACert
	// la respetan. A continuación putSettings reconstruye los agentes (applyLLM), lo que vuelve a lanzar el MCP
	// con los args/env nuevos.
	m.syncBrowserMCPProxy()
	return nil
}

// LLMRecordEnabled informa si la grabación de solicitudes y respuestas del LLM está activada (desactivada de
// forma predeterminada; settings.llm_record). El grabador la consulta en cada llamada, así que el interruptor
// tiene efecto inmediato sin reconstruir los agentes.
func (m *Manager) LLMRecordEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.llmRecOn
}

// SetLLMRecordEnabled guarda y aplica el interruptor de grabación del LLM. Tiene efecto de inmediato: no hace
// falta applyLLM, ya que el grabador lee la marca en cada llamada.
func (m *Manager) SetLLMRecordEnabled(on bool) error {
	if err := m.pg.SetBool(settingLLMRecord, on); err != nil {
		return err
	}
	m.mu.Lock()
	m.llmRecOn = on
	m.mu.Unlock()
	return nil
}

// NoaCompactionEnabled informa si el mecanismo experimental de compresión de contexto noa está activado
// (desactivado de forma predeterminada; settings.noa_compaction). Se lee en cada ejecución de agente mediante
// el resolvedor inyectado, así que un cambio tiene efecto en la siguiente ejecución sin reconstruir.
func (m *Manager) NoaCompactionEnabled() bool {
	return m.pg.GetBool(settingNoaCompaction, false)
}

// SetNoaCompaction guarda el interruptor de noa. Tiene efecto en la siguiente ejecución de agente: el
// resolvedor lo lee en cada ejecución, así que no hace falta reconstruir.
func (m *Manager) SetNoaCompaction(on bool) error {
	return m.pg.SetBool(settingNoaCompaction, on)
}

// LLMPoolEnabled informa si la conmutación por error de LLM («rotación») está activada (desactivada de forma
// predeterminada; settings.llm_pool_enabled). Se lee cuando se construye la cadena de proveedores (applyLLM),
// así que un cambio exige reconstruir; putSettings se encarga de eso.
func (m *Manager) LLMPoolEnabled() bool {
	if m.pg == nil {
		return false
	}
	return m.pg.GetBool(settingLLMPoolOn, false)
}

// SetLLMPoolEnabled guarda el interruptor de conmutación por error. Quien llama reconstruye después los
// agentes (applyLLM) para que tenga efecto.
func (m *Manager) SetLLMPoolEnabled(on bool) error { return m.pg.SetBool(settingLLMPoolOn, on) }

// LLMPoolBindFallback informa si un agente o una tarea VINCULADOS a un perfil concreto recurren igualmente a
// la cadena cuando ese perfil falla (desactivado de forma predeterminada: vincular es usar en exclusiva y, si
// falla, falla). Solo tiene sentido mientras LLMPoolEnabled esté activado.
func (m *Manager) LLMPoolBindFallback() bool {
	if m.pg == nil {
		return false
	}
	return m.pg.GetBool(settingLLMPoolBindFallback, false)
}

// SetLLMPoolBindFallback guarda el interruptor de respaldo para perfiles vinculados. Quien llama reconstruye
// después los agentes (applyLLM).
func (m *Manager) SetLLMPoolBindFallback(on bool) error {
	return m.pg.SetBool(settingLLMPoolBindFallback, on)
}

// WebSearch devuelve la configuración actual de la búsqueda web: si está activada, el backend ("ddgs" |
// "brave-free" | "tavily"), la API key de Brave, la API key de Tavily (cada una vacía si no se definió) y el
// proxy de salida dedicado (vacío = directo).
func (m *Manager) WebSearch() (on bool, backend, braveKey, tavilyKey, proxy string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	backend = m.webSearchBackend
	if backend == "" {
		backend = defaultWebSearchBackend
	}
	return m.webSearchOn, backend, m.braveKey, m.tavilyKey, m.webSearchProxy
}

// WebSearchOpts devuelve la configuración como el struct del paquete agent que el servidor entrega a cada
// agente. Queda deshabilitada cuando está apagada o cuando se eligió un backend con key sin su key (así, un
// backend a medio configurar nunca descarta la herramienta en silencio al construir la sesión).
func (m *Manager) WebSearchOpts() agent.WebSearchOpts {
	on, backend, braveKey, tavilyKey, proxy := m.WebSearch()
	if on && backend == "brave-free" && strings.TrimSpace(braveKey) == "" {
		on = false
	}
	if on && backend == "tavily" && strings.TrimSpace(tavilyKey) == "" {
		on = false
	}
	o := agent.WebSearchOpts{Enabled: on, Backend: backend, BraveKey: braveKey, TavilyKey: tavilyKey, Proxy: proxy}
	if backend == deepSeekWebSearchBackend {
		o.DeepSeekBaseURL, o.DeepSeekAPIKey, o.DeepSeekModel = m.deepSeekSearchCreds()
	}
	return o
}

// deepSeekSearchCreds resuelve las credenciales que el backend de búsqueda "deepseek" toma prestadas del
// perfil de LLM activo (no tiene key propia). Si ese perfil puede realmente hacer búsquedas del lado del
// servidor (DeepSeek solo las expone en el endpoint de formato Anthropic) NO se valida aquí, a propósito: la
// interfaz indica el requisito y el usuario decide. Un perfil que no pueda atenderlas simplemente falla al
// buscar (o con el botón «Probar» de la página de configuración), que es la misma respuesta que da cualquier
// otro backend ante una key incorrecta.
func (m *Manager) deepSeekSearchCreds() (baseURL, apiKey, model string) {
	p, err := m.pg.ActiveProfile()
	if err != nil || p == nil {
		return "", "", ""
	}
	return p.BaseURL, p.APIKey, p.Model
}

// SetWebSearch guarda y aplica los ajustes de la búsqueda web. braveKey, tavilyKey y proxy quedan sin cambios
// cuando son nil (así, accionar el interruptor no borra una key o un proxy guardados; para borrarlos, pasa un
// puntero a ""). Quien llama debe reconstruir después los agentes (applyLLM) para que los ajustes tengan efecto.
func (m *Manager) SetWebSearch(on bool, backend string, braveKey, tavilyKey, proxy *string) error {
	backend = strings.TrimSpace(backend)
	if backend == "" {
		backend = defaultWebSearchBackend
	}
	if err := m.pg.SetBool(settingWebSearchOn, on); err != nil {
		return err
	}
	if err := m.pg.SetSetting(settingWebSearchBackend, backend); err != nil {
		return err
	}
	m.mu.Lock()
	m.webSearchOn = on
	m.webSearchBackend = backend
	m.mu.Unlock()
	if braveKey != nil {
		if err := m.pg.SetSetting(settingBraveKey, *braveKey); err != nil {
			return err
		}
		m.mu.Lock()
		m.braveKey = *braveKey
		m.mu.Unlock()
	}
	if tavilyKey != nil {
		if err := m.pg.SetSetting(settingTavilyKey, *tavilyKey); err != nil {
			return err
		}
		m.mu.Lock()
		m.tavilyKey = *tavilyKey
		m.mu.Unlock()
	}
	if proxy != nil {
		p := strings.TrimSpace(*proxy)
		if err := m.pg.SetSetting(settingWebSearchProxy, p); err != nil {
			return err
		}
		m.mu.Lock()
		m.webSearchProxy = p
		m.mu.Unlock()
	}
	return nil
}

// browserMCPName es el MCP de Playwright sembrado, cuyos argumentos de proxy + entorno de CA se mantienen
// sincronizados con el interruptor de captura de tráfico.
const browserMCPName = "browser"

// syncBrowserMCPProxy concilia los argumentos de proxy + el entorno de CA del MCP de navegador sembrado con el
// estado actual de la captura de tráfico: captura activada → enruta Playwright por el proxy de grabación
// (--proxy-server) y confía en su CA del MITM (NODE_EXTRA_CA_CERTS); captura desactivada → quita ambos. Es
// idempotente y no hace nada si el usuario borró o renombró el MCP. Debe llamarse SIN tener tomado m.mu
// (ProxyAddr/ProxyCACert toman el lock).
func (m *Manager) syncBrowserMCPProxy() {
	servers, err := m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] sincronización del proxy de browser: falló la lectura de la lista de MCP: %v", err)
		return
	}
	var srv *pgdb.MCPServer
	for _, s := range servers {
		if s.Name == browserMCPName {
			srv = s
			break
		}
	}
	if srv == nil {
		return // el usuario lo quitó o renombró: no tocarlo
	}

	proxy := m.ProxyAddr()  // "" con la captura desactivada
	cert := m.ProxyCACert() // "" con la captura desactivada

	args := stripProxyArgs(decodeStrSlice(srv.Args))
	env := decodeStrMap(srv.Env)
	delete(env, "NODE_EXTRA_CA_CERTS")
	if proxy != "" {
		args = append(args, "--proxy-server", proxy)
		if cert != "" {
			env["NODE_EXTRA_CA_CERTS"] = cert
		}
	}
	srv.Args = encodeJSON(args)
	srv.Env = encodeJSON(env)
	if _, err := m.pg.SaveMCP(srv); err != nil {
		log.Printf("[mcp] falló la sincronización del proxy de browser: %v", err)
		return
	}
	if proxy != "" {
		log.Printf("[mcp] browser MCP conectado al proxy de captura %s (CA %s)", proxy, cert)
	} else {
		log.Printf("[mcp] se quitó el proxy de captura de browser MCP")
	}
}

// stripProxyArgs quita todas las opciones --proxy-server/--proxy-bypass (en las formas "--flag val" y
// "--flag=val") para poder volver a agregarlas limpias según el estado actual, sin modificar el slice de entrada.
func stripProxyArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--proxy-server" || a == "--proxy-bypass" {
			i++ // omite también el valor siguiente
			continue
		}
		if strings.HasPrefix(a, "--proxy-server=") || strings.HasPrefix(a, "--proxy-bypass=") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func decodeStrSlice(raw json.RawMessage) []string {
	var out []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func decodeStrMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func encodeJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// HostTools son herramientas que el host aporta en tiempo de ejecución y que se agregan a la lista base de
// TODOS los agentes (mediante ToolAugment); después, la tabla tools las filtra según la vinculación de cada
// agente. Por ahora son las herramientas de tráfico, sujetas al interruptor global de captura: la lista está
// vacía con la captura desactivada, así que ningún agente recibe traffic_search/traffic_get, sin importar la
// vinculación.
func (m *Manager) HostTools() []actool.CoreTool {
	if m.traffic == nil || !m.TrafficEnabled() {
		return nil
	}
	return m.traffic.Tools()
}

func (m *Manager) Assets() *pgdb.AssetStore  { return m.assets }
func (m *Manager) PG() *pgdb.DB              { return m.pg }
func (m *Manager) Traffic() *traffic.Traffic { return m.traffic }

// ProxyAddr devuelve la dirección del proxy de salida por el que los agentes enrutan el tráfico hacia los objetivos:
//   - captura ACTIVADA → el proxy MITM de grabación (que a su vez sale por el proxy global cuando hay uno
//     configurado); los agentes también reciben su CA (ver ProxyCACert).
//   - captura DESACTIVADA → directamente el proxy de salida global (CA vacía: certificados reales del
//     objetivo), o "" cuando no hay proxy global configurado (directo, sin grabación).
//
// Así, el proxy global tiene efecto en los dos modos: en el upstream del MITM cuando se captura, y en el
// propio entorno de bash del agente / WebFetch cuando no.
func (m *Manager) ProxyAddr() string {
	if m.traffic != nil && m.TrafficEnabled() {
		return m.traffic.ProxyAddr()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.globalProxy
}

// ProxyCACert devuelve la ruta del certificado de la CA en la que los agentes deben confiar para verificar
// HTTPS a través del proxy de salida. No está vacía ÚNICAMENTE cuando la captura de tráfico está activada (el
// MITM vuelve a firmar los certificados): el proxy global usado directamente (captura desactivada) es un simple
// reenviador que conserva los certificados reales del objetivo, así que ahí no hace falta una CA propia. Que
// esté vacía es también la señal de «grabación desactivada» para el worker (ver workerSystem).
func (m *Manager) ProxyCACert() string {
	if m.traffic == nil || !m.TrafficEnabled() {
		return ""
	}
	return m.traffic.CACertPath()
}

// GlobalProxy devuelve la URL configurada del proxy de salida global (vacía = directo).
func (m *Manager) GlobalProxy() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.globalProxy
}

// SetGlobalProxy valida, guarda y aplica el proxy de salida global (http/https/socks5, user:pass opcional;
// vacío = directo). Actualiza de inmediato el upstream del MITM; quien llama debe reconstruir después los
// agentes (applyLLM) para que el camino con la captura desactivada (entorno de bash / WebFetch) también tome
// el cambio.
func (m *Manager) SetGlobalProxy(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if _, err := traffic.ValidateProxyURL(raw); err != nil {
			return err
		}
	}
	if err := m.pg.SetSetting(settingGlobalProxy, raw); err != nil {
		return err
	}
	m.mu.Lock()
	m.globalProxy = raw
	m.mu.Unlock()
	if m.traffic != nil {
		if err := m.traffic.SetUpstreamProxy(raw); err != nil {
			return err
		}
	}
	// Mantén también la salida del MCP de navegador sincronizada con el nuevo proxy global.
	m.syncBrowserMCPProxy()
	return nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.traffic != nil {
		m.traffic.Close()
	}
	return m.pg.Close()
}

// isTerminalStatus informa si el estado de una tarea es final (done/failed/timeout).
// Es un envoltorio local del paquete sobre db.IsTerminal, para que todos los archivos del servidor compartan
// una sola definición.
func isTerminalStatus(status string) bool { return pgdb.IsTerminal(status) }

// unixOrZero devuelve los segundos unix de t, o 0 cuando el tiempo es nil.
func unixOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func unixNanoOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixNano()
}

func taskFromPG(pt *pgdb.Task, store *pgdb.ExplorationStore, ic *intercept.Interceptor) *Task {
	return &Task{
		ID: strconv.FormatInt(pt.ID, 10), ExpID: pt.ExplorationID,
		Name:       pt.Name,
		CategoryID: cloneInt64Ptr(pt.CategoryID), CategoryName: pt.CategoryName,
		PinnedAt:    unixOrZero(pt.PinnedAt),
		Description: pt.Description, Goal: pt.Goal, CreatedAt: pt.CreatedAt.Unix(), Paused: pt.Paused, Queued: pt.Queued,
		QueuedAt: unixNanoOrZero(pt.QueuedAt), QueueMode: pt.QueueMode,
		CompletedAt: unixOrZero(pt.CompletedAt), Status: pt.Status, ParentRef: pt.ParentRef,
		LLMProfileID:  pt.LLMProfileID,
		LLMProfileIDs: append([]int64(nil), pt.LLMProfileIDs...), ActiveLLMProfileID: pt.ActiveLLMProfileID,
		LLMChainRevision: pt.LLMChainRevision,
		LLMFailoverState: pt.LLMFailoverState, LLMFailoverReason: pt.LLMFailoverReason,
		SourceTaskIDs:  append([]int64(nil), pt.SourceTaskIDs...),
		CompanyIDs:     append([]int64(nil), pt.CompanyIDs...),
		TimeoutSeconds: pt.TimeoutSeconds, PlanHeartbeatSeconds: pt.PlanHeartbeatSeconds,
		CoverageEnabled: pt.CoverageEnabled,
		FirstRunAt:      unixOrZero(pt.FirstRunAt), DeadlineAt: unixOrZero(pt.DeadlineAt),
		Store: store, Guard: guard.NewWithInterceptor(ic), notify: make(chan struct{}, 1),
	}
}

// UpdateTaskMetadata cambia metadatos de la tarea que solo se usan en la lista, sin interrumpir ninguna
// llamada del planner, del agente principal ni de un worker.
func (m *Manager) UpdateTaskMetadata(taskID string, patch pgdb.TaskPatch) (*Task, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	id, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || id <= 0 {
		return nil, nil
	}
	updated, err := m.pg.UpdateTask(id, patch)
	if err != nil || updated == nil {
		return nil, err
	}
	m.mu.RLock()
	task := m.tasks[taskID]
	m.mu.RUnlock()
	if task == nil {
		return nil, nil
	}
	task.updateLifecycle(func(state *taskLifecycleState) {
		state.Name = updated.Name
		state.PinnedAt = unixOrZero(updated.PinnedAt)
	})
	return task, nil
}

// CreateTask crea una tarea + su exploración y la deja activa.
// timeoutSeconds es el presupuesto de tiempo real a nivel de tarea (0 = sin límite de tiempo).
func (m *Manager) CreateTask(description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error) {
	var ids []int64
	if llmProfileID != nil {
		ids = []int64{*llmProfileID}
	}
	return m.CreateTaskWithOptions(description, goal, pgdb.TaskCreateOptions{
		LLMProfileIDs: ids, TimeoutSeconds: timeoutSeconds, PlanHeartbeatSeconds: planHeartbeatSeconds,
	})
}

func (m *Manager) CreateTaskWithOptions(description, goal string, opts pgdb.TaskCreateOptions) (*Task, error) {
	if len(opts.CompanyIDs) > 0 {
		m.companyMu.Lock()
		defer m.companyMu.Unlock()
	}
	pt, err := m.pg.CreateTaskWithOptions(description, goal, opts)
	if err != nil {
		return nil, err
	}
	t := taskFromPG(pt, m.pg.Exploration(pt.ExplorationID), m.interceptor)
	m.mu.Lock()
	m.tasks[t.ID] = t
	m.active = t.ID
	m.mu.Unlock()
	return t, nil
}

// RenameTaskCategory guarda el nombre de una categoría y actualiza el DTO de cada tarea viva que la
// referencia. taskStateMu mantiene esto ordenado respecto de la reasignación de tareas.
func (m *Manager) RenameTaskCategory(id int64, name string) (*pgdb.TaskCategory, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	category, err := m.pg.RenameTaskCategory(id, name)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, task := range m.tasks {
		task.updateLifecycle(func(state *taskLifecycleState) {
			if state.CategoryID != nil && *state.CategoryID == id {
				state.CategoryName = category.Name
			}
		})
	}
	return category, nil
}

// DeleteTaskCategory mueve todas las tareas vivas afectadas al grupo sin categoría.
func (m *Manager) DeleteTaskCategory(id int64) (bool, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	deleted, err := m.pg.DeleteTaskCategory(id)
	if err != nil || !deleted {
		return deleted, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, task := range m.tasks {
		task.updateLifecycle(func(state *taskLifecycleState) {
			if state.CategoryID != nil && *state.CategoryID == id {
				state.CategoryID = nil
				state.CategoryName = ""
			}
		})
	}
	return true, nil
}

// SetTaskCategory actualiza una tarea viva sin interrumpir su ejecución.
func (m *Manager) SetTaskCategory(taskID string, categoryID *int64) (*pgdb.TaskCategory, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	id, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || id <= 0 {
		return nil, pgdb.ErrTaskCategoryTaskNotFound
	}
	category, err := m.pg.SetTaskCategory(id, categoryID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	task := m.tasks[taskID]
	m.mu.RUnlock()
	if task != nil {
		task.updateLifecycle(func(state *taskLifecycleState) {
			state.CategoryID = cloneInt64Ptr(categoryID)
			state.CategoryName = ""
			if category != nil {
				state.CategoryName = category.Name
			}
		})
	}
	return category, nil
}

// SetTasksCategory aplica un mismo cambio de categoría a varias tareas a la vez. La escritura en la base de
// datos y la actualización en memoria comparten taskStateMu, para que una actualización concurrente de una sola
// tarea no pueda intercalarse y dejar obsoleto un DTO vivo. El conjunto devuelto contiene los id que realmente
// se movieron; quien llama informa el resto como inexistentes.
func (m *Manager) SetTasksCategory(taskIDs []string, categoryID *int64) (map[string]bool, *pgdb.TaskCategory, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	numeric := make([]int64, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		id, err := strconv.ParseInt(taskID, 10, 64)
		if err != nil || id <= 0 {
			return nil, nil, pgdb.ErrTaskCategoryTaskNotFound
		}
		numeric = append(numeric, id)
	}
	updatedIDs, category, err := m.pg.SetTasksCategory(numeric, categoryID)
	if err != nil {
		return nil, nil, err
	}
	categoryName := ""
	if category != nil {
		categoryName = category.Name
	}
	updated := make(map[string]bool, len(updatedIDs))
	m.mu.RLock()
	tasks := make([]*Task, 0, len(updatedIDs))
	for _, id := range updatedIDs {
		taskID := strconv.FormatInt(id, 10)
		updated[taskID] = true
		if task := m.tasks[taskID]; task != nil {
			tasks = append(tasks, task)
		}
	}
	m.mu.RUnlock()
	for _, task := range tasks {
		task.updateLifecycle(func(state *taskLifecycleState) {
			state.CategoryID = cloneInt64Ptr(categoryID)
			state.CategoryName = categoryName
		})
	}
	return updated, category, nil
}

// DeleteCompanyWithAssets mantiene el borrado en cascada de la base de datos y las referencias a tareas vivas
// en una sola sección crítica a nivel del manager. Esto cierra el hueco en el que una tarea podía confirmar su
// alcance de empresa justo antes de registrarse y escapar de la barrida en memoria posterior al borrado.
func (m *Manager) DeleteCompanyWithAssets(id int64, deleteAssets bool) (int64, error) {
	m.companyMu.Lock()
	defer m.companyMu.Unlock()
	assetsDeleted, err := m.pg.Companies().DeleteCompanyWithAssets(id, deleteAssets)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	for _, task := range m.tasks {
		task.updateLifecycle(func(state *taskLifecycleState) {
			companyIDs := make([]int64, 0, len(state.CompanyIDs))
			for _, companyID := range state.CompanyIDs {
				if companyID != id {
					companyIDs = append(companyIDs, companyID)
				}
			}
			state.CompanyIDs = companyIDs
		})
	}
	m.mu.Unlock()
	return assetsDeleted, nil
}

// ReplaceTaskLLMProfiles restablece la cadena ordenada de proveedores de una tarea y refleja el estado
// confirmado en la referencia a la tarea viva. Las tareas en estado final también se pueden editar: su
// conversación con el agente principal sigue corriendo sobre la cadena después de que la tarea termina.
func (m *Manager) ReplaceTaskLLMProfiles(id string, profileIDs []int64, activeProfileID int64) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, err
	}
	if err := m.pg.ReplaceTaskLLMProfiles(n, profileIDs, activeProfileID); err != nil {
		return 0, err
	}
	pt, err := m.pg.GetTask(n)
	if err != nil || pt == nil {
		return 0, err
	}
	m.mu.Lock()
	if task := m.tasks[id]; task != nil {
		task.setLLMState(pt.LLMProfileID, pt.ActiveLLMProfileID, pt.LLMProfileIDs, pt.LLMChainRevision, pt.LLMFailoverState, pt.LLMFailoverReason)
	}
	m.mu.Unlock()
	// En una tarea en estado final no se reabren las intenciones bloqueadas por cuota: la tarea ya no tiene
	// workers en marcha, y reabrirlas solo las movería de blocked a open, donde nadie las ejecuta y además dejan
	// de cumplir la condición para «reejecutar la intención», con lo que quedarían en un estado muerto. Para que
	// una tarea en estado final continúe hay que reejecutar una intención o agregar un objetivo; ese camino vuelve
	// a admitir la tarea y la devuelve a ejecución.
	if pgdb.IsTerminal(pt.Status) {
		return 0, nil
	}
	if task, ok := m.Task(id); ok {
		reopened, reopenErr := task.Store.ReopenIntentsByBlockedReason(pgdb.IntentBlockedLLMQuota)
		if reopenErr != nil {
			return reopened, reopenErr
		}
		return reopened, nil
	}
	return 0, nil
}

// LoadExisting reconstruye las referencias a tareas en memoria desde el registro de tareas en PG.
func (m *Manager) LoadExisting() []*Task {
	pts, err := m.pg.ListTasks()
	if err != nil {
		log.Printf("[manager] reload: %v", err)
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var loaded []*Task
	for _, pt := range pts {
		id := strconv.FormatInt(pt.ID, 10)
		if _, ok := m.tasks[id]; ok {
			continue
		}
		t := taskFromPG(pt, m.pg.Exploration(pt.ExplorationID), m.interceptor)
		m.tasks[id] = t
		loaded = append(loaded, t)
	}
	if m.active == "" {
		var newest *Task
		for _, t := range m.tasks {
			if newest == nil || t.CreatedAt > newest.CreatedAt {
				newest = t
			}
		}
		if newest != nil {
			m.active = newest.ID
		}
	}
	if len(loaded) > 0 {
		log.Printf("[manager] reloaded %d task(s) from PG", len(loaded))
	}
	return loaded
}

// SetTaskPaused guarda el estado de pausa de una tarea.
func (m *Manager) SetTaskPaused(id string, paused bool) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	if err := m.pg.SetPaused(n, paused); err != nil {
		return err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Paused = paused
		})
	}
	m.mu.Unlock()
	return nil
}

// ApplyTaskAdmission confirma de forma atómica los campos del ciclo de vida que controla el planificador de
// concurrencia. Mantener el estado, la pausa y los metadatos de la cola en un solo UPDATE evita que una
// reanudación fallida deje una tarea revivida a medias (por ejemplo, en running pero todavía pausada por el
// usuario, o sacada de la cola sin que arranque el Engine).
//
// preservePosition se aplica solo cuando la fila ya está en cola. Una admisión repetida conserva su marca de
// tiempo FIFO; una tarea que se pausó explícitamente y ahora vuelve a la cola recibe una posición nueva al final.
func (m *Manager) ApplyTaskAdmission(id, expectedStatus, status string, queued bool, mode string, preservePosition bool) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	if queued {
		if mode != "bootstrap" && mode != "resume" {
			return fmt.Errorf("invalid queue mode %q", mode)
		}
	} else {
		mode = ""
	}

	var queuedAt, completedAt, firstRunAt, deadlineAt sql.NullTime
	var committedMode string
	err = m.pg.QueryRow(`UPDATE tasks
	SET status=$2,
	    completed_at=CASE
	        WHEN $2 IN ('done','failed','timeout') THEN COALESCE(completed_at, now())
	        ELSE NULL
	    END,
	    paused=false,
	    queued=$3,
	    queued_at=CASE
	        WHEN NOT $3 THEN NULL
	        WHEN $5 AND queued THEN COALESCE(queued_at, now())
	        ELSE now()
	    END,
	    queue_mode=CASE
	        WHEN NOT $3 THEN ''
	        WHEN ($5 AND queued AND queue_mode='bootstrap') OR $4='bootstrap' THEN 'bootstrap'
	        ELSE 'resume'
	    END,
	    first_run_at=CASE
	        WHEN $6='timeout' AND $2 NOT IN ('done','failed','timeout') THEN NULL
	        ELSE first_run_at
	    END,
	    deadline_at=CASE
	        WHEN $6='timeout' AND $2 NOT IN ('done','failed','timeout') THEN NULL
	        ELSE deadline_at
	    END
	WHERE id=$1 AND deleted_at IS NULL AND status=$6
	RETURNING queued_at, queue_mode, completed_at, first_run_at, deadline_at`, n, status, queued, mode, preservePosition, expectedStatus).
		Scan(&queuedAt, &committedMode, &completedAt, &firstRunAt, &deadlineAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("task %s lifecycle changed before admission (expected status %q)", id, expectedStatus)
	}
	if err != nil {
		return err
	}

	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Status = status
			state.Paused = false
			state.Queued = queued
			state.QueueMode = committedMode
			state.QueuedAt = 0
			if queuedAt.Valid {
				state.QueuedAt = queuedAt.Time.UnixNano()
			}
			state.CompletedAt = 0
			if completedAt.Valid {
				state.CompletedAt = completedAt.Time.Unix()
			}
			state.FirstRunAt = 0
			if firstRunAt.Valid {
				state.FirstRunAt = firstRunAt.Time.Unix()
			}
			state.DeadlineAt = 0
			if deadlineAt.Valid {
				state.DeadlineAt = deadlineAt.Time.Unix()
			}
		})
	}
	m.mu.Unlock()
	return nil
}

// ApplyTaskPause saca de forma atómica una tarea de la cola de admisión y registra la pausa del usuario.
// queue_mode se conserva a propósito para que, al reanudar una tarea bootstrap que nunca corrió, todavía se
// haga la descomposición de objetivos; pero la siguiente entrada a la cola recibe una marca queued_at nueva y,
// por lo tanto, pasa al final de la FIFO.
func (m *Manager) ApplyTaskPause(id string) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	var mode string
	err = m.pg.QueryRow(`UPDATE tasks
		SET paused=true, queued=false, queued_at=NULL
		WHERE id=$1 AND deleted_at IS NULL AND paused=false
		  AND status NOT IN ('done','failed','timeout')
		RETURNING COALESCE(queue_mode,'')`, n).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("task %s is unavailable for pause", id)
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Paused = true
			state.Queued = false
			state.QueuedAt = 0
			state.QueueMode = mode
		})
	}
	m.mu.Unlock()
	return nil
}

// EnqueueTask guarda la retención por concurrencia y sincroniza la referencia en memoria.
func (m *Manager) EnqueueTask(id, mode string) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	if mode != "bootstrap" && mode != "resume" {
		return fmt.Errorf("invalid queue mode %q", mode)
	}
	var queuedAt time.Time
	var committedMode string
	err = m.pg.QueryRow(`UPDATE tasks
		SET queued=true,
		    queued_at=CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END,
		    queue_mode=CASE
		        WHEN queue_mode='bootstrap' OR $2='bootstrap' THEN 'bootstrap'
		        ELSE 'resume'
		    END
		WHERE id=$1 AND deleted_at IS NULL
		RETURNING queued_at, queue_mode`, n, mode).Scan(&queuedAt, &committedMode)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("task %s is unavailable for enqueue", id)
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.QueuedAt = queuedAt.UnixNano()
			state.Queued = true
			state.QueueMode = committedMode
		})
	}
	m.mu.Unlock()
	return nil
}

// DequeueTask quita la retención por concurrencia. clearMode=false se usa cuando un usuario pausa una tarea en
// cola, para que una reanudación posterior siga sabiendo si hace falta bootstrap.
func (m *Manager) DequeueTask(id string, clearMode bool) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	if err := m.pg.Dequeue(n, clearMode); err != nil {
		return err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Queued = false
			state.QueuedAt = 0
			if clearMode {
				state.QueueMode = ""
			}
		})
	}
	m.mu.Unlock()
	return nil
}

// TaskStatus devuelve el estado actual en memoria de una tarea (vacío si no se conoce).
func (m *Manager) TaskStatus(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if t := m.tasks[id]; t != nil {
		return t.lifecycleSnapshot().Status
	}
	return ""
}

// StampTaskFirstRun graba first_run_at + deadline_at en la primera ejecución real (idempotente en la BD) y
// refleja deadline_at en la referencia viva. Devuelve la fecha límite en unix (0 = sin límite).
func (m *Manager) StampTaskFirstRun(id string) (int64, error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, err
	}
	m.mu.RLock()
	timeout := 0
	if t := m.tasks[id]; t != nil {
		timeout = t.TimeoutSeconds
	}
	m.mu.RUnlock()
	dl, err := m.pg.StampFirstRun(n, timeout)
	if err != nil {
		return 0, err
	}
	var dlUnix int64
	if dl != nil {
		dlUnix = dl.Unix()
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			if state.FirstRunAt == 0 {
				state.FirstRunAt = time.Now().Unix()
			}
			state.DeadlineAt = dlUnix
		})
	}
	m.mu.Unlock()
	return dlUnix, nil
}

// SetTaskStatusGuarded fija un estado FINAL solo si la tarea todavía no está en uno (resuelve la condición de
// carrera completed↔timeout: gana el primero que escribe un estado final). Refleja el estado ganador en la
// referencia viva. won=false significa que otro estado final ya quedó fijado.
func (m *Manager) SetTaskStatusGuarded(id, status string) (won bool, err error) {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return false, err
	}
	won, err = m.pg.SetTerminalStatusGuarded(n, status)
	if err != nil || !won {
		return won, err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Status = status
			if state.CompletedAt == 0 {
				state.CompletedAt = time.Now().Unix()
			}
		})
	}
	m.mu.Unlock()
	return true, nil
}

// SetTaskStatus guarda el estado del ciclo de vida de una tarea (p. ej., "done") y lo refleja en la referencia
// en memoria, para que el estado derivado del DTO lo muestre sin recargar.
func (m *Manager) SetTaskStatus(id, status string) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	if err := m.pg.SetStatus(n, status); err != nil {
		return err
	}
	m.mu.Lock()
	if t := m.tasks[id]; t != nil {
		t.updateLifecycle(func(state *taskLifecycleState) {
			state.Status = status
			// Refleja en la referencia viva la marca completed_at de la BD para que el DTO muestre la hora de
			// finalización sin recargar (estado final -> se graba una vez; si no, se limpia).
			if pgdb.IsTerminal(status) {
				if state.CompletedAt == 0 {
					state.CompletedAt = time.Now().Unix()
				}
			} else {
				state.CompletedAt = 0
			}
		})
	}
	m.mu.Unlock()
	return nil
}

// DeleteTask elimina una tarea y, de forma opcional, sus datos globales relacionados. El tráfico no tiene una
// columna con el id de la tarea, así que los intercambios relacionados se resuelven por los hosts exactos de
// las filas de activos de la tarea. Los archivos se apartan antes de la operación en la base de datos; el
// tráfico se aparta mientras PostgreSQL excluye a quienes escriben activos o anclas. Ambos se restauran si
// falla la base de datos y se purgan solo después de su commit.
func (m *Manager) DeleteTask(id string, opts DeleteTaskOptions) (DeleteTaskResult, error) {
	result := DeleteTaskResult{Deleted: id}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return result, err
	}
	registered, err := m.pg.GetTask(n)
	if err != nil {
		return result, err
	}
	if registered == nil {
		m.forgetTask(id, n)
		return result, nil
	}

	var fileStage *taskFileDeleteStage
	if opts.DeleteFiles {
		fileStage, err = stageTaskFiles(m.dir, id, registered.ExplorationID)
		if err != nil {
			return result, err
		}
		result.FilesDeleted = fileStage.deleted
	}

	var trafficStage *traffic.HostDeleteStage
	var prepare func(pgdb.TaskDeletePreparation) error
	if opts.DeleteTraffic && m.traffic != nil {
		prepare = func(p pgdb.TaskDeletePreparation) error {
			if len(p.TrafficHosts) == 0 {
				return nil
			}
			trafficStage, err = m.traffic.StageDeleteHostsExact(p.TrafficHosts)
			if err != nil {
				return err
			}
			result.TrafficDeleted = trafficStage.Deleted()
			return nil
		}
	}

	dbResult, err := m.pg.DeleteTaskCascadePrepared(
		n, opts.DeleteAssets, opts.DeleteFindings, opts.DeleteLLMRecords, prepare,
	)
	if err != nil {
		return result, rollbackTaskDelete(err, trafficStage, fileStage)
	}
	result.AssetsDeleted = dbResult.AssetsDeleted
	result.AssetsDetached = dbResult.AssetsDetached
	result.FindingsDeleted = dbResult.FindingsDeleted
	result.LLMRecordsDeleted = dbResult.LLMRecordsDeleted

	// PostgreSQL es ahora la autoridad: finaliza el borrado externo apartado y olvida la tarea viva aunque una
	// purga final informe un error. Esos errores tienen un tipo propio para que la capa HTTP igual pueda desmontar
	// la ejecución de la tarea, en lugar de revivir por error una tarea cuya fila en la base de datos ya no existe.
	var finalizeErrs []error
	if trafficStage != nil {
		if err := trafficStage.Commit(); err != nil {
			finalizeErrs = append(finalizeErrs, fmt.Errorf("finalize traffic deletion: %w", err))
		}
	}
	if fileStage != nil {
		if err := fileStage.commit(); err != nil {
			finalizeErrs = append(finalizeErrs, fmt.Errorf("finalize task file deletion: %w", err))
		}
	}
	m.forgetTask(id, n)
	if err := errors.Join(finalizeErrs...); err != nil {
		return result, &taskDeleteCommittedError{err: err}
	}
	return result, nil
}

// taskDeleteCommittedError significa que el borrado en PostgreSQL tuvo éxito, pero falló la purga de uno de los
// directorios temporales recuperables. La tarea debe seguir borrada.
type taskDeleteCommittedError struct{ err error }

func (e *taskDeleteCommittedError) Error() string {
	return "task deletion committed; external cleanup incomplete: " + e.err.Error()
}

func (e *taskDeleteCommittedError) Unwrap() error { return e.err }

func rollbackTaskDelete(cause error, trafficStage *traffic.HostDeleteStage, fileStage *taskFileDeleteStage) error {
	errs := []error{cause}
	// Invierte el orden de la preparación. Se intentan las dos restauraciones aunque falle la primera, y
	// errors.Join conserva el error original de PostgreSQL.
	if trafficStage != nil {
		if err := trafficStage.Rollback(); err != nil {
			errs = append(errs, fmt.Errorf("restore traffic after task delete failure: %w", err))
		}
	}
	if fileStage != nil {
		if err := fileStage.rollback(); err != nil {
			errs = append(errs, fmt.Errorf("restore task files after task delete failure: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) forgetTask(id string, numericID int64) {
	m.mu.Lock()
	delete(m.tasks, id)
	for _, task := range m.tasks {
		task.updateLifecycle(func(state *taskLifecycleState) {
			kept := make([]int64, 0, len(state.SourceTaskIDs))
			for _, sourceID := range state.SourceTaskIDs {
				if sourceID != numericID {
					kept = append(kept, sourceID)
				}
			}
			state.SourceTaskIDs = kept
		})
	}
	if m.active == id {
		m.active = ""
		for _, t := range m.tasks {
			m.active = t.ID
			break
		}
	}
	m.mu.Unlock()
}

type stagedTaskPath struct {
	source string
	staged string
}

type taskFileDeleteStage struct {
	stageDir string
	moves    []stagedTaskPath
	deleted  bool
	done     bool
}

// stageTaskFiles renombra de forma atómica el espacio de trabajo de la tarea y las transcripciones que le
// pertenecen hacia un directorio temporal en el mismo sistema de archivos. El guion final en el prefijo de la
// transcripción es importante: la exploración 12 no debe coincidir con la exploración 123.
func stageTaskFiles(dataDir, taskID string, explorationID int64) (*taskFileDeleteStage, error) {
	stage := &taskFileDeleteStage{}
	var targets []string
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if _, err := os.Lstat(taskDir); err == nil {
		targets = append(targets, taskDir)
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	transcriptDir := filepath.Join(dataDir, "transcripts")
	entries, err := os.ReadDir(transcriptDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		entries = nil
	}
	prefix := fmt.Sprintf("exp%d-", explorationID)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (!entry.IsDir() && !strings.HasSuffix(name, ".jsonl")) {
			continue
		}
		targets = append(targets, filepath.Join(transcriptDir, name))
	}
	if len(targets) == 0 {
		stage.done = true
		return stage, nil
	}

	parent := filepath.Join(dataDir, ".delete-staging")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	stage.stageDir, err = os.MkdirTemp(parent, "task-"+taskID+"-")
	if err != nil {
		return nil, err
	}
	for _, source := range targets {
		staged := filepath.Join(stage.stageDir, fmt.Sprintf("%d-%s", len(stage.moves), filepath.Base(source)))
		if err := os.Rename(source, staged); err != nil {
			cause := fmt.Errorf("stage task file %s: %w", source, err)
			if restoreErr := stage.rollback(); restoreErr != nil {
				return nil, errors.Join(cause, fmt.Errorf("restore partially staged task files: %w", restoreErr))
			}
			return nil, cause
		}
		stage.moves = append(stage.moves, stagedTaskPath{source: source, staged: staged})
	}
	stage.deleted = true
	return stage, nil
}

func (s *taskFileDeleteStage) commit() error {
	if s == nil || s.done {
		return nil
	}
	err := os.RemoveAll(s.stageDir)
	s.done = true
	return err
}

func (s *taskFileDeleteStage) rollback() error {
	if s == nil || s.done {
		return nil
	}
	var errs []error
	for i := len(s.moves) - 1; i >= 0; i-- {
		move := s.moves[i]
		if _, err := os.Lstat(move.source); err == nil {
			errs = append(errs, fmt.Errorf("restore destination already exists: %s", move.source))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("inspect restore destination %s: %w", move.source, err))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(move.source), 0o755); err != nil {
			errs = append(errs, fmt.Errorf("create restore parent for %s: %w", move.source, err))
			continue
		}
		if err := os.Rename(move.staged, move.source); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", move.source, err))
		}
	}
	if len(errs) == 0 && s.stageDir != "" {
		if err := os.RemoveAll(s.stageDir); err != nil {
			errs = append(errs, fmt.Errorf("remove task file stage: %w", err))
		}
	}
	s.done = true
	return errors.Join(errs...)
}

// deleteTaskFiles conserva el contrato de la función auxiliar independiente que usan las pruebas específicas.
func deleteTaskFiles(dataDir, taskID string, explorationID int64) (bool, error) {
	stage, err := stageTaskFiles(dataDir, taskID, explorationID)
	if err != nil {
		return false, err
	}
	deleted := stage.deleted
	if err := stage.commit(); err != nil {
		return deleted, err
	}
	return deleted, nil
}

func (m *Manager) Task(id string) (*Task, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	return t, ok
}

// ActiveTask devuelve la tarea activa en este momento (o nil).
func (m *Manager) ActiveTask() *Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == "" {
		return nil
	}
	return m.tasks[m.active]
}

// SetActive cambia la tarea activa. Devuelve false si el id no se conoce.
func (m *Manager) SetActive(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[id]; !ok {
		return false
	}
	m.active = id
	return true
}

func (m *Manager) ResolveTask(id string) *Task {
	if id == "" || id == "active" {
		return m.ActiveTask()
	}
	t, _ := m.Task(id)
	return t
}

func (m *Manager) List() []*Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, t)
	}
	// Las tareas fijadas van primero y, dentro de ese grupo, en orden descendente por hora de fijado; las tareas
	// comunes van en orden descendente por id. m.tasks es un map, así que hay que reordenar en cada consulta
	// periódica; el id da un orden de respaldo estable y único para las tareas creadas en el mismo instante.
	sort.Slice(out, func(i, j int) bool {
		iState := out[i].lifecycleSnapshot()
		jState := out[j].lifecycleSnapshot()
		if (iState.PinnedAt > 0) != (jState.PinnedAt > 0) {
			return iState.PinnedAt > 0
		}
		if iState.PinnedAt != jState.PinnedAt {
			return iState.PinnedAt > jState.PinnedAt
		}
		ai, _ := strconv.ParseInt(out[i].ID, 10, 64)
		aj, _ := strconv.ParseInt(out[j].ID, 10, 64)
		return ai > aj
	})
	return out
}

// Notify avisa que cambió el grafo de activos o de exploración (un consumidor con debounce despierta al
// planner). No bloquea.
func (t *Task) Notify() {
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

// NotifyDone es Notify más una pista: un worker acaba de terminar intentID y eso es lo que disparó este
// despertar. El planner lee en la ronda siguiente los disparadores acumulados, para poder detallar qué
// intención terminó (+ su resultado). Los eventos se acumulan (debounce) hasta que la ronda los vacía con
// drainTriggers.
func (t *Task) NotifyDone(intentID int64) {
	if intentID > 0 {
		t.trigMu.Lock()
		t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "done", IntentID: intentID})
		t.trigMu.Unlock()
	}
	t.Notify()
}

// NotifyFinding registra que un worker informó un hallazgo en intentID (summary) y luego despierta al planner,
// para que la ronda detalle qué intención encontró qué cosa.
func (t *Task) NotifyFinding(intentID int64, summary string) {
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "finding", IntentID: intentID, Detail: summary})
	t.trigMu.Unlock()
	t.Notify()
}

// NotifyGoal registra que en una sola llamada a set_goals se agregaron uno O MÁS objetivos (por la persona, a
// través del agente principal) y luego despierta al planner, para que la ronda siguiente detalle «la persona
// agregó N objetivos: …» en lugar de que el planner tenga que detectar los nuevos objetivos open en la vista
// general. Una llamada → un evento disparador (un lote de set_goals cuenta como uno, sin llenar la pantalla
// con un evento por objetivo). El evento sobrevive a una ronda en estado final que retorna antes de tiempo (el
// vaciado ocurre después de la compuerta), así que un set_goals que revive una tarea done igual lo muestra
// cuando la tarea está en marcha.
func (t *Task) NotifyGoal(texts []string) {
	if len(texts) == 0 {
		return
	}
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "goal", Goals: texts})
	t.trigMu.Unlock()
	t.Notify()
}

// NotifyHint registra que en una sola llamada a add_hint se agregaron una O MÁS pistas (por la persona, a
// través del agente principal, o por la orquestación entre tareas) y luego despierta al planner, para que la
// ronda siguiente reciba «la persona agregó N pistas estratégicas: …» y las mire directamente, en lugar de
// tener que detectar la pista nueva mezclada en la vista general del grafo.
// Una llamada → un evento disparador (un add_hint por lote cuenta como uno, no uno por pista).
func (t *Task) NotifyHint(texts []string) {
	if len(texts) == 0 {
		return
	}
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "hint", Hints: texts})
	t.trigMu.Unlock()
	t.Notify()
}

// NotifyGoalDeleted registra que la persona eliminó un objetivo (desde la gestión de objetivos de la vista
// general) y luego despierta al planner para que la ronda siguiente detalle qué objetivo se quitó. El evento
// sobrevive a una ronda en estado final que retorna antes de tiempo (el vaciado ocurre después de la compuerta).
func (t *Task) NotifyGoalDeleted(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "goal_deleted", Detail: text})
	t.trigMu.Unlock()
	t.Notify()
}

// NotifyGoalEdited registra que la persona editó un objetivo (desde la gestión de objetivos de la vista
// general) y luego despierta al planner para que la ronda siguiente detalle el cambio anterior→nuevo. El evento
// sobrevive a una ronda en estado final que retorna antes de tiempo (el vaciado ocurre después de la compuerta).
func (t *Task) NotifyGoalEdited(oldText, newText string) {
	oldText, newText = strings.TrimSpace(oldText), strings.TrimSpace(newText)
	if newText == "" {
		return
	}
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "goal_edited", OldGoal: oldText, NewGoal: newText})
	t.trigMu.Unlock()
	t.Notify()
}

// NotifyCancelled registra que la persona eliminó intentID (reason = motivo de la eliminación) y luego despierta
// al planner para que la ronda siguiente detalle qué intención se quitó y por qué.
// summary es el texto de la intención capturado antes de borrarla; hace falta para el borrado físico, en el que
// el nodo ya no existe cuando el planner lee el disparador. Se aplica tanto al borrado lógico (state='deleted')
// como al físico (en cascada).
func (t *Task) NotifyCancelled(intentID int64, summary, reason string) {
	if intentID > 0 {
		t.trigMu.Lock()
		t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "cancelled", IntentID: intentID, Summary: summary, Detail: reason})
		t.trigMu.Unlock()
	}
	t.Notify()
}

// drainTriggers devuelve y limpia los eventos disparadores acumulados desde la última ronda.
func (t *Task) drainTriggers() []agent.TriggerEvent {
	t.trigMu.Lock()
	defer t.trigMu.Unlock()
	ev := t.pendingTriggers
	t.pendingTriggers = nil
	return ev
}

// requeueTriggers devuelve a su lugar los eventos de una ronda que no se completó, delante de los que llegaron
// mientras tanto. No despierta al planner: quien llama decide cuándo reintentar.
func (t *Task) requeueTriggers(ev []agent.TriggerEvent) {
	if len(ev) == 0 {
		return
	}
	t.trigMu.Lock()
	defer t.trigMu.Unlock()
	t.pendingTriggers = append(append([]agent.TriggerEvent{}, ev...), t.pendingTriggers...)
}
