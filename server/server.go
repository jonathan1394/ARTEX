package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/llmpool"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/traffic"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// BuildVersion es la versión de la aplicación backend, inyectada desde cmd/artex al iniciar (que a su
// vez la obtiene de -ldflags "-X main.version=<tag>").
// El valor predeterminado es "dev" en compilaciones locales. Se expone al frontend mediante GET
// /api/health.
var BuildVersion = "dev"

// Server expone el backend de ARTEX mediante una API HTTP JSON para el frontend de shadcn/ui.
type Server struct {
	m      *Manager
	engine *Engine
	ctx    context.Context

	skillDir string // directorio raíz de los subdirectorios de skills
	jwtKey   []byte // clave de firma HS256 cargada desde dataDir/jwt.key o generada ahí

	// concMu serializa las decisiones sobre el límite de concurrencia (admisión + reconciliación) para que
	// un tick del scheduler y un cambio de ajustes o una creación de tarea por HTTP no puedan contar los
	// lugares libres sobre la misma instantánea y promover más tareas que las permitidas.
	concMu sync.Mutex

	cfgMu     sync.Mutex
	chatAgent *agent.ChatAgent // ejecutor conversacional de la página de chat; nil sin LLM
	// llmProv es el proveedor global con todos sus decoradores (grabador + cadena de conmutación por error)
	// que instala applyLLM. Los enrutadores de tareas lo usan después de que se borra una cadena explícita.
	llmProv   llm.Provider
	llmDirect llm.Provider // proveedor global concreto, antes de cualquier pool de conmutación por error
	llmCfg    agent.Config // configuración actual del LLM (la clave no se expone)
	llmOn     bool
	llmProf   string // nombre del perfil de LLM activo (para etiquetar en llmrec)

	// chatBusy protege la ejecución del agente principal de cada tarea: el manejador de chat lanza el
	// agente sobre el ctx de fondo del servidor (no el de la solicitud) y responde de inmediato, así que
	// recargar la página o agotar el tiempo límite de un proxy no puede abortar una ejecución en curso.
	// Este mapa serializa los turnos por tarea (una sola ejecución del agente principal a la vez por
	// tarea), para que mensajes simultáneos no corrompan la transcripción compartida exp<id>-main.
	chatMu   sync.Mutex
	chatBusy map[string]bool
	// chatCancel guarda la función de cancelación de cada ejecución de conversación en curso (con clave
	// convBusyKey), para que una detención manual pueda abortar SOLO la ejecución del agente de esa sesión.
	// Se asigna y se limpia junto con chatBusy bajo chatMu. Abortar una ejecución NO toca la cola de
	// disparos P3: la goroutine que la vacía simplemente pasa al siguiente disparo encolado.
	chatCancel map[string]context.CancelCauseFunc

	// triggerQ almacena los disparos P3 POR AGENTE. Una "bomba" por agente lanza ejecuciones hasta un
	// límite de concurrencia derivado de la estrategia del agente: serial → límite 1 (+ fusión opcional);
	// parallel → límite = trigger_max_parallel (0=∞), sin fusión. triggerActive cuenta las ejecuciones en
	// curso por agente (reemplaza un indicador booleano de vaciado); al terminar una ejecución se
	// decrementa y se vuelve a bombear para ocupar el lugar liberado. triggerCfg guarda en caché la última
	// estrategia leída del agente, así la bomba nunca consulta la base de datos mientras retiene queueMu.
	// Los agentes distintos siempre se ejecutan en paralelo. La cola está en memoria (igual que chatBusy);
	// un reinicio descarta los disparos pendientes y el scheduler vuelve a dispararlos desde las marcas de
	// agua en el siguiente tick.
	queueMu       sync.Mutex
	triggerQ      map[string][]triggeredRun
	triggerActive map[string]int
	triggerCfg    map[string]triggerBehavior

	// profChatAgents guarda en caché un ChatAgent por perfil (página de chat), con el id del perfil como
	// clave. Se construye de forma diferida en el primer uso y se invalida cuando se guarda/activa/elimina
	// cualquier perfil, para que las ediciones surtan efecto.
	profMu         sync.Mutex
	profChatAgents map[int64]*agent.ChatAgent // caché de ChatAgent por perfil (página de chat)

	// provByProfile guarda en caché UN proveedor por id de perfil de LLM, para que todos los agentes
	// asignados o fijados al mismo perfil compartan una sola instancia de proveedor y, por lo tanto, un
	// solo limitador de velocidad. applyLLM también resuelve el perfil global activo persistido a través de
	// esta caché, así que el respaldo global y las cadenas de las tareas no duplican por accidente la tasa
	// de solicitudes configurada. Se vacía al editar perfiles y luego la vuelve a llenar la reaplicación
	// del perfil activo.
	provCacheMu   sync.Mutex
	provByProfile map[int64]*provEntry
	provCacheGen  uint64

	// llmHealth es el estado del cortacircuitos, común a todo el proceso, para la conmutación por error de
	// LLM (rotación).
	// Vive deliberadamente FUERA de las cachés de proveedores: reconstruir la cadena (guardar un perfil no
	// relacionado, cambiar un ajuste) no debe borrar lo aprendido sobre qué backends se quedaron sin saldo
	// o están en su límite de velocidad.
	llmHealth *llmpool.Registry

	// Las cadenas explícitas de las tareas usan un único proveedor dinámico por tarea, compartido por los
	// objetivos, el planner, los workers y el agente principal. Los paquetes son estables; en ejecución
	// leen el perfil actual persistido en cada nueva llamada al LLM.
	taskAgentMu sync.Mutex
	taskAgents  map[string]*taskAgentBundle

	// El archivado en frío de tareas pasa por un único worker FIFO persistente. El canal de aviso con búfer
	// agrupa las ráfagas de encolado; la base de datos sigue siendo la fuente de verdad.
	archiveWake chan struct{}
	archiveWG   sync.WaitGroup
	side        *sideQuestionState
}

// provEntry es un proveedor en caché + su configuración para un id de perfil de LLM.
type provEntry struct {
	prov llm.Provider
	cfg  agent.Config
}

// triggeredRun es un disparo P3 encolado que espera el turno de su agente.
// taskID + mergeable permiten que quien vacía la cola fusione varios disparos por evento
// (hallazgo/objetivo) de la MISMA tarea en una sola conversación antes de que inicie (los disparos por
// intervalo no se fusionan).
type triggeredRun struct {
	agentKey  string
	title     string
	message   string // cuerpo del evento (texto del disparo + herramienta/entrada/resultado, etc.); no incluye el encabezado con descripción/objetivo de la tarea
	taskID    int64  // tarea de origen de los disparadores de hallazgo/objetivo; 0 para intervalo/ninguno
	taskDesc  string // descripción de la tarea (a nivel de tarea, igual para la misma tarea); al fusionar se muestra una sola vez
	taskGoal  string // objetivo de la tarea (a nivel de tarea, igual para la misma tarea); al fusionar se muestra una sola vez
	mergeable bool   // true para disparadores por evento de hallazgo/objetivo (se fusionan por taskID)
}

func New(ctx context.Context, m *Manager, skillDir string, dataDir string, keyDir string) *Server {
	key, err := loadOrCreateJWTKey(keyDir, dataDir)
	if err != nil {
		log.Fatalf("[auth] JWT key: %v", err)
	}
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx, skillDir: skillDir, jwtKey: key, chatBusy: map[string]bool{},
		chatCancel: map[string]context.CancelCauseFunc{}, triggerQ: map[string][]triggeredRun{},
		triggerActive: map[string]int{}, triggerCfg: map[string]triggerBehavior{},
		profChatAgents: map[int64]*agent.ChatAgent{},
		provByProfile:  map[int64]*provEntry{}, llmHealth: newLLMHealthRegistry(m.pg),
		taskAgents: map[string]*taskAgentBundle{}, archiveWake: make(chan struct{}, 1)}
	s.initSideQuestions()
	// El umbral y el enfriamiento del cortacircuitos son parámetros muy consultados en la ruta de fallos:
	// al iniciar se envía una vez la política global de reintentos al Registry y después se vuelve a enviar
	// cada vez que se guarda la política (saveLLMRetryPolicy).
	s.applyRetryPolicy()
	// Cada tarea usa un enrutador de tarea estable. Si la cadena explícita está vacía, ese enrutador la
	// resuelve con las asignaciones de los agentes y después con el proveedor global, así que agregar una
	// primera cadena a una tarea en ejecución surte efecto en su siguiente llamada al LLM.
	s.engine.SetAuthoritativeAgentResolver(func(t *Task) (*agent.Planner, *agent.Worker) {
		if !s.taskRuntimeAvailable(t, "planner", "worker") {
			return nil, nil
		}
		b := s.agentsForTask(t)
		return b.pl, b.wk
	})
	// Disponibilidad global (Ready()/llm_configured): hay un proveedor de LLM global activo instalado. Que
	// una tarea concreta pueda ejecutarse es aparte (ReadyFor → el resolutor de arriba).
	s.engine.SetReadiness(func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()
		return s.llmOn
	})
	// Conecta con los agentes las plantillas de prompt guardadas en la base de datos (plan de la nueva
	// versión, §3.3 / §5a). Sin una fila que los reemplace, los agentes conservan sus valores integrados:
	// el comportamiento no cambia.
	if m.pg != nil {
		agent.PromptOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil {
				return "", false
			}
			t, err := m.pg.CurrentPrompt(a.ID)
			if err != nil || t == "" {
				return "", false
			}
			return t, true
		}
		// Conecta los prompts de cierre (liquidación) guardados en la base de datos. Columna vacía → valor
		// integrado.
		agent.WrapupOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.WrapupPrompt == "" {
				return "", false
			}
			return a.WrapupPrompt, true
		}
		// Conecta los presupuestos de turnos de cierre guardados en la base de datos. 0 o ausente → valor
		// integrado de cada agente.
		agent.WrapupMaxTurnsOverride = func(key string) (int, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.WrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.WrapupMaxTurns, true
		}
		// Conecta el prompt y los turnos de cierre por TIEMPO LÍMITE DE TAREA guardados en la base de datos
		// (worker/planner). Vacío/0 → valor predeterminado.
		agent.WrapupTaskTimeoutOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.TaskTimeoutWrapupPrompt == "" {
				return "", false
			}
			return a.TaskTimeoutWrapupPrompt, true
		}
		agent.WrapupTaskTimeoutTurnsOverride = func(key string) (int, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.TaskTimeoutWrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.TaskTimeoutWrapupMaxTurns, true
		}
		wireAgentAugment(m.pg, s.skillDir, s.hostTools) // incorpora al conjunto de herramientas del agente los skills/MCP visibles + las herramientas host de tráfico/orquestación
		domainReg := buildDomainReg(m.Assets())
		wireTools(m.pg, domainReg) // tabla de herramientas integradas: filtra por agente + reemplaza descripción/schema + inyecta valores predeterminados
		seedPrompts(m.pg)          // siembra en agent_prompts el texto de los prompts predeterminados de los agentes integrados (solo si está vacío)
		s.seedOrchestrationTools() // siembra en la tabla tools las herramientas P2 de orquestación entre tareas (asignables por agente)
		if err := s.seedFindingRetester(); err != nil {
			log.Printf("[retester] seed: %v", err)
		}
		go s.evidenceStore().RunGC(s.ctx)
		s.seedPythonInterpreter()     // herramientas de script personalizadas: al iniciar detecta el intérprete de python y lo guarda (solo si está vacío)
		go newScheduler(s).Run(s.ctx) // planificación de disparadores P3 (intervalo/hallazgo/evento de objetivo), solo para agentes personalizados
		// Motor de entrega de notificaciones de vulnerabilidades por mensajería. Va en paralelo al Scheduler
		// pero es independiente: la inmediatez que exigen las notificaciones (3s) difiere del ritmo de los
		// disparadores, y un fallo en uno no arrastra al otro: una notificación atascada no debe afectar la
		// activación de agentes.
		go newNotifier(s).Run(s.ctx)
		// Llena la caché de herramientas de cualquier MCP habilitado que aún no tenga una (en particular, el
		// MCP de navegador sembrado en la primera ejecución). Es asíncrono para no bloquear nunca el inicio.
		go s.discoverEmptyMCPsOnStartup()
		logSink.SetDB(ctx, m.pg) // restaura las últimas 100 filas de registro y habilita la persistencia asíncrona
	}
	// precedencia: configuración persistida en la base de datos > variables de entorno.
	if cfg, ok := s.loadLLMConfig(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] saved LLM config init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from DB: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else if cfg, ok := agent.FromEnv(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] env provider init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from env: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else {
		log.Printf("[engine] no LLM provider configured — engine idle until set via /api/llm or env")
	}
	s.restoreTaskRuntimes()
	go s.reconcileConcurrency()
	s.startTaskArchiveWorker()
	s.wireInterceptReviewer() // aprobación de respaldo por LLM: los comandos que no coinciden con ninguna regla de intercepción los decide el modelo
	return s
}

// El plazo y los bucles de workers restaurados deben heredar el mismo contexto que las tareas nuevas,
// incluido el publicador de puntos de control de preguntas laterales instalado durante el inicio.
func (s *Server) restoreTaskRuntimes() {
	m := s.m
	// recarga las tareas persistidas en disco para que la lista sobreviva a un reinicio, y restaura el
	// estado de pausa persistido (una tarea pausada antes del reinicio sigue pausada).
	for _, t := range m.LoadExisting() {
		lifecycle := t.lifecycleSnapshot()
		// limpia las intenciones que quedaron en 'running' por una caída o reinicio anterior (ningún worker
		// vivo las posee) para que se vuelvan a tomar en lugar de quedar girando para siempre en la interfaz.
		if n, _ := t.Store.ResetRunningIntents(); n > 0 {
			log.Printf("[engine] task %s: %d intenciones que quedaron en running vuelven a open", t.ID, n)
		}
		if lifecycle.Paused {
			s.engine.Pause(t.ID, agent.AbortPausedOnReload)
		}
		// Tiempo límite a nivel de tarea: inicia un coordinador de deadline para cada tarea no terminal que
		// tenga timeout, independiente del bucle de planner/worker; así una tarea inactiva también puede
		// cerrarse al vencer el plazo después de un reinicio (si el deadline ya pasó, entra de inmediato en la
		// secuencia de cierre).
		if !isTerminalStatus(lifecycle.Status) {
			s.engine.startDeadlineCoordinator(s.ctx, t)
		}
	}
	// Restaura todas las tareas que ya habían sido admitidas antes del apagado. Iniciar solo la tarea
	// activa de la interfaz dejaba a las demás tareas no encoladas contando como ocupantes de la
	// concurrencia sin bucles vivos, lo que podía bloquear de forma permanente la cola FIFO persistente.
	// Los bucles pausados quedan inactivos; las tareas en cola se admiten más abajo a medida que haya
	// lugares.
	for _, t := range m.List() {
		lifecycle := t.lifecycleSnapshot()
		if !lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			s.engine.Run(s.ctx, t)
		}
	}
}

// agentMaxTurns devuelve el max_turns configurado para una clave de agente (0 = sin límite, que también
// es el respaldo cuando no hay base de datos o no hay fila).
func (s *Server) agentMaxTurns(key string) int {
	if s.m.pg == nil {
		return 0
	}
	a, err := s.m.pg.GetAgentByKey(key)
	if err != nil || a == nil {
		return 0
	}
	return a.MaxTurns
}

// agentRunSeconds devuelve el presupuesto de ejecución configurado en tiempo real (segundos) para una
// clave de agente (0 = sin límite; respaldo de 1200 cuando no hay base de datos o no hay fila, igual
// que el schema).
func (s *Server) agentRunSeconds(key string) int {
	if s.m.pg == nil {
		return 1200
	}
	a, err := s.m.pg.GetAgentByKey(key)
	if err != nil || a == nil {
		return 1200
	}
	return a.RunSecs
}

// loadLLMConfig lee de PG el perfil de LLM activo (llm_profiles).
func (s *Server) loadLLMConfig() (agent.Config, bool) {
	p, err := s.m.pg.ActiveProfile()
	if err != nil || p == nil {
		return agent.Config{}, false
	}
	cfg := agent.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = p.RatePerSecond, p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens, cfg.MaxTokensField = p.MaxTokens, p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	s.applyProfileRetry(&cfg, p)
	if cfg.APIKey == "" {
		return cfg, false
	}
	s.cfgMu.Lock()
	s.llmProf = p.Name
	s.cfgMu.Unlock()
	return cfg, true
}

// saveLLMConfig persiste la configuración del LLM en PG como el perfil "default" activo.
func (s *Server) saveLLMConfig(cfg agent.Config) error {
	// cfg.Provider() ya devuelve una de las tres cadenas de formato válidas (anthropic / openai /
	// openai-responses), que coinciden con la restricción CHECK de la base de datos.
	format := cfg.Provider()
	var id int64
	// El cuerpo de la solicitud de este endpoint legacy no incluye los parámetros de rotación,
	// envío/recepción ni límite de salida, así que se devuelven tal cual los valores ya guardados en la
	// base de datos; de lo contrario, cada guardado restablecería a cero sin avisar priority, pool_exclude,
	// streaming y el límite de salida (max_tokens / max_tokens_field) del perfil.
	var priority int
	var poolExclude bool
	streaming := true // en bases antiguas o registros nuevos, streaming de forma predeterminada
	var maxTokens int
	var maxTokensField string
	var sessionHeaderKey string
	var retry db.RetryOverride
	if profs, _ := s.m.pg.ListProfiles(); profs != nil {
		for _, p := range profs {
			if p.Name == "default" {
				id, priority, poolExclude, streaming = p.ID, p.Priority, p.PoolExclude, p.Streaming
				maxTokens, maxTokensField = p.MaxTokens, p.MaxTokensField
				sessionHeaderKey = p.SessionHeaderKey
				retry = p.Retry
				break
			}
		}
	}
	newID, err := s.m.pg.SaveProfile(&db.LLMProfile{
		ID: id, Name: "default", Format: format, Model: cfg.Model, BaseURL: cfg.BaseURL, Proxy: cfg.Proxy,
		APIKey: cfg.APIKey, RatePerSecond: cfg.RatePerSecond, RatePerMinute: cfg.RatePerMinute,
		ContextWindowK: cfg.ContextWindowK, ThinkingType: cfg.ThinkingType, ReasoningEffort: cfg.ReasoningEffort, IsDefault: true,
		Priority: priority, PoolExclude: poolExclude, Streaming: streaming,
		MaxTokens: maxTokens, MaxTokensField: maxTokensField, SessionHeaderKey: sessionHeaderKey,
		Retry: retry,
	})
	if err != nil {
		return err
	}
	return s.m.pg.SetActiveProfile(newID)
}

// reapplyActiveProfile recarga el motor en caliente desde el perfil activo de la base de datos, para
// que guardar o activar un perfil surta efecto sin reiniciar. Es de mejor esfuerzo: si falla, lo
// registra y deja intacto el motor en ejecución.
func (s *Server) reapplyActiveProfile() {
	cfg, ok := s.loadLLMConfig()
	if !ok {
		return
	}
	if err := s.applyLLM(cfg); err != nil {
		log.Printf("[engine] reapply active profile failed: %v", err)
		return
	}
	log.Printf("[engine] LLM reapplied from active profile: %s / %s", cfg.Provider(), cfg.Model)
}

// webSearchFor condiciona las opciones globales de búsqueda web (backend/clave) al indicador web_search
// propio de cada agente: el backend y la clave vienen de la configuración global, y cada agente decide
// si la activa o no.
func (s *Server) webSearchFor(key string) agent.WebSearchOpts {
	o := s.m.WebSearchOpts()
	if a, err := s.m.pg.GetAgentByKey(key); err != nil || a == nil || !a.WebSearch {
		o.Enabled = false
	}
	return o
}

// nonStreamingResolver devuelve un resolutor que captura la elección de streaming de un perfil.
// Los agentes lo leen en cada ejecución; un cambio de perfil reconstruye los agentes (applyLLM), así
// que el valor capturado siempre es el vigente para esta construcción.
func nonStreamingResolver(cfg agent.Config) func() bool {
	nonStreaming := !cfg.Stream
	return func() bool { return nonStreaming }
}

// maxTokensResolver es el equivalente de nonStreamingResolver para el límite de salida por respuesta.
func maxTokensResolver(cfg agent.Config) func() int {
	maxTokens := cfg.MaxTokens
	return func() int { return maxTokens }
}

// applyLLM construye (o reconstruye) el planner/worker/agente principal a partir de cfg y los instala
// en el motor en ejecución como el par GLOBAL activo. Es seguro llamarlo en ejecución (la interfaz
// configura el LLM).
func (s *Server) applyLLM(cfg agent.Config) error {
	var prov llm.Provider
	// Un perfil activo persistido debe usar el mismo proveedor en caché que las cadenas de tareas y las
	// asignaciones de agentes; de lo contrario, cada ruta tendría su propio limitador de velocidad.
	if active, _ := s.m.pg.ActiveProfile(); active != nil {
		if activeCfg, ok := s.loadProfileConfig(active.ID); ok && activeCfg == cfg {
			prov, _, _ = s.providerForProfile(active.ID)
		}
	}
	if prov == nil {
		var err error
		prov, err = cfg.NewProvider()
		if err != nil {
			return err
		}
		// Las configuraciones no persistidas o de variables de entorno no tienen clave de caché de perfil.
		s.cfgMu.Lock()
		profName := s.llmProf
		s.cfgMu.Unlock()
		prov = llmrec.Wrap(prov, s.m.PG(), cfg.Model, profName, cfg.ThinkingType, cfg.ReasoningEffort, s.m.LLMRecordEnabled)
		prov = bindSideProvider(prov, cfg, 0, profName)
	}
	s.cfgMu.Lock()
	s.llmDirect = prov
	s.cfgMu.Unlock()
	// Rotación de LLM (desactivada de forma predeterminada): envuelve la configuración activa en una cadena
	// de conmutación por error que pasa sola a la siguiente cuando la actual no está disponible.
	// Solo afecta a esta ruta, la que «usa la configuración global activa»: lo asignado a un agente o
	// fijado en una tarea pasa por providerForProfile y de forma predeterminada sigue usando esa
	// configuración en exclusiva (ver poolForBinding). Si está desactivada o no hay alternativas, devuelve
	// el proveedor original y el comportamiento no cambia.
	if act, err := s.m.pg.ActiveProfile(); err == nil && act != nil {
		prov = s.poolForActive(act.ID, prov, cfg)
	}
	// No hay un par planner/worker global: cada tarea se ejecuta con su propio par enrutado por tarea
	// (agentsForTask), resuelto mediante el resolutor autoritativo del motor. La disponibilidad global
	// (Ready()/llm_configured) se informa desde s.llmOn, que se asigna más abajo.

	tx := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	win := cfg.CompactionWindow()
	// chat sigue siendo el respaldo GLOBAL, ya que un solo ChatAgent atiende muchas claves de agente; su
	// asignación por agente se resuelve en el momento de Chat (runConversationSync → chatAgentForProfile).
	// El agente principal no tiene instancia global: cada tarea construye la suya con agentsForTask
	// (enrutada por tarea), así que aquí no se construye nada para él.
	s.cfgMu.Lock()
	// El agente de chat atiende MUCHOS agentes personalizados por clave → guarda las opciones GLOBALES
	// (backend/clave) y condiciona Enabled según el agente de cada conversación en el momento de Chat. Las
	// conversaciones siempre usan la configuración activa.
	s.chatAgent = agent.NewChatAgent(prov, cfg.Model, s.m.dir, tx, win) // ejecutor de la página de chat
	s.chatAgent.SetProxy(s.m.ProxyAddr(), s.m.ProxyCACert())
	s.chatAgent.SetWebSearch(s.m.WebSearchOpts())
	s.chatAgent.SetGuard(s.chatGuard())
	s.chatAgent.SetNonStreaming(nonStreamingResolver(cfg))
	s.chatAgent.SetMaxTokens(maxTokensResolver(cfg))
	s.chatAgent.SetNoaEnabled(s.m.NoaCompactionEnabled) // función experimental: compactación de contexto noa (se lee en cada ejecución)
	s.llmProv = prov
	s.llmCfg = cfg
	s.llmOn = true
	s.cfgMu.Unlock()
	s.invalidateTaskAgents()

	// despierta la tarea activa para que una tarea creada en inactividad empiece a explorar.
	if t := s.m.ActiveTask(); t != nil {
		t.Notify()
	}
	return nil
}

// loadProfileConfig construye un agent.Config a partir de un id de perfil específico (con su clave).
// ok=false cuando el perfil no existe o no tiene clave de API.
func (s *Server) loadProfileConfig(id int64) (agent.Config, bool) {
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return agent.Config{}, false
	}
	cfg := agent.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = p.RatePerSecond, p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens, cfg.MaxTokensField = p.MaxTokens, p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	s.applyProfileRetry(&cfg, p)
	if cfg.APIKey == "" {
		return cfg, false
	}
	return cfg, true
}

// effectiveProfileForAgent resuelve el id del perfil de LLM con el que debe ejecutarse un agente, por
// precedencia: asignación del agente (agents.llm_profile_id) → fijación (tarea/conversación) → nil
// (quien llama recurre al perfil global activo). No puede haber una asignación a un perfil eliminado
// (FK ON DELETE SET NULL); una que sea inválida por otra razón la descarta después loadProfileConfig,
// lo que permite que quien llama use el respaldo.
func (s *Server) effectiveProfileForAgent(agentKey string, pinID *int64) *int64 {
	if s.m.pg != nil && agentKey != "" {
		if a, _ := s.m.pg.GetAgentByKey(agentKey); a != nil && a.LLMProfileID != nil {
			return a.LLMProfileID
		}
	}
	return pinID
}

// resolveChatAgent elige el ChatAgent de una conversación: primero la asignación propia del agente o el
// perfil elegido para esta conversación, y la configuración global activa solo como respaldo. Tanto la
// verificación previa al envío como el ejecutor en segundo plano DEBEN usar esto: resolverlo de forma
// distinta en las dos rutas es la razón por la que una conversación que había elegido un perfil válido
// terminaba rechazada con "LLM no configurado" cuando no había una configuración global activa.
func (s *Server) resolveChatAgent(c *db.Conversation) *agent.ChatAgent {
	ca := s.chatAgentRef()
	if eff := s.effectiveProfileForAgent(c.AgentKey, c.LLMProfileID); eff != nil {
		if pa := s.chatAgentForProfile(*eff); pa != nil {
			ca = pa
		}
	}
	return ca
}

// chatUnavailableReason explica por qué no se pudo resolver ningún ChatAgent, para que el usuario sepa
// si debe agregar una configuración, activar una o elegir una para esta conversación, en lugar de un
// simple "no configurado" que oculta cuál de esos casos es.
func (s *Server) chatUnavailableReason() string {
	if s.m.pg != nil {
		if profiles, err := s.m.pg.ListProfiles(); err == nil && len(profiles) == 0 {
			return "Todavía no hay un LLM configurado: agrega una configuración en Sistema → Configuración de LLM"
		}
		if active, err := s.m.pg.ActiveProfile(); err == nil && active == nil {
			return "No hay una configuración de LLM activa: activa una en Sistema → Configuración de LLM o asigna una a esta conversación"
		}
	}
	return "El LLM no está listo y no se puede conversar: revisa en Sistema → Configuración de LLM que haya una configuración disponible y activa"
}

// providerForProfile devuelve un proveedor+cfg en caché para un id de perfil, de modo que todos los
// agentes asignados o fijados al mismo perfil comparten una instancia de proveedor (un solo limitador
// de velocidad).
// ok=false cuando el perfil no existe o es inválido → quien llama recurre al par global.
func (s *Server) providerForProfile(id int64) (llm.Provider, agent.Config, bool) {
	s.provCacheMu.Lock()
	if e := s.provByProfile[id]; e != nil {
		s.provCacheMu.Unlock()
		return e.prov, e.cfg, true
	}
	generation := s.provCacheGen
	s.provCacheMu.Unlock()
	cfg, ok := s.loadProfileConfig(id)
	if !ok {
		return nil, agent.Config{}, false
	}
	prov, err := cfg.NewProvider()
	if err != nil {
		log.Printf("[engine] build provider for LLM profile %d failed: %v", id, err)
		return nil, agent.Config{}, false
	}
	// Se envuelve con el grabador, etiquetado con el nombre de este perfil.
	if p, _ := s.m.pg.ProfileByID(id); p != nil {
		prov = llmrec.Wrap(prov, s.m.PG(), cfg.Model, p.Name, cfg.ThinkingType, cfg.ReasoningEffort, s.m.LLMRecordEnabled)
		prov = bindSideProvider(prov, cfg, id, p.Name)
	}
	s.provCacheMu.Lock()
	if generation != s.provCacheGen {
		s.provCacheMu.Unlock()
		return s.providerForProfile(id)
	}
	if e := s.provByProfile[id]; e != nil { // perdió la condición de carrera → conserva el ganador
		prov, cfg = e.prov, e.cfg
	} else {
		s.provByProfile[id] = &provEntry{prov: prov, cfg: cfg}
		log.Printf("[engine] built provider for LLM profile %d (%s / %s)", id, cfg.Provider(), cfg.Model)
	}
	s.provCacheMu.Unlock()
	return prov, cfg, true
}

// chatAgentForProfile devuelve un ChatAgent construido a partir de un perfil de LLM específico, en
// caché por id de perfil. Devuelve nil si el perfil no existe o no tiene clave de API.
func (s *Server) chatAgentForProfile(id int64) *agent.ChatAgent {
	s.profMu.Lock()
	cached := s.profChatAgents[id]
	s.profMu.Unlock()
	if cached != nil {
		return cached
	}
	prov, cfg, ok := s.providerForProfile(id)
	if !ok {
		return nil
	}
	tx := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	ca := agent.NewChatAgent(s.poolForBinding(id, prov, cfg), cfg.Model, s.m.dir, tx, cfg.CompactionWindow())
	ca.SetProxy(s.m.ProxyAddr(), s.m.ProxyCACert())
	ca.SetWebSearch(s.m.WebSearchOpts())
	ca.SetGuard(s.chatGuard())
	ca.SetNonStreaming(nonStreamingResolver(cfg))
	ca.SetMaxTokens(maxTokensResolver(cfg))
	ca.SetNoaEnabled(s.m.NoaCompactionEnabled) // función experimental: compactación de contexto noa (se lee en cada ejecución)
	s.profMu.Lock()
	if ex := s.profChatAgents[id]; ex != nil { // perdió la condición de carrera → conserva el ganador
		ca = ex
	} else {
		s.profChatAgents[id] = ca
	}
	s.profMu.Unlock()
	return ca
}

// invalidateProfileAgents descarta las cachés de ChatAgent y de proveedores por perfil, para que
// guardar/activar/eliminar un perfil, o cambiar la asignación de un agente, reconstruya los agentes de
// las tareas fijadas (y vuelva a resolver el modelo asignado a cada agente) en su siguiente ronda.
func (s *Server) invalidateProfileAgents() {
	s.profMu.Lock()
	s.profChatAgents = map[int64]*agent.ChatAgent{}
	s.profMu.Unlock()
	s.provCacheMu.Lock()
	s.provCacheGen++
	s.provByProfile = map[int64]*provEntry{}
	s.provCacheMu.Unlock()
	s.invalidateTaskAgents()
}

func (s *Server) chatAgentRef() *agent.ChatAgent {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.chatAgent
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerSideRoutes(mux)

	// Rutas de autenticación: exentas de la verificación JWT (se maneja en requireAuth)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/init", s.authInit)
	mux.HandleFunc("POST /api/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/auth/change-password", s.authChangePassword)

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/logs", s.getLogs)
	mux.HandleFunc("GET /api/logs/history", s.getLogsHistory)
	mux.HandleFunc("GET /api/logs/stream", s.streamLogs)

	// Actualización con un clic desde la página. Usa la autenticación JWT predeterminada (auth.go solo deja
	// pasar /api/auth/* y /api/health), así que estos endpoints que modifican el propio programa exigen
	// iniciar sesión por naturaleza.
	mux.HandleFunc("GET /api/update/check", s.updateCheck)
	mux.HandleFunc("POST /api/update/apply", s.updateApply)
	mux.HandleFunc("POST /api/update/rollback", s.updateRollback)
	mux.HandleFunc("GET /api/update/stream", s.updateStream)

	mux.HandleFunc("GET /api/tasks", s.listTasks)
	mux.HandleFunc("POST /api/tasks", s.createTask)
	mux.HandleFunc("GET /api/task-categories", s.pgListTaskCategories)
	mux.HandleFunc("POST /api/task-categories", s.pgCreateTaskCategory)
	mux.HandleFunc("PATCH /api/task-categories/{id}", s.pgRenameTaskCategory)
	mux.HandleFunc("DELETE /api/task-categories/{id}", s.pgDeleteTaskCategory)
	mux.HandleFunc("POST /api/tasks/category/batch", s.updateTasksCategoryBatch)
	mux.HandleFunc("GET /api/task-templates", s.pgListTaskTemplates)
	mux.HandleFunc("POST /api/task-templates", s.pgCreateTaskTemplate)
	mux.HandleFunc("PATCH /api/task-templates/{id}", s.pgUpdateTaskTemplate)
	mux.HandleFunc("DELETE /api/task-templates/{id}", s.pgDeleteTaskTemplate)
	mux.HandleFunc("GET /api/tasks/{id}", s.getTask)
	mux.HandleFunc("PATCH /api/tasks/{id}", s.updateTaskMetadata)
	mux.HandleFunc("PATCH /api/tasks/{id}/category", s.updateTaskCategory)
	// Reglas de intercepción/permiso de activos a nivel de tarea
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", s.taskInterceptListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", s.taskInterceptCreateRule)
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", s.taskInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", s.taskInterceptDeleteRule)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", s.taskInterceptToggleRule)
	mux.HandleFunc("POST /api/tasks/control/batch", s.controlTasksBatch)
	mux.HandleFunc("GET /api/task-archives", s.listTaskArchives)
	mux.HandleFunc("GET /api/task-archives/{id}", s.getTaskArchive)
	mux.HandleFunc("POST /api/tasks/{id}/archive", s.queueTaskArchive)
	mux.HandleFunc("POST /api/tasks/archive/batch", s.queueTaskArchivesBatch)
	mux.HandleFunc("POST /api/task-archives/{id}/restore", s.queueTaskArchiveRestore)
	mux.HandleFunc("POST /api/task-archives/restore/batch", s.restoreTaskArchivesBatch)
	mux.HandleFunc("DELETE /api/task-archives/{id}", s.queueTaskArchiveDelete)
	mux.HandleFunc("POST /api/task-archives/delete/batch", s.deleteTaskArchivesBatch)
	mux.HandleFunc("GET /api/tasks/{id}/coverage", s.taskCoverage)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", s.taskCoverageGraph)
	mux.HandleFunc("GET /api/tasks/{id}/asset-refs", s.taskAssetRefs)
	mux.HandleFunc("POST /api/tasks/{id}/assets", s.attachTaskAssets)
	mux.HandleFunc("DELETE /api/tasks/{id}/assets/{assetID}", s.detachTaskAsset)
	mux.HandleFunc("GET /api/tasks/{id}/intent-assets", s.taskIntentAssets)

	// Administrador de archivos del espacio de trabajo (sobre workDir)
	mux.HandleFunc("GET /api/workspace/list", s.wsList)
	mux.HandleFunc("GET /api/workspace/read", s.wsRead)
	mux.HandleFunc("POST /api/workspace/write", s.wsWrite)
	mux.HandleFunc("POST /api/workspace/mkdir", s.wsMkdir)
	mux.HandleFunc("DELETE /api/workspace/delete", s.wsDelete)
	mux.HandleFunc("GET /api/workspace/download", s.wsDownload)
	mux.HandleFunc("POST /api/workspace/upload", s.wsUpload)
	mux.HandleFunc("GET /api/tasks/{id}/scope", s.taskScopeList)
	mux.HandleFunc("POST /api/tasks/{id}/scope", s.taskScopeAdd)
	mux.HandleFunc("DELETE /api/tasks/{id}/scope/{sid}", s.taskScopeDelete)
	mux.HandleFunc("GET /api/tasks/{id}/goals", s.listGoals)                       // gestión de objetivos: lista todos los objetivos de esta tarea
	mux.HandleFunc("POST /api/tasks/{id}/goals", s.addGoal)                        // gestión de objetivos: agrega un objetivo manualmente (reactiva la tarea)
	mux.HandleFunc("PATCH /api/tasks/{id}/goals/{gid}", s.editGoal)                // gestión de objetivos: modifica un objetivo (reactiva la tarea)
	mux.HandleFunc("DELETE /api/tasks/{id}/goals/{gid}", s.deleteGoal)             // gestión de objetivos: borrado físico de un objetivo (no reactiva)
	mux.HandleFunc("GET /api/tasks/{id}/constraints", s.listConstraints)           // gestión de restricciones: lista las restricciones de operación de esta tarea
	mux.HandleFunc("POST /api/tasks/{id}/constraints", s.addConstraint)            // gestión de restricciones: agrega una restricción (sin avisar al planner)
	mux.HandleFunc("PATCH /api/tasks/{id}/constraints/{cid}", s.editConstraint)    // gestión de restricciones: modifica una restricción
	mux.HandleFunc("DELETE /api/tasks/{id}/constraints/{cid}", s.deleteConstraint) // gestión de restricciones: elimina una restricción
	mux.HandleFunc("POST /api/tasks/{id}/control", s.control)
	mux.HandleFunc("PUT /api/tasks/{id}/llm", s.updateTaskLLMProfiles)
	mux.HandleFunc("GET /api/tasks/{id}/llm/resolution", s.taskLLMResolutionHandler)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/control", s.controlIntent)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/messages", s.sendWorkerMessage)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/rerun", s.rerunIntent)    // vuelve a ejecutar una sola intención blocked/exhausted/stopped
	mux.HandleFunc("POST /api/tasks/{id}/intents/rerun-blocked", s.rerunBlocked) // vuelve a ejecutar en lote todas las intenciones blocked de esta tarea
	mux.HandleFunc("POST /api/active", s.setActive)

	mux.HandleFunc("GET /api/llm", s.getLLM)
	mux.HandleFunc("POST /api/llm", s.setLLM)
	mux.HandleFunc("POST /api/llm/test", s.testLLM)

	// sistema de activos
	mux.HandleFunc("GET /api/assets", s.listAssets)
	mux.HandleFunc("GET /api/assets/counts", s.assetCounts)
	mux.HandleFunc("POST /api/assets", s.insertAssets)
	mux.HandleFunc("DELETE /api/assets", s.deleteAssets)

	// sistema de empresas
	mux.HandleFunc("GET /api/companies", s.listCompanies)
	mux.HandleFunc("POST /api/companies", s.createCompany)
	mux.HandleFunc("GET /api/companies/{id}", s.getCompany)
	mux.HandleFunc("DELETE /api/companies/{id}", s.deleteCompany)
	mux.HandleFunc("POST /api/companies/{id}/scope", s.addCompanyScope)
	mux.HandleFunc("POST /api/companies/reattribute", s.reattribute)

	mux.HandleFunc("GET /api/exploration/frontier", s.frontier)
	mux.HandleFunc("GET /api/exploration/findings", s.findings)
	mux.HandleFunc("GET /api/exploration/findings/groups", s.findingGroups)
	mux.HandleFunc("GET /api/exploration/findings/asset-tree", s.findingAssetTree)
	mux.HandleFunc("GET /api/exploration/findings/stats", s.findingStats)
	mux.HandleFunc("GET /api/exploration/findings/export", s.findingsExport)
	s.registerFindingTraffic(mux)
	mux.HandleFunc("GET /api/exploration/findings/{id}", s.getFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/lineage", s.findingLineage)
	mux.HandleFunc("POST /api/exploration/findings/{id}/deepen", s.deepenFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/retests", s.listFindingRetests)
	mux.HandleFunc("GET /api/exploration/findings/retests/active", s.listActiveFindingRetests)
	mux.HandleFunc("POST /api/exploration/findings/{id}/retests", s.startFindingRetest)
	mux.HandleFunc("PATCH /api/exploration/findings/{id}", s.patchFinding)
	mux.HandleFunc("DELETE /api/exploration/findings/{id}", s.deleteFinding)
	mux.HandleFunc("GET /api/exploration/intents", s.intents)
	mux.HandleFunc("GET /api/exploration/graph", s.explorationGraph)
	mux.HandleFunc("GET /api/exploration/nodes", s.explorationNodes)
	mux.HandleFunc("GET /api/exploration/activity", s.activity)
	mux.HandleFunc("GET /api/exploration/activity/history", s.activityHistory)
	mux.HandleFunc("GET /api/exploration/main-sessions", s.mainSessions)
	mux.HandleFunc("POST /api/exploration/main-session/new", s.newMainSession)
	mux.HandleFunc("GET /api/exploration/activity/stream", s.streamActivity)
	mux.HandleFunc("GET /api/exploration/activity/{seq}", s.activityDetail)
	mux.HandleFunc("GET /api/exploration/tokens", s.tokenStats)
	mux.HandleFunc("GET /api/tokens/daily", s.tokenDailyStats)
	mux.HandleFunc("GET /api/tokens/conversations", s.conversationTokens)
	mux.HandleFunc("GET /api/tokens/usage", s.pgUsageStats) // agregación global de llm_usage (vista nueva del panel)

	mux.HandleFunc("GET /api/audit", s.getAudit)
	mux.HandleFunc("POST /api/gc", s.gc)
	mux.HandleFunc("GET /api/traffic", s.getTraffic)
	mux.HandleFunc("GET /api/traffic/hosts", s.getTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic", s.deleteTraffic)
	mux.HandleFunc("DELETE /api/traffic/hosts", s.deleteTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic/all", s.deleteAllTraffic)
	mux.HandleFunc("GET /api/traffic/exchange", s.getTrafficExchange)
	mux.HandleFunc("GET /api/traffic/blob", s.getTrafficBlob)
	mux.HandleFunc("GET /api/commands", s.pgListCommands)
	mux.HandleFunc("GET /api/commands/stats", s.pgToolStats) // cantidad de llamadas agregada por herramienta
	mux.HandleFunc("GET /api/llm/records", s.pgListLLMRecords)
	mux.HandleFunc("DELETE /api/llm/records", s.pgDeleteLLMRecords)
	mux.HandleFunc("GET /api/llm/records/tasks", s.pgLLMTasks)
	mux.HandleFunc("GET /api/llm/records/by-model", s.pgTokenByModel) // uso de tokens de esta tarea agregado por modelo
	mux.HandleFunc("GET /api/llm/records/{id}", s.pgGetLLMRecord)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	// Notificaciones de vulnerabilidades por mensajería. Los canales son un recurso con «varias instancias,
	// cada una con sus reglas de filtrado», así que forman su propio grupo de endpoints REST en lugar de
	// meterse en los pares clave-valor planos de /api/settings.
	mux.HandleFunc("GET /api/notify/meta", s.notifyMeta)
	mux.HandleFunc("GET /api/notify/channels", s.notifyListChannels)
	mux.HandleFunc("POST /api/notify/channels", s.notifyCreateChannel)
	mux.HandleFunc("PATCH /api/notify/channels/{id}", s.notifyUpdateChannel)
	mux.HandleFunc("DELETE /api/notify/channels/{id}", s.notifyDeleteChannel)
	mux.HandleFunc("POST /api/notify/channels/{id}/test", s.notifyTestChannel)
	mux.HandleFunc("GET /api/notify/deliveries", s.notifyListDeliveries)
	mux.HandleFunc("POST /api/notify/deliveries/{id}/retry", s.notifyRetryDelivery)
	mux.HandleFunc("POST /api/settings/web-search/test", s.testWebSearch)
	mux.HandleFunc("GET /api/report", s.getReport)
	mux.HandleFunc("GET /api/chat/mentions", s.searchChatMentions)
	mux.HandleFunc("POST /api/chat", s.chat)
	mux.HandleFunc("POST /api/chat/upload", s.chatUpload) // vía 1, carga de archivos: se guardan en uploads/ del directorio de trabajo de la conversación/tarea
	mux.HandleFunc("GET /api/tasks/{id}/chat/status", s.taskChatStatus)
	mux.HandleFunc("POST /api/tasks/{id}/chat/stop", s.stopChat)

	// --- API del panel de administración (fuente de datos PostgreSQL; plan de la nueva base de datos y el
	// panel de administración) ---
	mux.HandleFunc("DELETE /api/tasks/{id}", s.pgDeleteTask)
	// Agentes
	// conversaciones (página de chat)
	mux.HandleFunc("GET /api/conversations", s.pgListConversations)
	mux.HandleFunc("POST /api/conversations", s.pgCreateConversation)
	mux.HandleFunc("POST /api/conversations/delete/batch", s.pgDeleteConversationsBatch)
	mux.HandleFunc("PATCH /api/conversations/{id}", s.pgRenameConversation)
	mux.HandleFunc("PATCH /api/conversations/{id}/profile", s.pgUpdateConversation)
	mux.HandleFunc("DELETE /api/conversations/{id}", s.pgDeleteConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages", s.pgConversationMessages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", s.pgSendConversationMessage)
	mux.HandleFunc("POST /api/conversations/{id}/stop", s.pgStopConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages/{seq}", s.pgConversationMsgDetail)

	mux.HandleFunc("GET /api/agents", s.pgListAgents)
	mux.HandleFunc("POST /api/agents", s.pgCreateAgent)
	mux.HandleFunc("GET /api/agents/{key}", s.pgGetAgent)
	mux.HandleFunc("PATCH /api/agents/{key}", s.pgUpdateAgent)
	mux.HandleFunc("DELETE /api/agents/{key}", s.pgDeleteAgent)
	mux.HandleFunc("PUT /api/agents/{key}/config", s.pgSaveAgentConfig)
	mux.HandleFunc("PUT /api/agents/{key}/prompt", s.pgSavePrompt)
	mux.HandleFunc("POST /api/agents/{key}/prompt/reset", s.pgResetPrompt)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup", s.pgSaveWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/reset", s.pgResetWrapup)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup/task-timeout", s.pgSaveTaskTimeoutWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/task-timeout/reset", s.pgResetTaskTimeoutWrapup)
	mux.HandleFunc("GET /api/agents/{key}/triggers", s.pgListTriggers)
	mux.HandleFunc("POST /api/agents/{key}/triggers", s.pgCreateTrigger)
	mux.HandleFunc("PATCH /api/triggers/{id}", s.pgUpdateTrigger)
	mux.HandleFunc("DELETE /api/triggers/{id}", s.pgDeleteTrigger)
	mux.HandleFunc("GET /api/agents/{key}/prompts", s.pgListPromptVersions)
	mux.HandleFunc("GET /api/agents/{key}/variables", s.pgPromptVars)
	mux.HandleFunc("POST /api/agents/{key}/prompt/preview", s.pgPreviewPrompt)
	mux.HandleFunc("GET /api/agents/{key}/visibility", s.pgGetAgentVisibility)
	mux.HandleFunc("PUT /api/agents/{key}/visibility", s.pgSetAgentVisibility)
	// Catálogo de herramientas integradas (descripción y valores predeterminados de parámetros editables,
	// asignación por agente; key y handler están en el código)
	mux.HandleFunc("GET /api/tools", s.pgListTools)
	mux.HandleFunc("PUT /api/tools/{key}", s.pgUpdateTool)
	mux.HandleFunc("POST /api/tools/custom", s.pgCreateCustomTool)
	mux.HandleFunc("POST /api/tools/custom/test", s.pgTestCustomTool)
	mux.HandleFunc("PUT /api/tools/custom/{key}", s.pgUpdateCustomTool)
	mux.HandleFunc("DELETE /api/tools/custom/{key}", s.pgDeleteCustomTool)
	mux.HandleFunc("POST /api/settings/python/detect", s.pgDetectPython)
	mux.HandleFunc("POST /api/tools/{key}/reset", s.pgResetTool)
	// CRUD de MCP
	mux.HandleFunc("GET /api/mcp", s.pgListMCP)
	mux.HandleFunc("POST /api/mcp", s.pgSaveMCP)
	mux.HandleFunc("DELETE /api/mcp/{id}", s.pgDeleteMCP)
	mux.HandleFunc("GET /api/mcp/{id}/tools", s.pgMCPTools)
	mux.HandleFunc("POST /api/mcp/{id}/refresh", s.pgRefreshMCP)
	// Sincronización de activos: fuente de datos ScopeSentry
	mux.HandleFunc("GET /api/sync/scopesentry/status", s.syncSSStatus)
	mux.HandleFunc("POST /api/sync/scopesentry/datasource", s.syncSSDatasource)
	mux.HandleFunc("GET /api/sync/scopesentry/projects", s.syncSSProjects)
	mux.HandleFunc("GET /api/sync/scopesentry/tasks", s.syncSSTasks)
	mux.HandleFunc("POST /api/sync/scopesentry/sync", s.syncSSRun)
	// CRUD de skills (sistema de archivos)
	mux.HandleFunc("GET /api/skills", s.fsListSkills)
	mux.HandleFunc("POST /api/skills", s.fsCreateSkill)
	mux.HandleFunc("POST /api/skills/upload", s.fsUploadSkill)
	mux.HandleFunc("DELETE /api/skills/{name}", s.fsDeleteSkill)
	mux.HandleFunc("GET /api/skills/missing", s.fsMissingSkills)   // nombres de skills no encontrados (se quisieron usar pero no existen)
	mux.HandleFunc("GET /api/skills/{name}/usage", s.fsSkillUsage) // llamadas recientes de un skill
	mux.HandleFunc("PUT /api/skills/{name}/meta", s.fsUpdateSkillMeta)
	mux.HandleFunc("POST /api/skills/{name}/dirs", s.fsCreateDir)
	mux.HandleFunc("GET /api/skills/{name}/files", s.fsListFiles)
	// {file...} captura segmentos de ruta que incluyen barras (p. ej. scripts/extract.py)
	mux.HandleFunc("GET /api/skills/{name}/files/{file...}", s.fsReadFile)
	mux.HandleFunc("PUT /api/skills/{name}/files/{file...}", s.fsWriteFile)
	mux.HandleFunc("DELETE /api/skills/{name}/files/{file...}", s.fsDeletePath)
	// Visibilidad desde el recurso MCP (las rutas de skill más específicas tienen prioridad)
	mux.HandleFunc("GET /api/visibility/{kind}/{id}", s.pgResourceVisibility)
	mux.HandleFunc("POST /api/visibility/toggle", s.pgToggleVisibility)
	// Visibilidad de skills (por nombre; más específica, con prioridad sobre las rutas comodín de arriba)
	mux.HandleFunc("GET /api/visibility/skill/{name}", s.pgSkillVisibility)
	mux.HandleFunc("POST /api/visibility/skill/toggle", s.pgToggleSkillVisibility)
	// Varios perfiles de LLM
	mux.HandleFunc("GET /api/llm/profiles", s.pgListProfiles)
	mux.HandleFunc("POST /api/llm/profiles", s.pgSaveProfile)
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", s.pgDeleteProfile)
	mux.HandleFunc("POST /api/llm/profiles/active", s.pgActivateProfile)
	mux.HandleFunc("GET /api/llm/retry-policy", s.pgGetLLMRetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", s.pgSaveLLMRetryPolicy)
	mux.HandleFunc("GET /api/llm/pool", s.pgLLMPoolStatus)
	mux.HandleFunc("POST /api/llm/pool/reset", s.pgLLMPoolReset)
	mux.HandleFunc("POST /api/llm/models", s.pgListModels)

	// Gestión de reglas de intercepción
	mux.HandleFunc("GET /api/intercept/rules", s.interceptListRules)
	mux.HandleFunc("POST /api/intercept/rules", s.interceptCreateRule)
	mux.HandleFunc("PUT /api/intercept/rules/{id}", s.interceptUpdateRule)
	mux.HandleFunc("DELETE /api/intercept/rules/{id}", s.interceptDeleteRule)
	mux.HandleFunc("POST /api/intercept/rules/{id}/toggle", s.interceptToggleRule)

	// Gestión de reglas de intercepción de activos (lista negra global: dominio/IP/URL/CIDR)
	mux.HandleFunc("GET /api/asset-intercept/rules", s.assetInterceptListRules)
	mux.HandleFunc("POST /api/asset-intercept/rules", s.assetInterceptCreateRule)
	mux.HandleFunc("PUT /api/asset-intercept/rules/{id}", s.assetInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/asset-intercept/rules/{id}", s.assetInterceptDeleteRule)
	mux.HandleFunc("POST /api/asset-intercept/rules/{id}/toggle", s.assetInterceptToggleRule)

	mux.HandleFunc("GET /api/intercept/pending", s.interceptListPending)
	mux.HandleFunc("GET /api/intercept/pending/{id}", s.interceptGetOne)
	mux.HandleFunc("POST /api/intercept/pending/{id}/decide", s.interceptDecide)
	mux.HandleFunc("GET /api/intercept/history", s.interceptHistory)
	mux.HandleFunc("GET /api/intercept/history/{id}", s.interceptDetail)
	mux.HandleFunc("GET /api/intercept/history/{id}/execution", s.interceptExecution)
	mux.HandleFunc("GET /api/intercept/task/{taskID}", s.interceptListTaskItems)
	mux.HandleFunc("GET /api/intercept/tool-config", s.interceptGetToolConfig)
	mux.HandleFunc("PUT /api/intercept/tool-config", s.interceptSetToolConfig)
	mux.HandleFunc("GET /api/intercept/judge", s.interceptGetJudgeConfig)
	mux.HandleFunc("PUT /api/intercept/judge", s.interceptSetJudgeConfig)
	mux.HandleFunc("GET /api/intercept/judge/usage", s.interceptJudgeUsage) // uso acumulado de tokens de la aprobación de respaldo

	// /api/* pasa por CORS + JWT; todo lo demás lo sirve el frontend embebido (público: la autenticación se
	// aplica en el cliente y en la API). Con la compilación no-embed, el manejador de webui solo responde
	// 404 (hay que ejecutar `next dev` por separado).
	api := cors(limitBodies(s.requireAuth(mux)))
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/", s.webuiHandler())
	return root
}

// --- manejadores ---

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "service": "artex", "version": BuildVersion})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	out["engine_mode"] = "idle"              // enum de la especificación; se reemplaza más abajo cuando hay una tarea activa
	out["llm_configured"] = s.engine.Ready() // si hay algún proveedor de LLM instalado
	if tr := s.m.Traffic(); tr != nil {
		c, _ := tr.Count()
		out["traffic"] = c
		out["traffic_enabled"] = true
	}
	if counts, err := s.m.Assets().CountsByType(); err == nil {
		total := 0
		for _, n := range counts {
			total += n
		}
		out["assets"] = total
		out["asset_counts"] = counts
	}

	// resuelve la tarea: un ?task=<id> explícito se vincula a esa tarea (así una vista de detalle nunca
	// sigue en silencio a una tarea activa cambiada globalmente); vacío = la activa.
	taskParam := r.URL.Query().Get("task")
	t := s.m.ResolveTask(taskParam)
	if t == nil {
		if taskParam != "" && taskParam != "active" {
			writeErr(w, 404, "La tarea no existe")
			return
		}
		writeJSON(w, 200, out) // sin tarea seleccionada: solo campos globales
		return
	}
	out["llm_configured"] = s.engine.ReadyFor(t)

	st, _ := t.Store.Stats()
	out["exploration"] = st

	// estado de ejecución por tarea + latido (distinto de "LLM configurado").
	intents, _ := t.Store.ListByKind(db.KindIntent, 100000)
	inFlight := 0
	for _, in := range intents {
		if in.State == "running" {
			inFlight++
		}
	}
	goals, _ := t.Store.ListByKind(db.KindGoal, 10000)
	goalsMet := 0
	for _, g := range goals {
		if g.State == "met" {
			goalsMet++
		}
	}
	last := s.engine.LastActivity(t.ID)
	paused := s.engine.IsPaused(t.ID)
	activeCalls := s.engine.ActiveLLMCalls(t.ID)
	running := s.engine.ReadyFor(t) && s.engine.Started(t.ID) && !paused
	// Un motor vivo, basado en eventos y sin trabajo está inactivo y sano. Solo puede considerarse
	// estancada una intención running persistida que no tenga ninguna llamada al LLM correspondiente.
	stalled := running && activeCalls == 0 && inFlight > 0 && last > 0 && time.Now().Unix()-last > 120

	// engine_mode sigue el enum de la especificación (exploring|paused|stalled|idle).
	engineMode := "idle"
	switch {
	case paused:
		engineMode = "paused"
	case stalled:
		engineMode = "stalled"
	case running && activeCalls > 0:
		engineMode = "exploring"
	}
	out["engine_mode"] = engineMode

	out["active_task"] = map[string]any{
		"id": t.ID, "description": t.Description, "goal": t.Goal,
		"running":       running,
		"paused":        paused,
		"engine_mode":   engineMode,
		"in_flight":     inFlight,
		"llm_in_flight": activeCalls,
		"last_activity": last,
		"stalled":       stalled,
		"goals_total":   len(goals),
		"goals_met":     goalsMet,
	}
	writeJSON(w, 200, out)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	active := ""
	if t := s.m.ActiveTask(); t != nil {
		active = t.ID
	}
	list := s.m.List()
	metrics, _ := s.m.PG().TaskListMetricsAll()
	archiveBlockers, _ := s.m.PG().TaskArchiveBlockers()
	dtos := make([]TaskDTO, 0, len(list))
	for _, t := range list {
		dto := taskDTO(t, s.resolvedTaskStatus(t))
		applyTaskArchiveBlocker(&dto, archiveBlockers)
		metric := metrics[t.ExpID]
		dto.Tokens = tokenTotalDTO(metric.Tokens)
		// prefiere el latido vivo en memoria (más reciente) y recurre a la hora máxima de actividad persistida
		// (sobrevive a reinicios) para mostrar la duración de la ejecución.
		dto.LastActivity = metric.LastActivity
		if live := s.engine.LastActivity(t.ID); live > dto.LastActivity {
			dto.LastActivity = live
		}
		dto.GoalsTotal = metric.Goals.Total
		dto.GoalsMet = metric.Goals.Met
		dto.InFlight = metric.RunningIntents
		dto.Findings = FindingSeverityDTO{
			Critical: metric.Findings.Critical,
			High:     metric.Findings.High,
			Medium:   metric.Findings.Medium,
			Low:      metric.Findings.Low,
		}
		dtos = append(dtos, dto)
	}
	writeJSON(w, 200, map[string]any{"tasks": dtos, "active": active})
}

func (s *Server) resolvedTaskStatus(t *Task) string {
	if t == nil {
		return "created"
	}
	lifecycle := t.lifecycleSnapshot()
	switch {
	case isTerminalStatus(lifecycle.Status):
		return lifecycle.Status
	case lifecycle.Queued:
		return "queued"
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return "paused"
	case t.llmStateSnapshot().FailoverState == "chain_exhausted" && s.engine.Started(t.ID):
		// La disponibilidad del LLM es una dependencia de ejecución, no un estado del ciclo de vida. Mantener
		// en ejecución una tarea agotada permite que el usuario edite o restablezca su cadena directamente.
		return "running"
	case s.engine.ReadyFor(t) && s.engine.Started(t.ID):
		return "running"
	default:
		return "created"
	}
}

func (s *Server) setActive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !s.m.SetActive(req.ID) {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	// reanuda el motor de la tarea abierta (idempotente: no hace nada si ya está en ejecución).
	// Tareas en cola: solo se marcan como activas para poder verlas, sin iniciar el motor (se respeta el
	// límite de concurrencia; reconcile ocupa los lugares libres).
	if t, ok := s.m.Task(req.ID); ok && !t.lifecycleSnapshot().Queued {
		s.engine.Run(s.ctx, t)
	}
	writeJSON(w, 200, map[string]any{"active": req.ID})
}

// control pausa/reanuda la ejecución autónoma de una tarea (planner + workers).
func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" {
		writeErr(w, 400, "action debe ser pause o resume")
		return
	}
	result, err := s.applyTaskControl(t, req.Action)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// controlIntent pausa, reanuda o cancela una intención local de un worker. Un worker en ejecución
// siempre se detiene antes de modificar o limpiar el estado, para evitar que la salida de una
// herramienta que llega después de la acción del usuario vuelva a crear registros eliminados de la
// pizarra.
func (s *Server) controlIntent(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden controlar sus intenciones")
		return
	}
	defer s.engine.decInflight(t.ID)

	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || iid <= 0 {
		writeErr(w, 400, "El id de la intención no es válido")
		return
	}
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"` // obligatorio con cancel (eliminar): motivo de la eliminación
		Mode   string `json:"mode"`   // solo para cancel: soft (predeterminado, borrado lógico) | hard (borrado físico, elimina en cascada los descendientes exclusivos)
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON no válido: "+err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" && req.Action != "cancel" {
		writeErr(w, 400, "action debe ser pause, resume o cancel")
		return
	}

	result, err := s.applyIntentControl(r.Context(), t, iid, req.Action, req.Reason, req.Mode)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// rerunIntent vuelve a ejecutar una intención que no terminó bien (blocked/exhausted/stopped): la
// devuelve a open y un worker la toma de nuevo y la ejecuta desde cero (los fact/finding/asset ya
// escritos en el grafo se conservan); si la tarea ya está en estado terminal o pausada, de paso la
// reactiva.
// Sirve para «hacer clic en continuar en un work con error»: si quedó en blocked por inestabilidad de
// la red o del LLM, se reintenta con un clic.
func restoreRerunIntent(t *Task, before *db.Node) error {
	if t == nil || before == nil {
		return fmt.Errorf("missing intent rollback snapshot")
	}
	if before.State == "blocked" && before.BlockedReason != "" {
		return t.Store.SetIntentBlockedReason(before.ID, before.BlockedReason)
	}
	return t.Store.SetIntentState(before.ID, before.State)
}

func (s *Server) rerunIntent(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "El id de la intención no es válido")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden volver a ejecutar sus intenciones")
		return
	}
	defer s.engine.decInflight(t.ID)
	before, err := t.Store.GetNode(iid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	reopened, err := t.Store.ReopenIntent(iid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !reopened {
		writeErr(w, 409, "La intención no está en un estado que permita volver a ejecutarla (solo blocked/exhausted/stopped)")
		return
	}
	queued, err := s.admitTask(t, "resume")
	if err != nil {
		if rollbackErr := restoreRerunIntent(t, before); rollbackErr != nil {
			err = fmt.Errorf("%w; restore intent %d after admission failure: %v", err, iid, rollbackErr)
		}
		writeErr(w, 500, err.Error())
		return
	}
	log.Printf("[task] #%s: intención #%d reabierta (nueva ejecución)", t.ID, iid)
	writeJSON(w, 200, map[string]any{"id": t.ID, "reopened": iid, "queued": queued})
}

// rerunBlocked vuelve a ejecutar en lote todas las intenciones blocked de esta tarea (útil cuando una
// caída de la red o del LLM dejó varias en blocked y se quieren reintentar todas con un clic): las
// devuelve a open y reactiva la tarea; devuelve cuántas se reabrieron.
func (s *Server) rerunBlocked(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden volver a ejecutar sus intenciones")
		return
	}
	defer s.engine.decInflight(t.ID)
	intents, err := t.Store.ListByKind(db.KindIntent, 1000000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	before := make([]*db.Node, 0)
	for _, intent := range intents {
		if intent.State == "blocked" {
			copy := *intent
			before = append(before, &copy)
		}
	}
	n, err := t.Store.ReopenBlockedIntents()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	queued := false
	if n > 0 {
		queued, err = s.admitTask(t, "resume")
		if err != nil {
			rollbackErrors := make([]string, 0)
			for _, intent := range before {
				if rollbackErr := restoreRerunIntent(t, intent); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Sprintf("intent %d: %v", intent.ID, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				err = fmt.Errorf("%w; restore blocked intents after admission failure: %s", err, strings.Join(rollbackErrors, "; "))
			}
			writeErr(w, 500, err.Error())
			return
		}
		log.Printf("[task] #%s: se reabrieron en lote %d intenciones blocked", t.ID, n)
	}
	writeJSON(w, 200, map[string]any{"id": t.ID, "reopened": n, "queued": queued})
}

// getLLM devuelve la configuración actual del LLM (la clave nunca se expone).
func (s *Server) getLLM(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	writeJSON(w, 200, map[string]any{
		"configured":       s.llmOn,
		"provider":         s.llmCfg.Provider(),
		"model":            s.llmCfg.Model,
		"base_url":         s.llmCfg.BaseURL,
		"proxy":            s.llmCfg.Proxy,
		"key_set":          s.llmCfg.APIKey != "",
		"rate_per_second":  s.llmCfg.RatePerSecond,
		"rate_per_minute":  s.llmCfg.RatePerMinute,
		"context_window_k": s.llmCfg.ContextWindowK,
		"thinking_type":    s.llmCfg.ThinkingType,
		"reasoning_effort": s.llmCfg.ReasoningEffort,
	})
}

// setLLM configura el LLM en ejecución. Un api_key en blanco conserva la clave existente.
func (s *Server) setLLM(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider        string  `json:"provider"`
		Model           string  `json:"model"`
		BaseURL         string  `json:"base_url"`
		Proxy           string  `json:"proxy"`
		APIKey          string  `json:"api_key"`
		RatePerSecond   float64 `json:"rate_per_second"`
		RatePerMinute   float64 `json:"rate_per_minute"`
		ContextWindowK  int     `json:"context_window_k"`
		ThinkingType    string  `json:"thinking_type"`
		ReasoningEffort string  `json:"reasoning_effort"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cfg := agent.ConfigFrom(req.Provider, req.Model, req.BaseURL, req.APIKey, req.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = req.RatePerSecond, req.RatePerMinute
	cfg.ThinkingType = req.ThinkingType
	cfg.ReasoningEffort = req.ReasoningEffort
	if k := req.ContextWindowK; k > 0 { // 0 = conserva el predeterminado (200K); tope de 1M
		if k > 1000 {
			k = 1000
		}
		cfg.ContextWindowK = k
	}
	if cfg.APIKey == "" {
		s.cfgMu.Lock()
		cfg.APIKey = s.llmCfg.APIKey // conserva la clave existente si no se volvió a ingresar
		s.cfgMu.Unlock()
	}
	if cfg.APIKey == "" {
		writeErr(w, 400, "La API Key es obligatoria")
		return
	}
	// Valida la construcción del proveedor antes de persistirlo como el perfil activo.
	if _, err := cfg.NewProvider(); err != nil {
		writeErr(w, 400, "No se pudo inicializar el proveedor: "+err.Error())
		return
	}
	if err := s.saveLLMConfig(cfg); err != nil {
		writeErr(w, 500, "No se pudo guardar el proveedor: "+err.Error())
		return
	}
	s.invalidateProfileAgents()
	if _, ok := s.loadLLMConfig(); !ok {
		writeErr(w, 500, "El proveedor guardado no está disponible")
		return
	}
	if err := s.applyLLM(cfg); err != nil {
		writeErr(w, 400, "No se pudo inicializar el proveedor: "+err.Error())
		return
	}
	log.Printf("[engine] LLM configured via UI: %s / %s", cfg.Provider(), cfg.Model)
	s.getLLM(w, r)
}

// testLLM hace una finalización real mínima para verificar que la configuración funciona.
func (s *Server) testLLM(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider         string `json:"provider"`
		Model            string `json:"model"`
		BaseURL          string `json:"base_url"`
		Proxy            string `json:"proxy"`
		APIKey           string `json:"api_key"`
		ThinkingType     string `json:"thinking_type"`
		ReasoningEffort  string `json:"reasoning_effort"`
		ProfileID        *int64 `json:"profile_id"`         // se envía al probar un perfil guardado: si api_key está vacío se usa la clave que tiene guardada
		Streaming        *bool  `json:"streaming"`          // omitido = streaming, el mismo valor predeterminado que al guardar un perfil
		SessionHeaderKey string `json:"session_header_key"` // no vacío = la prueba también lleva ese encabezado de sesión personalizado, con un session id aleatorio de un solo uso
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cfg := agent.ConfigFrom(req.Provider, req.Model, req.BaseURL, req.APIKey, req.Proxy)
	// replica producción: envía los MISMOS parámetros de thinking para que un proveedor que rechace el
	// campo reasoning_effort/thinking también falle en la prueba (nada de "prueba correcta, ejecución con
	// 400").
	cfg.ThinkingType = req.ThinkingType
	cfg.ReasoningEffort = req.ReasoningEffort
	// Del mismo modo, el modo de envío/recepción respeta la elección del perfil: un endpoint que solo
	// admite uno de los dos canales debe quedar en evidencia aquí, y no descubrir recién en la conversación
	// que "la configuración que pasó la prueba no funciona para nada".
	if req.Streaming != nil {
		cfg.Stream = *req.Streaming
	}
	// El nombre del encabezado de sesión personalizado respeta esta configuración: si no está vacío, la
	// solicitud de prueba también lo envía (con un session id aleatorio de un solo uso, ver
	// TestConnection). Endpoints como opencode zen, que exigen x-opencode-session, responden 400
	// directamente si falta, así que la ruta de prueba también debe llevarlo; de lo contrario queda "la
	// conversación funciona, la prueba da 400".
	cfg.SessionHeaderKey = req.SessionHeaderKey
	// Prioridad para resolver la API Key: lo ingresado en el formulario > la clave guardada en el perfil
	// indicado > la clave de la configuración global.
	// La clave de un perfil guardado no se devuelve al navegador, así que al probar una configuración
	// guardada el formulario llega vacío y hay que tomarla de la base de datos.
	// Lo mismo vale para el nombre del encabezado de sesión: si el formulario no lo trae, se usa como
	// respaldo el valor del perfil guardado.
	if req.ProfileID != nil && (cfg.APIKey == "" || cfg.SessionHeaderKey == "") {
		if p, err := s.m.pg.ProfileByID(*req.ProfileID); err == nil && p != nil {
			if cfg.APIKey == "" {
				cfg.APIKey = p.APIKey
			}
			if cfg.SessionHeaderKey == "" {
				cfg.SessionHeaderKey = p.SessionHeaderKey
			}
		}
	}
	if cfg.APIKey == "" {
		s.cfgMu.Lock()
		cfg.APIKey = s.llmCfg.APIKey
		s.cfgMu.Unlock()
	}
	if cfg.APIKey == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "No se proporcionó la API Key"})
		return
	}
	// Los parámetros de reintento NO se llevan a la prueba de conexión: la prueba tiene un tiempo límite
	// estricto de 30s, y sumarle la cantidad de reintentos y los intervalos largos configurados solo haría
	// que un endpoint que funciona resulte en "fallo por tiempo límite". La prueba mira "si este endpoint
	// responde"; el ritmo de reintentos es asunto de cuando ya está en marcha.
	lat, reply, err := agent.TestConnection(r.Context(), cfg)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Devuelve la respuesta real del modelo para que "prueba superada" tenga respaldo: se ve que de verdad
	// contestó algo, y no solo un HTTP 200.
	writeJSON(w, 200, map[string]any{
		"ok": true, "latency_ms": lat.Milliseconds(), "model": cfg.Model, "reply": truncateReply(reply),
	})
}

// truncateReply recorta para mostrarla la respuesta de una prueba de conexión. Un modelo al que se le
// pide responder "OK" igual puede divagar (o pensar en voz alta); la interfaz solo necesita lo
// suficiente para mostrar que de verdad dijo algo. Se basa en runas para que el texto multibyte nunca
// se corte a mitad de un carácter.
func truncateReply(s string) string {
	const max = 200
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

type createTaskReq struct {
	Name                 string   `json:"name,omitempty"` // nombre opcional de la tarea; omitido/vacío = sin nombre
	CategoryID           *int64   `json:"category_id,omitempty"`
	Description          string   `json:"description"`
	Goal                 string   `json:"goal"`
	LLMProfileID         *int64   `json:"llm_profile_id,omitempty"`    // configuración de LLM con la que se ejecuta esta tarea; omitido/null = usa la configuración activa
	LLMProfileIDs        []int64  `json:"llm_profile_ids,omitempty"`   // cadena ordenada de configuraciones a nivel de tarea; la primera es la vigente al inicio
	SourceTaskIDs        []string `json:"source_task_ids,omitempty"`   // tareas de origen heredadas solo de forma directa y de solo lectura
	CompanyIDs           []int64  `json:"company_ids,omitempty"`       // asocia el alcance de la empresa y toma una instantánea de sus activos actuales como asociados; no copia activos ni fuerza la generación de intenciones
	TimeoutSeconds       int      `json:"timeout_seconds"`             // tiempo límite a nivel de tarea (segundos); 0/omitido = sin límite
	PlanHeartbeatSeconds int      `json:"plan_heartbeat_seconds"`      // intervalo de activación del latido del planner (segundos); 0/omitido = predeterminado 600 (10min); mínimo = predeterminado = 600, los valores menores suben automáticamente a 600
	SeedFirstIntent      *bool    `json:"seed_first_intent,omitempty"` // al crear, emite directamente una intención semilla (contenido = descripción + objetivo) para que el worker arranque sin esperar la primera ronda del planner; omitido/null = desactivado de forma predeterminada, sigue el flujo estándar de planificar y luego ejecutar. Solo se activa con un true explícito (en CTF, donde un solo work suele bastar, ahorra la ronda del planner previa al arranque).
	CoverageEnabled      *bool    `json:"coverage_enabled,omitempty"`  // función de cobertura de activos; omitido/null = activada de forma predeterminada (true). false = desactiva el cálculo, la visualización y la acumulación automática de alcance de la cobertura + oculta add_task_scope/list_untested_assets. La asociación con company no se ve afectada.
	// InterceptRules son las reglas de intercepción/permiso de activos a nivel de tarea (se ingresan al
	// crearla y se guardan en task_intercept_rules, no en la tabla global).
	InterceptRules []taskInterceptRuleReq `json:"intercept_rules,omitempty"`
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON no válido: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Description) == "" {
		req.Description = "Tarea sin nombre"
	}
	if len(req.LLMProfileIDs) == 0 && req.LLMProfileID != nil {
		req.LLMProfileIDs = []int64{*req.LLMProfileID}
	}
	if err := s.validateTaskProfileIDs(req.LLMProfileIDs); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.TimeoutSeconds < 0 {
		req.TimeoutSeconds = 0
	}
	if len(req.SourceTaskIDs) > db.MaxTaskSourceCount {
		writeErr(w, 400, fmt.Sprintf("Se pueden seleccionar %d tareas vinculadas como máximo", db.MaxTaskSourceCount))
		return
	}
	sourceIDs := make([]int64, 0, len(req.SourceTaskIDs))
	seenSources := map[int64]bool{}
	for _, raw := range req.SourceTaskIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seenSources[id] {
			writeErr(w, 400, "El id de una tarea vinculada no es válido o está repetido")
			return
		}
		if _, ok := s.m.Task(strconv.FormatInt(id, 10)); !ok {
			writeErr(w, 400, fmt.Sprintf("La tarea vinculada #%d no existe", id))
			return
		}
		seenSources[id] = true
		sourceIDs = append(sourceIDs, id)
	}
	companyIDs, err := db.NormalizeTaskCompanyIDs(req.CompanyIDs)
	if err != nil {
		writeErr(w, 400, fmt.Sprintf("Las empresas vinculadas no son válidas: selecciona %d empresas válidas como máximo", db.MaxTaskCompanyCount))
		return
	}
	req.CompanyIDs = companyIDs
	interceptRules, err := buildTaskInterceptRules(req.InterceptRules)
	if err != nil {
		writeErr(w, 400, "La regla de intercepción de la tarea no es válida: "+err.Error())
		return
	}
	t, err := s.m.CreateTaskWithOptions(req.Description, req.Goal, db.TaskCreateOptions{
		Name: strings.TrimSpace(req.Name), CategoryID: req.CategoryID,
		SourceTaskIDs: sourceIDs, CompanyIDs: req.CompanyIDs, LLMProfileIDs: req.LLMProfileIDs,
		TimeoutSeconds: req.TimeoutSeconds, PlanHeartbeatSeconds: req.PlanHeartbeatSeconds,
		CoverageEnabled: req.CoverageEnabled,
		InterceptRules:  interceptRules,
	})
	if err != nil {
		if errors.Is(err, db.ErrTaskCategoryInvalid) || errors.Is(err, db.ErrTaskCategoryNotFound) {
			writeErr(w, 400, "La categoría de tareas no existe o no es válida")
			return
		}
		if errors.Is(err, db.ErrTaskCompanyIDsInvalid) || errors.Is(err, db.ErrTaskCompanyNotFound) {
			writeErr(w, 400, "La empresa vinculada no existe o no es válida")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	log.Printf("[task] tarea nueva #%s «%s» objetivo: %s", t.ID, req.Description, req.Goal)
	// Flujo posterior a la creación compartido (seed + intención semilla + descomposición de objetivos en
	// segundo plano + engine.Run); es el mismo tramo que reutiliza spawn_task.
	// launchTask es asíncrono por dentro y no bloquea la interfaz: la descomposición de objetivos ocurre en
	// segundo plano y a la vista.
	s.launchTask(t, req.Description+" "+req.Goal, req.SeedFirstIntent != nil && *req.SeedFirstIntent)
	writeJSON(w, 201, taskDTO(t, s.resolvedTaskStatus(t)))
}

func (s *Server) validateTaskProfileIDs(ids []int64) error {
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return fmt.Errorf("El id de la configuración de LLM no es válido o está repetido")
		}
		seen[id] = true
		if _, ok := s.loadProfileConfig(id); !ok {
			return fmt.Errorf("La configuración de LLM #%d no existe o no tiene API Key", id)
		}
	}
	return nil
}

func (s *Server) updateTaskLLMProfiles(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	// La cadena se puede cambiar en cualquier estado del ciclo de vida (incluidos los terminales): después
	// de que la tarea termina, la conversación con el agente principal sigue usando esta cadena, y no poder
	// cambiarla cuando el modelo no está disponible equivaldría a bloquear también la interacción con las
	// tareas ya completadas.
	before := t.llmStateSnapshot()
	var req struct {
		LLMProfileIDs      []int64 `json:"llm_profile_ids"`
		ActiveLLMProfileID *int64  `json:"active_llm_profile_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON no válido: "+err.Error())
		return
	}
	if err := s.validateTaskProfileIDs(req.LLMProfileIDs); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	active := int64(0)
	if req.ActiveLLMProfileID != nil {
		active = *req.ActiveLLMProfileID
	}
	reopened, err := s.m.ReplaceTaskLLMProfiles(t.ID, req.LLMProfileIDs, active)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Las ediciones de perfiles afectan solo a las llamadas posteriores al LLM. Las llamadas en curso
	// conservan su proveedor. La reconciliación de concurrencia trata ActiveLLMCalls como un lugar ocupado
	// y pospone la transición a pausa/cola de una tarea no disponible hasta que la llamada regrese; un
	// aviso permite que una tarea en ejecución inactiva se reanude pronto.
	t.Notify()
	go s.reconcileConcurrency()
	llmState := t.llmStateSnapshot()
	result := map[string]any{
		"id": t.ID, "llm_profile_ids": llmState.ProfileIDs,
		"active_llm_profile_id": llmState.ActiveID,
		"llm_failover_state":    llmState.FailoverState, "reopened_intents": reopened,
	}
	if !sameOptionalID(before.ActiveID, llmState.ActiveID) {
		event := s.emitManualTaskLLMSwitch(t, before.ActiveID, llmState.ActiveID)
		result["switch_event"] = activityDTO(event)
	}
	writeJSON(w, 200, result)
}

var (
	reURL    = regexp.MustCompile(`https?://[^\s'"]+`)
	reIPPort = regexp.MustCompile(`\b((?:\d{1,3}\.){3}\d{1,3})(?::(\d{1,5}))?`)
	reDomain = regexp.MustCompile(`\b((?:[a-zA-Z0-9-]+\.)+[a-zA-Z]{2,})(?::(\d{1,5}))?`)
)

// parseTarget extrae un objetivo (esquema, host, puerto) de texto libre; admite URL completas,
// IP[:port] y domain[:port]. ok=false cuando no hay nada interpretable.
func parseTarget(text string) (scheme, host string, port int, ok bool) {
	text = strings.TrimSpace(text)
	if m := reURL.FindString(text); m != "" {
		if u, err := url.Parse(m); err == nil && u.Hostname() != "" {
			scheme = strings.ToLower(u.Scheme)
			host = strings.ToLower(u.Hostname())
			port = portOr(u.Port(), defaultPort(scheme))
			return scheme, host, port, true
		}
	}
	if m := reIPPort.FindStringSubmatch(text); m != nil {
		host = m[1]
		port = portOr(m[2], 80)
		return schemeForPort(port), host, port, true
	}
	if m := reDomain.FindStringSubmatch(text); m != nil {
		host = strings.ToLower(m[1])
		if m[2] == "" {
			return "https", host, 443, true
		}
		port = portOr(m[2], 443)
		return schemeForPort(port), host, port, true
	}
	return "", "", 0, false
}

func portOr(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return d
}
func defaultPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}
func schemeForPort(p int) string {
	if p == 443 || p == 8443 {
		return "https"
	}
	return "http"
}

// llmHost devuelve el host del endpoint de LLM configurado (para mantenerlo fuera del alcance).
func (s *Server) llmHost() string {
	s.cfgMu.Lock()
	base := s.llmCfg.BaseURL
	s.cfgMu.Unlock()
	if base == "" {
		return ""
	}
	if u, err := url.Parse(base); err == nil {
		return strings.ToLower(u.Hostname())
	}
	return ""
}

func (s *Server) seed(t *Task, text string) {
	scheme, host, port, ok := parseTarget(text)
	if !ok {
		log.Printf("[seed] task %s: no se pudo obtener un host/IP objetivo de %q; no se crea el sitio (configura el scope manualmente)", t.ID, text)
		return
	}
	// Protección P0-1: nunca tratar la pasarela de LLM configurada como un objetivo.
	if gw := s.llmHost(); gw != "" && host == gw {
		log.Printf("[seed] task %s: el objetivo %q es la puerta de enlace del LLM; se rechaza como objetivo de penetración", t.ID, host)
		return
	}

	u := scheme + "://" + host
	if !(scheme == "https" && port == 443) && !(scheme == "http" && port == 80) {
		u += ":" + strconv.Itoa(port)
	}
	var rootID int64
	if as := s.m.Assets(); as != nil {
		taskID, _ := strconv.ParseInt(t.ID, 10, 64)
		if net.ParseIP(host) != nil {
			rootID, _ = as.UpsertIP(db.UpsertIPReq{IP: host, TaskID: taskID})
		} else if scheme == "https" || scheme == "http" {
			rootID, _ = as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: u, TaskID: taskID})
		} else {
			rootID, _ = as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: host, TaskID: taskID})
		}
		if rootID > 0 {
			_ = as.SetTaskAssetSource(taskID, rootID, "task", "Inicializado a partir de la descripción o el objetivo de la tarea", nil)
		}
	}
	// ancla los activos sembrados a la raíz begin de esta tarea como linaje/procedencia (el grafo de
	// activos es global y compartido; el anclaje ya no condiciona las lecturas).
	if rootID > 0 {
		if begin, _ := t.Store.OriginFactID(); begin > 0 {
			_ = t.Store.Anchor(begin, rootID)
		}
	}
	log.Printf("[seed] task %s: sitio objetivo %s", t.ID, u)
	// No se llama a Notify aquí: si se activa o no la primera ronda lo decide de forma unificada
	// HasActiveIntent en engine.Run (las tareas con intención semilla se saltan la primera ronda). seed se
	// ejecuta antes que Run; si aquí se llamara a Notify, el aviso quedaría en el búfer del canal y
	// plannerLoop lo consumiría al iniciar, eludiendo el control de Run → la tarea con semilla igual
	// activaría por error la primera ronda.
}

// seedFirstIntent escribe UNA intención open (summary = descripción+objetivo) en la frontera de la
// tarea al crearla, para que un worker pueda tomarla y ejecutarla de inmediato sin esperar antes una
// ronda del planner. Replica una intención de primer nivel del planner: se enlaza desde el hecho de
// origen (RelDerivedFrom), así que sigue siendo rastreable hasta un nodo de hecho. Es de mejor
// esfuerzo: si falla, simplemente se vuelve al flujo normal impulsado por el planner.
func (s *Server) seedFirstIntent(t *Task) {
	summary := fmt.Sprintf("Cumplir el objetivo de la tarea: %s (tarea: %s)", t.Goal, t.Description)
	id, err := t.Store.AddIntent(map[string]any{"summary": summary}, 8, nil, "seed")
	if err != nil {
		log.Printf("[seed] task %s: falló el envío de la intención inicial: %v", t.ID, err)
		return
	}
	if origin, _ := t.Store.OriginFactID(); origin > 0 {
		_ = t.Store.Link(origin, db.RelDerivedFrom, id)
	}
	log.Printf("[seed] task %s: se envió la intención inicial #%d", t.ID, id)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	dto := taskDTO(t, s.resolvedTaskStatus(t))
	archiveBlockers, _ := s.m.PG().TaskArchiveBlockers()
	applyTaskArchiveBlocker(&dto, archiveBlockers)
	writeJSON(w, 200, dto)
}

// taskCoverage devuelve la cobertura aproximada de pruebas de los activos de una tarea
// (denominador/probados/pendientes).
func (s *Server) taskCoverage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store no está habilitado")
		return
	}
	// Función de cobertura de activos desactivada → corta antes y devuelve {enabled:false}; con eso el
	// frontend oculta la tarjeta y el progreso de cobertura.
	if !t.CoverageEnabled {
		writeJSON(w, 200, &db.Coverage{Enabled: false, ByType: []db.CoverageByType{}})
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	cov, err := as.TaskCoverageWithSources(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	cov.Enabled = true
	writeJSON(w, 200, cov)
}

// taskCoverageGraph devuelve el grafo de cobertura de activos dirigido por fuerzas de una tarea: todos
// los activos dentro del alcance (de cada tipo) + los nodos de dominio raíz/empresa usados como
// conexión, cada uno con tested/in_scope.
func (s *Server) taskCoverageGraph(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store no está habilitado")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	g, err := as.BuildCoverageGraph(taskID, t.ExpID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, g)
}

// taskAssetRefs devuelve las intenciones / hechos / hallazgos de esta tarea anclados a un id de activo
// dado; alimenta las secciones «Intenciones asociadas / Hechos asociados» del panel lateral de nodos
// del grafo de cobertura.
func (s *Server) taskAssetRefs(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	assetID, _ := strconv.ParseInt(r.URL.Query().Get("asset_id"), 10, 64)
	if assetID <= 0 {
		writeErr(w, 400, "Se necesita asset_id")
		return
	}
	refs, err := t.Store.AssetRefsWithSources(assetID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	intents := []CoverageAssetRefDTO{}
	facts := []CoverageAssetRefDTO{}
	findings := []CoverageAssetRefDTO{}
	for _, ref := range refs {
		dto := coverageAssetRefDTO(ref)
		switch ref.Kind {
		case "intent":
			intents = append(intents, dto)
		case "fact":
			facts = append(facts, dto)
		case "finding":
			findings = append(findings, dto)
		}
	}
	writeJSON(w, 200, map[string]any{"intents": intents, "facts": facts, "findings": findings})
}

// taskScopeList devuelve las filas de alcance de una tarea (fuentes del denominador de la cobertura).
func (s *Server) taskScopeList(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store no está habilitado")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	rows, err := as.ListTaskScopeWithSources(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"scope": rows})
}

func (s *Server) taskScopeAdd(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store no está habilitado")
		return
	}
	var body struct {
		Kind   string `json:"kind"`
		Value  string `json:"value"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	ts, err := as.AddAgentScope(taskID, body.Kind, body.Value, body.Reason, "manual")
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, ts)
}

func (s *Server) taskScopeDelete(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store no está habilitado")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	scopeID, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "El id del alcance no es válido")
		return
	}
	deleted, err := as.DeleteTaskScope(taskID, scopeID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !deleted {
		writeErr(w, 404, "El elemento del alcance no existe")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) frontier(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	fr, _ := t.Store.Frontier(atoiDefault(r.URL.Query().Get("limit"), 100))
	writeJSON(w, 200, taskNodeDTOs(fr))
}

func (s *Server) findings(w http.ResponseWriter, r *http.Request) {
	// Sin el parámetro task → página global de «Hallazgos»: lee de la tabla independiente findings (los
	// hallazgos se conservan aunque se elimine la tarea).
	// Con el parámetro task → solo esa tarea (para las pestañas de resumen/hallazgos de la tarea), lee de
	// exploration_nodes (si la tarea existe, los nodos existen).
	q := r.URL.Query()
	taskParam := q.Get("task")
	if taskParam == "" {
		// Con page/limit → paginación en el servidor {items,total,...}; sin ellos → arreglo simple (para los
		// totales del dashboard, con la misma estrategia de compatibilidad que el endpoint de intents). El
		// filtrado y el orden se trasladan siempre a SQL.
		if q.Get("page") == "" && q.Get("limit") == "" {
			fs, _ := s.m.pg.ListFindings(500)
			assets := s.resolveFindingAssets(fs)
			out := make([]FindingDTO, 0, len(fs))
			for _, f := range fs {
				out = append(out, findingFromDB(f, assets))
			}
			writeJSON(w, 200, out)
			return
		}
		page := findingPaginationParam(q.Get("page"), 1, 0)
		limit := findingPaginationParam(q.Get("limit"), 20, 200)
		fs, total, err := s.m.pg.ListFindingsPage(findingFilterFromQuery(q), page, limit)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		assets := s.resolveFindingAssets(fs)
		out := make([]FindingDTO, 0, len(fs))
		for _, f := range fs {
			out = append(out, findingFromDB(f, assets))
		}
		writeJSON(w, 200, map[string]any{"items": out, "total": total, "page": page, "page_size": limit})
		return
	}
	t := s.m.ResolveTask(taskParam)
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	f, err := t.Store.ListByKind(db.KindFinding, 200)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	tid, _ := strconv.ParseInt(t.ID, 10, 64)
	meta, err := s.m.pg.FindingMetaByNodeID(tid)
	if err != nil {
		log.Printf("[findings] task=%s meta: %v", t.ID, err)
	}
	var aidSet []int64
	for _, m := range meta {
		aidSet = append(aidSet, m.AssetIDs...)
	}
	assets := s.resolveAssetIDs(aidSet)
	out := findingDTOsForTask(t, f, meta, assets)

	// Los hallazgos de tareas relacionadas son una vista viva de solo lectura. Los metadatos de procedencia
	// permiten que la interfaz de la tarea oculte las acciones de modificación y conserve ids estables.
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		nodes, listErr := source.Store.ListByKind(db.KindFinding, 200)
		if listErr != nil {
			writeErr(w, 500, listErr.Error())
			return
		}
		for _, node := range nodes {
			node.SourceTaskID = source.Task.TaskID
			node.Inherited = true
		}
		sourceMeta, metaErr := s.m.pg.FindingMetaByNodeID(source.Task.TaskID)
		if metaErr != nil {
			log.Printf("[findings] source_task=%d meta: %v", source.Task.TaskID, metaErr)
		}
		var sourceAssetIDs []int64
		for _, item := range sourceMeta {
			sourceAssetIDs = append(sourceAssetIDs, item.AssetIDs...)
		}
		out = append(out, findingDTOsForOwner(
			i64s(source.Task.TaskID),
			source.Task.Description,
			nodes,
			sourceMeta,
			s.resolveAssetIDs(sourceAssetIDs),
		)...)
	}
	writeJSON(w, 200, out)
}

// normFilter convierte el centinela "all" del frontend (y el vacío) en "" para que la capa de base de
// datos lo trate como sin filtro.
func normFilter(v string) string {
	if v == "all" {
		return ""
	}
	return v
}

// resolveFindingAssets carga todos los activos anclados por los hallazgos dados, indexados por id, para
// que cada DTO de hallazgo pueda mostrar las etiquetas de sus activos.
func (s *Server) resolveFindingAssets(fs []*db.DBFinding) map[int64]*db.Asset {
	var ids []int64
	for _, f := range fs {
		ids = append(ids, f.AssetIDs...)
	}
	return s.resolveAssetIDs(ids)
}

// resolveAssetIDs elimina ids duplicados y carga sus filas de activos en un mapa id→activo.
func (s *Server) resolveAssetIDs(ids []int64) map[int64]*db.Asset {
	assets := map[int64]*db.Asset{}
	seen := map[int64]bool{}
	var uniq []int64
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return assets
	}
	list, err := s.m.pg.Assets().GetByIDs(uniq)
	if err != nil {
		log.Printf("[findings] resolve assets: %v", err)
	}
	for _, a := range list {
		assets[a.ID] = a
	}
	return assets
}

// findingStats entrega los agregados de toda la tabla (tarjetas de estadísticas + filtro por clase de
// vulnerabilidad) para la página paginada de Hallazgos.
func (s *Server) findingStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.m.pg.FindingStats()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

// getFinding devuelve un hallazgo por su id en la tabla independiente (finding_id del DTO), con los
// activos anclados ya resueltos para mostrarlos.
func (s *Server) getFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "El id de la vulnerabilidad no es válido")
		return
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "La vulnerabilidad no existe")
		return
	}
	assets := s.resolveAssetIDs(f.AssetIDs)
	dto := findingFromDB(f, assets)
	if contextTaskID := strings.TrimSpace(r.URL.Query().Get("context_task")); contextTaskID != "" {
		contextTask := s.m.ResolveTask(contextTaskID)
		if contextTask == nil {
			writeErr(w, 404, "La tarea del contexto no existe")
			return
		}
		sourceTaskID, inherited, allowed := findingProvenanceInTask(contextTask, f.TaskID)
		if !allowed {
			writeErr(w, 404, "La vulnerabilidad no está disponible en el contexto de la tarea")
			return
		}
		dto.SourceTaskID = sourceTaskID
		dto.Inherited = inherited
	}
	writeJSON(w, 200, dto)
}

// findingsExport exporta las vulnerabilidades de la página de hallazgos.
//
//	scope   = filtered (conserva los filtros de la página) | all (todas) | selected (los ids marcados)
//	format  = md-single (un solo .md integrado) | md-zip (un .md por vulnerabilidad, en un zip)
//	          | csv | json
//	ids     = ids de finding separados por comas (obligatorio con scope=selected)
//	los filtros severity/status/vulnclass/task_id/q/sort son los mismos que en la lista (para scope=filtered).
func (s *Server) findingsExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := q.Get("scope")
	format := q.Get("format")

	var ids []int64
	var filter db.FindingFilter
	switch scope {
	case "selected":
		for _, part := range strings.Split(q.Get("ids"), ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				writeErr(w, 400, "El id de la vulnerabilidad no es válido: "+part)
				return
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			writeErr(w, 400, "No hay vulnerabilidades seleccionadas")
			return
		}
	case "all":
		// filter vacío = no se agrega ninguna condición.
	case "filtered", "":
		filter = findingFilterFromQuery(q)
	default:
		writeErr(w, 400, "Alcance no válido: "+scope)
		return
	}

	fs, err := s.m.pg.ListFindingsForExport(filter, ids)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	stage, err := os.MkdirTemp("", "artex-finding-export-")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer os.RemoveAll(stage)
	if err = s.evidenceStore().StageFindingsExport(r.Context(), fs, stage, format == "md-zip"); err != nil {
		evidenceError(w, err)
		return
	}
	now := time.Now()
	stamp := now.Format("20060102-150405")
	setDownload := func(contentType, filename string) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	}

	switch format {
	case "md-single":
		setDownload("text/markdown; charset=utf-8", "findings-"+stamp+".md")
		_, _ = w.Write([]byte(report.FindingsMarkdown(fs, now)))
	case "md-zip":
		path := filepath.Join(stage, "findings.zip")
		if err := buildFindingsEvidenceZip(path, fs, stage, now); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		file, err := os.Open(path)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer file.Close()
		setDownload("application/zip", "findings-"+stamp+".zip")
		http.ServeContent(w, r, "findings.zip", now, file)
	case "csv":
		setDownload("text/csv; charset=utf-8", "findings-"+stamp+".csv")
		_, _ = w.Write(report.FindingsCSV(fs))
	case "json":
		assets := s.resolveFindingAssets(fs)
		out := make([]FindingDTO, 0, len(fs))
		for _, f := range fs {
			for i := range f.TrafficBindings {
				f.TrafficBindings[i].Snapshot.ReqHead = ""
				f.TrafficBindings[i].Snapshot.RespHead = ""
			}
			out = append(out, findingFromDB(f, assets))
		}
		setDownload("application/json; charset=utf-8", "findings-"+stamp+".json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
	default:
		writeErr(w, 400, "Formato no válido: "+format)
	}
}

func findingProvenanceInTask(contextTask *Task, findingTaskID *int64) (sourceTaskID string, inherited, allowed bool) {
	if contextTask == nil || findingTaskID == nil {
		return "", false, false
	}
	contextID, err := strconv.ParseInt(contextTask.ID, 10, 64)
	if err != nil {
		return "", false, false
	}
	if *findingTaskID == contextID {
		return "", false, true
	}
	for _, sourceID := range contextTask.lifecycleSnapshot().SourceTaskIDs {
		if sourceID == *findingTaskID {
			return i64s(sourceID), true, true
		}
	}
	return "", false, false
}

// findingLineage devuelve el sub-DAG de exploración desde la raíz de la tarea hasta el nodo de este
// hallazgo (el nodo del hallazgo + todos sus ancestros + las aristas entre ellos), para que la página
// de detalle muestre "cómo se llegó a este hallazgo". {nodes,edges} vacío cuando el hallazgo no tiene
// nodo/tarea (p. ej. se eliminó la tarea de origen).
func (s *Server) findingLineage(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "El id de la vulnerabilidad no es válido")
		return
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "La vulnerabilidad no existe")
		return
	}
	empty := map[string]any{"nodes": []any{}, "edges": []any{}}
	if f.NodeID == nil || f.TaskID == nil {
		writeJSON(w, 200, empty)
		return
	}
	t := s.m.ResolveTask(i64s(*f.TaskID))
	if t == nil {
		writeJSON(w, 200, empty)
		return
	}
	nodes, edges, err := t.Store.FindingLineage(*f.NodeID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": taskNodeDTOs(nodes), "edges": edgeDTOs(edges)})
}

// patchFinding actualiza parcialmente un hallazgo: cualquier subconjunto de {status, severity}.
// El id es el de la tabla independiente findings (finding_id del DTO). Los cambios de severidad se
// replican en el nodo de exploración de origen para que la vista por tarea siga sincronizada. Devuelve
// el DTO del hallazgo actualizado.
func (s *Server) patchFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "El id de la vulnerabilidad no es válido")
		return
	}
	var body struct {
		Status    *string `json:"status"`
		Severity  *string `json:"severity"`
		Name      *string `json:"name"`
		VulnClass *string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "JSON no válido: "+err.Error())
		return
	}
	if body.Status == nil && body.Severity == nil && body.Name == nil && body.VulnClass == nil {
		writeErr(w, 400, "No hay nada que actualizar: indica status/severity/name/vulnclass")
		return
	}
	if body.Status != nil {
		if !db.ValidFindingStatus(*body.Status) {
			writeErr(w, 400, "Estado no válido: "+*body.Status)
			return
		}
		// Usa la versión con notificación: la actualización del estado y el «evento de notificación por cambio
		// de estado» se guardan en la misma transacción, para evitar una ventana en la que el estado ya cambió
		// pero el evento se perdió. Si falla el registro del evento, la actualización del estado no se ve
		// afectada; por eso solo se escribe en el log y no se devuelve error a quien llama.
		from, found, notified, err := s.m.pg.SetFindingStatusWithNotify(r.Context(), id, *body.Status)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if !found {
			writeErr(w, 404, "La vulnerabilidad no existe")
			return
		}
		if !notified && from != *body.Status {
			log.Printf("[notify] no se registró el evento de cambio de estado finding=%d %s→%s (el estado sí se actualizó)", id, from, *body.Status)
		}
	}
	if body.Severity != nil {
		if !db.ValidSeverity(*body.Severity) {
			writeErr(w, 400, "Severidad no válida: "+*body.Severity)
			return
		}
		n, err := s.m.pg.SetFindingSeverity(id, *body.Severity)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "La vulnerabilidad no existe")
			return
		}
	}
	if body.Name != nil {
		n, err := s.m.pg.SetFindingName(id, strings.TrimSpace(*body.Name))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "La vulnerabilidad no existe")
			return
		}
	}
	if body.VulnClass != nil {
		n, err := s.m.pg.SetFindingVulnClass(id, strings.TrimSpace(*body.VulnClass))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "La vulnerabilidad no existe")
			return
		}
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "La vulnerabilidad no existe")
		return
	}
	writeJSON(w, 200, findingFromDB(f, s.resolveAssetIDs(f.AssetIDs)))
}

// deleteFinding elimina un hallazgo (fila de findings + nodo de exploración de origen).
// id es el de la tabla independiente findings (finding_id del DTO).
func (s *Server) deleteFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "El id de la vulnerabilidad no es válido")
		return
	}
	n, err := s.m.pg.DeleteFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if n == 0 {
		writeErr(w, 404, "La vulnerabilidad no existe")
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
}

func (s *Server) intents(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		// Compatibilidad: forma de lista simple cuando no se puede resolver la tarea.
		writeJSON(w, 200, []any{})
		return
	}
	q := r.URL.Query()
	limit := min(atoiDefault(q.Get("limit"), 300), 500)
	// Sin parámetros de paginación → conserva la respuesta heredada de arreglo simple para que quienes ya
	// la usan (y el sondeo) sigan funcionando sin cambios.
	if q.Get("before") == "" && q.Get("page") == "" {
		in, err := t.Store.ListByKind(db.KindIntent, limit)
		if err != nil {
			log.Printf("[intents] task=%s limit=%d: %v", t.ID, limit, err)
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, taskNodeDTOs(in))
		return
	}
	// Forma paginada: ?before=<id> (o ?page como marcador) → {items, has_more}, para que la lista de
	// sesiones de workers pueda pasar del antiguo límite fijo de 300 al desplazarse. También incluye los
	// resultados inmutables de intenciones de tareas directamente relacionadas; esas filas nunca participan
	// en la frontera ni en la ruta de toma de esta tarea.
	before := int64(atoiDefault(q.Get("before"), 0))
	in, hasMore, err := taskIntentHistoryPage(t.Store, before, limit, false, 0)
	if err != nil {
		log.Printf("[intents] task=%s before=%d limit=%d: %v", t.ID, before, limit, err)
		writeErr(w, 500, err.Error())
		return
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		items, sourceMore, sourceErr := taskIntentHistoryPage(source.Store, before, limit, true, source.Task.TaskID)
		if sourceErr != nil {
			writeErr(w, 500, sourceErr.Error())
			return
		}
		in = append(in, items...)
		hasMore = hasMore || sourceMore
	}
	sort.Slice(in, func(i, j int) bool { return in[i].ID > in[j].ID })
	if len(in) > limit {
		in = in[:limit]
		hasMore = true
	}
	writeJSON(w, 200, map[string]any{"items": taskNodeDTOs(in), "has_more": hasMore})
}

func inheritedIntentResult(state string) bool {
	switch state {
	case "done", "blocked", "exhausted", "stopped":
		return true
	default:
		return false
	}
}

// inheritedGraphSnapshot expone el historial inmutable de las tareas de origen sin filtrar trabajo que
// siga abierto o en ejecución. Las aristas se filtran junto con los nodos para que la respuesta no
// pueda contener ids sueltos que revelen la topología oculta de intenciones vivas.
func inheritedGraphSnapshot(nodes []*db.Node, edges []db.Edge, sourceTaskID int64) ([]*db.Node, []db.Edge) {
	visible := make(map[int64]struct{}, len(nodes))
	filteredNodes := make([]*db.Node, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || (node.Kind == db.KindIntent && !inheritedIntentResult(node.State)) {
			continue
		}
		node.SourceTaskID = sourceTaskID
		node.Inherited = true
		visible[node.ID] = struct{}{}
		filteredNodes = append(filteredNodes, node)
	}
	filteredEdges := make([]db.Edge, 0, len(edges))
	for _, edge := range edges {
		if _, ok := visible[edge.From]; !ok {
			continue
		}
		if _, ok := visible[edge.To]; !ok {
			continue
		}
		filteredEdges = append(filteredEdges, edge)
	}
	return filteredNodes, filteredEdges
}

// taskIntentHistoryPage devuelve una página de una exploración, de lo más nuevo a lo más antiguo.
// Un origen puede tener muchas intenciones abiertas/en ejecución, así que se sigue paginando hasta
// reunir suficientes resultados históricos en lugar de filtrar su frontera hacia la interfaz.
func taskIntentHistoryPage(store *db.ExplorationStore, before int64, limit int, inherited bool, sourceTaskID int64) ([]*db.Node, bool, error) {
	if !inherited {
		return store.ListByKindPage(db.KindIntent, before, limit)
	}
	batch := max(limit, 300)
	cursor := before
	out := make([]*db.Node, 0, limit+1)
	for {
		page, more, err := store.ListByKindPage(db.KindIntent, cursor, batch)
		if err != nil {
			return nil, false, err
		}
		for _, node := range page {
			if !inheritedIntentResult(node.State) {
				continue
			}
			node.SourceTaskID = sourceTaskID
			node.Inherited = true
			out = append(out, node)
			if len(out) > limit {
				return out[:limit], true, nil
			}
		}
		if !more || len(page) == 0 {
			return out, false, nil
		}
		cursor = page[len(page)-1].ID
	}
}

// explorationGraph devuelve toda la cadena de exploración (grafo de la tarea) como nodos+aristas.
func (s *Server) explorationGraph(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{"nodes": []any{}, "edges": []any{}})
		return
	}
	nodes, err := t.Store.Nodes(2000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	edges, err := t.Store.Edges(5000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		sourceNodes, nodeErr := source.Store.Nodes(2000)
		if nodeErr != nil {
			writeErr(w, 500, nodeErr.Error())
			return
		}
		sourceEdges, edgeErr := source.Store.Edges(5000)
		if edgeErr != nil {
			writeErr(w, 500, edgeErr.Error())
			return
		}
		sourceNodes, sourceEdges = inheritedGraphSnapshot(sourceNodes, sourceEdges, source.Task.TaskID)
		nodes = append(nodes, sourceNodes...)
		edges = append(edges, sourceEdges...)
	}
	writeJSON(w, 200, map[string]any{"nodes": taskNodeDTOs(nodes), "edges": edgeDTOs(edges)})
}

// explorationNodes alimenta la pizarra de mensajes: los nodos de exploración propios de esta tarea como
// una serie temporal paginada (lo más nuevo primero, salvo con ?order=asc), filtrable por kind/state y
// por una subcadena del payload. Los nodos heredados quedan deliberadamente fuera: la pizarra informa
// lo que esta tarea hace en este momento, y paginar entre los almacenes de las tareas de origen dejaría
// al cursor sin sentido.
// La respuesta también incluye las aristas que tocan la página más los nodos vecinos a los que apuntan,
// para que cada fila pueda indicar de dónde salió y qué produjo.
func (s *Server) explorationNodes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 1)
	size := atoiDefault(q.Get("size"), 20)
	t := s.m.ResolveTask(q.Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{
			"items": []any{}, "total": 0, "page": page, "size": size,
			"edges": []any{}, "refs": map[string]any{},
		})
		return
	}
	filter := db.NodeFilter{
		Kinds:  csvValues(q.Get("kind")),
		States: csvValues(q.Get("state")),
		Query:  q.Get("q"),
		Asc:    q.Get("order") == "asc",
	}
	nodes, total, err := t.Store.NodesPage(filter, page, size)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	ids := make([]int64, 0, len(nodes))
	onPage := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
		onPage[n.ID] = true
	}
	edges, err := t.Store.EdgesTouching(ids)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	neighbourSet := map[int64]bool{}
	for _, e := range edges {
		if !onPage[e.From] {
			neighbourSet[e.From] = true
		}
		if !onPage[e.To] {
			neighbourSet[e.To] = true
		}
	}
	neighbourIDs := make([]int64, 0, len(neighbourSet))
	for id := range neighbourSet {
		neighbourIDs = append(neighbourIDs, id)
	}
	neighbours, err := t.Store.NodesByIDs(neighbourIDs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	refs := make(map[string]TaskNodeDTO, len(neighbours))
	for _, n := range neighbours {
		refs[i64s(n.ID)] = taskNodeDTO(n)
	}
	writeJSON(w, 200, map[string]any{
		"items":  taskNodeDTOs(nodes),
		"total":  total,
		"page":   page,
		"size":   size,
		"edges":  edgeDTOs(edges),
		"refs":   refs,
		"assets": s.nodeAnchoredAssets(t, append(ids, neighbourIDs...)),
	})
}

// nodeAnchoredAssets resuelve los exploration_anchors de los nodos dados en etiquetas de activos listas
// para mostrar, indexadas por id de nodo. Los anclajes son un adorno de procedencia para la pizarra de
// mensajes; un fallo aquí no debe costarle la página a quien llama, así que los errores se registran y
// se degradan a "sin activos".
func (s *Server) nodeAnchoredAssets(t *Task, nodeIDs []int64) map[string][]FindingAssetDTO {
	out := map[string][]FindingAssetDTO{}
	anchors, err := t.Store.NodeAssets(nodeIDs)
	if err != nil {
		log.Printf("[broadcast] node assets: %v", err)
		return out
	}
	var flat []int64
	for _, ids := range anchors {
		flat = append(flat, ids...)
	}
	assets := s.resolveAssetIDs(flat)
	for nodeID, ids := range anchors {
		if dtos := findingAssetDTOs(ids, assets); len(dtos) > 0 {
			out[i64s(nodeID)] = dtos
		}
	}
	return out
}

// csvValues separa un parámetro de consulta delimitado por comas y descarta las entradas vacías.
func csvValues(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// activity devuelve el registro de pasos de ejecución de los workers (incremental con ?since=seq).
func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{"items": []any{}, "cursor": 0})
		return
	}
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 300)
	var intentPtr *int64
	if iv := r.URL.Query().Get("intent"); iv != "" {
		if n, err := strconv.ParseInt(iv, 10, 64); err == nil {
			intentPtr = &n
		}
	}
	var (
		items  []db.Activity
		cursor int64
		err    error
	)
	if intentPtr != nil {
		items, cursor, err = t.Store.ActivityListWithSources(*intentPtr, since, limit)
	} else {
		items, cursor, err = t.Store.ActivityList(nil, since, limit)
	}
	if err != nil {
		log.Printf("[activity] task=%s since=%d limit=%d intent=%v: %v", t.ID, since, limit, intentPtr, err)
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor})
}

// parseActivitySession convierte una clave de sesión estable (main | plan | intent:<ID>) en un filtro
// de sesión para la base de datos. El agente de objetivos y el Planner están ambos bajo
// worker="planner" (la única sesión Plan); una sesión de Worker es una intención, identificada por el
// id de su nodo.
func parseActivitySession(sess string) (db.ActivitySessionFilter, bool) {
	switch {
	case sess == "" || sess == "main":
		// "main" a secas = el segmento actual; quien llama resuelve MainSeg mediante el almacén.
		return db.ActivitySessionFilter{Main: true}, true
	case strings.HasPrefix(sess, "main:"):
		seg, err := strconv.Atoi(strings.TrimPrefix(sess, "main:"))
		if err != nil || seg < 0 {
			return db.ActivitySessionFilter{}, false
		}
		return db.ActivitySessionFilter{Main: true, MainSeg: &seg}, true
	case sess == "plan":
		return db.ActivitySessionFilter{Worker: "planner"}, true
	case strings.HasPrefix(sess, "intent:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(sess, "intent:"), 10, 64)
		if err != nil {
			return db.ActivitySessionFilter{}, false
		}
		return db.ActivitySessionFilter{NodeID: &id}, true
	}
	return db.ActivitySessionFilter{}, false
}

// activitySessionStore resuelve una sesión de worker contra la tarea actual y sus orígenes directos.
// Planner/main siempre permanecen locales; las sesiones de intenciones heredadas son historial
// inmutable y usan la exploración de origen solo para lecturas.
func activitySessionStore(t *Task, filter db.ActivitySessionFilter) (*db.ExplorationStore, int64, error) {
	if filter.NodeID == nil {
		return t.Store, 0, nil
	}
	node, err := t.Store.GetNodeWithSources(*filter.NodeID)
	if err != nil {
		return nil, 0, err
	}
	if node == nil || node.Kind != db.KindIntent {
		return nil, 0, nil
	}
	if !node.Inherited {
		return t.Store, 0, nil
	}
	if !inheritedIntentResult(node.State) {
		return nil, 0, nil
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		return nil, 0, err
	}
	for _, source := range sources {
		if source.Task.TaskID == node.SourceTaskID {
			return source.Store, source.Task.TaskID, nil
		}
	}
	return nil, 0, nil
}

// activityHistory entrega una página del historial de actividad de una sesión, paginado en orden
// inverso.
// La página más reciente (sin ?before) abre una sesión; ?before=<id> trae la página anterior al
// desplazarse hacia arriba. snapshot_cursor es el id máximo a nivel de TAREA en el momento de la
// consulta: el cliente lo usa para abrir el único SSE de la tarea en since=snapshot_cursor, de modo que
// el historial (id<=cursor) y la cola en vivo (id>cursor) se unan sin huecos ni solapamientos.
func (s *Server) activityHistory(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	q := r.URL.Query()
	sess := q.Get("session")
	filter, ok := parseActivitySession(sess)
	if !ok {
		writeErr(w, 400, "La sesión no es válida")
		return
	}
	if filter.Main && filter.MainSeg == nil { // "main" a secas → el segmento actual
		seg, err := t.Store.CurrentMainSeg()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		filter.MainSeg = &seg
	}
	before := int64(atoiDefault(q.Get("before"), 0))
	limit := min(atoiDefault(q.Get("limit"), 200), 500) // tope para que una solicitud no pueda traer una porción sin límite
	store, sourceTaskID, err := activitySessionStore(t, filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if store == nil {
		writeErr(w, 404, "La sesión no existe")
		return
	}
	// El navegador sigue solo el difusor de esta tarea. El cursor de unión del SSE se mantiene local
	// incluso cuando la transcripción del worker abierta viene de una tarea relacionada.
	snapshot, err := t.Store.ActivityMaxID()
	if err != nil {
		log.Printf("[activity/history] task=%s session=%s snapshot: %v", t.ID, sess, err)
		writeErr(w, 500, err.Error())
		return
	}
	var items []db.Activity
	var hasMore bool
	if sourceTaskID > 0 {
		// Las sesiones de origen solo se pueden leer mientras la intención siga en estado terminal. La consulta
		// a la base de datos también quita de los datos heredados las filas de razonamiento y contabilidad del
		// modelo.
		items, hasMore, err = store.ActivityPageForTerminalIntent(*filter.NodeID, before, limit)
	} else {
		items, hasMore, err = store.ActivityPage(filter, before, limit)
	}
	if err != nil {
		log.Printf("[activity/history] task=%s session=%s before=%d limit=%d: %v", t.ID, sess, before, limit, err)
		writeErr(w, 500, err.Error())
		return
	}
	if sourceTaskID > 0 {
		for i := range items {
			items[i].SourceTaskID = sourceTaskID
			items[i].Inherited = true
		}
	}
	earliest := before
	if len(items) > 0 {
		earliest = items[0].ID
	}
	writeJSON(w, 200, map[string]any{
		"items":           activityDTOs(items),
		"snapshot_cursor": snapshot,
		"earliest_cursor": earliest,
		"has_more":        hasMore,
	})
}

// tokenStats devuelve el uso de tokens por worker (entrada/salida/lectura y escritura de caché) de una
// tarea: agente principal, planner y cada work#N.
func (s *Server) tokenStats(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{
			"workers":  []db.TokenUsage{},
			"sessions": []db.SessionTokenUsage{},
			"total":    tokenTotalDTO(db.TokenUsage{}),
		})
		return
	}
	stats, err := t.Store.TokenStatsByWorker()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	sessions, err := t.Store.TokenStatsBySession()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	total, err := t.Store.TokenTotal() // total de toda la tarea (todos los agentes)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"workers": stats, "sessions": sessions, "total": tokenTotalDTO(total)})
}

// tokenDailyStats devuelve el consumo global de tokens agregado por día calendario (UTC) de todas las
// tareas durante los últimos ?days=N días (30 de forma predeterminada).
func (s *Server) tokenDailyStats(w http.ResponseWriter, r *http.Request) {
	days := atoiDefault(r.URL.Query().Get("days"), 30)
	if s.m.pg == nil {
		writeJSON(w, 200, []any{})
		return
	}
	buckets, err := s.m.pg.TokenDailyAll(days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if buckets == nil {
		buckets = []db.DailyTokenBucket{}
	}
	writeJSON(w, 200, buckets)
}

// conversationTokens devuelve resúmenes de tokens por conversación para que el dashboard pueda sumar el
// uso del chat (conversaciones) a sus estadísticas de tokens por perfil y por día, que de otro modo
// cuentan solo el uso de las tareas (exploración).
func (s *Server) conversationTokens(w http.ResponseWriter, r *http.Request) {
	if s.m.pg == nil {
		writeJSON(w, 200, []any{})
		return
	}
	rows, err := s.m.pg.ConversationTokenSummaries()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

// streamActivity es la cola SSE en vivo: reproduce el historial posterior a ?since=<seq> y luego envía
// cada actividad nueva que se agrega a la tarea. El cursor seq hace que la unión entre historial y vivo
// no tenga huecos; al reconectar, el cliente pasa su último seq para recuperar los eventos descartados.
// El ?intent=<id> opcional limita el stream a una sesión de worker.
// getLogs devuelve las líneas recientes del registro del backend (Seq > since), con la más nueva al
// final.
func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 500)
	lines, cursor := logSink.recent(since, limit)
	writeJSON(w, 200, map[string]any{"items": lines, "cursor": cursor})
}

// getLogsHistory devuelve desde la base de datos líneas de registro más antiguas (anteriores a un db_id
// dado).
// GET /api/logs/history?before=<db_id>&limit=200
// Devuelve {items:[LogLine], has_more: bool}.
func (s *Server) getLogsHistory(w http.ResponseWriter, r *http.Request) {
	if s.m.pg == nil {
		writeJSON(w, 200, map[string]any{"items": []any{}, "has_more": false})
		return
	}
	before := int64(atoiDefault(r.URL.Query().Get("before"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 200)
	if limit > 500 {
		limit = 500
	}
	// Si no se indica before, devuelve las filas más recientes de la base de datos (igual que la
	// restauración del búfer circular).
	var (
		rows []*db.DBLog
		err  error
	)
	if before <= 0 {
		rows, err = s.m.pg.RecentLogs(limit)
	} else {
		rows, err = s.m.pg.ListLogsBefore(before, limit)
	}
	if err != nil {
		writeErr(w, 500, "db: "+err.Error())
		return
	}
	items := make([]LogLine, 0, len(rows))
	for _, r := range rows {
		items = append(items, LogLine{
			DBID:  r.ID,
			TS:    r.CreatedAt.Format(time.RFC3339),
			Level: r.Level,
			Tag:   r.Tag,
			Text:  r.Text,
		})
	}
	writeJSON(w, 200, map[string]any{"items": items, "has_more": len(rows) == limit})
}

// streamLogs es la cola SSE en vivo del registro del backend: reproduce el historial posterior a
// ?since=<seq> y luego envía cada línea nueva.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "La conexión no admite streaming")
		return
	}
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := logSink.subscribe()
	defer unsub()
	send := func(l LogLine) {
		b, _ := json.Marshal(l)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	lines, cursor := logSink.recent(since, 1000)
	for _, l := range lines {
		send(l)
	}
	if cursor > since {
		since = cursor
	}
	flusher.Flush()

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-ch:
			if !ok {
				return
			}
			if l.Seq <= since {
				continue
			}
			since = l.Seq
			send(l)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) streamActivity(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "La conexión no admite streaming")
		return
	}
	var intentPtr *int64
	if iv := r.URL.Query().Get("intent"); iv != "" {
		if n, err := strconv.ParseInt(iv, 10, 64); err == nil {
			intentPtr = &n
		}
	}
	// Precedencia del cursor: la reconexión automática del navegador envía Last-Event-ID (el último id que
	// recibió); se confía en él antes que en el parámetro de consulta para que la reconexión continúe
	// exactamente donde se cortó. Una conexión nueva o manual no trae ese encabezado y en su lugar pasa
	// since=<snapshot_cursor> de la página de historial.
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	if le := r.Header.Get("Last-Event-ID"); le != "" {
		if n, err := strconv.ParseInt(le, 10, 64); err == nil {
			since = n
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // desactiva el búfer del proxy

	// Se suscribe ANTES de reproducir el historial para no perder los eventos intermedios; elimina los
	// duplicados del solapamiento omitiendo los eventos del canal cuyo id ya se reprodujo.
	ch, unsub := s.engine.Broadcaster().Subscribe(t.ID)
	defer unsub()

	// Emite una línea SSE id: estándar para que el navegador la devuelva como Last-Event-ID al reconectar
	// automáticamente (ver la precedencia del cursor más arriba).
	sendSSE := func(a db.Activity) {
		b, _ := json.Marshal(activityDTO(a))
		fmt.Fprintf(w, "id: %d\ndata: %s\n\n", a.ID, b)
		flusher.Flush()
	}

	// Compensa por lotes lo acumulado en la base de datos después de `since` hasta ponerse al día. Este es
	// el hueco entre la instantánea del historial y la cola en vivo, NO la primera página del historial
	// (esa es el endpoint /activity/history). Una tarea larga puede tener mucho más que un lote, por eso se
	// usa un bucle en lugar de una sola lectura fija; ante un error de consulta se registra y se cierra
	// para que el cliente se reconecte y reintente desde su último id (la difusión puede perder eventos; la
	// base de datos es la fuente de verdad). Mientras tanto el Broadcaster sigue acumulando eventos en
	// vivo; la omisión id<=since de más abajo descarta los que esta reproducción ya cubrió.
	const replayBatch = 500
	for {
		items, cursor, err := t.Store.ActivityList(intentPtr, since, replayBatch)
		if err != nil {
			log.Printf("[activity/stream] task=%s replay since=%d: %v", t.ID, since, err)
			return
		}
		for _, a := range items {
			sendSSE(a)
		}
		if cursor > since {
			since = cursor
		}
		if len(items) < replayBatch {
			break
		}
	}
	flusher.Flush()

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case a, ok := <-ch:
			if !ok {
				return
			}
			if a.ID <= since {
				continue // ya reproducido
			}
			if intentPtr != nil && (a.NodeID == nil || *a.NodeID != *intentPtr) {
				continue // sesión acotada: solo los pasos de esta intención
			}
			since = a.ID
			sendSSE(a)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// activityDetail devuelve de forma diferida el blob de detalle completo de un paso.
func (s *Server) activityDetail(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "No hay tarea")
		return
	}
	seq, _ := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	d, err := taskActivityDetail(t, seq)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"detail": d})
}

// taskActivityDetail conserva el comportamiento heredado de las tareas locales (incluidas las filas de
// razonamiento), mientras que los detalles heredados se limitan a intenciones de workers en estado
// terminal.
// Esto evita que adivinar un id global de actividad exponga transcripciones del planner/main de origen
// o en curso.
func taskActivityDetail(t *Task, seq int64) (string, error) {
	return t.Store.ActivityDetailWithSources(seq)
}

func (s *Server) getTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"enabled": false, "exchanges": []any{}})
		return
	}
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 0)
	size := atoiDefault(q.Get("size"), 100)
	ex, matched, _ := tr.Page(traffic.PageQuery{
		Host:    q.Get("host"),
		Method:  q.Get("method"),
		Query:   q.Get("q"),
		Body:    q.Get("body"),
		Path:    q.Get("path"),
		Status:  q.Get("status"),
		RespMin: int64(atoiDefault(q.Get("resp_min"), -1)),
		RespMax: int64(atoiDefault(q.Get("resp_max"), -1)),
		Sort:    q.Get("sort"),
		Order:   q.Get("order"),
	}, page, size)
	count, _ := tr.Count() // total global, para la tarjeta de estadísticas
	writeJSON(w, 200, map[string]any{
		"enabled":   s.m.TrafficEnabled(), // refleja el interruptor de captura
		"proxy":     s.m.ProxyAddr(),
		"count":     count,   // total grabado (sin filtrar)
		"total":     matched, // filas que coinciden con el filtro actual (para la paginación)
		"page":      page,
		"size":      size,
		"exchanges": trafficDTOs(ex),
		"gaps":      tr.Gaps(), // hosts con tráfico que pasó sin grabarse
	})
}

// getTrafficHosts devuelve los hosts grabados distintos con sus cantidades, para el selector de
// objetivo de la página (elegir un host → filtrar la lista y luego eliminarlo).
func (s *Server) getTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"hosts": []any{}})
		return
	}
	hosts, err := tr.Hosts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"hosts": hosts})
}

// deleteTraffic elimina el tráfico grabado de todos los hosts que contienen la subcadena host de la
// consulta (el filtro de host de la página se basa en subcadenas, así que lo filtrado es lo que se
// elimina): filas del índice + árbol de archivos de cada host, y después recolecta los blobs a los que
// ya no hace referencia ningún intercambio restante. Host vacío → 400.
// Devuelve la cantidad de intercambios eliminados.
func (s *Server) deleteTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "La captura de tráfico está deshabilitada")
		return
	}
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	if host == "" {
		writeErr(w, 400, "Falta el host")
		return
	}
	n, err := tr.DeleteHost(host)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteTrafficHosts elimina el tráfico de un conjunto de hosts EXACTOS (cuerpo JSON {"hosts": [...]}):
// es la ruta por lotes para la eliminación con selección múltiple de la página. La coincidencia es
// exacta, así que elegir "api.example.com" nunca arrastra "api.example.com.cn".
// Devuelve la cantidad de intercambios eliminados.
func (s *Server) deleteTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "La captura de tráfico está deshabilitada")
		return
	}
	var req struct {
		Hosts []string `json:"hosts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "El cuerpo de la solicitud no es válido")
		return
	}
	hosts := make([]string, 0, len(req.Hosts))
	for _, h := range req.Hosts {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		writeErr(w, 400, "Faltan los hosts")
		return
	}
	n, err := tr.DeleteHostsExact(hosts)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteAllTraffic purga todos los intercambios grabados y luego compacta el índice para que el espacio
// de verdad se devuelva al sistema de archivos: un índice vacío es el único momento en que una
// reescritura completa resulta barata. La evidencia ya vinculada a un hallazgo vive en el almacén de
// evidencias y se deja intacta a propósito. Devuelve la cantidad de intercambios eliminados y los bytes
// de índice recuperados.
func (s *Server) deleteAllTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "La captura de tráfico está deshabilitada")
		return
	}
	n, reclaimed, err := tr.DeleteAll()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n, "reclaimed": reclaimed})
}

// getTrafficExchange devuelve la solicitud/respuesta completa sin procesar de un intercambio, leída
// bajo demanda del árbol de tráfico (los cuerpos no están en la lista paginada).
func (s *Server) getTrafficExchange(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "La captura de tráfico está deshabilitada")
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeErr(w, 400, "Falta el id")
		return
	}
	req, resp, err := tr.Get(id)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"req": req, "resp": resp})
}

// getTrafficBlob transmite un cuerpo demasiado grande por su sha256. Los cuerpos que superan el umbral
// en línea no los entrega el endpoint de intercambio (este devuelve una vista previa más un puntero
// "@blob sha256:<hash>"), así que es así como la interfaz los obtiene completos.
// Se transmite en lugar de cargarse en un búfer: son justo los cuerpos demasiado grandes para tenerlos
// en memoria.
func (s *Server) getTrafficBlob(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "La captura de tráfico está deshabilitada")
		return
	}
	hash := strings.TrimSpace(r.URL.Query().Get("hash"))
	if hash == "" {
		writeErr(w, 400, "Falta el hash")
		return
	}
	f, size, err := tr.Blob(hash)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", hash+".bin"))
	if _, err := io.Copy(w, f); err != nil {
		log.Printf("[traffic] se interrumpió la descarga del blob %s: %v", hash, err)
	}
}

// getSettings devuelve los ajustes de la aplicación en ejecución que la interfaz puede cambiar. La
// clave de la API de Brave se devuelve como un indicador booleano de presencia (brave_key_set), nunca
// el valor en sí, para que la interfaz pueda mostrar "configurada" sin devolver el secreto.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.settingsPayload())
}

func (s *Server) settingsPayload() map[string]any {
	on, backend, braveKey, tavilyKey, proxy := s.m.WebSearch()
	pyStored, _, _ := s.m.pg.GetSetting(settingPythonInterp)
	concOn, concLimit := s.m.ConcurrencyLimit()
	if concLimit == 0 {
		concLimit = defaultConcurrencyLimit // aunque esté desactivado, devuelve a la interfaz un valor predeterminado razonable
	}
	return map[string]any{
		"traffic_capture":          s.m.TrafficEnabled(),
		"agent_traffic_binding":    s.m.pg.GetBool(settingAgentTrafficBinding, false),
		"llm_record":               s.m.LLMRecordEnabled(),
		"web_search_enabled":       on,
		"web_search_backend":       backend,
		"brave_key_set":            strings.TrimSpace(braveKey) != "",
		"tavily_key_set":           strings.TrimSpace(tavilyKey) != "",
		"web_search_proxy":         proxy,                       // proxy de salida independiente (http/https/socks5); vacío = conexión directa
		"global_proxy":             s.m.GlobalProxy(),           // proxy de salida global (http/https/socks5), por el que pasa todo el tráfico hacia los objetivos; vacío = conexión directa
		"python_interpreter":       strings.TrimSpace(pyStored), // valor fijado por el usuario o automáticamente (vacío = usa la detección en ejecución)
		"workers":                  s.m.Workers(),               // cantidad de agentes de trabajo concurrentes (3 de forma predeterminada); se aplica a las tareas que se inicien después
		"task_concurrency_enabled": concOn,                      // interruptor del límite de concurrencia de tareas (desactivado de forma predeterminada)
		"task_concurrency_limit":   concLimit,                   // máximo de tareas en ejecución simultánea (5 de forma predeterminada al activarlo)
		// Rotación de LLM (conmutación por error). Desactivada de forma predeterminada; al activarla, los
		// agentes que usan la configuración global activa pasan solos a la siguiente configuración cuando la
		// actual no está disponible. bind_fallback solo tiene sentido con la rotación activada (desactivado de
		// forma predeterminada).
		"llm_pool_enabled":       s.m.LLMPoolEnabled(),
		"llm_pool_bind_fallback": s.m.LLMPoolBindFallback(),
		// Alcance de inyección de las restricciones de operación (todas activadas de forma predeterminada):
		// incorpora las restricciones allow/deny de esta tarea al prompt de sistema del agente correspondiente.
		"constraints_inject_planner": s.constraintInjectPlanner(),
		"constraints_inject_worker":  s.constraintInjectWorker(),
		// Función experimental: compactación de contexto noa impulsada por el modelo (desactivada de forma
		// predeterminada). Al activarla, noa se encarga de la compactación de contexto de los cuatro tipos de
		// agentes integrados a la plataforma y reemplaza la compaction integrada; se lee una vez por ejecución
		// y se aplica a las ejecuciones que se inicien después.
		"noa_compaction": s.m.NoaCompactionEnabled(),
		// Opciones globales de las notificaciones de vulnerabilidades por mensajería. Los canales en sí son
		// recursos independientes que se gestionan con /api/notify/*; aquí solo van las tres opciones que «se
		// aplican a todos los canales».
		"notify_enabled":             s.m.pg.GetBool(settingNotifyEnabled, true),
		"notify_public_base_url":     notifyPublicBaseURL(s.m.pg),
		"notify_digest_interval_min": notifyDigestIntervalMin(s.m.pg),
	}
}

// notifyPublicBaseURL lee la dirección externa que se usa en los enlaces de retorno de las
// notificaciones.
func notifyPublicBaseURL(pg *db.DB) string {
	v, _, _ := pg.GetSetting(settingNotifyPublicBaseURL)
	return v
}

// notifyDigestIntervalMin lee el período del resumen (minutos); si es inválido o no está configurado,
// recurre al valor predeterminado.
// Devuelve el valor predeterminado y no una cadena vacía para que la interfaz pueda poner el valor
// vigente en el campo.
func notifyDigestIntervalMin(pg *db.DB) int {
	v, ok, _ := pg.GetSetting(settingNotifyDigestMinutes)
	if !ok {
		return notifyDefaultDigestMinutes
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return notifyDefaultDigestMinutes
	}
	return n
}

// pgDetectPython vuelve a ejecutar la detección del intérprete, lo guarda y lo devuelve.
func (s *Server) pgDetectPython(w http.ResponseWriter, r *http.Request) {
	p := detectPython()
	if p == "" {
		writeErr(w, 404, "No se detectó python (ni python3 ni python están en PATH)")
		return
	}
	if err := s.m.pg.SetSetting(settingPythonInterp, p); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"python_interpreter": p})
}

// putSettings aplica un cambio de ajustes. Cambiar traffic_capture reconstruye los agentes (applyLLM)
// para que surta efecto el nuevo estado de proxy/herramientas de tráfico/prompt: cuando está
// desactivado, los agentes no reciben configuración de proxy, ni herramientas de tráfico, ni contenido
// sobre el proxy en el prompt.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrafficCapture      *bool `json:"traffic_capture"`
		AgentTrafficBinding *bool `json:"agent_traffic_binding"`
		LLMRecord           *bool `json:"llm_record"` // interruptor de grabación del LLM (desactivado de forma predeterminada); efecto inmediato, sin reconstruir los agentes
		// Búsqueda web. WebSearchEnabled/Backend activan la herramienta y eligen el backend; BraveKey/TavilyKey
		// son opcionales: omitirlas (null) deja intacta la clave guardada, y enviar "" la borra.
		WebSearchEnabled *bool   `json:"web_search_enabled"`
		WebSearchBackend *string `json:"web_search_backend"`
		BraveKey         *string `json:"brave_search_api_key"`
		TavilyKey        *string `json:"tavily_search_api_key"`
		WebSearchProxy   *string `json:"web_search_proxy"`   // proxy de salida independiente (http/https/socks5); null = sin cambios, "" = borrar
		GlobalProxy      *string `json:"global_proxy"`       // proxy de salida global (http/https/socks5); null = sin cambios, "" = borrar (conexión directa)
		PythonInterp     *string `json:"python_interpreter"` // ruta del intérprete de python para las herramientas de script personalizadas
		Workers          *int    `json:"workers"`            // cantidad de agentes de trabajo concurrentes (>0); se aplica a las tareas que se inicien después
		// Límite de concurrencia de tareas: máximo de tareas «en ejecución» al mismo tiempo. Desactivado = sin
		// límite; activado, las tareas nuevas que lo superan quedan en cola y se inician solas cuando hay
		// lugar.
		ConcurrencyEnabled *bool `json:"task_concurrency_enabled"`
		ConcurrencyLimit   *int  `json:"task_concurrency_limit"`
		// Interruptor de la rotación de LLM (conmutación por error) + interruptor de «recurrir también a la
		// cadena de rotación si falla la configuración asignada». Ambos exigen reconstruir la cadena de
		// proveedores para surtir efecto, así que pasan por la ruta changed → applyLLM de más abajo.
		LLMPoolEnabled      *bool `json:"llm_pool_enabled"`
		LLMPoolBindFallback *bool `json:"llm_pool_bind_fallback"`
		// Interruptores del alcance de inyección de las restricciones de operación (todos activados de forma
		// predeterminada); efecto inmediato (planner/worker los leen en cada ronda), sin reconstruir los
		// agentes.
		ConstraintsInjectPlanner *bool `json:"constraints_inject_planner"`
		ConstraintsInjectWorker  *bool `json:"constraints_inject_worker"`
		// Función experimental: interruptor de la compactación de contexto noa (desactivado de forma
		// predeterminada); se lee en cada ejecución y se aplica a las que se inicien después, sin reconstruir
		// los agentes.
		NoaCompaction *bool `json:"noa_compaction"`
		// Opciones globales de las notificaciones de vulnerabilidades por mensajería. El motor de entrega lee
		// las tres una vez por ronda, así que los cambios surten efecto de inmediato, sin reconstruir los
		// agentes ni reiniciar.
		NotifyEnabled    *bool   `json:"notify_enabled"`
		NotifyBaseURL    *string `json:"notify_public_base_url"`
		NotifyDigestMins *int    `json:"notify_digest_interval_min"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.ConstraintsInjectPlanner != nil {
		if err := s.m.pg.SetBool(settingConstraintsInjectPlanner, *req.ConstraintsInjectPlanner); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.ConstraintsInjectWorker != nil {
		if err := s.m.pg.SetBool(settingConstraintsInjectWorker, *req.ConstraintsInjectWorker); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NoaCompaction != nil {
		// Resolutor que se lee en cada ejecución: el cambio se aplica de inmediato a las ejecuciones que se
		// inicien después, sin reconstruir con applyLLM.
		if err := s.m.SetNoaCompaction(*req.NoaCompaction); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// Opciones globales de notificación: el motor de entrega las vuelve a leer en cada ronda, así que
	// surten efecto de inmediato sin reiniciar.
	if req.NotifyEnabled != nil {
		if err := s.m.pg.SetBool(settingNotifyEnabled, *req.NotifyEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyBaseURL != nil {
		// Siempre se quita la barra final: los enlaces de retorno se arman con fmt.Sprintf("%s/function/..."),
		// y conservar la barra final produciría rutas con doble barra como "//function/...".
		base := trimTrailingSlash(strings.TrimSpace(*req.NotifyBaseURL))
		if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			writeErr(w, 400, "La dirección de enlace de retorno debe empezar con http:// o https://")
			return
		}
		if err := s.m.pg.SetSetting(settingNotifyPublicBaseURL, base); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyDigestMins != nil {
		// Mínimo de 1 minuto: un período más corto equivale a notificar en tiempo real, y en ese caso
		// corresponde pasar el canal directamente al modo realtime.
		if *req.NotifyDigestMins < 1 || *req.NotifyDigestMins > 24*60 {
			writeErr(w, 400, "El período de resumen debe estar entre 1 y 1440 minutos")
			return
		}
		if err := s.m.pg.SetSetting(settingNotifyDigestMinutes, strconv.Itoa(*req.NotifyDigestMins)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.Workers != nil {
		if err := s.m.SetWorkers(*req.Workers); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if req.ConcurrencyEnabled != nil || req.ConcurrencyLimit != nil {
		// PUT parcial: los campos no enviados se completan con el valor actual, para que cambiar uno solo no
		// restablezca el otro.
		curOn, curLimit := s.m.ConcurrencyLimit()
		if curLimit == 0 {
			curLimit = defaultConcurrencyLimit
		}
		on, limit := curOn, curLimit
		if req.ConcurrencyEnabled != nil {
			on = *req.ConcurrencyEnabled
		}
		if req.ConcurrencyLimit != nil {
			limit = *req.ConcurrencyLimit
		}
		if err := s.m.SetConcurrency(on, limit); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// Reconcilia de inmediato una vez: al desactivarlo deja pasar todo lo que está en cola, y al subir el
		// límite inicia tareas para ocupar los lugares, sin esperar al siguiente tick.
		go s.reconcileConcurrency()
	}
	if req.PythonInterp != nil {
		if err := s.m.pg.SetSetting(settingPythonInterp, strings.TrimSpace(*req.PythonInterp)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.LLMRecord != nil {
		// El grabador lee este indicador en cada llamada, así que el cambio surte efecto de inmediato, sin
		// reconstruir con applyLLM.
		if err := s.m.SetLLMRecordEnabled(*req.LLMRecord); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	changed := false
	if req.LLMPoolEnabled != nil {
		if err := s.m.SetLLMPoolEnabled(*req.LLMPoolEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true // cambia la forma de la propia cadena de proveedores → reconstruir
	}
	if req.LLMPoolBindFallback != nil {
		if err := s.m.SetLLMPoolBindFallback(*req.LLMPoolBindFallback); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if req.LLMPoolEnabled != nil || req.LLMPoolBindFallback != nil {
		// El planner/worker de las tareas fijadas y los agentes de chat por perfil retienen proveedores
		// construidos con el estado ANTERIOR del interruptor: se descartan para que tomen el nuevo.
		s.invalidateProfileAgents()
	}
	if req.AgentTrafficBinding != nil {
		if err := s.m.pg.SetBool(settingAgentTrafficBinding, *req.AgentTrafficBinding); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.TrafficCapture != nil {
		if err := s.m.SetTrafficEnabled(*req.TrafficCapture); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if req.GlobalProxy != nil {
		// Un fallo de validación (esquema/host incorrecto) es un error del cliente, no un 500.
		if err := s.m.SetGlobalProxy(*req.GlobalProxy); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		changed = true // la salida con la captura desactivada queda fijada en los agentes al construirlos → reconstruir
	}
	if req.WebSearchEnabled != nil || req.WebSearchBackend != nil || req.BraveKey != nil || req.TavilyKey != nil || req.WebSearchProxy != nil {
		// Completa los campos no especificados con el estado actual para que un PUT parcial no los restablezca.
		on, backend, _, _, _ := s.m.WebSearch()
		if req.WebSearchEnabled != nil {
			on = *req.WebSearchEnabled
		}
		if req.WebSearchBackend != nil {
			backend = *req.WebSearchBackend
		}
		if err := s.m.SetWebSearch(on, backend, req.BraveKey, req.TavilyKey, req.WebSearchProxy); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if changed {
		// reconstruye los agentes para que surtan efecto el nuevo proxy/herramientas/prompt/búsqueda web (solo
		// si hay un LLM configurado).
		s.cfgMu.Lock()
		cfg, on := s.llmCfg, s.llmOn
		s.cfgMu.Unlock()
		if on {
			if err := s.applyLLM(cfg); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		}
	}
	writeJSON(w, 200, s.settingsPayload())
}

// testWebSearch ejecuta una búsqueda real de "test" con el backend/proxy/clave indicados (o los
// guardados actualmente) para verificar que la configuración de verdad llega a un backend de búsqueda,
// igual que testLLM. El backend y el proxy vienen de la solicitud (así se prueban los cambios del
// formulario sin guardar); las claves de API vacías recurren a los valores guardados para que el
// usuario no tenga que volver a escribirlas. Siempre responde 200 con {ok, error?, count?, backend?}.
func (s *Server) testWebSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Backend   string `json:"web_search_backend"`
		Proxy     string `json:"web_search_proxy"`
		BraveKey  string `json:"brave_search_api_key"`
		TavilyKey string `json:"tavily_search_api_key"`
	}
	// Un cuerpo vacío es válido: se recurre por completo a la configuración guardada más abajo.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		writeErr(w, 400, err.Error())
		return
	}
	_, backend, storedBraveKey, storedTavilyKey, _ := s.m.WebSearch()
	if strings.TrimSpace(req.Backend) != "" {
		backend = req.Backend
	}
	// El proxy se toma del formulario tal cual (vacío = conexión directa), así la prueba refleja
	// exactamente lo que se muestra, incluido un "borrar el proxy para probar la conexión directa"
	// intencional antes de guardar.
	proxy := strings.TrimSpace(req.Proxy)
	// Las claves de API son secretos que el formulario omite cuando ya están guardadas, así que se recurre
	// a las guardadas.
	braveKey := storedBraveKey
	if strings.TrimSpace(req.BraveKey) != "" {
		braveKey = req.BraveKey
	}
	tavilyKey := storedTavilyKey
	if strings.TrimSpace(req.TavilyKey) != "" {
		tavilyKey = req.TavilyKey
	}
	cfg := actool.WebSearchConfig{Backend: backend, BraveAPIKey: braveKey, TavilyAPIKey: tavilyKey, Proxy: proxy}
	// Tope estricto para que un proxy lento o bloqueado no pueda dejar colgada la solicitud.
	wall := 30 * time.Second
	// Las credenciales de deepseek no están en el formulario, vienen de la configuración de LLM activa;
	// además, cada búsqueda ejecuta una inferencia del modelo, por lo que el límite general de 30s queda
	// justo y se amplía solo para este caso. Aquí no se prejuzga si la configuración sirve: esta prueba es
	// precisamente el medio para que el usuario lo confirme, y si no funciona, el error de más abajo
	// informa más que cualquier predicción.
	probeQuery := "test"
	if strings.TrimSpace(backend) == deepSeekWebSearchBackend {
		cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, cfg.DeepSeekModel = s.m.deepSeekSearchCreds()
		wall = 120 * time.Second
		// Los términos de búsqueda los decide el propio modelo del lado de DeepSeek; "test" es tan vago que
		// haría que se salte la búsqueda y responda directamente.
		probeQuery = "DeepSeek company official website"
	}
	ctx, cancel := context.WithTimeout(r.Context(), wall)
	defer cancel()
	results, err := actool.WebSearchProbe(ctx, cfg, probeQuery, 3)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "backend": backend})
		return
	}
	if len(results) == 0 {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "La búsqueda devolvió 0 resultados (puede haber un límite de solicitudes o un problema con el proxy)", "backend": backend})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "count": len(results), "backend": backend})
}

// mainSessions lista los segmentos de conversación del agente principal de la tarea (de lo más nuevo a
// lo más antiguo) y el actual. El frontend los muestra como sesiones intercambiables bajo «Agente
// principal».
func (s *Server) mainSessions(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	list, err := t.Store.ListMainSessions()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	current := 0
	if len(list) > 0 {
		current = list[0].Seq // lo más nuevo primero
	}
	writeJSON(w, 200, map[string]any{"sessions": list, "current": current})
}

// newMainSession inicia un segmento nuevo de conversación con el agente principal. Solo avanza el
// contador de segmentos: el grafo de exploración, los activos y el objetivo de la tarea no se tocan,
// así que el agente principal continúa sobre la misma tarea con una transcripción y un contexto
// limpios.
func (s *Server) newMainSession(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden crear conversaciones")
		return
	}
	m, err := t.Store.NewMainSession()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"seq": m.Seq, "created_at": rfc3339(m.CreatedAt), "current": m.Seq})
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "No hay una tarea activa")
		return
	}
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden enviar mensajes")
		return
	}
	// Nota: la pausa de la tarea (paused) no bloquea la conversación con el agente principal. Su sesión de
	// orquestación es independiente de la pausa de planner/worker, y se puede seguir conversando durante la
	// pausa (pausar solo termina el turno que esté en curso, ver control()).
	var req struct {
		Message     string           `json:"message"`
		Attachments []chatAttachment `json:"attachments,omitempty"` // archivos subidos por la vía 1 (ruta relativa al directorio de trabajo de la tarea)
		Seg         *int             `json:"seg,omitempty"`         // segmento de la sesión principal de destino; si falta = el más reciente
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, req.Message)
	if !ok {
		return
	}
	// La admisión se serializa con la cancelación del chat que hace la eliminación. Marca cada turno de
	// chat como ocupado antes de su primera escritura de actividad/archivo, incluidos los turnos en modo de
	// reglas.
	// Si la eliminación gana la carrera, la segunda verificación de la barrera rechaza esta solicitud.
	s.chatMu.Lock()
	if s.engine.IsDeleting(t.ID) {
		s.chatMu.Unlock()
		writeErr(w, 409, "La tarea se está eliminando; no se pueden enviar mensajes")
		return
	}
	if s.chatBusy[t.ID] {
		s.chatMu.Unlock()
		writeErr(w, 409, "El agente principal está procesando el mensaje anterior; espera un momento")
		return
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: req.Message})
	s.chatBusy[t.ID] = true
	s.chatCancel[t.ID] = cancel
	s.chatMu.Unlock()

	// El turno pertenece al segmento del agente principal en el que el usuario esté conversando (cualquier
	// segmento es interactivo, como las conversaciones de chat de primer nivel). Se marca con él cada fila
	// mainagent para que la transcripción y la actividad de este turno queden en ese segmento.
	// Si falta seg (clientes antiguos), se recurre al segmento más nuevo.
	mainSeg := 0
	if req.Seg != nil && *req.Seg >= 0 {
		mainSeg = *req.Seg
	} else {
		mainSeg, _ = t.Store.CurrentMainSeg()
	}
	segPtr := &mainSeg

	// Persiste y difunde el turno humano para que la sesión de orquestación del agente principal sobreviva
	// a las recargas de página y se actualice en vivo: la conversación vive en el stream de actividad como
	// worker="mainagent" (la tabla de actividad por tarea, reproducida mediante SSE). Si hay adjuntos, el
	// Detail de la actividad lleva {text, attachments} para que la transcripción muestre las tarjetas de
	// adjuntos.
	humanTurn := userActivityWithAttachments("mainagent", req.Message, req.Attachments)
	humanTurn.MainSeg = segPtr
	s.engine.emitActivity(t, humanTurn)
	var ma *agent.MainAgent
	if s.taskRuntimeAvailable(t, "mainagent") {
		ma = s.agentsForTask(t).main
	}
	if ma != nil {
		// Ejecuta el agente sobre un ctx cancelable por turno (NO r.Context()): el turno puede tardar minutos
		// (bucle con varias herramientas), y atarlo al ciclo de vida de la solicitud hacía que una recarga de
		// página o el tiempo límite de un proxy lo cancelara a mitad de la ejecución ("context canceled"). Los
		// pasos y la respuesta final llegan en vivo por SSE (worker="mainagent"), así que el manejador responde
		// de inmediato y el navegador nunca necesita mantener abierta la solicitud.
		go func() {
			defer func() {
				s.finishTaskChat(t.ID, cancel)
			}()
			// emite cada paso (thinking/tool_use/tool_result/text/result) para que la sesión del agente principal
			// muestre su trabajo en vivo, como worker/planner. La respuesta final es el paso "result" capturado: no
			// se emite una respuesta aparte (quedaría duplicada).
			emit := func(rec db.Activity) {
				rec.MainSeg = segPtr
				s.engine.emitActivity(t, rec)
			}
			maTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
			resume := func() { s.reviveTask(t) } // set_goals agrega objetivos → devuelve la tarea a running
			// Agrega al mensaje que se envía al agente la lista de RUTAS ABSOLUTAS de los adjuntos subidos, con la
			// que puede abrir los archivos mediante Read/Bash.
			// taskDir = directorio de trabajo del agente (CWD), el mismo que usan chatUpload al guardar y
			// ensureRunDir.
			taskDir := filepath.Join(s.m.dir, "tasks", t.ID)
			agentMsg := composeAgentMessage(agentMessage, req.Attachments, taskDir)
			s.engine.BeginLLMCall(t.ID)
			_, err := ma.Chat(ctx, maTaskID, mainSeg, s.m.Assets(), t.Store, t.Goal, agentMsg, emit, t.Notify, resume, t.NotifyGoal, t.NotifyHint)
			s.engine.EndLLMCall(t.ID)
			if err != nil && ctx.Err() == nil {
				s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", IsError: true, Summary: "(Error del agente principal: " + err.Error() + ")", MainSeg: segPtr})
			}
		}()
		writeJSON(w, 202, map[string]any{"status": "accepted", "mode": "llm"})
		return
	}
	reply := s.fallbackChat(t, req.Message)
	s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: segPtr})
	s.finishTaskChat(t.ID, cancel)
	writeJSON(w, 200, map[string]any{"reply": reply, "mode": "rule"})
}

func (s *Server) cancelTaskChat(taskID string, cause error) bool {
	s.chatMu.Lock()
	cancel := s.chatCancel[taskID]
	if cancel != nil {
		cancel(cause)
	}
	s.chatMu.Unlock()
	return cancel != nil
}

func (s *Server) finishTaskChat(taskID string, cancel context.CancelCauseFunc) {
	cancel(agent.AbortChatTurnFinished)
	s.chatMu.Lock()
	delete(s.chatBusy, taskID)
	delete(s.chatCancel, taskID)
	s.chatMu.Unlock()
}

// taskChatStatus informa el estado autoritativo del turno del agente principal de la tarea.
// Las marcas de tiempo de actividad no son un indicador confiable, porque una llamada a herramienta o
// al LLM puede durar minutos sin emitir ningún evento intermedio.
func (s *Server) taskChatStatus(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "La tarea no existe")
		return
	}
	s.chatMu.Lock()
	running := s.chatBusy[t.ID]
	s.chatMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"running": running})
}

// stopChat aborta el turno en curso del agente principal de una tarea (botón de detención manual).
// Es el equivalente de pgStopConversation: cancela solo el turno actual; planner/workers no se ven
// afectados y siguen ejecutándose. El usuario puede enviar un mensaje nuevo de inmediato.
func (s *Server) stopChat(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.cancelTaskChat(t.ID, agent.AbortChatStoppedByUser) {
		writeJSON(w, 200, map[string]any{"status": "idle"})
		return
	}
	writeJSON(w, 200, map[string]any{"status": "stopping"})
}

// Comandos del modo de reglas. Se conservan los de las versiones en inglés y en chino.
var (
	intentCommands = []string{"intención", "intencion", "intent", "意图"}
	hintCommands   = []string{"pista", "hint", "提示"}
)

// commandText devuelve el texto que sigue a uno de los comandos. Compara por runas
// para no cortar un carácter acentuado y exige palabra completa en los comandos
// latinos: "intenta probar X" no es el comando "intent".
func commandText(msg string, commands []string) (string, bool) {
	runes := []rune(msg)
	for _, c := range commands {
		n := len([]rune(c))
		if len(runes) < n || strings.ToLower(string(runes[:n])) != c {
			continue
		}
		if len(runes) > n && c[0] < 0x80 && unicode.IsLetter(runes[n]) {
			continue
		}
		return strings.TrimLeft(string(runes[n:]), ":： \t\n"), true
	}
	return "", false
}

// fallbackChat es el manejador de dirección humana sin LLM: comandos simples + resumen de la situación.
func (s *Server) fallbackChat(t *Task, msg string) string {
	m := strings.TrimSpace(msg)
	if text, ok := commandText(m, intentCommands); ok {
		_, _ = t.Store.AddIntent(map[string]any{"summary": text}, 9, nil, "human")
		return "Se inyectó una intención de alta prioridad: " + text
	}
	if text, ok := commandText(m, hintCommands); ok {
		_, _ = t.Store.AddNode(db.KindHint, map[string]any{"text": text}, 0, "active", "human", nil)
		return "Se registró la pista; el planificador la leerá la próxima vez: " + text
	}
	assetCounts, _ := s.m.Assets().CountsByType()
	assets := 0
	for _, c := range assetCounts {
		assets += c
	}
	fnd, _ := t.Store.ListByKind(db.KindFinding, 1000)
	fr, _ := t.Store.Frontier(1000)
	return fmt.Sprintf("(Modo de reglas, sin LLM configurado) Situación actual: %d activos, %d intenciones por tomar, %d hallazgos confirmados.\nComandos disponibles: \"intención ...\" inyecta una intención y \"pista ...\" da una pista al planificador.", assets, len(fr), len(fnd))
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "No hay una tarea activa")
		return
	}
	findings, _ := t.Store.ListByKind(db.KindFinding, 1000) // solo vulnerabilidades (los hechos son KindFact, aparte, y no entran en el informe)
	counts := map[string]int{}
	for _, ty := range []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"} {
		ns, _ := s.m.Assets().QueryByType(ty, 100000, 0)
		if len(ns) > 0 {
			counts[ty] = len(ns)
		}
	}
	md := report.Markdown(report.Input{
		Title: t.Description, Goal: t.Goal, GeneratedAt: time.Now(),
		AssetCounts: counts, Findings: findings,
	})
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(md))
}

func (s *Server) getAudit(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	writeJSON(w, 200, map[string]any{"entries": t.Guard.Audit(), "attributions": t.Guard.Attributions()})
}

// gc es un stub que no hace nada (la GC aún no está implementada en el nuevo almacén de activos).
func (s *Server) gc(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"removed": 0})
}

// --- utilidades ---

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func atoiDefault(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}
