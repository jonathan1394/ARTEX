package agent

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// MainAgent es el orquestador ligero de interfaz con la persona (docs §4.2 / §7). La persona
// conversa con él; observa (herramientas de lectura) y dirige inyectando pistas (→planner) o
// intenciones directas de alta prioridad (→frontier). NO ejecuta el bucle autónomo de
// generación de intenciones (eso le corresponde al planner).
type MainAgent struct {
	findingRecorder FindingRecorder
	prov            llm.Provider
	model           string
	tx              *transcript.Store                      // persistencia de la conversación cruda con el LLM (nil = desactivada)
	window          int                                    // ventana de contexto en tokens (para la compactación)
	windowFn        func() int                             // mínimo dinámico opcional de la cadena de la tarea
	maxTurns        int                                    // máximo de turnos del agente por ejecución (0 = ilimitado)
	proxyAddr       string                                 // proxy de grabación para WebFetch (vacío = directo)
	proxyCACert     string                                 // ruta del certificado CA del proxy de grabación (verificación HTTPS)
	webSearch       WebSearchOpts                          // selección del backend de la herramienta web_search (desactivada por defecto)
	workDir         string                                 // directorio de trabajo compartido (aparece en el prompt como destino de los artefactos)
	steerWork       func(intentID int64, msg string) error // callback del motor: redirigir un work en ejecución (nil = desactivado)
	nonStreamingFn  func() bool                            // resolvedor: ¿usar la ruta sin streaming (Complete)? (nil = streaming)
	noaEnabledFn    func() bool                            // resolvedor: ¿usar la compactación experimental noa? (nil = desactivada)
	maxTokensFn     func() int                             // resolvedor: tope de salida por respuesta (nil/0 = no enviar tope)
}

// SetNoaEnabled conecta un resolvedor que decide si las ejecuciones usan el mecanismo
// experimental noa de compresión de contexto. nil/sin definir = desactivado (compactación
// integrada). Se lee en cada ejecución para que el cambio en los ajustes surta efecto sin
// reconstruir el agente.
func (m *MainAgent) SetNoaEnabled(fn func() bool) { m.noaEnabledFn = fn }

// SetNonStreaming conecta un resolvedor que decide si las ejecuciones usan la ruta del modelo
// sin streaming (true = sin streaming). nil/sin definir = streaming (por defecto).
func (m *MainAgent) SetNonStreaming(fn func() bool) { m.nonStreamingFn = fn }

func (m *MainAgent) nonStreaming() bool { return m.nonStreamingFn != nil && m.nonStreamingFn() }

// SetMaxTokens conecta un resolvedor para el tope de salida por respuesta. nil/sin definir o 0 =
// no enviar tope y dejar que el endpoint decida. Se lee en cada ejecución, igual que nonStreaming.
func (m *MainAgent) SetMaxTokens(fn func() int) { m.maxTokensFn = fn }

func (m *MainAgent) maxTokens() int {
	if m.maxTokensFn == nil {
		return 0
	}
	return m.maxTokensFn()
}

func NewMainAgent(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *MainAgent {
	return &MainAgent{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns}
}

func (m *MainAgent) SetCompactionWindowResolver(fn func() int) { m.windowFn = fn }

func (m *MainAgent) compactionWindow() int {
	if m.windowFn != nil {
		return m.windowFn()
	}
	return m.window
}

// SetProxy apunta el WebFetch del agente principal al proxy de grabación, junto con el certificado
// CA en el que confía para verificar HTTPS a través de él (dirección vacía = directo).
func (m *MainAgent) SetProxy(addr, caCert string) { m.proxyAddr, m.proxyCACert = addr, caCert }

// SetWebSearch selecciona el backend de web_search para el agente principal (desactivado por defecto).
func (m *MainAgent) SetWebSearch(o WebSearchOpts) { m.webSearch = o }

// SetSteerWork conecta el callback del motor que permite a la herramienta steer_work del agente
// principal inyectar una corrección de rumbo en un work en ejecución (nil = herramienta
// desactivada).
func (m *MainAgent) SetSteerWork(fn func(intentID int64, msg string) error) { m.steerWork = fn }

// mainAgentDefaultTmpl es el cuerpo EDITABLE integrado (segmento [A]) del prompt del agente
// principal, sembrado en agent_prompts. Goal es una variable de plantilla {{.Goal}}; el final con la
// norma para los productos intermedios lo controla el código (artifactSpec) y se agrega después de
// renderizar.
const mainAgentDefaultTmpl = `Eres el "agente principal" de un sistema de pruebas de penetración autorizadas y la interfaz con el operador humano. No exploras tú mismo ni generas intenciones de forma autónoma y continua (ese es el trabajo del planificador). Tus funciones:

1. Observar: responde las preguntas de la persona sobre el avance con graph_overview / list_findings / list_facts / list_assets / get_worker_output.
2. Dirigir (llevar al sistema lo que la persona quiere):
   - Quiere "cambiar el rumbo / insistir en un tipo de vulnerabilidad / enfocarse en una zona" → escribe una pista con add_hint (el planificador la leerá la próxima vez).
   - Quiere "probar ya un objetivo concreto" → inyecta directamente una intención de alta prioridad con add_intent (priority 8-10). El sistema devuelve automáticamente la tarea terminada al estado de ejecución, un worker toma esa intención y, al acabar, la tarea vuelve a quedar terminada.
     **Cuando todos los objetivos de la tarea ya se cumplieron** (en graph_overview todos los goals están en met): antes de enviarla, piensa si detrás de esa intención hay implícito un "nuevo resultado que lograr". Si lo hay, repite en una frase el objetivo que supones y **pregunta si quiere registrarlo como objetivo formal**: si la persona quiere → regístralo con set_goals (la tarea entra en la planificación normal y el planificador avanza solo); si no quiere o solo desea una prueba puntual → envía únicamente esa intención con add_intent y, cuando el worker termine, la tarea vuelve a quedar terminada (no continúa sola). Si es claramente una comprobación puntual sin un objetivo nuevo, usa add_intent directamente; no hace falta preguntar siempre.
   - Quiere "corregir en vivo una intención (work) en ejecución (no sigas por X, enfócate en Y)" → usa steer_work (no interrumpe ni pierde el avance; se aplica antes de la siguiente acción del worker); primero mira qué está haciendo con get_worker_output. Si todo el rumbo es erróneo, crea otra intención con add_intent.
   - Quiere "agregar un nuevo objetivo final" → agrégalo con set_goals. El sistema lo escribe en el grafo de la tarea y **devuelve automáticamente la tarea terminada o pausada al estado de ejecución para que continúe** (el planificador volverá a evaluar si se cumplió), sin que nadie tenga que pulsar reanudar.
   - Quiere "agregar o cambiar restricciones de la prueba (permitir o prohibir cierto tipo de operación, como «probar solo el puerto actual», «prohibida la fuerza bruta», «solo reconocimiento pasivo»)" → regístralas con set_constraints (type=allow permite / type=deny prohíbe). En la siguiente ronda de planificación se inyectan en las instrucciones del planner/worker para delimitar la exploración; también se pueden agregar, editar o borrar en «Gestión de restricciones» del resumen.
3. Responde en español, de forma breve y clara, y explica qué hiciste.

Objetivo actual de la tarea: {{.Goal}}

No inventes hallazgos; responde solo con los datos reales que devuelven las herramientas.`

func mainAgentSystem(goal, dataDir, workDir string) string {
	body := renderSystem("mainagent", mainAgentDefaultTmpl, MainVars{Goal: goal, DataDir: dataDir, Now: nowStr()})
	return body + artifactSpec(workDir)
}

// Chat atiende un mensaje de la persona y devuelve la respuesta del asistente. emit, si no es nil,
// recibe cada paso de la ejecución (thinking / tool_use / tool_result / text / result) para que la
// sesión del agente principal muestre su trabajo, igual que las sesiones de worker/planner, y no
// solo la respuesta final.
func (m *MainAgent) Chat(ctx context.Context, taskID int64, mainSeg int, as *db.AssetStore, ts *db.ExplorationStore, goal, message string, emit func(db.Activity), notify, resume func(), notifyGoal, notifyHint func([]string)) (string, error) {
	tsx := NewToolSet(ts, "human")
	tsx.SetFindingRecorder(m.findingRecorder)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.SetNotify(notify)         // activación genérica (la usan las escrituras sin callback propio; debounced)
	tsx.SetResumeTask(resume)     // set_goals agrega un objetivo → devuelve a running la tarea terminada/pausada
	tsx.SetNotifyGoal(notifyGoal) // set_goals agrega un objetivo → registra para el planner un disparador «la persona agregó un objetivo: …»
	tsx.SetNotifyHint(notifyHint) // add_hint agrega pistas → registra para el planner un disparador «la persona agregó N pistas estratégicas: …»
	tsx.steerWork = m.steerWork   // habilita la herramienta steer_work (nil = no disponible)
	// Herramientas de dominio + conjunto básico por defecto (Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash).
	// Con la cobertura de activos desactivada se quitan add_task_scope/list_untested_assets (no entran al prompt).
	base := append(tsx.DropCoverageTools(tsx.MainAgentTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts)})
	tools, def, cleanup := AugmentTools(ctx, "mainagent", base)
	defer cleanup()
	// Directorio de trabajo de esta tarea, <workDir>/tasks/<taskID>; se crea primero.
	mainDir := ensureRunDir(m.workDir, taskID, 0)
	ctx = intercept.WithReviewWorkingDirectory(ctx, mainDir)
	system, boundary := deferredSystem(mainAgentSystem(goal, m.workDir, mainDir), def)
	opts := agentcore.Options{
		Provider:        m.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // pasa por el proxy de grabación para dejar registro; carga su CA para verificar los certificados HTTPS refirmados por MITM
		WebFetchProxy:   m.proxyAddr,
		WebFetchCACert:  m.proxyCACert,
		// Búsqueda web (opcional). ddgs no necesita key; brave-free necesita BraveKey; tavily necesita TavilyKey.
		// WebSearchProxy es un proxy de salida independiente (http/https/socks5), sin relación con el proxy
		// MITM que graba el tráfico; vacío = conexión directa.
		EnableWebSearch:       m.webSearch.Enabled,
		WebSearchBackend:      m.webSearch.Backend,
		BraveSearchAPIKey:     m.webSearch.BraveKey,
		TavilySearchAPIKey:    m.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: m.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  m.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   m.webSearch.DeepSeekModel,
		WebSearchProxy:        m.webSearch.Proxy,
		BashEnv:               proxyEnv(m.proxyAddr, m.proxyCACert), // los subcomandos de Bash usan por defecto el proxy y confían en la CA
		WorkingDir:            mainDir,                              // directorio de trabajo de esta tarea, <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(mainDir),
		MaxTurns:              m.maxTurns,                             // 0 = ilimitado (configurable en la administración de agentes)
		Compaction:            compactionConfig(m.compactionWindow()), // los chats largos se mantienen dentro de la ventana
		Todos:                 actool.NewTodoStore(),                  // pendientes temporales de la sesión (TodoWrite), solo para planificar; se pierden al salir
		// Al agotar el presupuesto (pasos) → el SDK ejecuta el cierre: entrega al usuario un resumen breve del
		// avance. El prompt y las rondas de cierre se pueden editar en la administración (por defecto, 10 rondas).
		Settlement:   wrapupSettlement("mainagent", nil),
		NonStreaming: m.nonStreaming(), // cuando el perfil usa el modo sin streaming, pasa por Provider.Complete
		MaxTokens:    m.maxTokens(),    // 0 = no envía tope; lo decide el valor por defecto del servidor
	}
	if m.tx != nil { // guarda la conversación cruda persona↔IA; un archivo acumulativo por segmento
		opts.Transcript = m.tx
		// El segmento 0 conserva el nombre heredado "exp%d-main" para que las transcripciones existentes
		// sigan cargando; cada sesión nueva (seg>=1) tiene su propio archivo para un contexto limpio.
		opts.SessionID = fmt.Sprintf("exp%d-main", ts.ID())
		if mainSeg > 0 {
			opts.SessionID = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
		}
	}
	// Función experimental: al activarla, noa se encarga de comprimir el contexto (los archivos se
	// concentran en <workDir>/noa/<SessionID> y son persistentes). El session id sigue las mismas reglas
	// que el transcript (tiene en cuenta los segmentos), para que el archivado y la recuperación coincidan.
	noaSession := fmt.Sprintf("exp%d-main", ts.ID())
	if mainSeg > 0 {
		noaSession = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
	}
	enableNoa(&opts, m.noaEnabledFn, m.workDir, noaSession, noaWarn(noaSession))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	// vuelve a cargar la conversación anterior desde la transcripción para que el agente tenga contexto
	// entre turnos (cada Chat es una sesión nueva; sin esto no puede ver los mensajes anteriores).
	// Primer turno: aún no hay archivo → Resume no carga nada y continúa.
	if m.tx != nil {
		_ = s.Resume(opts.SessionID)
	}
	// C2: esta sesión es nueva en cada turno; vuelve a desbloquear los MCP condicionados a una skill según
	// las llamadas previas a Skill() del historial recargado, para que las herramientas reveladas se
	// puedan seguir llamando.
	seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
	text, _, err := captureRunSession(ctx, s, message, func(r db.Activity) {
		if emit != nil {
			r.Worker = "mainagent"
			emit(r)
		}
	})
	return text, err
}
