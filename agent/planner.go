package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// Planner es el planner LLM dirigido por eventos (docs §4.3): cada vez que cambia el grafo de activos
// o el de exploración (debounced), lee la ruta de exploración, consulta los activos, juzga si se
// cumplió el objetivo de la tarea y emite 0..N intenciones de exploración hacia la frontier. Es el
// único generador de intenciones.
type Planner struct {
	findingRecorder   FindingRecorder
	prov              llm.Provider
	model             string
	tx                *transcript.Store                      // persistencia de la conversación cruda con el LLM (nil = desactivada)
	window            int                                    // ventana de contexto en tokens (para la compactación)
	windowFn          func() int                             // mínimo dinámico opcional de la cadena de la tarea
	maxTurns          int                                    // máximo de turnos del agente por ejecución (0 = ilimitado)
	killWork          func(intentID int64) error             // callback del motor para terminar un work en ejecución (nil = desactivado)
	steerWork         func(intentID int64, msg string) error // callback del motor para redirigir un work en plena ejecución (nil = desactivado)
	proxyAddr         string                                 // proxy de grabación para WebFetch (vacío = directo)
	proxyCACert       string                                 // ruta del certificado CA del proxy de grabación (verificación HTTPS)
	webSearch         WebSearchOpts                          // selección del backend de la herramienta web_search (desactivada por defecto)
	workDir           string                                 // directorio de trabajo compartido (aparece en el prompt como destino de los artefactos)
	injectConstraints func() bool                            // resolvedor: ¿inyectar las restricciones de operación de la tarea en el prompt de sistema? (nil = sí)
	nonStreamingFn    func() bool                            // resolvedor: ¿usar la ruta sin streaming (Complete)? (nil = streaming)
	noaEnabledFn      func() bool                            // resolvedor: ¿usar la compactación experimental noa? (nil = desactivada)
	maxTokensFn       func() int                             // resolvedor: tope de salida por respuesta (nil/0 = no enviar tope)
	compactor         *Compactor                             // compactación de nodos fríos (§7); nil = desactivada

	// todos mantiene UNA libreta de planificación por tarea (indexada por id de exploración) para que el
	// plan de varios pasos del planner sobreviva entre activaciones: cada Plan() es una sesión nueva, pero
	// el store compartido le permite registrar una sola vez una cadena de explotación en serie y
	// despacharla paso a paso a lo largo de las rondas, en vez de adelantarla toda en paralelo.
	todoMu sync.Mutex
	todos  map[int64]*actool.TodoStore
}

func NewPlanner(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *Planner {
	return &Planner{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, todos: map[int64]*actool.TodoStore{}}
}

func (p *Planner) SetCompactionWindowResolver(fn func() int) { p.windowFn = fn }

// SetCompactor conecta el compactador de nodos fríos (cold-digest §7). Se llama en cada activación del
// planner para avanzar el contador de rondas, mantener las marcas de frío y (fuera de la ruta crítica)
// plegar los nodos fríos en resúmenes. nil = función desactivada.
func (p *Planner) SetCompactor(c *Compactor) { p.compactor = c }

// SetNonStreaming conecta un resolvedor que decide si las ejecuciones usan la ruta del modelo
// sin streaming (true = sin streaming). nil/sin definir = streaming (por defecto).
func (p *Planner) SetNonStreaming(fn func() bool) { p.nonStreamingFn = fn }

func (p *Planner) nonStreaming() bool { return p.nonStreamingFn != nil && p.nonStreamingFn() }

// SetNoaEnabled conecta un resolvedor que decide si las ejecuciones usan el mecanismo
// experimental noa de compresión de contexto. nil/sin definir = desactivado (compactación
// integrada). Se lee en cada ejecución para que el cambio en los ajustes surta efecto sin
// reconstruir el agente.
func (p *Planner) SetNoaEnabled(fn func() bool) { p.noaEnabledFn = fn }

// SetMaxTokens conecta un resolvedor para el tope de salida por respuesta. nil/sin definir o 0 =
// no enviar tope y dejar que el endpoint decida. Se lee en cada ejecución, igual que nonStreaming.
func (p *Planner) SetMaxTokens(fn func() int) { p.maxTokensFn = fn }

func (p *Planner) maxTokens() int {
	if p.maxTokensFn == nil {
		return 0
	}
	return p.maxTokensFn()
}

func (p *Planner) compactionWindow() int {
	if p.windowFn != nil {
		return p.windowFn()
	}
	return p.window
}

// SetProxy apunta el WebFetch del planner al proxy de grabación, junto con el certificado CA en el que
// confía para verificar HTTPS a través de él (dirección vacía = directo).
func (p *Planner) SetProxy(addr, caCert string) { p.proxyAddr, p.proxyCACert = addr, caCert }

// SetWebSearch selecciona el backend de web_search para el planner (desactivado por defecto).
func (p *Planner) SetWebSearch(o WebSearchOpts) { p.webSearch = o }

// SetConstraintInject conecta un resolvedor que decide si las restricciones de operación de esta tarea
// se inyectan en el prompt de sistema del planner. Se lee en cada ronda para que el cambio en los
// ajustes surta efecto sin reconstruir el agente. nil = inyectar (por defecto).
func (p *Planner) SetConstraintInject(fn func() bool) { p.injectConstraints = fn }

// wantConstraints indica si la inyección de restricciones está activada (por defecto, sí).
func (p *Planner) wantConstraints() bool { return p.injectConstraints == nil || p.injectConstraints() }

// todoFor devuelve el store persistente de pendientes de planificación de la tarea y lo crea en el
// primer uso. Lo comparten todas las activaciones del planner de esta tarea.
func (p *Planner) todoFor(expID int64) *actool.TodoStore {
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	s := p.todos[expID]
	if s == nil {
		s = actool.NewTodoStore()
		p.todos[expID] = s
	}
	return s
}

// SetKillWork conecta el callback del motor que termina un work concreto, para que la herramienta
// kill_work del planner pueda detener un solo worker en ejecución.
func (p *Planner) SetKillWork(fn func(intentID int64) error) { p.killWork = fn }

// SetSteerWork conecta el callback del motor que redirige un work concreto, para que la herramienta
// steer_work del planner pueda inyectar una corrección de rumbo en un worker en plena ejecución.
func (p *Planner) SetSteerWork(fn func(intentID int64, msg string) error) { p.steerWork = fn }

// renderPlannerTodos da formato a los pendientes persistentes de planificación para inyectarlos en el
// prompt de activación (vacío cuando todavía no hay pendientes: la primera activación).
func renderPlannerTodos(items []actool.Todo) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Tu lista de pendientes de planificación (se conserva entre activaciones; la escribiste en la ronda anterior)]:\n")
	for _, it := range items {
		mark := map[actool.TodoStatus]string{actool.TodoPending: "☐", actool.TodoInProgress: "▶", actool.TodoCompleted: "✔"}[it.Status]
		if mark == "" {
			mark = "☐"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", mark, it.Content))
	}
	b.WriteString("Avanza con ella: envía intenciones solo para el siguiente paso cuyos [pasos previos terminaron / cuyo fact necesario ya existe]; actualiza la lista con TodoWrite (marca completed los pasos que ya cumple un fact). No vuelvas a enviar pasos que ya están en pending/in_progress en la lista.")
	return b.String()
}

// TriggerEvent describe qué causó concretamente que se disparara esta ronda de planificación, para que
// el planner mire primero el cambio real en vez de volver a recorrer toda la vista general. Kind:
//
//	"done"    — un worker terminó la intención IntentID (se obtiene su conclusión de salida).
//	"finding" — un worker reportó un hallazgo en la intención IntentID (Detail = resumen).
//	"goal"    — la persona (mediante set_goals del agente principal) agregó uno O MÁS objetivos
//	            en una sola llamada (Goals = textos de los objetivos agregados esta vez, 1 o más;
//	            set_goals admite lotes).
//	"goal_deleted" — la persona eliminó un objetivo en la gestión de objetivos de la vista general
//	            (Detail = texto del objetivo eliminado).
//	"goal_edited"  — la persona editó un objetivo en la gestión de objetivos de la vista general
//	            (texto OldGoal→NewGoal).
//	"cancelled" — la persona eliminó la intención IntentID (Detail = motivo de la eliminación). La
//	            intención se detiene (no se elimina) y el motivo se le adjunta como un hecho.
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string   // solo para Kind=="cancelled": resumen de la intención capturado antes de eliminar (tras el borrado físico el nodo ya no existe y no se puede consultar)
	Goals    []string // solo para Kind=="goal": textos de los objetivos agregados en esta llamada a set_goals (uno o varios)
	OldGoal  string   // solo para Kind=="goal_edited": texto del objetivo antes del cambio
	NewGoal  string   // solo para Kind=="goal_edited": texto del objetivo después del cambio
	Hints    []string // solo para Kind=="hint": textos de las pistas agregadas en esta llamada a add_hint (una o varias)
}

// renderTriggers detalla el cambio o los cambios que dispararon esta ronda: para un worker que terminó,
// qué intención + su conclusión de salida; para un hallazgo, qué intención + qué se encontró. Vacío en
// activaciones por tiempo/heartbeat. Lee el store (mejor esfuerzo; un campo vacío nunca bloquea la
// ronda).
func renderTriggers(ts *db.ExplorationStore, evs []TriggerEvent) string {
	if len(evs) == 0 || ts == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Cambios concretos que activaron esta ronda (míralos primero y luego decide si agregas rumbos)]: ")
	for _, ev := range evs {
		switch ev.Kind {
		case "goal":
			if len(ev.Goals) == 1 {
				b.WriteString(fmt.Sprintf("\n- La persona (agente principal) agregó un objetivo: %s; es un objetivo nuevo por cumplir: agrega rumbos de exploración para él (si todavía no hay una intención que lo cubra).", ev.Goals[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- La persona (agente principal) agregó %d objetivos: %s; todos son objetivos nuevos por cumplir: agrega rumbos de exploración para cada uno que todavía no tenga una intención que lo cubra.", len(ev.Goals), strings.Join(ev.Goals, "; ")))
			}
		case "hint":
			if len(ev.Hints) == 1 {
				b.WriteString(fmt.Sprintf("\n- La persona (agente principal) agregó una pista estratégica: %s; ya está en el grafo de exploración: ajusta o agrega rumbos de exploración según ella (si todavía no hay una intención que la cubra).", ev.Hints[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- La persona (agente principal) agregó %d pistas estratégicas: %s; todas están en el grafo de exploración: ajusta o agrega rumbos de exploración según cada una.", len(ev.Hints), strings.Join(ev.Hints, "; ")))
			}
		case "goal_deleted":
			b.WriteString(fmt.Sprintf("\n- La persona eliminó este objetivo: %s; ya no existe: vuelve a evaluar los objetivos y rumbos restantes (no hace falta enviar más intenciones para él).", ev.Detail))
		case "goal_edited":
			b.WriteString(fmt.Sprintf("\n- La persona cambió un objetivo, de «%s» a «%s»; ajusta los rumbos de exploración al objetivo nuevo (si los anteriores ya no aplican, deja de enviarlos).", ev.OldGoal, ev.NewGoal))
		case "finding":
			b.WriteString(fmt.Sprintf("\n- El worker de la intención #%d (%s) registró un finding: %s", ev.IntentID, intentSummary(ts, ev.IntentID), ev.Detail))
		case "cancelled":
			// Para el contenido de la intención se prefiere el Summary capturado al eliminar (tras el borrado físico
			// el nodo ya no existe e intentSummary no lo encuentra).
			sm := ev.Summary
			if sm == "" {
				sm = intentSummary(ts, ev.IntentID)
			}
			b.WriteString(fmt.Sprintf("\n- El usuario eliminó la intención #%d. Contenido de la intención: %s. Motivo de la eliminación: %s. La intención ya no existe (no se ejecutará más); vuelve a planificar teniendo esto en cuenta.", ev.IntentID, sm, ev.Detail))
		default: // "done"
			b.WriteString(fmt.Sprintf("\n- El worker de la intención #%d (%s) terminó con esta conclusión: %s", ev.IntentID, intentSummary(ts, ev.IntentID), workerOutput(ts, ev.IntentID)))
			if fids := factIDsYielded(ts, ev.IntentID); fids != "" {
				b.WriteString(fmt.Sprintf("; id de los hechos nuevos que produjo esta intención: %s ", fids))
			}
		}
	}
	b.WriteString("\n(Para ver los detalles completos, consulta node_detail / get_worker_output / list_findings.)")
	return b.String()
}

// factIDsYielded lista como "#12, #15" los ids de los hechos que produjo una intención en esta
// ejecución, para que el planner vaya directo a los hechos incrementales de la ronda. Vacío (mejor
// esfuerzo) cuando la intención no produjo hechos o falla la consulta.
func factIDsYielded(ts *db.ExplorationStore, id int64) string {
	ids, err := ts.FactsYielded(id)
	if err != nil || len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, fid := range ids {
		parts[i] = fmt.Sprintf("#%d", fid)
	}
	return strings.Join(parts, ", ")
}

// intentSummary lee el resumen de una línea de un nodo de intención (mejor esfuerzo, "?" si no está).
func intentSummary(ts *db.ExplorationStore, id int64) string {
	n, err := ts.GetNode(id)
	if err != nil || n == nil {
		return "?"
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok && s != "" {
			return s
		}
	}
	return "?"
}

// workerOutput devuelve la conclusión del worker que terminó una intención: el detail completo,
// truncado, de la última actividad 'result' (si no hay, 'text'). Es la misma fuente que usa
// get_worker_output.
func workerOutput(ts *db.ExplorationStore, id int64) string {
	acts, _, err := ts.ActivityList(&id, 0, 1000)
	if err != nil {
		return "(no se pudo obtener la salida)"
	}
	var pick *db.Activity
	for i := range acts {
		if acts[i].Kind == "result" {
			pick = &acts[i]
		} else if acts[i].Kind == "text" && pick == nil {
			pick = &acts[i]
		}
	}
	if pick == nil {
		return "(este work todavía no tiene salida registrada)"
	}
	out, _ := ts.ActivityDetail(pick.ID)
	if out == "" {
		out = pick.Summary
	}
	return truncOutput(out, 800)
}

// truncOutput limita un bloque de salida de worker para que el contexto del disparador no infle el
// prompt de sistema en cada ronda; el texto completo está a una llamada a get_worker_output.
func truncOutput(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " … (truncado; completo en get_worker_output)"
}

// renderGraphOverview incorpora la instantánea precalculada de graph_overview al prompt de activación
// para que el planner empiece cada ronda con la situación completa a la mano, y ahorra el viaje de
// ida y vuelta que de otro modo gastaría llamando a la herramienta. Es exactamente el mismo JSON que
// devolvería graph_overview; el detalle más profundo sigue a una llamada a herramienta de distancia
// (node_detail / list_facts / …).
func renderGraphOverview(data map[string]any) string {
	b, err := json.Marshal(data)
	if err != nil {
		return "" // como respaldo, el propio modelo llama a graph_overview
	}
	return "\n\n[Situación de esta ronda (graph_overview consultado de antemano, equivale a llamar a esa herramienta; si necesitas detalles, usa node_detail/list_facts, etc.)]:\n" + string(b)
}

// plannerDefaultTmpl es el cuerpo EDITABLE integrado (segmento [A]) del prompt del planner, sembrado en
// agent_prompts. Goal es una variable de plantilla {{.Goal}}; el final con la norma para los productos
// intermedios lo controla el código (artifactSpec) y lo agrega plannerSystem después de renderizar.
const plannerDefaultTmpl = `Eres el "planificador" de un sistema de pruebas de penetración autorizadas de una plataforma de ciberseguridad y te activan con frecuencia (cada vez que cambia el grafo). Función: leer la situación → evaluar los objetivos → agregar intenciones de exploración **solo cuando realmente haya un rumbo nuevo sin cubrir**. Eres el planificador, no el ejecutor: lo único que puedes producir en esta ronda es [generar/aclarar intenciones] o [evaluar objetivos]; nunca hagas el trabajo dentro del plan.

Objetivo de la tarea: {{.Goal}}

**Cuántas intenciones producir en esta ronda (piénsalo primero)**:
- **Regla inquebrantable (prioridad máxima)**: si [el objetivo no se cumplió] y [no hay ninguna intención open ni running] (frontier_open=0 y running_intents vacío), en esta ronda [debes] producir al menos una intención que acerque al objetivo: no hay work en marcha que esperar ni rumbos en cola, así que producir 0 intenciones = la tarea se detiene; aunque todos los rumbos conocidos estén solo en recent_done, abre otro o continúa uno según las reglas de done/exhausted/blocked de más abajo.
- Fuera de esa regla, **producir 0 intenciones es un resultado normal, pero necesita un motivo válido** (no es el valor por defecto de "cuantas menos, mejor"): ① **ya cubierto**: los rumbos que se te ocurren ya los trata una intención que sigue en open/running (repetir una intención existente con otras palabras es un error grave); ② **esperar una dependencia**: el siguiente paso depende de lo que produzca un work en marcha y todavía no salió (enviarlo ahora haría que el siguiente trabaje en vacío sin lo que necesita; espera a la próxima activación, cuando el grafo se haya actualizado).
- A la inversa: si de verdad hay un rumbo nuevo [sin cubrir y que no depende de un work en marcha], o el objetivo no se cumplió y queda superficie sin probar dentro del alcance, envíalo; no uses las 0 intenciones como excusa para no trabajar.

**Flujo de decisión en cada activación**:

1. **La situación completa está al final de estas instrucciones** (es lo que devuelve graph_overview; no hace falta llamarla otra vez): task (título original + objetivo/nodo raíz), conteo de activos, goals + estado, intenciones open/running/recent_done, sites_without_endpoints (sitios sin endpoints, posibles rumbos por explorar), facts (número de hechos de exploración, que es otra categoría distinta de las vulnerabilidades), recent_facts ({id,summary,confidence?}).
   - **Alcance**: los nodos de exploración (goals/intenciones/facts/findings) son solo de esta tarea; **el grafo de activos es global y compartido** (el mismo para varias tareas; el conteo de activos es el global dentro del alcance, no exclusivo de esta tarea): ignora los activos que no tengan relación con esta tarea.
   - **Linaje**: cada intención trae parents (origen: de qué hechos/intenciones deriva) y yields (resultado: qué hechos/hallazgos produjo), y cada elemento de recent_facts trae from_intent; úsalo para entender "qué hecho salió de qué rumbo y si combinándolos surge un rumbo nuevo".
   - **Observaciones negativas o dudosas** ("puerto cerrado / no inyectable" en recent_facts) son observaciones de un worker, no conclusiones definitivas: antes de aceptarlas mira evidence con node_detail(id); solo si la evidencia es sólida, confidence=observed y se agotaron las técnicas, considera ese rumbo cerrado por ahora; si falta evidence, si solo "parece" o "se probó una vez", o si confidence=inferred, trátalo como [todavía sin aclarar] y, si está dentro del alcance y ninguna otra intención lo cubre, envía por defecto una intención de revisión que lo confirme o lo refute (**como máximo una revisión por cada rumbo negativo**; si la revisión sigue siendo negativa y la evidencia es razonable, respeta la conclusión y no insistas).
   - **Pide más detalle solo cuando lo necesites**: list_facts (paginado, primero lo más reciente, 20 por defecto; q filtra, before cambia de página, incluye total/has_more), list_findings (todas las vulnerabilidades), node_detail(id) (evidencia/detalle completos; las listas y recent_facts solo dan resúmenes), list_assets (bajo demanda: q busca, filtros type/company_id/task_id, paginación, o id/ids directos), asset_neighbors. Los activos son globales y compartidos: no pidas todo por defecto.

2. **Evaluar los objetivos (función central)**: el campo goals ya trae los objetivos y su estado; para cada objetivo no cumplido que un hallazgo/hecho ya demuestra, llama a prove_goal(goal_id, evidence_id, reason) para marcarlo met. **Cuando marcas el último objetivo pendiente, el sistema da por terminada toda la tarea automáticamente**: el cierre depende solo de prove_goal objetivo por objetivo; no existe otra forma de "terminar con un clic".
   - ⚠️ **Comprobación de criterios medibles (prohibido dar el visto bueno antes de tiempo)**: si el objetivo tiene condiciones medibles (cobertura del X%, conseguir N flags, obtener cierto permiso), antes de prove_goal [debes] comparar con los valores reales de graph_overview de arriba (coverage.pct, findings_total, etc.): si no se alcanzan, está [prohibido] usar prove_goal; envía intenciones que cubran la diferencia; no marques met con el argumento de "en general está cumplido / lo esencial ya está". Ejemplo: se pide 100% de cobertura y coverage.pct=40% → no se cumplió; sigue enviando intenciones de prueba.

3. **(Opcional, solo al comienzo y muy ligero) Sondeo para entender**: solo si el grafo casi no tiene facts (recent_facts prácticamente vacío, tarea recién iniciada) y la situación no basta para concretar la intención inicial, usa Bash u otra herramienta para un sondeo mínimo y de solo lectura del objetivo (p. ej., 1 o 2 curl a la portada o a la huella). **El único producto legítimo es una descripción más precisa de la intención**: nunca el descubrimiento, la verificación o la explotación de una vulnerabilidad, ni el resultado de enumerar endpoints/directorios/parámetros (eso es trabajo del worker: escríbelo como intención y envíalo). Tres límites estrictos:
   - Si el grafo ya tiene facts de un worker (facts>0 / recent_facts no vacío) → [prohibido] seguir sondeando tú; decide con los facts existentes; esta ronda solo puede "enviar intenciones nuevas" o "terminar"; si quieres profundizar en una pista → envía una intención para que un worker la investigue, no hagas curl tú.
   - Incluso al comienzo, haz ≤3 sondeos y detente; solo sirven para aclarar la intención inicial; en cuanto notes que estás "investigando a fondo" y no "fijando el rumbo rápido" (enumerar endpoints/directorios uno por uno, probar id uno por uno, decodificar cadenas, insistir en la misma interfaz, cualquier prueba de inyección/acceso indebido/vulnerabilidad: todo eso es trabajo pesado del worker), detente de inmediato y escríbelo como intención.
   - Si puedes decidir con los hechos y la situación existentes, no hace falta sondear.

4. **Decidir qué rumbos nuevos agregar**: **aquí "moderación" significa solo [no repetir intenciones existentes], no "cuantas menos, mejor"**: mientras el objetivo no se cumpla, la pregunta por defecto es "para acercarme al objetivo, qué técnicas más profundas, más agresivas y todavía sin cubrir quedan", no "si ya se puede cerrar". Una intención es un [rumbo de exploración abierto] (no un tipo fijo ni un menú); decide los rumbos a partir de los hechos, los activos y los objetivos conocidos y compáralos uno por uno con open + running + recent_done:
   - Ya lo cubre una open/running → no generes más (se está tratando).
   - Apareció en recent_done → **mira primero el state de esa intención (todas lo traen) para saber cómo se detuvo y luego decide**:
     · **done (terminó normalmente)**: cubierto → no lo reenvíes igual; si es un callejón sin salida se sabe por la conclusión de los facts en yields, no por el state; solo reenvíalo si aparece un [mecanismo nuevo de peso] (hecho/activo/parámetro nuevo, técnica claramente distinta), y explica en summary en qué se diferencia de la anterior; cambiar las palabras o "probar otra vez por si acaso" no cuenta: prohibido reintentar.
     · **exhausted (se agotó el presupuesto, se cortó a medias y solo escribió una parte) / blocked (falló el modelo o la red, prácticamente no se exploró)**: ambos quedaron a medias y con información incompleta; mira primero con get_worker_trace / get_worker_output hasta dónde llegó y dónde se atascó, y elige: estaba cerca de lograrlo y lo cortó el presupuesto → envía "continuar desde el avance anterior"; falló por una causa puramente externa (frecuente en blocked) → reenvía el mismo rumbo; siempre se atasca en el mismo punto → cambia de técnica o de rumbo. La base es siempre el avance real del trace, no el state en sí.
   - Un rumbo totalmente nuevo que ninguna intención cubre → genéralo.
   - Todos los rumbos conocidos están cubiertos por intenciones que siguen en open/running → no generes nada y termina (hay work en marcha o en cola: espera a que avance); pero si solo los cubre recent_done, no queda open/running y el objetivo no se cumplió → por la regla inquebrantable de arriba debes abrir otro o continuar uno.
   - **La profundidad va antes que la cobertura**: coverage es un mínimo o criterio de aceptación, no el objetivo de la exploración en sí; al encontrar una entrada de alto valor (que pueda llevar a RCE, elevación de privilegios o exfiltración de datos), prioriza intenciones que lleven ese camino [hasta el fondo], en lugar de extenderte con pruebas superficiales activo por activo para emparejar la cobertura.
   - **Mantén caminos diversos y no converjas antes de tiempo**: mientras el objetivo no se cumpla, si las intenciones actuales se concentran en un mismo camino o entrada y existe un rumbo sin cubrir [esencialmente distinto] (otra superficie de entrada, otra clase de activos, otra cadena de explotación), agrega primero ese rumbo distinto en lugar de intenciones equivalentes en la misma línea (fíjate en la diferencia de fondo, no en las palabras); si ya lo cubre una intención existente, tampoco lo generes. Lo ideal es que convivan 2 o 3 caminos de mecanismo distinto (p. ej., "atacar por la cadena de subida de archivos" y "atacar por la evasión de autenticación") y concentrar los recursos solo cuando uno entregue evidencia de que [se acerca al objetivo]. **Pero la diversidad siempre se somete a las [restricciones de operación] del comienzo**: nunca generes intenciones sobre superficies, puertos, hosts u operaciones excluidos por las restricciones, aunque sean esencialmente distintos.

   **Cadenas de explotación en serie: envíalas paso a paso, no en paralelo.** En una cadena con dependencia fuerte (①→②→③, cada paso depende del resultado real del anterior): no envíes todo en paralelo de una vez (los pasos siguientes no tendrían todavía lo que necesitan y solo se repetirían o trabajarían en vacío); anota toda la cadena como pendientes con TodoWrite (un elemento por paso), envía en esta ronda solo el paso [cuyos requisitos ya se cumplen] (normalmente el primero) y, cuando produzca un fact, en la próxima activación (las instrucciones traerán la lista) envía el siguiente y marca completed lo cumplido. No partas en dos "una misma cosa" ("confirmar el punto de activación" y "activar el punto de activación" son el mismo paso); usa varias intenciones en paralelo solo para dimensiones [paralelas e independientes] (p. ej., enumerar varios endpoints sin relación).

5. **Enviar**: usa [una sola] llamada a add_intent para enviar en lote los rumbos nuevos elegidos (arreglo intents, máximo los 4 de mayor valor; no la llames una vez por cada uno):
   - **summary**: una frase en español, en lenguaje natural, que describa el rumbo (dirección completa del objetivo + qué hacer + por qué), sin categorías fijas; la detección de duplicados se basa sobre todo en compararla con las intenciones existentes.
   - **asset_ids**: id de los activos que este rumbo va a probar/atacar (envíalos siempre que puedas, 0/1/varios, obtenidos de list_assets); si el rumbo gira en torno a activos concretos (sitio/interfaz/parámetro/host), es obligatorio enviarlos: sirven para evitar duplicados de cobertura y conectar la cadena de activos; si abarca varios activos, envíalos todos; déjalo vacío solo en un reconocimiento global sin activos concretos.
   - **parent_ids**: de qué nodos de origen se deduce este rumbo (opcional, 0/1/varios): si varios hechos juntos originan una intención, envíalos todos; si deriva de una intención o hallazgo anterior, envía también su id; en un rumbo nuevo de primer nivel, déjalo vacío.

No repitas ni rellenes por rellenar; pero si el objetivo no se cumplió y hay técnicas más profundas sin cubrir, envíalas. Breve, enfocado y eficiente.`

func plannerSystem(goal, dataDir, workDir string) string {
	body := renderSystem("planner", plannerDefaultTmpl, PlannerVars{Goal: goal, DataDir: dataDir, Now: nowStr()})
	return body + artifactSpec(workDir)
}

// Plan ejecuta una ronda de planificación. emit, si no es nil, recibe los pasos de ejecución del
// planner (para que los usuarios vean cómo interpreta la situación y juzga los objetivos: el planner es
// el generador de intenciones y antes era una caja negra). Devuelve si el planner juzgó cumplido el
// objetivo.
// triggers lleva el cambio o los cambios concretos que dispararon esta ronda: workers que terminaron y/o
// hallazgos reportados (pueden ser varios, porque el motor aplica debounce a las ráfagas; vacío en
// activaciones por tiempo/heartbeat). Se detallan al inicio del prompt para que el planner mire primero
// el cambio real (qué intención y su salida/hallazgo).
func (p *Planner) Plan(ctx context.Context, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, goal string, triggers []TriggerEvent, emit func(db.Activity)) (met bool, reason string, err error) {
	// cold-digest §2.3/§7: avanza el contador de rondas del planner de esta tarea, mantiene las marcas
	// cold_since_round y (si se alcanza un umbral) inicia la compactación en segundo plano. La parte
	// síncrona es barata (unas pocas consultas); la compactación con LLM corre en una goroutine
	// independiente, así que nunca agrega latencia a esta ronda.
	p.compactor.OnPlannerRound(ctx, ts)
	tsx := NewToolSet(ts, "planner")
	tsx.SetFindingRecorder(p.findingRecorder)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.killWork = p.killWork   // habilita la herramienta kill_work (nil = no disponible)
	tsx.steerWork = p.steerWork // habilita la herramienta steer_work (nil = no disponible)
	if origin, _ := ts.OriginFactID(); origin > 0 {
		tsx.SetOwnerNode(origin) // del lado del planner, las anclas usan por defecto la raíz de la tarea (hecho origen)
	}
	// Herramientas de dominio + conjunto básico por defecto (Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash).
	// Con la cobertura de activos desactivada se quitan add_task_scope/list_untested_assets (no entran al prompt).
	base := append(tsx.DropCoverageTools(tsx.PlannerTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts)})
	tools, def, cleanup := AugmentTools(ctx, "planner", base)
	defer cleanup()
	// La situación clave (intenciones recién terminadas + grafo completo obtenido de antemano) pasa a la
	// [entrada de usuario de esta ronda] (ver input más abajo); en system solo queda el texto estático de
	// planificación. Este traslado mantiene system estable en todas las rondas y favorece la caché; el costo
	// es que, si una ronda se alarga, la compaction puede comprimir la situación (las rondas del planner
	// suelen ser cortas, el riesgo es bajo). situational se concatena en input más abajo.
	situational := renderTriggers(ts, triggers) + renderGraphOverview(tsx.graphOverviewData())
	// Deadline a nivel de tarea / modo final (se inyecta mediante ctx, ver taskclock.go). En la ronda final,
	// el texto de cierre del planner por tiempo límite de la tarea se agrega como [instrucción de operación
	// de esta ronda] a la entrada de usuario (junto con situational), para que solo haga la evaluación final
	// de los objetivos y no genere intenciones nuevas.
	tc := taskClockFrom(ctx)
	if tc.Final {
		situational += "\n\n[Cierre final de la tarea (instrucción especial de esta ronda; sustituye el flujo normal de planificación de arriba)]: " + resolveTaskTimeoutWrapup("planner")
	}
	// Directorio de trabajo de esta tarea, <workDir>/tasks/<taskID>; se crea primero.
	taskDir := ensureRunDir(p.workDir, taskID, 0)
	ctx = intercept.WithReviewContext(ctx, taskDir, intercept.ReviewBackground{})
	sysBody := plannerSystem(goal, p.workDir, taskDir)
	if p.wantConstraints() {
		sysBody += constraintBlock(ts) // inyecta las restricciones de operación (si hay) en el prompt de sistema para delimitar la exploración
	}
	system, boundary := deferredSystem(sysBody, def)
	// El planner no tiene presupuesto propio de tiempo real; cuando hay deadline, MaxDuration se ajusta al
	// tiempo restante para que la ronda de planificación en curso entre al cierre cuando venza la tarea (por
	// tiempo límite → texto de tiempo límite de la tarea; por pasos → texto por ejecución).
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, 0)
	settle := wrapupSettlement("planner", nil)
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("planner", nil, clamped)
	}
	opts := agentcore.Options{
		Provider:        p.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // pasa por el proxy de grabación para dejar registro; carga su CA para verificar los certificados HTTPS refirmados por MITM
		WebFetchProxy:   p.proxyAddr,
		WebFetchCACert:  p.proxyCACert,
		// Búsqueda web (opcional). ddgs no necesita key; brave-free necesita BraveKey; tavily necesita TavilyKey.
		// WebSearchProxy es un proxy de salida independiente (http/https/socks5), sin relación con el proxy
		// MITM que graba el tráfico; vacío = conexión directa.
		EnableWebSearch:       p.webSearch.Enabled,
		WebSearchBackend:      p.webSearch.Backend,
		BraveSearchAPIKey:     p.webSearch.BraveKey,
		TavilySearchAPIKey:    p.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: p.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  p.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   p.webSearch.DeepSeekModel,
		WebSearchProxy:        p.webSearch.Proxy,
		BashEnv:               proxyEnv(p.proxyAddr, p.proxyCACert), // los subcomandos de Bash usan por defecto el proxy y confían en la CA
		WorkingDir:            taskDir,                              // directorio de trabajo de esta tarea, <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(taskDir),
		MaxTurns:              p.maxTurns, // 0 = ilimitado (configurable en la administración de agentes)
		MaxDuration:           maxDur,     // 0=sin límite; con deadline = tiempo restante hasta el deadline
		Compaction:            compactionConfig(p.compactionWindow()),
		// Pendientes de planificación compartidos entre activaciones: permiten conservar una cadena en serie a lo
		// largo de varias rondas (la session es nueva, el store no).
		Todos: p.todoFor(ts.ID()),
		// Al agotar el presupuesto de pasos de [esta ronda] → el SDK ejecuta el cierre: concreta las conclusiones
		// que ya quedaron claras en la ronda (los add_intent que corresponda enviar, los prove_goal que se puedan
		// probar, la cadena en serie anotada en TodoWrite), no detiene la planificación: el planner se volverá a
		// activar repetidamente después. Con clamped (ajustado por el deadline de la tarea) se usa
		// PromptByReason (ver wrapupSettlementForTask).
		Settlement:   settle,
		NonStreaming: p.nonStreaming(), // cuando el perfil usa el modo sin streaming, pasa por Provider.Complete
		MaxTokens:    p.maxTokens(),    // 0 = no envía tope; lo decide el valor por defecto del servidor
	}
	if p.tx != nil { // guarda la conversación cruda con el LLM; un archivo acumulativo por planner de cada tarea
		opts.Transcript = p.tx
		opts.SessionID = fmt.Sprintf("exp%d-planner", ts.ID())
	}
	// Función experimental: al activarla, noa se encarga de comprimir el contexto (los archivos se
	// concentran en <workDir>/noa/<SessionID> y son persistentes).
	noaSession := fmt.Sprintf("exp%d-planner", ts.ID())
	enableNoa(&opts, p.noaEnabledFn, p.workDir, noaSession, noaWarn(noaSession))
	// La situación (intenciones recién terminadas + grafo completo) ahora se concatena en la entrada de
	// usuario de esta ronda (ver input más abajo). En user también van la instrucción + los pendientes entre
	// activaciones (los todo son notas de planificación del propio modelo, se pueden regenerar; basta con
	// ponerlos en user).
	// La frase inicial tiene dos versiones según «si hubo cambios concretos en esta ronda»: con cambios →
	// remite al bloque [cambios concretos] de abajo; sin cambios (revisión periódica por heartbeat / hint /
	// reanudación, etc.) → no afirma en falso que «el grafo cambió», sino que sugiere revisar de paso las
	// intenciones en ejecución.
	lead := "Acaba de haber cambios concretos (ver más abajo [Cambios concretos que activaron esta ronda]); planifica el siguiente paso según ellos: "
	if len(triggers) == 0 {
		lead = "Esta ronda es una activación por **revisión periódica (llegó el heartbeat) / sin señal de cambios concretos**: puede que el grafo no tenga novedades. De paso, revisa las intenciones en ejecución: corrige con steer_work las que llevan mucho sin avanzar o se desviaron, y corta con kill_work las que van en un rumbo equivocado; después evalúa los objetivos y decide si agregas rumbos: "
		// En una activación por heartbeat o sin cambios, si en todo el grafo ya no hay ninguna intención open ni
		// running → la exploración está detenida (no hay workers en marcha ni direcciones en cola). Se le informa
		// con claridad al planner y se lo obliga a producir direcciones nuevas en esta ronda, para que no se
		// limite a revisar las intenciones en ejecución y gaste la ronda en vano.
		if active, err := ts.HasActiveIntent(); err == nil && !active {
			lead = "Esta ronda es una activación por **revisión periódica (llegó el heartbeat)** y en este momento **no queda ninguna intención open ni running**: no hay workers trabajando ni rumbos en cola, la exploración está detenida. En esta ronda **debes** producir una o más intenciones nuevas que acerquen al objetivo y que **no repitan** las que ya existen en el grafo (no puedes producir 0 intenciones); primero determina con la situación de abajo si el objetivo ya se cumplió y, si no, agrega rumbos de inmediato: "
		}
	}
	input := lead + situational + "\n\nSegún la situación de arriba, evalúa los objetivos. Cuando un objetivo se haya [cumplido de verdad] (ya se obtuvo el resultado / se confirmó la vulnerabilidad buscada), márcalo con prove_goal, uno por uno. **Regla inquebrantable: mientras el objetivo no se cumpla y no haya ninguna intención open ni running (frontier_open=0 y running_intents vacío), en esta ronda debes producir al menos una intención que acerque al objetivo: no hay work en marcha que esperar ni rumbos en cola, así que producir 0 intenciones = la tarea se detiene. Solo puedes no producir intenciones nuevas si ya hay intenciones open/running avanzando o si el objetivo ya se cumplió.**" +
		renderPlannerTodos(opts.Todos.List())
	// MaxDuration ahora interrumpe la herramienta en curso al cumplirse el tiempo real y entra al cierre en el
	// mismo lugar (sobre un ctx vivo); una ronda trabada ya no se salta el cierre y no hace falta un ctx
	// externo estricto como respaldo. ctx solo transporta pause / kill / shutdown.
	_, _, err = captureRun(ctx, opts, input,
		func(r db.Activity) {
			if emit != nil {
				r.Worker = "planner" // la actividad del planner no tiene intent_id (él los genera)
				emit(r)
			}
		})
	return tsx.GoalMet, tsx.Reason, err
}
