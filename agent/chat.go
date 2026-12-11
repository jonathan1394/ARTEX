package agent

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// ChatAgent es el ejecutor conversacional genérico, independiente de las tareas, que está detrás de
// la página de chat. Generaliza MainAgent.Chat: se puede chatear con cualquier agente (integrado O
// personalizado, por key), con el historial de varios turnos reanudado desde la transcripción. Es un
// ASISTENTE PURO: las herramientas base son las DefaultTools del SDK (Bash/Read/Write/Edit/
// LS/Glob/Grep) más los skills/MCP visibles para esa key; NO se inyecta contexto del grafo ni de la
// tarea de pentest (eso sigue siendo exclusivo de MainAgent).
type ChatAgent struct {
	prov           llm.Provider
	model          string
	workDir        string
	tx             *transcript.Store
	window         int
	proxyAddr      string
	proxyCACert    string
	webSearch      WebSearchOpts
	guard          *guard.Guard // opcional; nil desactiva los hooks de intercepción para el chat
	nonStreamingFn func() bool  // resolver: ¿usar la ruta sin streaming (Complete)? (nil = streaming)
	noaEnabledFn   func() bool  // resolver: ¿usar la compactación experimental noa? (nil = desactivada)
	maxTokensFn    func() int   // resolver: límite de salida por respuesta (nil/0 = no enviar límite)
}

func NewChatAgent(prov llm.Provider, model, workDir string, tx *transcript.Store, window int) *ChatAgent {
	return &ChatAgent{prov: prov, model: model, workDir: workDir, tx: tx, window: window}
}

// SetNonStreaming conecta un resolver que decide si las ejecuciones de chat usan la ruta del modelo
// sin streaming (true = sin streaming). nil/sin definir = streaming.
func (c *ChatAgent) SetNonStreaming(fn func() bool) { c.nonStreamingFn = fn }

func (c *ChatAgent) nonStreaming() bool { return c.nonStreamingFn != nil && c.nonStreamingFn() }

// SetNoaEnabled conecta un resolver que decide si las ejecuciones de chat usan el mecanismo
// experimental de compresión de contexto noa. nil/sin definir = desactivado (compactación integrada).
// Se lee en cada ejecución para que el interruptor de los ajustes tenga efecto sin reconstruir el
// agente.
func (c *ChatAgent) SetNoaEnabled(fn func() bool) { c.noaEnabledFn = fn }

// SetMaxTokens conecta un resolver para el límite de salida por respuesta. nil/sin definir o 0 = no
// enviar límite y dejar que decida el endpoint. Se lee en cada ejecución, igual que nonStreaming.
func (c *ChatAgent) SetMaxTokens(fn func() int) { c.maxTokensFn = fn }

func (c *ChatAgent) maxTokens() int {
	if c.maxTokensFn == nil {
		return 0
	}
	return c.maxTokensFn()
}

// SetProxy dirige WebFetch/Bash del agente de chat al proxy de registro, junto con el certificado CA
// en el que confía (addr vacío = directo). Se mantiene por paridad con los demás agentes.
func (c *ChatAgent) SetProxy(addr, caCert string) { c.proxyAddr, c.proxyCACert = addr, caCert }

// SetWebSearch selecciona el backend de web_search para el agente de chat (desactivado de forma
// predeterminada).
func (c *ChatAgent) SetWebSearch(o WebSearchOpts) { c.webSearch = o }

// SetGuard adjunta un guard (con las reglas de intercepción configuradas por el usuario) a este
// agente de chat. Se debe llamar antes de Chat; es seguro llamarla varias veces.
func (c *ChatAgent) SetGuard(g *guard.Guard) { c.guard = g }

// chatWorkDirSpec devuelve un aviso sobre el directorio de trabajo que se agrega al system prompt de
// todos los agentes de chat. Es equivalente a artifactSpec, pero sin la redacción propia del pentest
// ("payload", «capturar el cuerpo de la respuesta»), que resultaría extraña en un asistente general.
func chatWorkDirSpec(workDir string) string {
	return "\n\n**Norma para los archivos generados**: cuando necesites escribir archivos, hazlo siempre en el directorio de trabajo " + workDir + " (es el CWD predeterminado: las rutas relativas caen aquí y también puedes usar esta ruta absoluta); no escribas en /tmp ni en otras rutas absolutas."
}

// chatSystem renderiza el cuerpo del prompt gestionado en la BD para agentKey. Los agentes
// personalizados no tienen un valor predeterminado por key en el código, así que
// DefaultAssistantPrompt es el respaldo del renderizado.
func chatSystem(agentKey, dataDir, workDir string) string {
	return renderSystem(agentKey, DefaultAssistantPrompt, chatVars{DataDir: dataDir, Now: nowStr()}) + chatWorkDirSpec(workDir)
}

// chatVars lleva las variables de ejecución a las que puede hacer referencia el prompt de un agente
// personalizado. DataDir (raíz de datos del servidor) + Now (hora del servidor, actualizada en cada
// turno) son las universales; cualquier otro {{.X}} falla al renderizar y se recurre a
// DefaultAssistantPrompt.
type chatVars struct{ DataDir, Now string }

// Chat ejecuta UN turno de una conversación con el agente identificado por agentKey, reanudando el
// historial previo asociado a sessionID. maxTurns es el presupuesto de pasos del agente por turno
// (0 = sin límite). maxDuration es el presupuesto de tiempo real de ejecución por turno (0 = sin
// límite); el temporizador se reinicia cada vez que se llama a Chat, así que un mensaje nuevo del
// usuario siempre inicia una cuenta regresiva nueva. webSearch controla la búsqueda en la red para
// ESTE agente (el backend y la key globales siguen viniendo de la configuración del agente de chat,
// pero cada agente decide si está activada). emit recibe cada paso de la ejecución (thinking /
// tool_use / tool_result / text / result), etiquetado con la key del agente como carril de worker.
func (c *ChatAgent) Chat(ctx context.Context, agentKey, sessionID, message string, maxTurns int, maxDuration time.Duration, webSearch bool, emit func(db.Activity)) (string, error) {
	// condiciona las opciones globales de búsqueda web al indicador propio de este agente.
	ws := c.webSearch
	if !webSearch {
		ws.Enabled = false
	}

	// Directorio de trabajo por sesión: <workDir>/sessions/<sessionID>/
	// Aísla las escrituras de archivos entre conversaciones, igual que los workers usan i<intentID>/.
	sessionWorkDir := filepath.Join(c.workDir, "sessions", sessionID)
	_ = os.MkdirAll(sessionWorkDir, 0o755)
	ctx = intercept.WithReviewWorkingDirectory(ctx, sessionWorkDir)

	// Asistente puro: DefaultTools como base; AugmentTools agrega los skills/MCP visibles para la key y
	// permite que la tabla tools de la BD filtre o reemplace. Las DefaultTools no tienen filas en la
	// tabla tools, así que siempre pasan.
	base := actool.DefaultTools()
	ctx = WithRunInfo(ctx, RunInfo{SessionID: sessionID})
	tools, def, cleanup := AugmentTools(ctx, agentKey, base)
	defer cleanup()

	system, boundary := deferredSystem(chatSystem(agentKey, c.workDir, sessionWorkDir), def)
	opts := agentcore.Options{
		Provider:        c.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // pasa por el proxy de registro para dejar rastro; carga la CA del proxy para verificar los certificados HTTPS refirmados por el MITM
		WebFetchProxy:   c.proxyAddr,
		WebFetchCACert:  c.proxyCACert,
		// Búsqueda en internet (opcional). ddgs no necesita key; brave-free necesita BraveKey; tavily
		// necesita TavilyKey. WebSearchProxy es un proxy de salida independiente (http/https/socks5), sin
		// relación con el proxy MITM que registra el tráfico; si está vacío, la conexión es directa.
		EnableWebSearch:       ws.Enabled,
		WebSearchBackend:      ws.Backend,
		BraveSearchAPIKey:     ws.BraveKey,
		TavilySearchAPIKey:    ws.TavilyKey,
		DeepSeekSearchBaseURL: ws.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  ws.DeepSeekAPIKey,
		DeepSeekSearchModel:   ws.DeepSeekModel,
		WebSearchProxy:        ws.Proxy,
		BashEnv:               proxyEnv(c.proxyAddr, c.proxyCACert), // los subcomandos de Bash usan el proxy + confían en la CA de forma predeterminada
		WorkingDir:            sessionWorkDir,
		MaxTurns:              maxTurns,
		MaxDuration:           maxDuration,
		Compaction:            compactionConfig(c.window),
		Todos:                 actool.NewTodoStore(),
		// La salida grande de las herramientas se vuelca a cmd-output/ dentro del directorio de la sesión.
		// El límite de truncamiento es el predeterminado del SDK (30000 caracteres de tool.Capture).
		ToolOutputDir: filepath.Join(sessionWorkDir, "cmd-output"),
		// Al agotar el presupuesto (pasos) → el SDK ejecuta el cierre: produce un resumen de una frase. El
		// prompt y el número de rondas de cierre se pueden editar en la administración según la key de este
		// agente (cada agente personalizado tiene los suyos; vacío/0 usa el valor general predeterminado: 10
		// rondas).
		Settlement:   wrapupSettlement(agentKey, nil),
		NonStreaming: c.nonStreaming(), // si este profile elige sin streaming, se usa Provider.Complete
		MaxTokens:    c.maxTokens(),    // 0 = no enviar límite; decide el valor predeterminado del servidor
	}
	if c.guard != nil {
		opts.Hooks = c.guard.Hooks()
	}
	if c.tx != nil { // guarda la conversación humano↔IA sin procesar; un archivo acumulativo por hilo
		opts.Transcript = c.tx
		opts.SessionID = sessionID
	}
	// Función experimental: al activarla, noa se encarga de la compresión del contexto (los archivos se
	// concentran en <workDir>/noa/<SessionID>, de forma persistente).
	enableNoa(&opts, c.noaEnabledFn, c.workDir, "chat-"+sessionID, noaWarn("chat-"+sessionID))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	// Recarga la conversación previa para que el agente tenga contexto entre turnos (cada Chat es una
	// sesión nueva). Primer turno: aún no hay archivo → Resume no carga nada y continúa.
	if c.tx != nil {
		_ = s.Resume(sessionID)
	}
	// Vuelve a desbloquear los MCP condicionados a un skill a partir de las llamadas previas a Skill()
	// del historial recargado, para que las herramientas reveladas sigan disponibles en la sesión nueva.
	seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
	text, _, err := captureRunSession(ctx, s, message, func(r db.Activity) {
		if emit != nil {
			r.Worker = agentKey
			emit(r)
		}
	})
	return text, err
}
