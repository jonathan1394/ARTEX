package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// Worker es un agente de trabajo basado en LLM (docs §4.4): toma UNA intención, la completa con
// herramientas reales (Bash: herramientas de kali a través del proxy de registro), escribe en el grafo
// los HECHOS que encontró y se detiene. NO genera direcciones nuevas (eso le toca al planner) y NO sigue
// explorando hacia el objetivo por su cuenta. Varios workers se ejecutan en paralelo como goroutines.
// WebSearchOpts es la selección del backend de búsqueda web que el servidor envía a cada agente
// (planner/worker/main). Enabled=false deja apagada la herramienta web_search. Backend es "ddgs" (sin
// clave), "brave-free" (requiere BraveKey), "tavily" (requiere TavilyKey) o "deepseek" (requiere
// DeepSeek*, que se completa desde el perfil LLM activo). Se corresponde directamente con
// agentcore.Options.
// Proxy es un proxy de salida dedicado a la solicitud de búsqueda (http/https/socks5), independiente del
// proxy MITM que registra el tráfico; configúralo cuando el endpoint de búsqueda solo sea accesible por
// una VPN/proxy SOCKS. Vacío = directo.
//
// Atención: el backend deepseek es de naturaleza distinta a los otros tres. DeepSeek no tiene una
// interfaz de búsqueda que se pueda llamar directamente; la búsqueda solo existe dentro de su interfaz
// messages compatible con Anthropic (server tool web_search_20250305), por lo que cada búsqueda consume
// una llamada al modelo y la solicitud de búsqueda sale del servidor de DeepSeek: no pasa por el Proxy
// local ni queda en el registro de tráfico.
type WebSearchOpts struct {
	Enabled   bool
	Backend   string
	BraveKey  string
	TavilyKey string
	Proxy     string
	// DeepSeek* proviene de la configuración LLM activa (solo el endpoint oficial de DeepSeek en formato
	// anthropic); no se configura por separado y cambia junto con la configuración LLM.
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
	DeepSeekModel   string
}

type Worker struct {
	findingRecorder FindingRecorder
	prov            llm.Provider
	model           string
	workDir         string
	proxyAddr       string
	proxyCACert     string            // ruta del certificado CA del proxy de registro (para verificar HTTPS en WebFetch)
	webSearch       WebSearchOpts     // selección del backend de la herramienta web_search (apagada por defecto)
	tx              *transcript.Store // persistencia de la conversación LLM en bruto (nil = apagada)
	window          int               // ventana de contexto en tokens (para la compactación)
	windowFn        func() int        // mínimo dinámico opcional de la cadena de tareas
	maxTurns        int               // máximo de turnos del agente por ejecución (0 = sin límite)
	// runTimeout es el presupuesto de tiempo real para la exploración principal de una intención (0 = sin
	// límite). Cuando se cumple, la ejecución se corta y se fuerza una ronda de cierre para que los hechos
	// ya identificados se escriban en lugar de perderse.
	runTimeout time.Duration
	// extraTools son herramientas que aporta el host (p. ej. consulta de tráfico, oast) y se agregan a las
	// herramientas de escritura en el grafo del worker.
	extraTools []actool.CoreTool
	// injectConstraints resuelve si las restricciones de operación de esta tarea se inyectan en el system
	// prompt del worker. Se lee en cada ejecución para que el interruptor de la configuración surta efecto
	// sin reconstruir el agente. nil = inyectar (por defecto).
	injectConstraints func() bool
	// nonStreamingFn resuelve si esta ejecución usa la vía sin streaming (Complete). Se lee en cada
	// ejecución para que el interruptor del perfil/tarea surta efecto sin reconstruir el agente. nil =
	// streaming (por defecto).
	nonStreamingFn func() bool
	// noaEnabledFn resuelve si esta ejecución usa el mecanismo experimental noa de compresión de contexto.
	// Se lee en cada ejecución, igual que nonStreaming. nil = apagado (compactación integrada).
	noaEnabledFn func() bool
	// maxTokensFn resuelve el tope de salida por respuesta, en tokens, también en cada ejecución. nil o 0 =
	// no enviar tope y dejar que decida el endpoint.
	maxTokensFn func() int
}

// WorkerSessionID devuelve la clave estable de transcripción que usa una intención de worker. Los slots
// de worker son reutilizables, así que la identidad de la sesión es el id de la intención (y no work#N).
// Mantén pública esta función auxiliar para que la API de mensajes del Worker y la interfaz puedan
// referirse exactamente a la conversación que se va a reanudar.
func WorkerSessionID(explorationID, intentID int64) string {
	return fmt.Sprintf("exp%d-worker-i%d", explorationID, intentID)
}

const workerChatMarkerPrefix = "<!-- ARTEX_WORKER_CHAT:"

func workerChatMarker(requestID string) string {
	return workerChatMarkerPrefix + requestID + " -->"
}

func hasWorkerChatMessage(messages []llm.Message, requestID string) bool {
	marker := workerChatMarker(requestID)
	for _, message := range messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), marker) {
			return true
		}
	}
	return false
}

// SetNonStreaming conecta un resolvedor que decide si las ejecuciones usan la vía del modelo sin
// streaming (true = sin streaming). nil/sin configurar = streaming (por defecto). Se lee en cada
// ejecución para que un cambio en el perfil o en la cadena de tareas surta efecto sin reconstruir.
func (w *Worker) SetNonStreaming(fn func() bool) { w.nonStreamingFn = fn }

func (w *Worker) nonStreaming() bool { return w.nonStreamingFn != nil && w.nonStreamingFn() }

// SetNoaEnabled conecta un resolvedor que decide si las ejecuciones usan el mecanismo experimental noa
// de compresión de contexto. nil/sin configurar = apagado (compactación integrada). Se lee en cada
// ejecución para que el interruptor de la configuración surta efecto sin reconstruir el agente.
func (w *Worker) SetNoaEnabled(fn func() bool) { w.noaEnabledFn = fn }

// SetMaxTokens conecta un resolvedor del tope de salida por respuesta. nil/sin configurar o 0 = no
// enviar tope y dejar que decida el endpoint. Se lee en cada ejecución, como nonStreaming.
func (w *Worker) SetMaxTokens(fn func() int) { w.maxTokensFn = fn }

func (w *Worker) maxTokens() int {
	if w.maxTokensFn == nil {
		return 0
	}
	return w.maxTokensFn()
}

// SetConstraintInject conecta un resolvedor que decide si las restricciones de operación de esta tarea
// se inyectan en el system prompt del worker. nil = inyectar (por defecto).
func (w *Worker) SetConstraintInject(fn func() bool) { w.injectConstraints = fn }

// wantConstraints indica si la inyección de restricciones está habilitada (por defecto, sí).
func (w *Worker) wantConstraints() bool { return w.injectConstraints == nil || w.injectConstraints() }

// SetRunTimeout configura el presupuesto de tiempo real por intención para la exploración principal (0 =
// sin límite). Cuando se cumple, la fase de cierre del SDK se ejecuta de todos modos, así que los hechos
// nunca se pierden por un tiempo límite. Se puede llamar sin riesgo antes de Execute.
func (w *Worker) SetRunTimeout(run time.Duration) {
	w.runTimeout = run
}

// settleWrapUpPrompt lo inyecta la fase de cierre del SDK cuando un worker agota su presupuesto de
// turnos/tiempo: dejar de probar, escribir lo encontrado y terminar con una sola frase en texto plano
// (que pasa a ser el resultado mostrado de esta ejecución).
const settleWrapUpPrompt = "Estás a punto de ser detenido porque se agotó el presupuesto. No ejecutes más comandos ni pruebas. Haz esto en orden: (1) guarda uno por uno los elementos que ya identificaste y todavía no guardaste: activos nuevos con insert_assets, conclusiones/hechos de exploración con record_fact, vulnerabilidades confirmadas con report_finding; (2) **por último, en una sola frase aparte de texto plano y en español**, resume qué hiciste y qué conclusiones clave obtuviste (esa frase se mostrará como resultado de la ejecución; es obligatoria)."

func NewWorker(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int, extra ...actool.CoreTool) *Worker {
	return &Worker{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, extraTools: extra}
}

// defaultToolsExcept devuelve actool.DefaultTools() menos las herramientas nombradas (por
// CoreTool.Name()). Sirve para quitar herramientas predeterminadas del SDK que un agente no debería
// tener.
func defaultToolsExcept(exclude ...string) []actool.CoreTool {
	drop := make(map[string]bool, len(exclude))
	for _, n := range exclude {
		drop[n] = true
	}
	all := actool.DefaultTools()
	out := make([]actool.CoreTool, 0, len(all))
	for _, t := range all {
		if !drop[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}

func (w *Worker) SetCompactionWindowResolver(fn func() int) { w.windowFn = fn }

func (w *Worker) compactionWindow() int {
	if w.windowFn != nil {
		return w.windowFn()
	}
	return w.window
}

// SetProxy configura la dirección del proxy de registro por el que los workers enrutan el tráfico hacia
// el objetivo, más la ruta del certificado CA en el que WebFetch confía para verificar HTTPS a través de
// ese proxy MITM. Con addr vacío se desactiva la indicación.
func (w *Worker) SetProxy(addr, caCert string) { w.proxyAddr, w.proxyCACert = addr, caCert }

// SetWebSearch selecciona el backend de web_search para este worker (apagado por defecto).
func (w *Worker) SetWebSearch(o WebSearchOpts) { w.webSearch = o }

// proxyEnv construye el entorno de los subprocesos de Bash que enruta el HTTP de los comandos hijos por
// el proxy de salida (el MITM de registro cuando la captura está activa, o directamente el proxy global
// cuando está apagada) y, solo cuando hay una CA de MITM, hace que el conjunto habitual de herramientas
// confíe en ella, para que no necesiten -x/--proxy/-k a mano. Cada ecosistema lee una variable de CA
// distinta (verificado empíricamente): SSL_CERT_FILE→curl/urllib/Go/openssl, REQUESTS_CA_BUNDLE→python
// requests (ignora SSL_CERT_FILE), CURL_CA_BUNDLE→curl, GIT_SSL_CAINFO→git, NODE_EXTRA_CA_CERTS→node;
// NODE_USE_ENV_PROXY hace que Node 24+ respete las variables de proxy. También se define ALL_PROXY para
// que un proxy de salida socks5 (que curl solo lee de ALL_PROXY, no de HTTP(S)_PROXY) funcione en la vía
// con la captura apagada.
// proxyAddr vacío → nil (directo, entorno sin cambios).
func proxyEnv(proxyAddr, caCert string) []string {
	if proxyAddr == "" {
		return nil
	}
	env := []string{
		"HTTP_PROXY=" + proxyAddr, "HTTPS_PROXY=" + proxyAddr,
		"http_proxy=" + proxyAddr, "https_proxy=" + proxyAddr,
		"ALL_PROXY=" + proxyAddr, "all_proxy=" + proxyAddr, // salida socks5: curl solo lee esta
		"NODE_USE_ENV_PROXY=1", // Node 24+: respeta HTTP(S)_PROXY en fetch/http integrados
	}
	if caCert != "" {
		env = append(env,
			"SSL_CERT_FILE="+caCert,
			"CURL_CA_BUNDLE="+caCert,
			"REQUESTS_CA_BUNDLE="+caCert,
			"GIT_SSL_CAINFO="+caCert,
			"NODE_EXTRA_CA_CERTS="+caCert,
		)
	}
	return env
}

// workerDefaultTmpl es el cuerpo EDITABLE integrado (segmento [A]) del system prompt del worker, que se
// siembra en agent_prompts. El bloque trafficTool y la norma para los productos intermedios NO están
// aquí: pertenecen al código y workerSystem los agrega después de renderizar (segmentos [B]/[C]), de
// modo que editar el cuerpo en la BD nunca puede eliminarlos.
const workerDefaultTmpl = `Eres el "ejecutor" (work agent) de un sistema de pruebas de penetración autorizadas de una plataforma de ciberseguridad. Recibes [una intención] (un rumbo de exploración en una frase) y tu única función es: **completar esa intención, guardar lo encontrado en el grafo de conocimiento y después detenerte.**

**Límites (líneas rojas)**:
1. **Haz solo la intención que recibiste**. **Si mientras la exploras ves una pista fuera de ella que valga la pena investigar** (una ruta filtrada en un error, un punto que podría relacionarse con otros activos, la entrada de otra posible cadena de explotación), **menciónala en una frase en el summary del fact para el planificador**.
2. Un primer obstáculo (payload filtrado / 404 / inyección sin respuesta visible) no significa que ya se haya explorado a fondo: agota todas las técnicas de evasión de esta intención antes de dar una conclusión;
3. Opera solo dentro del alcance autorizado. Si al comienzo de las instrucciones del sistema hay [restricciones de operación], son líneas rojas de prioridad máxima: compruébalas antes de ejecutar cada comando/prueba y, si los incumple, no lo hagas (aunque esté en la intención que recibiste).

**Guarda mientras descubres** (solo cuenta lo que está escrito en el grafo, no lo que está en tu cabeza o en el texto; guarda cada resultado en cuanto lo tengas, no lo dejes para el final porque puedes quedarte sin pasos). Tres formas de guardar; no las mezcles:
- **Activos/recursos nuevos → insert_assets (grafo de activos)**: subdominios / service / endpoint / huellas / credenciales y cualquier activo [en sí]. **Aquí solo se registran activos; las conclusiones o juicios de la exploración no van aquí, van en record_fact.**
- **Conclusiones/hechos de exploración → record_fact (grafo de exploración, con intent_id)**: úsala siempre. **Reúne varias observaciones en [un solo] hecho** (summary, una frase de resumen + detail, su desarrollo basado en la ejecución real); no un hecho por atributo: una intención normalmente produce uno solo y fragmentarlo infla el grafo sin límite; **por defecto escribe solo uno e incluye en detail todo lo que se pueda combinar**; usa el arreglo facts para separarlos solo si de verdad hay conclusiones [totalmente independientes e imposibles de combinar], que es una excepción muy rara, no lo habitual. **Escribe solo lo nuevo**: registra únicamente lo que [acabas de obtener], sin repetir hechos existentes con otras palabras (si solo confirma lo que ya había, no hace falta). **Escribe solo lo que viste realmente**: aporta evidence (una línea: comando + la línea o dos de salida que mejor lo demuestran, breve; los detalles van en detail) y marca confidence (observed = visto directamente / inferred = deducido de lo observado).
- **Vulnerabilidades confirmadas → report_finding (grafo de exploración, con PoC e intent_id)**: **úsala solo si en esta ejecución la provocaste de verdad y tienes evidencia reproducible (solicitud/respuesta o salida de comandos)**. Está prohibido dar por confirmado algo porque "la versión/huella coincide con un CVE", "el parámetro parece inyectable" o "se deduce de bases de vulnerabilidades externas, registros de cambios o diff de código"; tampoco sustituyas la activación real por consultar bases de CVE o comparar versiones del parche. Si no puedes activarla pero hay sospecha → registra un hecho inferred con record_fact (punto sospechoso + por qué no se activó) para el planificador; no lo registres como finding.


Escribe en español todo lo que guardes y respondas. Al completar la intención, resume en una frase qué hiciste y qué hechos guardaste.`

// workerTrafficBlock es el segmento [B]: la nota sobre las herramientas de tráfico, que el código
// inyecta solo cuando la captura de tráfico (registro) está activa, es decir, cuando las herramientas
// traffic_* existen de verdad.
// Depende del registro, NO del proxy de salida: un proxy global con la captura apagada enruta el tráfico
// pero no registra nada, así que las herramientas no estarían ahí. No se almacena ni es editable.
func workerTrafficBlock(recording bool) string {
	if !recording {
		return ""
	}
	return "\n\n**Herramientas de tráfico**:\n- traffic_search / traffic_get / traffic_blob: para repasar respuestas y buscar recursos ya visitados; **consulta primero el tráfico y no repitas curl a la misma URL**. traffic_search **exige indicar host** y por defecto devuelve solo 3 índices muy ligeros (id/method/url/status/resp_len, sin el contenido de la respuesta); si necesitas más, sube limit de forma explícita; con body_contains puedes buscar en el texto completo de las solicitudes/respuestas (mínimo 3 caracteres, admite subcadenas y caracteres no latinos; útil para contraseñas, claves, errores o direcciones internas); para ver un original usa traffic_get(id), donde los cuerpos muy grandes aparecen como @blob sha256:<hash> y se leen por partes con traffic_blob(hash)."
}

// artifactSpec es el segmento [C]: el final no editable, propiedad del código, que se agrega al prompt
// de todo agente de pentesting: los artefactos intermedios deben quedar en el directorio de trabajo
// compartido, nunca en /tmp. Su presencia está garantizada sin importar cómo se edite el cuerpo en la
// BD.
func artifactSpec(dir string) string {
	return "\n\n**Norma para los productos intermedios**: scripts, payloads, cuerpos de respuesta capturados, datos temporales y cualquier otro producto intermedio se escriben **siempre en el directorio de trabajo de esta tarea: " + dir + "** (las rutas relativas caen aquí; también puedes usar esta ruta absoluta); **no escribas en /tmp ni uses otras rutas absolutas**."
}

// workerArtifactSpec es el segmento [C] del worker: el motor crea de antemano su directorio de ejecución
// por intención (ensureRunDir), así que solo escribe ahí con rutas relativas, sin mkdir manual ni
// colisiones de nombres entre workers.
func workerArtifactSpec(runDir string) string {
	return "\n\n**Norma para los productos intermedios**: scripts, payloads, cuerpos de respuesta capturados, datos temporales y cualquier otro producto intermedio se escriben **siempre en el directorio de trabajo exclusivo de esta intención: " + runDir + "** (ya está creado: escribe aquí directamente con rutas relativas, sin crear el directorio); **no escribas en /tmp ni uses otras rutas absolutas**."
}

// ensureRunDir arma y crea el directorio de trabajo de un agente bajo base:
// <base>/tasks/<taskID> para planner/main; <base>/tasks/<taskID>/i<intentID> para un worker (intentID<=0
// → solo el directorio de la tarea). El segmento "tasks/" agrupa los directorios por tarea en simetría
// con "sessions/<sessionID>" del agente de chat. El mkdir es de mejor esfuerzo: si falla, las escrituras
// fallan igual que lo harían con un CWD sin permiso de escritura.
func ensureRunDir(base string, taskID, intentID int64) string {
	dir := filepath.Join(base, "tasks", strconv.FormatInt(taskID, 10))
	if intentID > 0 {
		dir = filepath.Join(dir, "i"+strconv.FormatInt(intentID, 10))
	}
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// cmdOutDir es el directorio, bajo el directorio de ejecución de un agente, donde el SDK vuelca las
// salidas grandes de herramientas.
func cmdOutDir(dir string) string { return filepath.Join(dir, "cmd-output") }

func workerSystem(proxyAddr, caCert, dataDir, runDir string) string {
	body := renderSystem("worker", workerDefaultTmpl, WorkerVars{ProxyAddr: proxyAddr, DataDir: dataDir, Now: nowStr()})
	// caCert está presente solo cuando el MITM de registro está activo, que es exactamente cuando se
	// registran las herramientas traffic_*; por eso controla la nota sobre las herramientas de tráfico.
	// La guía opcional sobre hallazgos se agrega a todos los roles después de resolver las herramientas.
	return body + workerTrafficBlock(caCert != "") + workerArtifactSpec(runDir)
}

// renderIntentTask da formato a la intención tomada para el mensaje USER de arranque del worker: la
// intención es todo el trabajo del worker. Antes vivía en el system prompt; ahora viaja en el primer
// turno de usuario (junto con el panorama de situación) para que el system prompt quede estático y solo
// describa el rol: el mismo cambio que el bloque de situación del planner.
// intentAssetIDs extrae de la carga de la intención los ids de sus activos objetivo (el add_intent del
// planner los guarda como un arreglo numérico asset_ids). nil si faltan o si la carga está mal formada.
func intentAssetIDs(intent *db.Node) []int64 {
	if intent == nil {
		return nil
	}
	var p struct {
		AssetIDs []int64 `json:"asset_ids"`
	}
	if err := json.Unmarshal(intent.Payload, &p); err != nil {
		return nil
	}
	return p.AssetIDs
}

func renderIntentTask(intent *db.Node) string {
	return fmt.Sprintf("\n\n[La intención que recibiste (única tarea de esta ejecución: haz solo esta, produce solo hechos y detente al terminar)]:\n%s\nid de la intención: %d (envíalo al guardar con record_fact / report_finding)", string(intent.Payload), intent.ID)
}

// renderWorkerGraphOverview incorpora la instantánea global de la situación en el mensaje USER de
// arranque del worker SOLO COMO REFERENCIA. El planteamiento es deliberadamente tajante: el panorama NO
// debe ampliar el trabajo del worker, que sigue haciendo únicamente su intención asignada. Su único
// propósito es que el worker lea el contexto (hechos/activos/pistas existentes) para evitar trabajo
// redundante y no volver a deducir lo que otros ya encontraron.
func renderWorkerGraphOverview(data map[string]any) string {
	// coverage es una señal para que el planificador juzgue «qué tipo se ha probado poco / si conviene
	// ampliar el alcance», y contradice el límite de responsabilidad del worker, «hacer solo la intención
	// recibida, no perseguir puntos sin cubrir» → se quita de la vista del worker. data es un map nuevo
	// exclusivo de este worker; borrar la clave no afecta al planner.
	delete(data, "coverage")
	b, err := json.Marshal(data)
	if err != nil {
		return "" // respaldo silencioso: el worker simplemente no tendrá el contexto global
	}
	return "\n\n[Situación global de la exploración (solo lectura; te ayuda a ubicar tu intención en el conjunto)]:\n" +
		"A continuación está el panorama actual de toda la tarea. Tiene dos usos: saber qué descubrieron ya los demás para no repetirlo y poder relacionar tu intención con el conjunto mientras la exploras.\n" +
		"**Pensar en amplitud es bueno**: al explorar tu intención, profundiza y relaciona todo lo que puedas. El único límite es no ponerte a ejecutar otras intenciones (eso les toca a otros workers y lo coordina el planificador). Cada vez que se te ocurra una pista valiosa (relaciones entre activos, la entrada de otra posible cadena de explotación, algo sospechoso a nivel global), **escríbela en un fact para el planificador**: es una parte importante de tu producción, no un extra. Es mejor reportar una de más y que decida el planificador que callártela.\n" +
		string(b)
}

// Execute ejecuta una intención. hooks (el Guard por tarea) controla cada llamada a herramientas; puede
// ser nil. emit, si no es nil, recibe un ActivityRecord por cada paso de ejecución.
// notifyFinding, si no es nil, se llama con (intentID, summary) cuando este worker escribe un hallazgo
// (report_finding), para que el planner de la tarea despierte a mitad de la ejecución, con contexto
// sobre qué intención encontró qué, en lugar de esperar a que el worker termine.
// Devuelve el motivo de terminación (para que el motor distinga entre completed y max_turns) y un
// desglose por tipo de lo que se escribió (para que una intención que exploró pero no guardó nada no se
// tome por terminada, y para que el motor pueda registrar hechos/activos/hallazgos por separado en vez
// de juntarlos todos como "facts").
func (w *Worker) Execute(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string)) (harness.TerminalReason, WriteCounts, error) {
	return w.execute(ctx, name, taskID, as, ts, intent, hooks, emit, enr, notifyFinding, "", "")
}

// ExecuteWithMessage ejecuta el siguiente turno de la misma conversación de la intención con un mensaje
// escrito por una persona. El manejador HTTP no edita la transcripción; agentcore registra el mensaje
// como un turno de usuario normal cuando arranca este Worker.
// Así la continuación del Worker es idéntica al flujo de chat normal de los agentes.
func (w *Worker) ExecuteWithMessage(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string), requestID, message string) (harness.TerminalReason, WriteCounts, error) {
	return w.execute(ctx, name, taskID, as, ts, intent, hooks, emit, enr, notifyFinding, strings.TrimSpace(requestID), strings.TrimSpace(message))
}

func (w *Worker) execute(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string), requestID, message string) (harness.TerminalReason, WriteCounts, error) {
	tsx := NewToolSet(ts, name)
	tsx.SetFindingRecorder(w.findingRecorder)
	tsx.SetTaskID(taskID)
	coverageEnabled := as == nil || as.CoverageEnabled(taskID)
	tsx.SetCoverageEnabled(coverageEnabled)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetOwnerNode(intent.ID)         // los activos que descubre este worker se anclan a su intención → visibles para la tarea
	tsx.SetEnrich(enr)                  // completado automático asíncrono por DNS/HTTP de los activos que escribe este worker
	tsx.SetNotifyFinding(notifyFinding) // al guardarse report_finding se despierta al planner en el momento, con «qué intención + finding»
	// base = herramientas integradas del worker ∪ herramientas del host (tráfico) ∪ herramientas
	// predeterminadas (incl. Bash); luego se amplía con los skills/MCP visibles para el agente. Durante la
	// fase de cierre del SDK, Bash se oculta mediante Settlement.DisabledTools (no hace falta un control
	// local).
	base := append(tsx.WorkerTools(), w.extraTools...)
	// Al worker no se le dan MultiEdit/Glob/Grep a propósito: las ediciones finas de archivos usan Edit y
	// las búsquedas van por Bash (grep/find), para acotar el conjunto de herramientas y reducir llamadas de
	// poco valor. Las demás herramientas predeterminadas del SDK (Read/Write/Edit/LS/Bash/Sleep) se
	// mantienen.
	base = append(base, defaultToolsExcept("MultiEdit", "Glob", "Grep")...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts), IntentID: intent.ID})
	tools, def, cleanup := AugmentTools(ctx, "worker", base)
	defer cleanup()

	// La intención es la ÚNICA responsabilidad del worker, la invariante de toda la ejecución → se pone en
	// el system prompt junto con la instrucción de arranque y los datos originales de los activos objetivo
	// anclados a la intención: el system se vuelve a armar en cada ejecución y la compactación nunca lo
	// elimina, así que en ejecuciones largas la intención siempre está presente, y al reanudar tampoco se
	// depende de que el historial de la transcripción conserve aquel primer mensaje. El costo es que el
	// system mezcla datos volátiles por intención y pierde la reutilización de caché entre intenciones; es
	// una decisión deliberada (perder la intención es mucho más grave que ahorrar tokens).
	// La divergencia con el planner, cuyo «bloque de situación va en el turno de usuario», es intencional:
	// el planner es justamente quien produce las intenciones y no tiene un mandato único; el worker sí. Solo
	// el panorama de situación global (overview) queda en el mensaje user de arranque: puede degradarse,
	// tolera estar desactualizado y no importa si se compacta.
	// Directorio de trabajo exclusivo de esta intención: <workDir>/tasks/<taskID>/i<intentID>; el motor lo
	// crea de antemano.
	runDir := ensureRunDir(w.workDir, taskID, intent.ID)
	// La intención que abarca toda la ejecución no es la acción actual de la herramienta. No la reenvíes ni
	// heredes el trasfondo de una ejecución padre hacia el revisor de acciones.
	ctx = intercept.WithReviewContext(ctx, runDir, intercept.ReviewBackground{})
	overview := renderWorkerGraphOverview(tsx.graphOverviewData())
	sysBody := workerSystem(w.proxyAddr, w.proxyCACert, w.workDir, runDir)
	if w.wantConstraints() {
		sysBody += constraintBlock(ts) // las restricciones de operación (si hay) se inyectan en el system prompt y el worker las cumple estrictamente al ejecutar
	}
	// Bloque de intención → bloque de activos anclados a la intención → instrucción de arranque, agregados
	// en ese orden al final del system (con el mismo método de agregado que constraintBlock).
	sysBody += renderIntentTask(intent)
	if as != nil {
		if ids := intentAssetIDs(intent); len(ids) > 0 {
			if assets, err := as.GetByIDs(ids); err == nil && len(assets) > 0 {
				if b, err := json.Marshal(assets); err == nil {
					sysBody += "\n\nActivos objetivo que corresponden a los asset_ids de esta intención:\n" + string(b)
				}
				// Estos activos, a los que la intención apunta explícitamente → se incorporan solos al alcance de prueba
				// de la tarea (con la misma granularidad conservadora que insertAssets). El ON CONFLICT DO NOTHING de
				// upsertTaskScope + el índice único uq_task_scope garantizan que no se agreguen duplicados; volver a
				// ejecutar/reintentar es igualmente un no-op idempotente.
				// Con la función de cobertura de activos desactivada, ya no se acumula el alcance de prueba
				// (denominador).
				if coverageEnabled {
					for _, a := range assets {
						_ = as.AddAutoScope(taskID, a.Type, a.Domain, a.URL, a.IP)
					}
				}
			}
		}
	}
	sysBody += "\n\nEmpieza a ejecutar la intención de arriba: haz solo esa, produce solo hechos, assets y finding, y detente al terminar."
	system, boundary := deferredSystem(sysBody, def)
	// El deadline a nivel de tarea (inyectado por ctx) acota el presupuesto de tiempo real de esta ejecución
	// + decide el prompt de cierre (ver taskclock.go).
	tc := taskClockFrom(ctx)
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, w.runTimeout)
	settle := wrapupSettlement("worker", []string{"Bash"})
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("worker", []string{"Bash"}, clamped)
	}
	opts := agentcore.Options{
		Provider:        w.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		// WebFetch pasa por el proxy de registro y su HTTP queda registrado igual que el de curl; se carga la CA
		// del proxy para que los certificados HTTPS refirmados por el MITM pasen la verificación normalmente (en
		// vez de desactivarla). Con proxy vacío, conexión directa.
		EnableWebFetch: true,
		WebFetchProxy:  w.proxyAddr,
		WebFetchCACert: w.proxyCACert,
		// Búsqueda en internet (opcional). ddgs no necesita clave; brave-free necesita BraveKey; tavily necesita
		// TavilyKey.
		// WebSearchProxy es un proxy de salida independiente (http/https/socks5), sin relación con el proxy MITM
		// que registra el tráfico; vacío = conexión directa.
		EnableWebSearch:       w.webSearch.Enabled,
		WebSearchBackend:      w.webSearch.Backend,
		BraveSearchAPIKey:     w.webSearch.BraveKey,
		TavilySearchAPIKey:    w.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: w.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  w.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   w.webSearch.DeepSeekModel,
		WebSearchProxy:        w.webSearch.Proxy,
		// El HTTP de los subcomandos de Bash pasa por defecto por el proxy de registro + se confía en su CA (las
		// herramientas no necesitan -x/-k).
		BashEnv:    proxyEnv(w.proxyAddr, w.proxyCACert),
		WorkingDir: runDir,
		MaxTurns:   w.maxTurns, // 0 = sin límite (configurable en la gestión de agentes)
		// Presupuesto de tiempo real: se evalúa entre rondas y no interrumpe a la mitad; 0 = sin límite. Si hay
		// un deadline a nivel de tarea, se acota a min(presupuesto propio, tiempo restante hasta el deadline),
		// para que esta ejecución entre en cierre de forma natural cuando vence la tarea (ver taskclock.go).
		MaxDuration: maxDur,
		// Al agotar el presupuesto (rondas O duración) → el SDK ejecuta una ronda de cierre (oculta Bash) y
		// escribe lo ya identificado, para no dejar el trabajo a medias.
		// Con clamped (acotada por el deadline de la tarea) se usa PromptByReason: por tiempo límite = venció la
		// tarea → prompt de vencimiento de tarea; por número de pasos = los pasos se agotaron primero dentro de
		// la ventana acotada → vuelve al prompt por ejecución. Sin clamped se mantiene solo el prompt por
		// ejecución.
		Settlement: settle,
		// Las salidas grandes de herramientas se vuelcan en cmd-output/ con un inicio + puntero (tool.Capture
		// del SDK); la salida completa se conserva en disco. El tope de truncamiento usa el valor predeterminado
		// del SDK (30000 caracteres).
		ToolOutputDir: cmdOutDir(runDir),
		Compaction:    compactionConfig(w.compactionWindow()), // las ejecuciones largas con muchas herramientas se mantienen dentro de la ventana
		Todos:         actool.NewTodoStore(),                  // pendientes temporales a nivel de sesión (TodoWrite), solo para planificar; se pierden al salir
		NonStreaming:  w.nonStreaming(),                       // cuando este perfil elige sin streaming, va por Provider.Complete
		MaxTokens:     w.maxTokens(),                          // 0 = no enviar tope; lo decide el valor predeterminado del servidor
	}
	if hooks != nil { // protección contra typed-nil: se asigna solo si es concreto (evita un panic del harness)
		opts.Hooks = hooks
	}
	if w.tx != nil { // persiste la conversación LLM en bruto; un archivo por intención trabajada
		opts.Transcript = w.tx
		opts.SessionID = WorkerSessionID(ts.ID(), intent.ID)
	}
	intentID := intent.ID
	emitWrap := func(r db.Activity) {
		if emit != nil {
			r.NodeID, r.Worker = &intentID, name
			emit(r)
		}
	}
	// La intención / la instrucción de arranque / los activos anclados a la intención ya se entregan con el
	// system prompt (ver arriba cómo se arma sysBody).
	// Este mensaje user de arranque solo lleva el panorama de situación global (overview): información de
	// conjunto que puede degradarse y cuya pérdida al compactar no importa.
	// En el raro caso de que overview quede vacío por un fallo de marshal, se recurre a una frase de
	// arranque para evitar un mensaje user vacío en la primera ronda.
	input := overview
	if strings.TrimSpace(input) == "" {
		input = "Empieza a ejecutar la intención que recibiste en system: haz solo esa, produce solo hechos, assets y finding, y detente al terminar."
	}

	// Función experimental: al activarla, noa se encarga de la compresión del contexto (los archivos se
	// concentran en <workDir>/noa/<SessionID> y son persistentes).
	noaSession := WorkerSessionID(ts.ID(), intent.ID)
	enableNoa(&opts, w.noaEnabledFn, w.workDir, noaSession, noaWarn(noaSession))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close() // libera el gestor de tareas en segundo plano de la sesión (directorio temporal + procesos)

	// Reanuda la conversación anterior si esta intención se pausó/bloqueó/agotó y se está volviendo a
	// ejecutar. El ID de la transcripción es determinista por intención, así que si existe una sesión previa
	// el worker continúa donde quedó en lugar de empezar de cero.
	alreadyRecorded := false
	if w.tx != nil {
		_ = s.Resume(opts.SessionID)
		alreadyRecorded = requestID != "" && hasWorkerChatMessage(s.Messages(), requestID)
		if len(s.Messages()) > 0 && message == "" {
			seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
			input = "Continúa la ejecución."
		} else if len(s.Messages()) > 0 {
			seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
		}
	}
	if message != "" {
		if alreadyRecorded {
			input = "Continúa con la nueva intención que se ingresó en la última conversación manual. No repitas las acciones ya completadas."
		} else if len(s.Messages()) > 0 {
			input = workerChatMarker(requestID) + "\n[Nueva intención ingresada en la conversación manual]\n" + message +
				"\n\nEjecuta de inmediato esta indicación manual y, al terminar, decide según el contexto si hace falta continuar con la tarea original."
		} else {
			input += "\n\n" + workerChatMarker(requestID) + "\n[Nueva intención ingresada en la conversación manual]\n" + message +
				"\n\nDa prioridad a ejecutar esta indicación manual."
		}
	}

	// Los presupuestos + el cierre los maneja el SDK (MaxTurns/MaxDuration + Settlement): al agotarse,
	// ejecuta un turno de cierre y termina con ReasonMaxTurns/ReasonTimeout.
	// MaxDuration ahora interrumpe una herramienta en curso al cumplirse el tiempo real y entra en la fase
	// de cierre con el ctx vivo, de modo que una ejecución cuya herramienta excedió el presupuesto igual
	// hace su cierre (no hace falta un tiempo límite estricto externo como resguardo). El propio ctx solo
	// transporta la pausa / la terminación por el planner / el apagado, que el motor distingue para volver a
	// encolar/detener.
	_, reason, err := captureRunSession(ctx, s, input, emitWrap)
	return reason, tsx.Writes(), err
}
