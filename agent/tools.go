package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// compactIntents reduce las intenciones a {id, summary, state, asset_ids, parents,
// yields} para que el planner vea tanto la dirección como su LINAJE: parents (los
// nodos de origen de los que derivó: hechos/intenciones/hallazgos) y yields (los hechos/
// hallazgos que produjo), sin traer los payloads completos. parentsOf/yieldsOf se
// construyen a partir de las aristas de exploración en graph_overview.
func compactIntents(ns []*db.Node, parentsOf, yieldsOf map[int64][]int64) []map[string]any {
	out := make([]map[string]any, 0, len(ns))
	for _, n := range ns {
		var p map[string]any
		_ = json.Unmarshal(n.Payload, &p)
		m := map[string]any{"id": n.ID, "summary": p["summary"], "state": n.State}
		if n.Inherited {
			m["source_task_id"] = n.SourceTaskID
			m["inherited"] = true
		}
		// asset_ids es la señal estructurada de «qué activos cubre esta dirección» para evitar
		// duplicados; como respaldo se usan las claves heredadas del payload (target_ids en plural y luego
		// target_id en singular), para que las intenciones guardadas antes del cambio de nombre sigan
		// mostrando sus anclas.
		if tg, ok := p["asset_ids"]; ok && tg != nil {
			m["asset_ids"] = tg
		} else if tg, ok := p["target_ids"]; ok && tg != nil {
			m["asset_ids"] = tg
		} else if tg, ok := p["target_id"]; ok && tg != nil && tg != "" {
			m["asset_ids"] = []any{tg}
		}
		if ps := parentsOf[n.ID]; len(ps) > 0 {
			m["parents"] = ps // origen: de qué nodos deriva esta intención (varios hechos pueden producir juntos una intención)
		}
		if ys := yieldsOf[n.ID]; len(ys) > 0 {
			m["yields"] = ys // destino: qué hechos/hallazgos produjo esta intención
		}
		out = append(out, m)
	}
	return out
}

// ToolSet expone a un agente LLM el grafo dual respaldado por PG (activos + exploración).
// Se crea un ToolSet por ejecución de planner/worker; aquí viven las señales de cada ejecución.
type ToolSet struct {
	findingRecorder FindingRecorder
	as              *db.AssetStore   // store de activos (opcional; nil = herramientas de activos no disponibles)
	cs              *db.CompanyStore // store de empresas (opcional)
	ts              *db.ExplorationStore
	worker          string
	taskID          int64 // tasks.id de PG; 0 cuando se desconoce (pruebas / lecturas entre tareas del orquestador)
	// coverageDisabled refleja tasks.coverage_enabled=false. Se guarda invertido para que el valor cero
	// (todas las construcciones existentes de ToolSet) signifique ACTIVADO, igual que el valor por defecto
	// de la DB (true). Cuando es true: graphOverviewData quita el bloque de cobertura, se omite el hook de
	// alcance automático (insertAssets) y se filtran add_task_scope/list_untested_assets de la lista de
	// herramientas del agente. El campo scope permanece en cualquier caso.
	coverageDisabled bool
	// ownerNode es el nodo de exploración al que se asocian las escrituras: los activos que toca esta
	// ejecución quedan anclados a él como linaje/procedencia (NO visibilidad: el grafo de activos es global
	// y compartido). Worker = la intención que reclamó; planner = la raíz de inicio.
	ownerNode int64
	GoalMet   bool
	Reason    string
	writes    WriteCounts
	// killWork, si está definido, termina un work en ejecución por id de intención (callback del motor,
	// conectado por el planner). nil = la herramienta kill_work informa que no está disponible.
	killWork func(intentID int64) error
	// steerWork, si está definido, pone en cola una corrección de rumbo para el work que ejecuta un id de
	// intención (callback del motor, conectado por el planner): el worker la inyecta antes de su próxima
	// llamada a herramienta y replanifica, sin que se lo termine. nil = herramienta no disponible.
	steerWork func(intentID int64, msg string) error
	// enrich, si está definido, recibe disparadores asíncronos de completado automático (resolución DNS
	// para un dominio, sondeo HTTP para un sitio). nil = sin enriquecimiento del motor.
	enrich EnrichTrigger
	// notify, si está definido, activa el planner de la tarea tras un cambio en el grafo que conviene
	// replanificar pronto (hoy: una pista nueva). nil = sin activación (la pista igual se guarda y se lee en
	// la próxima ronda disparada por otros eventos). debounced.
	notify func()
	// notifyFinding, si está definido, activa el planner de la tarea cuando esta ejecución reporta un
	// hallazgo y lleva (intentID, summary) para que la ronda pueda detallar qué intención encontró qué.
	// Se conecta para los workers; nil en los demás casos → recurre a notify (activación simple).
	notifyFinding func(intentID int64, summary string)
	// resumeTask, si está definido, revive la tarea tras un cambio en el grafo que debería hacer que una
	// tarea detenida vuelva a ejecutarse (hoy: set_goals agrega un objetivo). Devuelve a running una tarea
	// terminal o pausada y (re)inicia los bucles del motor; un simple notify() no puede hacerlo, porque la
	// compuerta de estado terminal del planner se traga las activaciones. Se conecta SOLO para el agente
	// principal (dirección humana); nil para el descomponedor de objetivos y los workers.
	resumeTask func()
	// notifyGoal, si está definido, activa el planner Y registra UN disparador «la persona agregó N
	// objetivos: …» para toda una llamada a set_goals (tiene en cuenta los lotes: una llamada, un
	// disparador, no uno por objetivo), para que la ronda siguiente detalle los objetivos agregados (en
	// lugar de que el planner tenga que detectar los objetivos open nuevos en la vista general). Se conecta
	// SOLO para el agente principal; nil para el descomponedor de objetivos (en la ronda 0 no hay un planner
	// en ejecución al que informar) y los workers → estos recurren al notify simple.
	notifyGoal func(texts []string)
	// notifyHint, si está definido, activa el planner Y registra UN disparador «la persona agregó N pistas
	// estratégicas: …» para toda una llamada a add_hint (tiene en cuenta los lotes: una llamada, un
	// disparador), para que la ronda siguiente sepa que la disparó una pista nueva y la detalle, en lugar de
	// que el planner tenga que detectarla plegada en la vista general del grafo. Se conecta para el agente
	// principal + la orquestación entre tareas; nil en los demás casos → recurre al notify simple.
	notifyHint func(texts []string)
}

// SetNotifyGoal conecta el callback que dispara al agregar objetivos (ver ToolSet.notifyGoal). Solo lo
// define el chat del agente principal, para que los objetivos agregados en ejecución se anuncien al
// planner por su nombre.
func (t *ToolSet) SetNotifyGoal(fn func([]string)) { t.notifyGoal = fn }

// SetNotifyHint conecta el callback que dispara al agregar pistas (ver ToolSet.notifyHint). Lo definen el
// chat del agente principal y la orquestación entre tareas, para que una pista agregada en ejecución
// dispare una ronda del planner anunciada por su nombre en vez de una activación simple.
func (t *ToolSet) SetNotifyHint(fn func([]string)) { t.notifyHint = fn }

// SetResumeTask conecta el callback que revive la tarea (ver ToolSet.resumeTask). Solo lo define el chat
// del agente principal, para que los objetivos agregados en ejecución puedan devolver a running una tarea
// terminada.
func (t *ToolSet) SetResumeTask(fn func()) { t.resumeTask = fn }

// SetNotify conecta el callback que activa el planner (ver ToolSet.notify). Lo definen quienes tienen la
// referencia a la tarea (chat del agente principal, orquestación entre tareas).
func (t *ToolSet) SetNotify(fn func()) { t.notify = fn }

// SetNotifyFinding conecta el callback de activación por hallazgo (ver ToolSet.notifyFinding).
func (t *ToolSet) SetNotifyFinding(fn func(int64, string)) { t.notifyFinding = fn }

// EnrichTrigger es el motor de enriquecimiento visto desde la capa de herramientas (ver el paquete
// enrich). Se mantiene aquí como interfaz para no acoplar agent → enrich.
type EnrichTrigger interface {
	ResolveDomain(id int64, host string)
	ProbeSite(id int64, url string)
}

// WriteCounts desglosa por tipo de nodo lo que un worker guardó en esta ejecución, para que el motor
// registre un resumen exacto de lo que «escribió de vuelta» en lugar de agrupar activos y hallazgos
// como "facts" (record_fact → Facts, insert_assets → Assets, report_finding → Findings; cada elemento
// de un lote cuenta una vez).
type WriteCounts struct {
	Facts    int
	Assets   int
	Findings int
}

// Total son todos los nodos guardados en esta ejecución, sin importar el tipo: la señal de
// «exploró pero no guardó nada» (Total == 0).
func (w WriteCounts) Total() int { return w.Facts + w.Assets + w.Findings }

// String genera el desglose por tipo para los logs, p. ej. "hechos 1, activos 25, vulnerabilidades 0".
func (w WriteCounts) String() string {
	return fmt.Sprintf("hechos %d, activos %d, vulnerabilidades %d", w.Facts, w.Assets, w.Findings)
}

// Writes informa lo que esta ejecución escribió de vuelta, separado por tipo de nodo (para que el motor
// pueda distinguir «exploró pero no guardó nada» de una intención completada y registrar un desglose
// fiel en lugar de llamar "facts" a los activos/hallazgos).
func (t *ToolSet) Writes() WriteCounts { return t.writes }

func NewToolSet(ts *db.ExplorationStore, worker string) *ToolSet {
	return &ToolSet{ts: ts, worker: worker}
}

// SetTaskID define el id de tarea de PG en este ToolSet para que report_finding pueda hacer una
// escritura doble en la tabla independiente findings (que sobrevive a la eliminación de la tarea).
func (t *ToolSet) SetTaskID(id int64) { t.taskID = id }

// SetCoverageEnabled registra si esta tarea tiene activada la función de cobertura de activos
// (activada por defecto). Con false, graphOverviewData omite el bloque de cobertura y
// DropCoverageTools filtra de la lista del agente las dos herramientas exclusivas de cobertura. NO
// detiene la acumulación del alcance: el hook de alcance automático de insertAssets corre en ambos
// casos, porque task_scope es el límite de la tarea (la base de filtrado de las consultas de activos),
// no solo un denominador de cobertura.
func (t *ToolSet) SetCoverageEnabled(enabled bool) { t.coverageDisabled = !enabled }

// CoverageDisabled indica si la función de cobertura está desactivada para esta tarea.
func (t *ToolSet) CoverageDisabled() bool { return t.coverageDisabled }

// coverageOnlyTools son las herramientas del LLM que solo tienen sentido con la cobertura de activos
// activada. Cuando la función está desactivada se filtran de la lista de herramientas del agente, para
// que no contaminen el prompt ni permitan que el modelo construya un denominador desactivado.
// add_task_scope NO está aquí a propósito: task_scope es el límite de la tarea (la base de filtrado de
// las consultas de activos), no solo un denominador de cobertura, así que los agentes responsables de
// definir el alcance la conservan en ambos casos, en sincronía con el hook de alcance automático de
// insertAssets, que también corre sin importar el interruptor.
var coverageOnlyTools = map[string]bool{"list_untested_assets": true}

// DropCoverageTools devuelve tools sin las herramientas exclusivas de cobertura cuando esta tarea tiene
// la función desactivada; en otro caso devuelve tools sin cambios.
func (t *ToolSet) DropCoverageTools(tools []actool.CoreTool) []actool.CoreTool {
	if !t.coverageDisabled {
		return tools
	}
	out := tools[:0:0]
	for _, tool := range tools {
		if coverageOnlyTools[tool.Name()] {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// Reutilización entre tareas: accesores exportados que devuelven la lógica de herramientas por tarea
// ligada al store de ESTE ToolSet. Las herramientas de orquestación del host construyen un ToolSet para
// una tarea cualquiera y luego hacen Call sobre ellas, de modo que las lecturas y pistas entre tareas
// reutilizan exactamente la misma lógica que las herramientas internas de la tarea. (readTool ignora
// ToolContext, así que Call(…,nil) es seguro; add_hint es un writeTool, pero aquí tampoco desreferencia
// el contexto.)
func (t *ToolSet) GraphOverviewTool() actool.CoreTool      { return t.graphOverview() }
func (t *ToolSet) ListFindingsTool() actool.CoreTool       { return t.listFindings() }
func (t *ToolSet) GetWorkerTraceTool() actool.CoreTool     { return t.getWorkerTrace() }
func (t *ToolSet) ListWorkerTracesTool() actool.CoreTool   { return t.listWorkerTraces() }
func (t *ToolSet) SearchWorkerTracesTool() actool.CoreTool { return t.searchAllWorkerTraces() }
func (t *ToolSet) NodeDetailTool() actool.CoreTool         { return t.nodeDetail() }
func (t *ToolSet) AddHintTool() actool.CoreTool            { return t.addHint() }

// SetEnrich conecta el motor de enriquecimiento asíncrono (completado automático DNS/HTTP).
func (t *ToolSet) SetEnrich(e EnrichTrigger) { t.enrich = e }

// SetOwnerNode define el nodo de exploración al que se anclan las escrituras (worker: su nodo de
// intención; planner/principal: la raíz de inicio). Los activos creados o referenciados mientras
// ownerNode está definido se anclan a él como linaje (no visibilidad).
func (t *ToolSet) SetOwnerNode(id int64) { t.ownerNode = id }

// anchorOwner registra una arista de linaje desde el nodo propietario de esta ejecución hacia un activo
// (no-op si no está definido). Solo es procedencia: el grafo de activos es global y compartido, así que
// esto ya no afecta qué activos puede leer una tarea.
func (t *ToolSet) anchorOwner(assetID int64) {
	if t.ts != nil && t.ownerNode > 0 && assetID > 0 {
		_ = t.ts.Anchor(t.ownerNode, assetID)
	}
}

// pid interpreta un id que puede llegar como número o cadena JSON ("" / 0 → 0).
func pid(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return v
	}
	return 0
}

// pidList interpreta una lista de ids (number|string) y descarta los ceros y los no válidos.
func pidList(raw []json.RawMessage) []int64 {
	var out []int64
	for _, r := range raw {
		if v := pid(r); v > 0 {
			out = append(out, v)
		}
	}
	return out
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}
func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func intp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func idp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func readTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

func writeTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// readExpTool / writeExpTool construyen una herramienta de dominio cuyo manejador desreferencia el
// ExplorationStore ligado a la tarea. Dos ToolSets llevan un store nil: el cascarón del catálogo que solo
// sirve para sembrar (nunca se llama) y el de nivel de servidor detrás de buildDomainReg, que la tabla
// tools puede vincular a CUALQUIER agente, incluidos los que nunca corren dentro de una tarea
// (auto/pentest/reporter/agentes personalizados/preguntas paralelas). Rechazar ahí hace que una herramienta
// mal vinculada sea solo una llamada fallida; sin la protección era una desreferencia de nil y, como los
// manejadores de herramientas corren en la goroutine propia del harness, el panic queda fuera del alcance de
// todos los recover() del servidor y mata el proceso completo.
func (t *ToolSet) readExpTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return readTool(name, desc, schema, t.needExploration(name, run))
}

func (t *ToolSet) writeExpTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return writeTool(name, desc, schema, t.needExploration(name, run))
}

// needExploration envuelve un manejador para que solo corra con un store de exploración.
// Las herramientas que se degradan de forma más útil que «no disponible» (report_finding remite a
// add_task_hint, set_goals/set_constraints a la propia tarea) conservan en su lugar su protección
// particular.
func (t *ToolSet) needExploration(name string, run func(context.Context, json.RawMessage) (actool.Result, error)) func(context.Context, json.RawMessage) (actool.Result, error) {
	return func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		if t.ts == nil {
			return actool.Errorf(name + " necesita el contexto de una tarea (grafo de exploración): este agente no se ejecuta dentro de una tarea, no puede obtener su grafo y la herramienta no está disponible. Úsala dentro de una tarea o cambia a una herramienta de lectura entre tareas que reciba task_id (get_task_node_detail / list_task_findings / get_task_graph, etc.)."), nil
		}
		return run(ctx, in)
	}
}

func jsonResult(v any) (actool.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

// --- herramientas de lectura (planner + worker) ---

func (t *ToolSet) graphOverview() actool.CoreTool {
	return t.readExpTool("graph_overview",
		"(Grafo de la cadena de exploración) Resumen condensado de la situación: conteo de activos, sitios sin interfaces, frontier, hallazgos y hints (pistas estratégicas de la persona/agente principal, que deben tenerse en cuenta al generar intenciones). Llámala primero al planificar.",
		obj(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			return jsonResult(t.graphOverviewData())
		})
}

// graphOverviewData calcula la instantánea resumida de la situación que comparten la herramienta
// graph_overview y el prompt de activación del planner (que la inyecta de antemano para que el modelo no
// gaste un turno llamando a la herramienta: cada ronda de planificación empieza con un contexto vacío y
// siempre necesita esto primero).
func (t *ToolSet) graphOverviewData() map[string]any {
	out := map[string]any{}
	// el resumen de objetivos se incorpora aquí para que el planner no tenga que llamar a list_goals en cada ronda.
	goals, _ := t.ts.ListByKind(db.KindGoal, 100)
	gsum := make([]map[string]any, 0, len(goals))
	for _, g := range goals {
		var p map[string]any
		_ = json.Unmarshal(g.Payload, &p)
		gsum = append(gsum, map[string]any{"id": g.ID, "state": g.State, "text": p["text"]})
	}
	out["goals"] = gsum
	// hints: pistas estratégicas que la persona o el agente principal cuelga en el grafo con add_hint; se
	// incorporan aquí para que el planner las lea en cada ronda al generar intenciones (si no, se escribirían
	// sin leerse nunca).
	hints, _ := t.ts.ListByKind(db.KindHint, 50)
	hsum := make([]map[string]any, 0, len(hints))
	for _, h := range hints {
		var p map[string]any
		_ = json.Unmarshal(h.Payload, &p)
		hint := map[string]any{"id": h.ID, "state": h.State, "text": p["text"]}
		if findingTrafficBindingEnabled() && p["traffic_refs"] != nil {
			hint["traffic_refs"] = p["traffic_refs"]
		}
		hsum = append(hsum, hint)
	}
	out["hints"] = hsum
	// linaje según las aristas de exploración: los padres de una intención (aquello de lo que
	// derivó con derived_from, quizá varios hechos combinados) y sus yields (los
	// hechos/hallazgos que produjo). factFrom asocia un hecho → la intención que lo
	// produjo. Esta es la capa de relaciones que les faltaba a las listas planas.
	edges, _ := t.ts.Edges(5000)
	parentsOf := map[int64][]int64{}
	yieldsOf := map[int64][]int64{}
	factFrom := map[int64]int64{}
	for _, e := range edges {
		switch e.Rel {
		case db.RelDerivedFrom, db.RelSpawns: // origen: derived_from (hecho/hallazgo/intención→intención) o spawns (hecho origen→objetivo, heredado inicio→intención)
			parentsOf[e.To] = append(parentsOf[e.To], e.From)
		case db.RelYields: // intención --yields--> hecho/hallazgo
			yieldsOf[e.From] = append(yieldsOf[e.From], e.To)
			factFrom[e.To] = e.From
		}
	}
	// cold-digest §6: los miembros plegados en un resumen activo se muestran en cold_digests
	// (abajo), no en las listas planas recent_*. `covered` asocia el id del miembro → el id de su resumen.
	// §6, comprobación de reactivación al renderizar: un miembro cubierto que volvió a estar caliente (una
	// intención nueva derivó de él) debe reaparecer en esta ronda; por eso `hidden` solo pliega un miembro
	// cuando está cubierto Y sigue frío.
	covered, _ := t.ts.CoveredMembers()
	// Conjunto caliente al renderizar (ancestro de una intención viva / hecho bajo una intención viva).
	// §6, comprobación de reactivación: un miembro cubierto que revivió (ahora caliente) NO debe seguir
	// plegado: hidden() solo pliega un miembro cuando está cubierto Y sigue frío. Se calcula en cada ronda
	// (barato con tamaños reales de grafo); un mapa nil se degrada de forma segura.
	var hotAtRender map[int64]bool
	if cg, _, err := loadColdGraph(t.ts); err == nil {
		hotAtRender = cg.hotSet()
	}
	hidden := func(id int64) bool { _, c := covered[id]; return c && !hotAtRender[id] }
	const openIntentsCap = 30
	fr, _ := t.ts.Frontier(openIntentsCap) // priority DESC, id ASC: las primeras N de mayor prioridad; el total real está en frontier_open
	out["open_intents"] = compactIntents(fr, parentsOf, yieldsOf)
	all, _ := t.ts.ListByKind(db.KindIntent, 300)
	var running, recentDone []*db.Node
	for _, n := range all {
		switch n.State {
		case "running":
			running = append(running, n)
		case "done", "blocked", "exhausted":
			if hidden(n.ID) {
				continue // está en un cold_digest y sigue frío: se muestra en cold_digests (§6.2)
			}
			recentDone = append(recentDone, n) // lo más reciente primero (all va por id descendente); los plegados ya se quitaron; al emitir se toman los N más recientes
		}
	}
	out["running_intents"] = compactIntents(running, parentsOf, yieldsOf)
	// done_intents_total: total de intenciones finalizadas (done/blocked/exhausted), con un nombre paralelo a
	// recent_done_intents, que es solo su vista truncada a la ventana más reciente. Las dos claves juntas se
	// explican solas («lo que ves es N/total») y evitan que el planner, al descartar duplicados, tome «no se
	// muestra» como «nunca se envió», sin tener que aclararlo aparte en el prompt.
	if dt, err := t.ts.CountFinishedIntents(); err == nil {
		out["done_intents_total"] = dt
	}
	// frontier_open: total real de intenciones abiertas (open_intents es solo la vista truncada a las N de mayor prioridad).
	if fo, err := t.ts.CountOpenIntents(); err == nil {
		out["frontier_open"] = fo
	} else {
		out["frontier_open"] = len(fr)
	}
	// los hallazgos (vulnerabilidades confirmadas) y los hechos (resultados de exploración de los workers)
	// son ahora tipos de nodo distintos. recent_facts muestra los resúmenes de los hechos (en especial los
	// resultados negativos) para que el planner los vea en una sola llamada; el contenido completo se obtiene
	// con node_detail(id).
	vulnNodes, _ := t.ts.ListByKind(db.KindFinding, 1000)
	factNodes, _ := t.ts.ListByKind(db.KindFact, 1000) // el más reciente primero
	out["findings_total"] = len(vulnNodes)             // total de vulnerabilidades confirmadas (la evaluación de objetivos se basa en él); el detalle está en finding_list (ventana más reciente)
	out["facts"] = len(factNodes)                      // número de hechos/conclusiones de exploración (incluidas las conclusiones negativas)
	// findings es el producto de mayor valor de la tarea → la vista general lleva la ventana más reciente (≤10;
	// vulnNodes ya viene por id descendente, es decir, lo más reciente primero), para que el planner vea de un
	// vistazo las últimas vulnerabilidades confirmadas al juzgar los objetivos en cada ronda; para verlas todas
	// o las más antiguas se usa list_findings.
	// Cada una solo conserva {id, summary, from_intent?}: from_intent es la intención que produjo la vulnerabilidad.
	// evidence/assets/vulnclass/severity/state, etc. se siguen obteniendo con list_findings / node_detail(id).
	const findingListCap = 10
	findingList := make([]map[string]any, 0, findingListCap)
	for _, n := range vulnNodes {
		if len(findingList) >= findingListCap {
			break
		}
		var fp map[string]any
		_ = json.Unmarshal(n.Payload, &fp)
		m := map[string]any{"id": n.ID, "summary": fp["summary"]}
		if from := factFrom[n.ID]; from > 0 {
			m["from_intent"] = from // qué intención produjo esta vulnerabilidad
		}
		findingList = append(findingList, m)
	}
	out["finding_list"] = findingList
	// recent_facts: la ventana más reciente de hechos no plegados (≤N; factNodes va por id descendente, es
	// decir, lo más reciente primero). Los que ya se plegaron en un digest y siguen fríos (hidden) van en
	// cold_digests y no se repiten aquí. Cada uno lleva {id, summary, from_intent?, confidence?}; los detalles
	// como evidence se obtienen con node_detail(id). Para los más antiguos se usa list_facts.
	const recentFactsCap = 20
	recentFacts := make([]map[string]any, 0, recentFactsCap)
	for _, n := range factNodes {
		if len(recentFacts) >= recentFactsCap {
			break
		}
		if hidden(n.ID) {
			continue // ya plegado en un digest y sigue frío: ver cold_digests
		}
		m := compactNode(n)
		if from := factFrom[n.ID]; from > 0 {
			m["from_intent"] = from // qué intención produjo este hecho
		}
		// confidence se incluye en la vista general: así el planificador ve de un vistazo qué conclusión es solo
		// inferred (en especial, no debe tomar las conclusiones negativas como definitivas); evidence es más larga y
		// se deja para node_detail(id).
		var fp map[string]any
		if json.Unmarshal(n.Payload, &fp) == nil {
			if c, ok := fp["confidence"].(string); ok && c != "" {
				m["confidence"] = c
			}
		}
		recentFacts = append(recentFacts, m)
	}
	out["recent_facts"] = recentFacts
	// recent_done_intents: la ventana más reciente de intenciones finalizadas no plegadas (≤N; recentDone ya va
	// por id descendente). Para las más antiguas está el conteo done_intents_total + node_detail(id).
	const recentDoneCap = 12
	if len(recentDone) > recentDoneCap {
		recentDone = recentDone[:recentDoneCap]
	}
	out["recent_done_intents"] = compactIntents(recentDone, parentsOf, yieldsOf)
	// cold-digest §6.1: los body de los digest de la zona fría plegada, se toman los primeros N por fecha
	// descendente de su miembro más reciente; de los digest más antiguos que se truncan solo se da el id (aún se
	// pueden expandir con expand_digest), para evitar que la única salida de la zona fría crezca sin límite.
	const coldDigestsCap = 15
	if cds, more := coldDigestsRecent(t.ts, coldDigestsCap); len(cds) > 0 {
		out["cold_digests"] = cds // [{id, body, member_count}]: se lee body directamente (§6.1)
		if len(more) > 0 {
			out["cold_digests_more"] = more // ids de los digest más antiguos truncados; se expanden con expand_digest(id)
		}
	}
	// la tarea original (raíz), para que el planner siempre la tenga y no solo los
	// objetivos descompuestos.
	if description, goal, err := t.ts.Root(); err == nil {
		out["task"] = map[string]any{"description": description, "goal": goal}
	}
	// Las tareas de origen directas son una vista de pizarra en vivo y de solo lectura. Sus resúmenes se
	// guardan en un campo aparte para que sus intenciones nunca entren en la frontier de esta tarea
	// ni se confundan con trabajo que se puede reclamar localmente.
	out["related_tasks"] = t.relatedTaskOverviews()
	// coverage: referencia aproximada de la cobertura de pruebas de activos: de los activos dentro del alcance
	// (task_scope), la proporción que algún fact ya tocó + by_type (total/probados por tipo). Para ver qué
	// activos concretos faltan por probar, el agente llama a list_untested_assets según lo necesite y decide por
	// su cuenta. Solo existe en el contexto de una tarea.
	// Con la función de cobertura de activos desactivada (coverageDisabled): solo se conserva host_count
	// (información sobre el número de hosts objetivo) y se descartan las métricas de cobertura como
	// denominator/tested/pct/by_type/note, para no contaminar el contexto ni inducir a usar
	// add_task_scope/list_untested_assets, que ya están ocultas.
	if t.as != nil && t.ts != nil && t.taskID > 0 {
		{
			m := map[string]any{}
			if !t.coverageDisabled {
				if cov, err := t.as.TaskCoverageWithSources(t.taskID); err == nil {
					m["denominator"] = cov.Denominator
					m["tested"] = cov.Tested
					m["by_type"] = cov.ByType
					m["note"] = "coverage: cobertura de pruebas de activos (incluidas las interfaces y demás activos relacionados); es una estimación aproximada, solo de referencia: abarca el scope y los anclajes de hechos de la tarea actual y de las vinculadas directamente; el scope vinculado es de solo lectura. Los activos contenedores o las enumeraciones grandes la hacen bajar; no deduzcas de ella que ya se probó todo; puedes ampliar el alcance de esta tarea con add_task_scope y ver los activos sin probar con list_untested_assets [normalmente no hace falta llamar a list_untested_assets: avanza según la tarea]; "
					if cov.Denominator == 0 {
						m["pct"] = nil
						m["status"] = "alcance sin definir"
					} else {
						m["pct"] = cov.Pct
					}
				}
			}
			if hosts, err := t.as.HostsByTaskWithSources(t.taskID); err == nil {
				// Solo se da el total de hosts; la lista de host ya no se despliega en graph_overview (en tareas de alcance
				// amplio era una gran cantidad de cadenas repetida en cada ronda, de valor limitado para decidir la
				// planificación); los hosts concretos se consultan con list_assets cuando hace falta.
				m["host_count"] = len(hosts)
			}
			if len(m) > 0 {
				out["coverage"] = m
			}
		}
	}
	return out
}

func inheritedMap(m map[string]any, sourceTaskID int64) map[string]any {
	m["source_task_id"] = sourceTaskID
	m["inherited"] = true
	return m
}

const (
	relatedOverviewTotalTextRunes      = 48_000
	relatedOverviewMaxTextPerSource    = 8_000
	relatedOverviewMaxGoalsPerSource   = 8
	relatedOverviewMaxHintsPerSource   = 6
	relatedOverviewMaxFactsPerSource   = 12
	relatedOverviewMaxFindingsPerTask  = 6
	relatedOverviewMaxIntentsPerTask   = 8
	relatedOverviewMaxScopePerSource   = 12
	relatedOverviewMaxDigestsPerSource = 6
)

// overviewTextBudget limita el texto heredado del prompt y a la vez conserva una porción justa para cada
// origen directo. La evidencia completa sigue disponible mediante las herramientas de lectura bajo demanda,
// así que el truncamiento de aquí no descarta datos guardados en la pizarra.
type overviewTextBudget struct {
	remaining int
	truncated bool
}

func relatedOverviewBudgetForSources(sourceCount int) int {
	if sourceCount <= 0 {
		return 0
	}
	if sourceCount > db.MaxTaskSourceCount {
		sourceCount = db.MaxTaskSourceCount
	}
	perSource := relatedOverviewTotalTextRunes / sourceCount
	if perSource > relatedOverviewMaxTextPerSource {
		perSource = relatedOverviewMaxTextPerSource
	}
	return perSource
}

func (b *overviewTextBudget) take(value any, fieldLimit int) string {
	var text string
	switch value := value.(type) {
	case string:
		text = strings.TrimSpace(value)
	case nil:
		return ""
	default:
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	if text == "" {
		return ""
	}
	if b.remaining <= 0 || fieldLimit <= 0 {
		b.truncated = true
		return ""
	}
	runes := []rune(text)
	limit := fieldLimit
	if limit > b.remaining {
		limit = b.remaining
	}
	if len(runes) > limit {
		b.truncated = true
		if limit == 1 {
			text = "…"
		} else {
			text = string(runes[:limit-1]) + "…"
		}
		runes = []rune(text)
	}
	b.remaining -= len(runes)
	return text
}

func recentTerminalIntents(store *db.ExplorationStore, limit int) []*db.Node {
	if limit <= 0 {
		return []*db.Node{}
	}
	const batch = 300
	cursor := int64(0)
	out := make([]*db.Node, 0, limit)
	for len(out) < limit {
		page, more, err := store.ListByKindPage(db.KindIntent, cursor, batch)
		if err != nil || len(page) == 0 {
			break
		}
		for _, intent := range page {
			switch intent.State {
			case "done", "blocked", "exhausted", "stopped":
				out = append(out, intent)
			}
			if len(out) >= limit {
				break
			}
		}
		if !more {
			break
		}
		cursor = page[len(page)-1].ID
	}
	return out
}

// relatedTaskOverviews resume el estado persistente de la pizarra de las tareas de origen directas.
// A propósito lee los métodos del store local de cada origen, nunca los orígenes relacionados de este, así
// que la herencia es de un solo nivel.
func (t *ToolSet) relatedTaskOverviews() []map[string]any {
	sources, err := t.ts.DirectSourceStores()
	if err != nil {
		return []map[string]any{}
	}
	if len(sources) > db.MaxTaskSourceCount {
		sources = sources[:db.MaxTaskSourceCount]
	}
	perSourceTextBudget := relatedOverviewBudgetForSources(len(sources))
	out := make([]map[string]any, 0, len(sources))
	for _, source := range sources {
		ts := source.Store
		// §2 entre tareas: genera la vista plegada PROPIA de la tarea de origen: quita los
		// miembros que ya plegó y muestra sus cold_digests en modo de solo lectura.
		hidden := hiddenMembersFor(ts)
		budget := overviewTextBudget{remaining: perSourceTextBudget}
		item := map[string]any{
			"source_task_id": source.Task.TaskID,
			"inherited":      true,
			"task": map[string]any{
				"description": budget.take(source.Task.Description, 800),
				"goal":        budget.take(source.Task.Goal, 800),
				"status":      source.Task.Status,
			},
		}
		stats, statsErr := ts.Stats()

		edges, _ := ts.Edges(5000)
		parentsOf := map[int64][]int64{}
		yieldsOf := map[int64][]int64{}
		factFrom := map[int64]int64{}
		for _, edge := range edges {
			switch edge.Rel {
			case db.RelDerivedFrom, db.RelSpawns:
				parentsOf[edge.To] = append(parentsOf[edge.To], edge.From)
			case db.RelYields:
				yieldsOf[edge.From] = append(yieldsOf[edge.From], edge.To)
				factFrom[edge.To] = edge.From
			}
		}

		goals, _ := ts.ListByKind(db.KindGoal, relatedOverviewMaxGoalsPerSource)
		goalSummary := make([]map[string]any, 0, len(goals))
		for _, goal := range goals {
			var payload map[string]any
			_ = json.Unmarshal(goal.Payload, &payload)
			goalSummary = append(goalSummary, inheritedMap(map[string]any{
				"id": goal.ID, "state": goal.State, "text": budget.take(payload["text"], 400),
			}, source.Task.TaskID))
		}
		item["goals"] = goalSummary

		hints, _ := ts.ListByKind(db.KindHint, relatedOverviewMaxHintsPerSource)
		hintSummary := make([]map[string]any, 0, len(hints))
		for _, hint := range hints {
			var payload map[string]any
			_ = json.Unmarshal(hint.Payload, &payload)
			hintSummary = append(hintSummary, inheritedMap(map[string]any{
				"id": hint.ID, "state": hint.State, "text": budget.take(payload["text"], 400),
			}, source.Task.TaskID))
		}
		item["hints"] = hintSummary

		facts, _ := ts.ListByKind(db.KindFact, relatedOverviewMaxFactsPerSource)
		findings, _ := ts.ListByKind(db.KindFinding, relatedOverviewMaxFindingsPerTask)
		intentNodes, _ := ts.ListByKind(db.KindIntent, 300)
		terminalIntent := make(map[int64]bool, len(intentNodes))
		for _, intent := range intentNodes {
			terminalIntent[intent.ID] = inheritedIntentSummaryState(intent.State)
		}
		item["facts"] = len(facts)
		item["findings"] = len(findings)
		if statsErr == nil {
			item["facts"] = stats[db.KindFact]
			item["findings"] = stats[db.KindFinding]
			if stats[db.KindGoal] > len(goals) || stats[db.KindHint] > len(hints) ||
				stats[db.KindFact] > len(facts) || stats[db.KindFinding] > len(findings) {
				budget.truncated = true
			}
		}
		recentFindings := make([]map[string]any, 0, len(findings))
		for _, finding := range findings {
			entry := inheritedMap(compactFinding(finding), source.Task.TaskID)
			entry["summary"] = budget.take(entry["summary"], 400)
			recentFindings = append(recentFindings, entry)
		}
		item["recent_findings"] = recentFindings
		recentFacts := make([]map[string]any, 0, len(facts))
		for _, fact := range facts {
			if hidden(fact.ID) {
				continue // plegado en los cold_digests de este origen: se muestra allí (§2/§6.2)
			}
			m := inheritedMap(compactNode(fact), source.Task.TaskID)
			m["summary"] = budget.take(m["summary"], 400)
			if from := factFrom[fact.ID]; from > 0 && terminalIntent[from] {
				m["from_intent"] = from
			}
			var payload map[string]any
			if json.Unmarshal(fact.Payload, &payload) == nil {
				if confidence, ok := payload["confidence"].(string); ok && confidence != "" {
					m["confidence"] = confidence
				}
			}
			recentFacts = append(recentFacts, m)
		}
		item["recent_facts"] = recentFacts

		recentDoneRaw := recentTerminalIntents(ts, relatedOverviewMaxIntentsPerTask)
		recentDone := recentDoneRaw[:0] // filtro in situ: quita las intenciones plegadas de este origen (§2)
		for _, intent := range recentDoneRaw {
			if hidden(intent.ID) {
				continue
			}
			recentDone = append(recentDone, intent)
		}
		for _, intent := range recentDone {
			intent.Inherited = true
			intent.SourceTaskID = source.Task.TaskID
		}
		intentResults := compactIntents(recentDone, parentsOf, yieldsOf)
		for i, intent := range recentDone {
			intentResults[i]["summary"] = budget.take(intentResults[i]["summary"], 400)
			acts, _, err := ts.ActivityPageForTerminalIntent(intent.ID, 0, 20)
			if err != nil {
				continue
			}
			var resultSummary, textFallback string
			for _, activity := range acts {
				switch activity.Kind {
				case "result":
					resultSummary = activity.Summary
				case "text":
					textFallback = activity.Summary
				}
			}
			if resultSummary == "" {
				resultSummary = textFallback
			}
			if resultSummary != "" {
				intentResults[i]["result_summary"] = budget.take(resultSummary, 800)
			}
		}
		item["recent_intent_results"] = intentResults
		// §2 entre tareas: la zona fría plegada de la tarea de origen, de solo lectura, con el miembro más
		// reciente primero y con tope, igual que la de la tarea actual. Los miembros (y los resúmenes que exceden
		// el tope) se pueden resolver con expand_digest(id)/node_detail(id), que buscan en las tareas de origen.
		if cds, more := coldDigestsRecent(ts, relatedOverviewMaxDigestsPerSource); len(cds) > 0 {
			for _, cd := range cds {
				cd["inherited"] = true
				cd["source_task_id"] = source.Task.TaskID
			}
			item["cold_digests"] = cds
			if len(more) > 0 {
				item["cold_digests_more"] = more // ids de los digest más antiguos truncados; se expanden con expand_digest(id)
			}
		}
		if statsErr == nil {
			item["node_stats"] = stats
		}

		if t.as != nil {
			if scopeRows, err := t.as.ListTaskScope(source.Task.TaskID); err == nil && len(scopeRows) > 0 {
				scopeCount := len(scopeRows)
				if len(scopeRows) > relatedOverviewMaxScopePerSource {
					scopeRows = scopeRows[:relatedOverviewMaxScopePerSource]
					budget.truncated = true
				}
				scope := make([]map[string]any, 0, len(scopeRows))
				for _, row := range scopeRows {
					entry := map[string]any{"kind": row.Kind, "source": budget.take(row.Source, 300)}
					switch {
					case row.Domain != "":
						entry["value"] = budget.take(row.Domain, 400)
					case row.Net != "":
						entry["value"] = budget.take(row.Net, 400)
					case row.Value != "":
						entry["value"] = budget.take(row.Value, 400)
					case row.CompanyID != nil:
						entry["company_id"] = *row.CompanyID
					}
					scope = append(scope, entry)
				}
				item["asset_scope"] = scope
				item["asset_scope_count"] = scopeCount
			}
			if coverage, err := t.as.TaskCoverage(source.Task.TaskID, source.Task.ExplorationID); err == nil {
				item["asset_coverage"] = map[string]any{
					"denominator": coverage.Denominator,
					"tested":      coverage.Tested,
					"pct":         coverage.Pct,
					"by_type":     coverage.ByType,
				}
			}
		}
		if budget.truncated {
			item["summary_truncated"] = true
		}
		out = append(out, item)
	}
	return out
}

func inheritedIntentSummaryState(state string) bool {
	switch state {
	case "done", "blocked", "exhausted", "stopped":
		return true
	default:
		return false
	}
}

// compactNode reduce cualquier nodo de exploración a id + summary + state y descarta los
// detail/evidence extensos (se obtienen bajo demanda con node_detail).
func compactNode(n *db.Node) map[string]any {
	var p map[string]any
	_ = json.Unmarshal(n.Payload, &p)
	m := map[string]any{"id": n.ID, "state": n.State, "summary": p["summary"]}
	if n.Inherited {
		inheritedMap(m, n.SourceTaskID)
	}
	return m
}

// compactFinding es compactNode más los campos propios de vulnerabilidades vulnclass/severity.
func compactFinding(n *db.Node) map[string]any {
	var p map[string]any
	_ = json.Unmarshal(n.Payload, &p)
	m := map[string]any{"id": n.ID, "state": n.State, "summary": p["summary"]}
	if n.Inherited {
		inheritedMap(m, n.SourceTaskID)
	}
	if vc, ok := p["vulnclass"]; ok && vc != nil && vc != "" {
		m["vulnclass"] = vc
	}
	if sv, ok := p["severity"]; ok && sv != nil && sv != "" {
		m["severity"] = sv
	}
	return m
}

func (t *ToolSet) listFindings() actool.CoreTool {
	return t.readExpTool("list_findings", "Lista las [vulnerabilidades confirmadas] de esta tarea y de las vinculadas directamente (compacto: id+task_id+intent_id+vulnclass+severity+resumen+estado). Los elementos de tareas vinculadas llevan source_task_id/inherited=true y son de solo lectura. Aquí solo hay vulnerabilidades; para los hechos de exploración usa list_facts y para el detalle, node_detail(id).",
		obj(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			f, _ := t.ts.ListByKindWithSources(db.KindFinding, 500)
			if err := t.ts.PopulateFindingTrafficIDs(f); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			intentOf, _ := t.ts.FindingIntentsWithSources() // id del hallazgo -> id de la intención que lo produjo
			taskID := t.taskID
			if taskID <= 0 {
				taskID, _ = t.ts.TaskID()
			}
			out := make([]map[string]any, 0, len(f))
			for _, n := range f {
				m := compactFinding(n)
				if n.FindingID > 0 {
					m["finding_id"], m["finding_node_id"], m["traffic_count"] = n.FindingID, n.ID, n.TrafficCount
				}
				if n.Inherited {
					m["task_id"] = n.SourceTaskID
				} else {
					m["task_id"] = taskID
				}
				if iid, ok := intentOf[n.ID]; ok {
					m["intent_id"] = iid
				}
				out = append(out, m)
			}
			return jsonResult(out)
		})
}

// factsPageSize es el tamaño de página por defecto de list_facts. Los hechos se acumulan en las tareas
// largas; devolverlos todos de una vez (el comportamiento anterior) podía desbordar el contexto, así que
// por defecto se da la página más reciente y el agente pagina o filtra para ver más.
const factsPageSize = 20

func (t *ToolSet) listFacts() actool.CoreTool {
	return t.readExpTool("list_facts", "Lista por páginas los [hechos/conclusiones de exploración] de esta tarea y de las vinculadas directamente, primero los más recientes (compacto: id+resumen+estado; los resúmenes largos se truncan, el texto completo está en node_detail(id)). Todos los parámetros son opcionales: limit (20 por defecto, máximo 100), before (cursor: envía el next_before de la página anterior para obtener otra más antigua; omitido/0 = la más reciente), q (filtra por palabra clave del resumen). Devuelve {facts, total, has_more, next_before}: total es el total tras filtrar; si has_more=true, sigue paginando con next_before. Los elementos de tareas vinculadas llevan source_task_id/inherited=true y son de solo lectura. Para vulnerabilidades usa list_findings.",
		obj(map[string]any{
			"limit":  intp("Cantidad de resultados, 20 por defecto, máximo 100"),
			"before": intp("Cursor de paginación: devuelve solo hechos más antiguos con id menor que este valor; omitido o 0 = página más reciente"),
			"q":      str("Filtra por palabra clave del resumen del hecho (sin distinguir mayúsculas); omitido = sin filtro"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Limit  int    `json:"limit"`
				Before int64  `json:"before"`
				Q      string `json:"q"`
			}
			_ = json.Unmarshal(in, &a)
			limit := a.Limit
			if limit <= 0 {
				limit = factsPageSize
			}
			if limit > 100 {
				limit = 100
			}
			f, hasMore, total, err := t.ts.ListByKindPageWithSources(db.KindFact, a.Before, limit, strings.TrimSpace(a.Q))
			if err != nil {
				return actool.Result{}, err
			}
			out := make([]map[string]any, 0, len(f))
			for _, n := range f {
				out = append(out, compactFact(n))
			}
			res := map[string]any{"facts": out, "total": total, "has_more": hasMore}
			if hasMore && len(f) > 0 {
				res["next_before"] = f[len(f)-1].ID // se envía de vuelta para obtener la página siguiente (más antigua)
			}
			return jsonResult(res)
		})
}

// factSummaryMax limita el resumen de un hecho en la salida de list_facts. Los hechos llevan conclusiones
// de una línea, pero nada obliga a que sean breves; un resumen descontrolado no debe inflar toda una
// página. El texto completo sigue disponible con node_detail(id).
const factSummaryMax = 160

// compactFact es compactNode con el resumen limitado en runas para list_facts, de modo que una página de
// hechos queda acotada sin importar cuánto haya crecido un resumen.
func compactFact(n *db.Node) map[string]any {
	m := compactNode(n)
	if s, ok := m["summary"].(string); ok && len([]rune(s)) > factSummaryMax {
		m["summary"] = string([]rune(s)[:factSummaryMax]) + "…"
		m["summary_truncated"] = true
	}
	return m
}

func (t *ToolSet) nodeDetail() actool.CoreTool {
	return t.readExpTool("node_detail", "Obtiene por id el contenido completo de un [nodo del grafo de exploración] de esta tarea o de una vinculada directamente. Los nodos heredados llevan source_task_id/inherited=true y son de solo lectura. Solo acepta id de nodos de exploración devueltos por list_facts/list_findings/graph_overview; para activos usa list_assets/asset_neighbors.",
		obj(map[string]any{"id": idp("id del nodo del grafo de exploración (no es un id de activo)")}, "id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				ID json.RawMessage `json:"id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.ID)
			if id <= 0 {
				return actool.Errorf("id es obligatorio"), nil
			}
			n, err := t.ts.GetNodeWithSources(id)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == nil {
				return actool.Errorf(fmt.Sprintf("No se encontró el nodo de exploración %d. Si buscas un activo, usa list_assets / asset_neighbors (los activos y los nodos de exploración usan espacios de id distintos; un id de activo no sirve para node_detail).", id)), nil
			}
			if err := t.ts.PopulateFindingTrafficIDs([]*db.Node{n}); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(n) // payload completo, incl. detail / evidence, más los ids explícitos de hallazgos
		})
}

// --- herramientas de escritura del planner ---

// intentItem es una dirección de exploración de add_intent, en modo por lotes o individual.
type intentItem struct {
	Summary   string            `json:"summary"`
	AssetIDs  []json.RawMessage `json:"asset_ids"`
	ParentIDs []json.RawMessage `json:"parent_ids"`
	Priority  int               `json:"priority"`
}

// addOneIntent crea un nodo de intención, lo conecta con su linaje de origen y devuelve el id.
// Restricción: una intención solo se puede anclar a conocimiento confirmado: cada parent_id debe ser un
// nodo fact/finding existente (no puede colgar de otra intención/objetivo/pista). Para una dirección
// totalmente nueva de nivel superior se deja parent_ids vacío y, como respaldo, se conecta al origin fact.
// Así, desde la propia ruta de creación se obliga a que «cada intención esté conectada a un nodo fact y
// nazca de un descubrimiento, no de una planificación sin base».
func (t *ToolSet) addOneIntent(it intentItem) (int64, error) {
	if strings.TrimSpace(it.Summary) == "" {
		return 0, fmt.Errorf("summary no puede estar vacío")
	}
	// Primero valida las anclas (antes de crear el nodo, para que un ancla incorrecta no deje una intención huérfana).
	parents := pidList(it.ParentIDs)
	for _, pidv := range parents {
		n, err := t.ts.GetNodeWithSources(pidv)
		if err != nil || n == nil {
			return 0, fmt.Errorf("parent_id %d no existe en esta tarea ni en las vinculadas directamente: parent_ids debe contener id de nodos de [hecho (fact)/hallazgo (finding)] existentes; en un rumbo nuevo de primer nivel, deja parent_ids vacío", pidv)
		}
		if n.Kind != db.KindFact && n.Kind != db.KindFinding {
			return 0, fmt.Errorf("parent_id %d es un nodo %q y no puede servir de ancla para una intención: las intenciones solo se anclan a [hechos (fact)/hallazgos (finding)] confirmados, no a intenciones, objetivos ni pistas; en un rumbo nuevo de primer nivel, deja parent_ids vacío", pidv, n.Kind)
		}
	}
	priority := it.Priority
	if priority == 0 {
		priority = 5
	}
	anchors := pidList(it.AssetIDs)
	// Intercepción de activos: si los activos vinculados a la intención coinciden con una regla de intercepción
	// de activos del sistema, se prohíbe enviar esa intención.
	if t.as != nil && len(anchors) > 0 {
		hits, err := t.as.CheckAssetsIntercept(t.taskID, anchors)
		if err != nil {
			return 0, fmt.Errorf("falló la comprobación de intercepción de activos: %w", err)
		}
		if len(hits) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "Los activos vinculados a la intención «%s» no pasaron la comprobación del alcance de la prueba; deja de probar esos activos: ", it.Summary)
			for _, h := range hits {
				fmt.Fprintf(&b, "\n - %s", h.Describe())
			}
			return 0, fmt.Errorf("%s", b.String())
		}
	}
	payload := map[string]any{"summary": it.Summary}
	if len(anchors) > 0 {
		payload["asset_ids"] = anchors
	}
	id, err := t.ts.AddIntent(payload, priority, anchors, "planner")
	if err != nil {
		return 0, err
	}
	// linaje de origen: enlaza cada padre fact/finding (ya validado) → esta intención, para que se pueda
	// expresar que «varios hechos se combinan en una intención nueva».
	for _, parent := range parents {
		_ = t.ts.Link(parent, db.RelDerivedFrom, id)
	}
	// una intención de nivel superior (sin padre explícito) se conecta al hecho origen, de modo que toda
	// intención se pueda rastrear hasta un nodo de hecho: al inicio de la tarea el único hecho es el
	// origen, y las primeras intenciones derivan de él.
	if len(parents) == 0 {
		if origin, _ := t.ts.OriginFactID(); origin > 0 {
			_ = t.ts.Link(origin, db.RelDerivedFrom, id)
		}
	}
	return id, nil
}

func (t *ToolSet) addIntent() actool.CoreTool {
	return t.writeExpTool("add_intent", "Genera [rumbos de exploración], los escribe en el frontier y los conecta a la cadena de exploración. Una intención es un rumbo de exploración abierto, no un tipo fijo: describe libremente en summary, en una frase, qué explorar/verificar/explotar.\n"+
		"★Mejor por lotes: pon en el arreglo intents todos los rumbos nuevos de la ronda y envíalos de una vez (ahorra llamadas). Devuelve el arreglo ids, con la misma longitud y orden que intents (id=0 en los que fallan; detalles en errors). Para uno solo, omite intents y usa directamente summary en el nivel superior.",
		obj(map[string]any{
			"intents":    map[string]any{"type": "array", "description": "[Opción preferida] Arreglo de rumbos de exploración por agregar, procesados en orden. Cada elemento tiene los mismos campos que el nivel superior (summary/asset_ids/parent_ids/priority). Devuelve ids con la misma longitud y orden que este arreglo.", "items": map[string]any{"type": "object"}},
			"summary":    str("[Uno solo] Describe este rumbo de exploración en una frase: qué hacer + por qué. Basta con explicar bien el rumbo; no depende de id de activos."),
			"asset_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "[id de los activos objetivo] que este rumbo va a probar/atacar (**envíalos siempre que puedas**, 0/1/varios; son id de activos devueltos por list_assets, no id de nodos de exploración): a qué activos apunta este rumbo (sitio/interfaz/parámetro/host, etc.). Si gira en torno a activos concretos, es obligatorio enviarlos: es la marca estructurada de «qué objetivos ataca esta exploración», evita duplicados de cobertura y conecta la intención con la cadena de activos. Déjalo vacío solo en un reconocimiento global que realmente no tenga activos objetivo concretos."},
			"parent_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "id de anclas de origen (opcional, 0/1/varios): de qué [hechos (fact)/hallazgos (finding) confirmados] se deduce este rumbo. **Solo admite id de nodos fact/finding existentes, no de intenciones, objetivos ni pistas**: la intención debe anclarse en conocimiento confirmado, guiada por hallazgos y no planificada de la nada. Si varios hechos originan juntos una intención, envíalos todos; en un rumbo nuevo de reconocimiento de primer nivel, déjalo vacío (se engancha automáticamente al origin fact, el punto de partida de la tarea)."},
			"priority":   intp("Prioridad de 0 a 10, 5 por defecto"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Intents    []intentItem `json:"intents"`
				intentItem              // modo individual: summary/asset_ids/parent_ids/priority de nivel superior
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Intents) > 0
			items := a.Intents
			if !batch {
				items = []intentItem{a.intentItem}
			}

			ids := make([]int64, len(items))
			errs := map[string]string{}
			createdAny := false
			for i, it := range items {
				id, err := t.addOneIntent(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				createdAny = true
			}

			// La persona envía una intención directa mediante el agente principal → si la tarea ya está done (rama
			// goalless, sin objetivos open), la devuelve a running para que un worker pueda tomar la intención y
			// ejecutarla. resumeTask solo lo conecta el Chat del agente principal (SetResumeTask); en el ToolSet del
			// planner es nil, así que cuando el propio planner llama a add_intent este tramo es no-op y no afecta su
			// generación normal de intenciones. El nodo de intención ya se creó arriba (open), por lo que al revivir la
			// tarea no se la juzgará agotada por error.
			if createdAny && t.resumeTask != nil {
				t.resumeTask()
			}

			if !batch { // individual: conserva la respuesta original
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("intent created: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) listGoals() actool.CoreTool {
	return t.readExpTool("list_goals", "Lista los nodos de objetivo de esta tarea y su estado (open/met), para evaluar si se cumplieron.",
		obj(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			g, _ := t.ts.ListByKind(db.KindGoal, 100)
			return jsonResult(g)
		})
}

func (t *ToolSet) proveGoal() actool.CoreTool {
	return t.writeExpTool("prove_goal", "Llámala cuando determines que un hallazgo/hecho demuestra que se cumplió un objetivo: conecta el nodo de evidencia con el del objetivo y marca el objetivo como met.",
		obj(map[string]any{
			"goal_id":     idp("id del nodo del objetivo"),
			"evidence_id": idp("id del nodo del hallazgo/hecho que lo demuestra"),
			"reason":      str("Por qué esta evidencia cumple el objetivo"),
		}, "goal_id", "evidence_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				GoalID     json.RawMessage `json:"goal_id"`
				EvidenceID json.RawMessage `json:"evidence_id"`
				Reason     string          `json:"reason"`
			}
			_ = json.Unmarshal(in, &a)
			goal, ev := pid(a.GoalID), pid(a.EvidenceID)
			if goal == 0 || ev == 0 {
				return actool.Errorf("goal_id y evidence_id son obligatorios"), nil
			}
			goalNode, err := t.ts.GetNode(goal)
			if err != nil || goalNode == nil || goalNode.Kind != db.KindGoal {
				return actool.Errorf("goal_id debe ser un nodo de objetivo de esta tarea (los objetivos de tareas vinculadas son de solo lectura)"), nil
			}
			evidenceNode, err := t.ts.GetNodeWithSources(ev)
			if err != nil || evidenceNode == nil || (evidenceNode.Kind != db.KindFact && evidenceNode.Kind != db.KindFinding) {
				return actool.Errorf("evidence_id debe ser un nodo de hecho/vulnerabilidad de esta tarea o de una vinculada directamente"), nil
			}
			_ = t.ts.Link(ev, db.RelProves, goal)
			_ = t.ts.SetNodeState(goal, "met")
			// Cada vez que se marca un objetivo como met, comprueba si [todos los objetivos] de esta tarea ya están met;
			// si es así, da la tarea por terminada automáticamente (define GoalMet), sin depender de que el modelo llame
			// de forma explícita a goal_met.
			if goals, err := t.ts.ListByKind(db.KindGoal, 1000); err == nil && len(goals) > 0 {
				allMet := true
				for _, g := range goals {
					if g.State != "met" {
						allMet = false
						break
					}
				}
				if allMet {
					t.GoalMet = true
					t.Reason = fmt.Sprintf("los %d objetivos están en met (el último fue el goal %d)", len(goals), goal)
					return actool.Text(fmt.Sprintf("goal %d marked met; se cumplieron todos los objetivos de la tarea y el sistema la dio por terminada automáticamente", goal)), nil
				}
			}
			return actool.Text(fmt.Sprintf("goal %d marked met", goal)), nil
		})
}

func (t *ToolSet) goalMet() actool.CoreTool {
	return writeTool("goal_met", "[Termina la tarea completa de inmediato]: llámala solo cuando confirmes que [todos los objetivos de la tarea se cumplieron de verdad y el conjunto está cerrado] (se refiere a la tarea [completa]; haber cumplido solo un objetivo, una flag o una vulnerabilidad [no cuenta]: en ese caso marca el objetivo con prove_goal). ⚠️No sirve para “terminar esta ronda de planificación”: si no hay intenciones nuevas que enviar o estás esperando el resultado de un worker, [termina la ronda sin llamar a esta herramienta] (0 intenciones es completamente normal). Lo habitual es demostrar los objetivos uno por uno con prove_goal; goal_met solo es un atajo para cerrar todo sin demostrarlos por separado.",
		obj(map[string]any{"reason": str("Motivo por el que se cumplió (debe ser evidencia de que el objetivo se logró de verdad, no un motivo para terminar la ronda como “no hay rumbos nuevos”)")}, "reason"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Reason string }
			_ = json.Unmarshal(in, &a)
			t.GoalMet = true
			t.Reason = a.Reason
			return actool.Text("acknowledged: goal marked met"), nil
		})
}

// --- herramientas de escritura del worker ---

func (t *ToolSet) addFinding() actool.CoreTool {
	return writeTool("report_finding", "Registra una vulnerabilidad confirmada; aporta en evidence la salida de comandos, los registros u otra evidencia verificable. Dentro de una tarea, envía el intent_id actual. En la respuesta, finding_id es el ID del registro independiente de la vulnerabilidad y finding_node_id es el ID del nodo de exploración (la primera línea conserva el número de ese nodo).", obj(map[string]any{
		"vulnclass": str("Clase de vulnerabilidad"), "name": str("Nombre de la vulnerabilidad"), "severity": str("critical|high|medium|low"), "summary": str("Resumen del hallazgo"),
		"intent_id": idp("id de la intención en la tarea actual"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "id de los activos afectados"},
		"evidence":         str("Texto de la evidencia/PoC"),
		"evidence_hint_id": idp("Opcional: ID del nodo de hint de esta tarea que corresponde a esta vulnerabilidad; incluye automáticamente sus traffic_refs estructurados; no se pueden citar hints heredados ni de otras vulnerabilidades"),
		"traffic_refs": map[string]any{"type": "array", "description": "Opcional; en vulnerabilidades HTTP/HTTPS, busca y comprueba una por una que las solicitudes/respuestas realmente respaldan la conclusión y después pon los ID reales en el orden de reproducción. Para vulnerabilidades que no son HTTP (TCP, etc.), tráfico no capturado o sin un registro exacto, omítelo o envía []; no impide registrar; puedes explicar el motivo en evidence y aportar otra evidencia verificable. No adivines ID, no deduzcas la relación por dominio/hora ni repitas pruebas solo para conseguir el paquete. Finalidades: baseline control normal / proof demostración de la vulnerabilidad / verification verificación adicional / supporting evidencia de apoyo.",
			"items": obj(map[string]any{"traffic_id": str("ID de tráfico real devuelto por traffic_search"), "role": map[string]any{"type": "string", "enum": []string{"baseline", "proof", "verification", "supporting"}}, "note": str("Cómo respalda este tráfico la conclusión")}, "traffic_id")},
	}, "vulnclass", "severity", "summary"), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		var a struct {
			VulnClass, Name, Severity, Summary, Evidence string
			IntentID                                     json.RawMessage   `json:"intent_id"`
			AssetIDs                                     []json.RawMessage `json:"asset_ids"`
			TrafficRefs                                  []db.TrafficRef   `json:"traffic_refs"`
			EvidenceHintID                               json.RawMessage   `json:"evidence_hint_id"`
		}
		if err := json.Unmarshal(in, &a); err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if t.ts == nil {
			return actool.Errorf("report_finding necesita el contexto de una tarea; en una conversación de la plataforma, traspasa la vulnerabilidad a la tarea correspondiente con add_task_hint e incluye en el hint los traffic_refs existentes para que el agente de la tarea la registre. Si ya está registrada, puedes vincular tráfico con bind_finding_traffic."), nil
		}
		// Vinculación automática desactivada: ignora los parámetros de evidencia en lugar de rechazar la llamada.
		// stripTrafficParameters ya los quita del esquema anunciado, pero los modelos suelen emitir campos de todos
		// modos; fallar aquí descartaría un hallazgo confirmado por un parámetro sobrante. La ruta de éxito de abajo
		// informa evidence_status "not_bound" con la nota de «desactivada; puedes vincular el tráfico manualmente en
		// la página», que es lo que necesita quien llama.
		if !findingTrafficBindingEnabled() {
			a.TrafficRefs, a.EvidenceHintID = nil, nil
		}
		if len(a.EvidenceHintID) > 0 && pid(a.EvidenceHintID) <= 0 {
			return actool.Errorf("evidence_hint_id debe ser un ID válido de nodo de hint; si no hay hint de traspaso, omítelo"), nil
		}
		refs, err := t.findingRefsFromHint(pid(a.EvidenceHintID), a.TrafficRefs)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		input := db.RecordFindingInput{TaskID: t.taskID, ExplorationID: t.ts.ID(), IntentID: pid(a.IntentID), VulnClass: a.VulnClass, Name: a.Name, Severity: a.Severity, Summary: a.Summary, Evidence: a.Evidence, Worker: t.worker, AssetIDs: pidList(a.AssetIDs)}
		var recorded *db.RecordedFinding
		if t.findingRecorder != nil {
			recorded, err = t.findingRecorder.Record(ctx, input, refs)
		} else if len(refs) > 0 {
			return actool.Errorf("El almacenamiento de evidencia de tráfico no está disponible; la vulnerabilidad no se registró"), nil
		} else {
			recorded, err = t.ts.RecordFinding(ctx, input)
		}
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if t.notifyFinding != nil {
			iid := input.IntentID
			if iid <= 0 {
				iid = t.ownerNode
			}
			t.notifyFinding(iid, a.Summary)
		} else if t.notify != nil {
			t.notify()
		}
		t.writes.Findings++
		// Conserva el contrato de la primera línea con el ID de nodo para los disparadores existentes del reporter.
		for i := range recorded.Traffic.Bindings {
			recorded.Traffic.Bindings[i].Snapshot.ReqHead = ""
			recorded.Traffic.Bindings[i].Snapshot.RespHead = ""
		}
		result := struct {
			*db.RecordedFinding
			EvidenceStatus string `json:"evidence_status"`
			EvidenceNote   string `json:"evidence_note,omitempty"`
		}{RecordedFinding: recorded, EvidenceStatus: "bound"}
		if len(recorded.Traffic.Bindings) == 0 {
			result.EvidenceStatus = "not_bound"
			result.EvidenceNote = "La vulnerabilidad se guardó sin tráfico vinculado. Con TCP o sin paquetes puedes continuar normalmente; si ya tienes tráfico HTTP verificado, vincúlalo con bind_finding_traffic (si está disponible) o en la página de la vulnerabilidad y termina el traspaso de evidencia. No crees la vulnerabilidad otra vez."
			if !findingTrafficBindingEnabled() {
				result.EvidenceNote = "La vulnerabilidad se guardó. La vinculación automática de tráfico por agentes está desactivada; puedes vincular el tráfico manualmente en la página."
			}
		}
		raw, _ := json.Marshal(result)
		return actool.Text(fmt.Sprintf("finding recorded: %d\n%s", recorded.NodeID, raw)), nil
	})
}

// recordFact escribe un RESULTADO/conclusión general de exploración (no una vulnerabilidad ni un
// activo nuevo) en el grafo de EXPLORACIÓN, encadenado a la intención que lo produjo.
// Este es el lugar para las observaciones y, sobre todo, para los resultados negativos
// («puerto cerrado», «parámetro no inyectable», «no se encontró login»). Esas conclusiones
// NO se deben meter en el grafo de activos con upsert_asset.
// factItem es un hecho de record_fact, en modo por lotes o individual.
type factItem struct {
	Summary    string            `json:"summary"`
	Detail     string            `json:"detail"`
	Evidence   string            `json:"evidence"`   // una línea de evidencia clave (comando + línea relevante de la salida) que respalda la conclusión y facilita verificarla después
	Confidence string            `json:"confidence"` // observed (visto directamente) | inferred (deducido de los indicios)
	IntentID   json.RawMessage   `json:"intent_id"`
	AssetIDs   []json.RawMessage `json:"asset_ids"`
}

// recordOneFact escribe un nodo fact y lo conecta a la intención (intent→yields→fact). defaultIntent es la
// intención por defecto en modo por lotes (se usa cuando este elemento no trae intent_id).
func (t *ToolSet) recordOneFact(it factItem, defaultIntent int64) (int64, error) {
	if strings.TrimSpace(it.Summary) == "" {
		return 0, fmt.Errorf("summary no puede estar vacío")
	}
	payload := map[string]any{"summary": it.Summary}
	if it.Detail != "" {
		payload["detail"] = it.Detail
	}
	if e := strings.TrimSpace(it.Evidence); e != "" {
		payload["evidence"] = e
	}
	if c := strings.TrimSpace(it.Confidence); c != "" {
		payload["confidence"] = c
	}
	intent := pid(it.IntentID)
	if intent <= 0 {
		intent = defaultIntent
	}
	if intent > 0 {
		node, err := t.ts.GetNode(intent)
		if err != nil || node == nil || node.Kind != db.KindIntent {
			return 0, fmt.Errorf("intent_id debe ser una intención de esta tarea (las intenciones de tareas vinculadas son de solo lectura)")
		}
	}
	// un hecho es un tipo de nodo PROPIO (distinto de un hallazgo de vulnerabilidad).
	id, err := t.ts.AddNode(db.KindFact, payload, 5, "confirmed", t.worker, pidList(it.AssetIDs))
	if err != nil {
		return 0, err
	}
	if intent > 0 {
		_ = t.ts.Link(intent, db.RelYields, id) // cadena: intención -> hecho
	}
	t.writes.Facts++
	return id, nil
}

func (t *ToolSet) recordFact() actool.CoreTool {
	return t.writeExpTool("record_fact", "Escribe un [hecho/conclusión] de exploración en el grafo y lo conecta con la intención que lo produjo (intent_id). Sirve para registrar los resultados de la exploración: tanto las [conclusiones positivas] (huellas, enumeraciones) como las [conclusiones negativas] ('puerto cerrado', 'parámetro no inyectable', 'no se encontró un acceso de inicio de sesión').\n"+
		"⚠️Las distintas observaciones de una exploración se [reúnen en un solo hecho]; no las separes en varios: si se pueden combinar en un hecho, hazlo: summary = una frase que resuma la conclusión, detail = los detalles (puede incluir varios puntos concretos). Ejemplo: intención de huella → un hecho {summary:'Se identificó la pila tecnológica y las características de respuesta del sitio X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, en vez de uno para el código de estado, otro para la huella y otro para el título. Una intención normalmente produce un solo hecho; fragmentarlos infla el grafo sin límite.\n"+
		"★El arreglo facts sirve para escribir de una vez varias conclusiones [distintas entre sí] (cada una puede omitir intent_id y usa el del nivel superior). Devuelve el arreglo ids, con la misma longitud y orden que facts.\n"+
		"⚠️Escribe solo conclusiones que hayas [visto realmente] en la salida de las herramientas, sin suponer. evidence y confidence evitan que conclusiones imprecisas contaminen el grafo:\n"+
		"  · evidence = [una línea] de evidencia clave que respalda la conclusión (comando + la línea o dos de salida que mejor lo demuestran), **muy breve**: los detalles ya están en detail, no pegues aquí salidas largas.\n"+
		"  · confidence = observed (visto directamente en la salida) | inferred (deducido de lo observado).\n"+
		"  · **Conclusiones negativas** (no inyectable / puerto cerrado / entrada no encontrada, etc.): escribe solo \"observación + interpretación tentativa\": cuenta lo que viste de verdad; si se abandona el rumbo lo decide el planificador con la visión global; evidence es obligatoria; si no agotaste las técnicas o la evidencia es débil (incluido haber probado una sola vez o que solo lo parezca) marca inferred; marca observed solo si las agotaste y lo viste directamente.",
		obj(map[string]any{
			"facts":      map[string]any{"type": "array", "description": "[Úsalo cuando haya varias conclusiones distintas] Arreglo de hechos con los mismos campos que el nivel superior (summary/detail/evidence/confidence/intent_id/asset_ids); si omites intent_id se usa el del nivel superior. Devuelve ids con la misma longitud y orden que este arreglo.", "items": map[string]any{"type": "object"}},
			"summary":    str("[Frase de resumen] de la conclusión de esta exploración (síntesis de detail)"),
			"intent_id":  idp("id de la intención que produjo este hecho (la que tomaste; en lotes sirve como valor por defecto de cada elemento)"),
			"detail":     str("Detalles de este hecho: escribe aquí todas las observaciones de esta exploración"),
			"evidence":   str("[Una línea] de evidencia clave: comando + la línea o dos de salida que mejor demuestran la conclusión. Muy breve, sin pegar salidas largas (los detalles van en detail)."),
			"confidence": str("observed (visto directamente en la salida) | inferred (deducido de lo observado). En las conclusiones negativas es obligatorio indicarlo con honestidad."),
			"asset_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "id de los activos relacionados (opcional, 0/1/varios): a qué activos se refiere este hecho"},
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Facts    []factItem `json:"facts"`
				factItem            // modo individual + intent_id por defecto del lote
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Facts) > 0
			items := a.Facts
			if !batch {
				items = []factItem{a.factItem}
			}
			defaultIntent := pid(a.factItem.IntentID) // intent_id de nivel superior = valor por defecto del lote

			ids := make([]int64, len(items))
			errs := map[string]string{}
			for i, it := range items {
				id, err := t.recordOneFact(it, defaultIntent)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
			}

			if !batch { // individual: conserva la respuesta original
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("fact recorded: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

type hintItem struct {
	Text        string            `json:"text"`
	AssetIDs    []json.RawMessage `json:"asset_ids"`
	TrafficRefs []db.TrafficRef   `json:"traffic_refs"`
}

// addOneHint cuelga un nodo hint (active/human) en el grafo de exploración, con anclaje opcional a activos, y devuelve el id.
func (t *ToolSet) addOneHint(it hintItem) (int64, error) {
	if len(it.TrafficRefs) > 0 && !findingTrafficBindingEnabled() {
		return 0, fmt.Errorf("La vinculación automática de tráfico por agentes está desactivada y no se guardó el hint con traffic_refs; actívala en la configuración del sistema o traspasa solo el texto")
	}
	if strings.TrimSpace(it.Text) == "" {
		return 0, fmt.Errorf("text no puede estar vacío")
	}
	var anchors []int64
	for _, raw := range it.AssetIDs {
		if tid := pid(raw); tid > 0 {
			anchors = append(anchors, tid)
		}
	}
	refs, err := db.NormalizeTrafficRefs(it.TrafficRefs)
	if err != nil {
		return 0, err
	}
	payload := map[string]any{"text": it.Text}
	if len(refs) > 0 {
		payload["traffic_refs"] = refs
	}
	// El planner no se activa aquí por cada elemento: addHint lo hace una sola vez cuando termina de escribir
	// todo el lote (con el texto de las pistas), para evitar que un add_hint con varias pistas inunde una por
	// una las líneas de disparadores del planner.
	return t.ts.AddNode(db.KindHint, payload, 0, "active", "human", anchors)
}

type goalItem struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass"`
}

// addOneGoal cuelga un nodo goal (open) en el grafo de exploración, conectado a la raíz de la tarea (origin
// fact, rel spawns). origin se toma de t.worker (por defecto system): lo que escribe el descomponedor goals
// se registra como "goals" y lo que agrega el agente principal en ejecución, como "human". De activar el
// planner se encarga setGoals una sola vez al terminar el lote (ver abajo); aquí solo se guarda en la base.
func (t *ToolSet) addOneGoal(it goalItem) (int64, error) {
	text := strings.TrimSpace(it.Text)
	if text == "" {
		return 0, fmt.Errorf("text no puede estar vacío")
	}
	payload := map[string]any{"text": text}
	if vc := strings.TrimSpace(it.VulnClass); vc != "" {
		payload["vulnclass"] = vc
	}
	origin := t.worker
	if origin == "" {
		origin = "system"
	}
	id, err := t.ts.AddNode(db.KindGoal, payload, 0, "open", origin, nil)
	if err != nil {
		return 0, err
	}
	if of, _ := t.ts.OriginFactID(); of > 0 && id > 0 {
		_ = t.ts.Link(of, db.RelSpawns, id) // los objetivos descienden de la raíz de la tarea (hecho origen)
	}
	return id, nil
}

// setGoals agrega objetivos de exploración (nodos goal) a [esta tarea]. Es tanto la herramienta de entrega
// del descomponedor de objetivos como la que usa el agente principal para agregar objetivos en ejecución: la
// misma herramienta administrada, cuya descripción/schema se puede cambiar en la web y que se vincula por
// agente.
func (t *ToolSet) setGoals() actool.CoreTool {
	return writeTool("set_goals",
		"Agrega objetivos de exploración (goal) a [esta tarea]. Objetivo = resultado final entregable o comprobable, no un paso de ataque ni una acción de reconocimiento.\n"+
			"★Mejor por lotes: pon varios objetivos en el arreglo goals y envíalos de una vez; devuelve ids con la misma longitud y orden (id=0 en los que fallan; detalles en errors). Para uno solo, omite goals y usa directamente text en el nivel superior.\n"+
			"vulnclass es opcional: la clase de vulnerabilidad (p. ej., SQLi/IDOR); déjalo vacío en objetivos de lógica de negocio. El sistema determina si el objetivo se cumplió y lo marca met; esta herramienta solo agrega.",
		obj(map[string]any{
			"goals":     map[string]any{"type": "array", "description": "[Opción preferida] Arreglo de objetivos por agregar, procesados en orden. Cada elemento: text (obligatorio, un objetivo final independiente y comprobable) + vulnclass (opcional). Devuelve ids con la misma longitud y orden que este arreglo.", "items": map[string]any{"type": "object"}},
			"text":      str("[Uno solo] Un objetivo final independiente y comprobable"),
			"vulnclass": str("[Uno solo] Clase de vulnerabilidad (si está clara), p. ej., SQLi/IDOR; en objetivos de lógica de negocio puede quedar vacío"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("set_goals no está habilitada: ExplorationStore no se inicializó"), nil
			}
			var a struct {
				Goals    []goalItem `json:"goals"`
				goalItem            // modo individual: text/vulnclass de nivel superior
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Goals) > 0
			items := a.Goals
			if !batch {
				items = []goalItem{a.goalItem}
			}

			ids := make([]int64, len(items))
			errs := map[string]string{}
			var addedTexts []string
			for i, it := range items {
				id, err := t.addOneGoal(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				addedTexts = append(addedTexts, strings.TrimSpace(it.Text))
			}
			if len(addedTexts) > 0 {
				// Activa el planner (una vez por lote). Se prefiere notifyGoal: una llamada a set_goals registra un solo
				// disparador «la persona agregó N objetivos: …», sin inundar uno por uno; el descomponedor y el worker no
				// tienen este callback → recurren al notify simple (el descomponedor en la ronda 0 ni siquiera tiene notify
				// conectado, es decir, no hace nada, porque en ese momento el planner aún no arrancó).
				switch {
				case t.notifyGoal != nil:
					t.notifyGoal(addedTexts)
				case t.notify != nil:
					t.notify()
				}
				// El agente principal agrega objetivos en ejecución → devuelve a running la tarea terminada/pausada para que
				// siga (la compuerta de estado terminal se traga el notify común, hay que revivirla de forma explícita).
				// Solo mainagent tiene conectado este callback; en el descomponedor y el worker es nil.
				if t.resumeTask != nil {
					t.resumeTask()
				}
			}

			if !batch { // individual: conserva la respuesta original
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("goal added: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

type constraintItem struct {
	Text string `json:"text"`
	Type string `json:"type"` // allow | deny
}

// addOneConstraint guarda una restricción de operación en task_constraints. origin se toma de t.worker (por
// defecto system): el descomponedor escribe "goals" y el agente principal, "human".
func (t *ToolSet) addOneConstraint(it constraintItem) (int64, error) {
	text := strings.TrimSpace(it.Text)
	if text == "" {
		return 0, fmt.Errorf("text no puede estar vacío")
	}
	kind := strings.TrimSpace(strings.ToLower(it.Type))
	if kind == "" {
		kind = "deny" // por defecto se trata como prohibición: es más conservador cuando no se indicó el tipo
	}
	if kind != "allow" && kind != "deny" {
		return 0, fmt.Errorf("type debe ser allow o deny")
	}
	return t.ts.AddConstraint(kind, text, t.worker)
}

// setConstraints agrega restricciones de operación a [esta tarea] (allow=qué se permite hacer / deny=qué se
// prohíbe hacer). Es tanto la herramienta de entrega con la que el descomponedor de objetivos extrae
// restricciones en la ronda 0 como la que usa el agente principal para agregarlas en ejecución: la misma
// herramienta administrada, cuya descripción/schema se puede cambiar en la web y que se vincula por agente.
// Las restricciones se inyectan en el prompt de sistema de planner/worker para delimitar la exploración.
func (t *ToolSet) setConstraints() actool.CoreTool {
	return writeTool("set_constraints",
		"Agrega restricciones de operación a [esta tarea] para delimitar la exploración: type=allow (operaciones permitidas) o deny (operaciones prohibidas).\n"+
			"Restricción = norma sobre «qué operaciones se pueden o no se pueden hacer» (p. ej., «probar solo el puerto actual, sin escanear otros», «prohibido escribir en la base de producción», «solo reconocimiento pasivo»); no es un objetivo ni un paso de ataque.\n"+
			"★Mejor por lotes: pon varias en el arreglo constraints y envíalas de una vez; devuelve ids con la misma longitud y orden (id=0 en las que fallan; detalles en errors). Para una sola, omite constraints y usa directamente text/type en el nivel superior.\n"+
			"Registra solo las restricciones [escritas expresamente] en el objetivo o la descripción de la tarea, sin inventarlas; si dudas del tipo, usa deny (más conservador).",
		obj(map[string]any{
			"constraints": map[string]any{"type": "array", "description": "[Opción preferida] Arreglo de restricciones por agregar, procesadas en orden. Cada elemento: text (obligatorio, una restricción) + type (allow|deny). Devuelve ids con la misma longitud y orden que este arreglo.", "items": map[string]any{"type": "object"}},
			"text":        str("[Una sola] Contenido de la restricción de operación"),
			"type":        str("[Una sola] allow (permitir) o deny (prohibir); si falta, se trata como deny"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("set_constraints no está habilitada: ExplorationStore no se inicializó"), nil
			}
			var a struct {
				Constraints    []constraintItem `json:"constraints"`
				constraintItem                  // modo individual: text/type de nivel superior
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Constraints) > 0
			items := a.Constraints
			if !batch {
				items = []constraintItem{a.constraintItem}
			}
			ids := make([]int64, len(items))
			errs := map[string]string{}
			for i, it := range items {
				id, err := t.addOneConstraint(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
			}
			if !batch { // individual: conserva la respuesta simple
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("constraint added: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) addHint() actool.CoreTool {
	return t.writeExpTool("add_hint", "Coloca en el grafo de exploración pistas estratégicas de la persona/agente principal; el planificador las lee la próxima vez que genera intenciones.\n"+
		"★Mejor por lotes: pon varias pistas en el arreglo hints y envíalas de una vez (ahorra llamadas). Devuelve el arreglo ids, con la misma longitud y orden que hints (id=0 en las que fallan; detalles en errors). Para una sola, omite hints y usa directamente text en el nivel superior.",
		obj(map[string]any{
			"hints":        map[string]any{"type": "array", "description": "[Opción preferida] Arreglo de pistas por agregar, procesadas en orden. Cada elemento tiene los mismos campos que el nivel superior (text/asset_ids/traffic_refs). Devuelve ids con la misma longitud y orden que este arreglo.", "items": obj(map[string]any{"text": str("Contenido de la pista"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": HintTrafficSchema()})},
			"text":         str("[Una sola] Contenido de la pista, p. ej., 'priorizar las interfaces posteriores a la autenticación'"),
			"traffic_refs": HintTrafficSchema(),
			"asset_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "id de los activos a los que se ancla (opcional, 0/1/varios)"},
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Hints    []hintItem `json:"hints"`
				hintItem            // modo individual: text/asset_ids de nivel superior
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Hints) > 0
			items := a.Hints
			if !batch {
				items = []hintItem{a.hintItem}
			}

			ids := make([]int64, len(items))
			errs := map[string]string{}
			var addedTexts []string
			for i, it := range items {
				id, err := t.addOneHint(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				addedTexts = append(addedTexts, strings.TrimSpace(it.Text))
			}
			if len(addedTexts) > 0 {
				// Activa el planner (una vez por lote). Se prefiere notifyHint: una llamada a add_hint registra un solo
				// disparador «la persona agregó N pistas estratégicas: …», para que el planner sepa que «a esta ronda la
				// disparó una hint nueva» y vea el contenido de las pistas; si ese callback no está conectado, se recurre al
				// notify simple (bare wake; la hint sigue plegada en el grafo para que la lea por su cuenta).
				switch {
				case t.notifyHint != nil:
					t.notifyHint(addedTexts)
				case t.notify != nil:
					t.notify()
				}
			}

			if !batch { // individual: conserva la respuesta original
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("hint added: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

// killWorkTool permite al planner terminar un solo work en ejecución (por id de intención).
func (t *ToolSet) killWorkTool() actool.CoreTool {
	return t.writeExpTool("kill_work", "Termina una intención (work) en ejecución. Sirve para detener exploraciones desviadas o sin sentido; la intención terminada se marca como stopped y no se vuelve a tomar automáticamente. Antes de decidir, mira qué está haciendo con get_worker_output.",
		obj(map[string]any{"intent_id": idp("id de la intención por terminar (= identificador del work)")}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.killWork == nil {
				return actool.Errorf("kill_work no está disponible en este momento"), nil
			}
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id es obligatorio"), nil
			}
			node, err := t.ts.GetNode(id)
			if err != nil || node == nil || node.Kind != db.KindIntent {
				return actool.Errorf("intent_id debe ser una intención de esta tarea (las intenciones de tareas vinculadas son de solo lectura)"), nil
			}
			if err := t.killWork(id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("Se envió la señal de terminación al work de la intención %d", id)), nil
		})
}

// steerWorkTool permite al planner inyectar una corrección de rumbo en un work en ejecución SIN terminarlo:
// el mensaje le llega al worker antes de su próxima llamada a herramienta y este replanifica su siguiente
// paso (se conserva el contexto ya reunido). Sirve para ajustes dentro de la misma intención («deja de hacer
// X, concéntrate en Y»); si toda la dirección está mal, se usa kill_work + una intención nueva.
func (t *ToolSet) steerWorkTool() actool.CoreTool {
	return t.writeExpTool("steer_work", "Inyecta en vivo una corrección en una intención (work) en ejecución, sin interrumpirla ni perder el avance: el worker recibe tu indicación antes de la siguiente acción y se ajusta. Sirve para correcciones [dentro de la intención] como 'no sigas por X, enfócate en Y'; si todo el rumbo es erróneo, usa kill_work y crea otra intención. Conviene mirar antes qué está haciendo con get_worker_output.",
		obj(map[string]any{
			"intent_id": idp("id de la intención por corregir (= identificador del work)"),
			"message":   str("Corrección para el worker: indica con claridad qué debe dejar de hacer y hacia dónde ir"),
		}, "intent_id", "message"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.steerWork == nil {
				return actool.Errorf("steer_work no está disponible en este momento"), nil
			}
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
				Message  string          `json:"message"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id es obligatorio"), nil
			}
			node, err := t.ts.GetNode(id)
			if err != nil || node == nil || node.Kind != db.KindIntent {
				return actool.Errorf("intent_id debe ser una intención de esta tarea (las intenciones de tareas vinculadas son de solo lectura)"), nil
			}
			if strings.TrimSpace(a.Message) == "" {
				return actool.Errorf("message es obligatorio"), nil
			}
			if err := t.steerWork(id, a.Message); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("Se inyectó la corrección en el work de la intención %d (se aplica en el siguiente paso)", id)), nil
		})
}

// getWorkerOutput devuelve, por id de intención, el texto de la conclusión final de un work (o la que había al interrumpirse).
func (t *ToolSet) getWorkerOutput() actool.CoreTool {
	return t.readExpTool("get_worker_output", "Obtiene la conclusión final de una intención (work) de esta tarea o de una vinculada directamente. Los resultados de tareas vinculadas llevan source_task_id/inherited=true y son de solo lectura. Si terminó normalmente, devuelve su resumen; si se detuvo (stopped) o falló, devuelve la última salida hasta ese momento.",
		obj(map[string]any{"intent_id": idp("id de la intención (= identificador del work)")}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id es obligatorio"), nil
			}
			intentNode, err := t.ts.GetNodeWithSources(id)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if intentNode == nil || intentNode.Kind != db.KindIntent {
				return actool.Errorf("intent_id no pertenece a esta tarea ni a las vinculadas directamente"), nil
			}
			acts, _, err := t.ts.ActivityListWithSources(id, 0, 1000)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var chosen, fallback *db.Activity
			for i := range acts {
				switch acts[i].Kind {
				case "result":
					chosen = &acts[i]
					fallback = &acts[i]
				case "text":
					fallback = &acts[i]
				}
			}
			pick := chosen
			if pick == nil {
				pick = fallback
			}
			if pick == nil {
				if intentNode.Inherited {
					return jsonResult(inheritedMap(map[string]any{
						"intent_id": id, "final_text": "(este work todavía no tiene ninguna salida)",
					}, intentNode.SourceTaskID))
				}
				return actool.Text("(este work todavía no tiene ninguna salida)"), nil
			}
			detail, _ := t.ts.ActivityDetailWithSources(pick.ID)
			if detail == "" {
				detail = pick.Summary
			}
			result := map[string]any{
				"intent_id": id, "final_text": detail,
				"summary": pick.Summary, "is_error": pick.IsError,
			}
			if intentNode.Inherited {
				inheritedMap(result, intentNode.SourceTaskID)
			}
			return jsonResult(result)
		})
}

// traceSteps genera filas de traza solo con resúmenes y vuelve a truncar cada uno a 100
// caracteres: el resumen guardado tiene un tope de 200 para la transcripción de la interfaz, pero
// las herramientas de traza lo necesitan más corto porque la lista de pasos de un work completo tiene
// muchas filas.
func traceSteps(acts []db.Activity) []map[string]any {
	steps := make([]map[string]any, 0, len(acts))
	for i := range acts {
		step := map[string]any{
			"step_id": acts[i].ID, "kind": acts[i].Kind, "tool": acts[i].Tool,
			"is_error": acts[i].IsError, "summary": firstLine(acts[i].Summary, 100),
		}
		if acts[i].Inherited {
			inheritedMap(step, acts[i].SourceTaskID)
		}
		steps = append(steps, step)
	}
	return steps
}

// getWorkerTrace expone el PROCESO de ejecución de un work (no solo su salida final):
// lista resúmenes de los pasos, busca por palabra clave dentro de un work o trae el detalle
// completo de unos pocos pasos concretos. Los pasos de thinking se excluyen en todos los casos.
func (t *ToolSet) getWorkerTrace() actool.CoreTool {
	return t.readExpTool("get_worker_trace",
		"Muestra el [proceso de ejecución] de una intención (work) (a diferencia de get_worker_output, que solo da la conclusión final). Tres usos:\n"+
			"① solo intent_id → devuelve la secuencia de resúmenes de cada paso del work (summary de ≤100 caracteres, con step_id; es un esquema de las acciones, sin la salida completa);\n"+
			"② intent_id + q → devuelve solo los resúmenes de los pasos que contienen la palabra clave (busca en el resumen y en la salida completa; sigue dando solo summary, para ver el contenido usa ③);\n"+
			"③ intent_id + step_ids → devuelve el contenido completo (detail) de esos pasos; máximo 5 por llamada: si envías más, devuelve los 5 primeros e informa del resto en notice/omitted_step_ids.\n"+
			"Uso típico: localiza con ①/② el step_id que te interesa y después obtén su salida completa con ③. No incluye los pasos de razonamiento (thinking). Admite el trace histórico de tareas vinculadas directamente; sus resultados llevan source_task_id/inherited=true y son de solo lectura.",
		obj(map[string]any{
			"intent_id": idp("id de la intención (= identificador del work)"),
			"q":         str("Palabra clave: devuelve solo los pasos cuyo resumen o salida completa la contienen (opcional; incompatible con step_ids)"),
			"step_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "step_id cuyo contenido completo quieres (los devuelven ①/②; máximo 5 por llamada: si envías más, devuelve los 5 primeros y lista el resto en omitted_step_ids)"},
			"limit":     intp("Límite de resultados para la secuencia de resúmenes o la búsqueda (opcional)"),
		}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				IntentID json.RawMessage   `json:"intent_id"`
				Q        string            `json:"q"`
				StepIDs  []json.RawMessage `json:"step_ids"`
				Limit    int               `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id es obligatorio"), nil
			}
			intentNode, nodeErr := t.ts.GetNodeWithSources(id)
			if nodeErr != nil {
				return actool.Errorf(nodeErr.Error()), nil
			}
			if intentNode == nil || intentNode.Kind != db.KindIntent {
				return actool.Errorf("intent_id no pertenece a esta tarea ni a las vinculadas directamente"), nil
			}
			// ③ detalle por ids de pasos; el store ya excluye los de thinking.
			if len(a.StepIDs) > 0 {
				// Primero quita duplicados e ids no válidos para que la basura o las repeticiones no consuman
				// el tope por llamada. detail se devuelve completo (sin truncar), así que el
				// tope acota el resultado de una herramienta; si se supera, se entregan los primeros N y
				// se le dice al modelo exactamente qué ids quedaron pendientes, en lugar de devolver un error
				// y obligarlo a replanificar la llamada.
				const maxStepIDs = 5
				var ids []int64
				seen := make(map[int64]bool)
				for _, raw := range a.StepIDs {
					if v := pid(raw); v > 0 && !seen[v] {
						seen[v] = true
						ids = append(ids, v)
					}
				}
				var omitted []int64
				if len(ids) > maxStepIDs {
					omitted = append(omitted, ids[maxStepIDs:]...)
					ids = ids[:maxStepIDs]
				}
				acts, err := t.ts.ActivityByIDsWithSources(ids)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				steps := make([]map[string]any, 0, len(acts))
				for i := range acts {
					if acts[i].NodeID == nil || *acts[i].NodeID != id || acts[i].Inherited != intentNode.Inherited ||
						(acts[i].Inherited && acts[i].SourceTaskID != intentNode.SourceTaskID) {
						continue
					}
					step := map[string]any{
						"step_id": acts[i].ID, "kind": acts[i].Kind, "tool": acts[i].Tool,
						"is_error": acts[i].IsError, "detail": acts[i].Detail,
					}
					if acts[i].Inherited {
						inheritedMap(step, acts[i].SourceTaskID)
					}
					steps = append(steps, step)
				}
				result := map[string]any{"intent_id": id, "steps": steps, "returned_step_ids": ids}
				if len(omitted) > 0 {
					// returned_step_ids/omitted_step_ids permiten que el modelo decida de forma programática
					// si vale la pena otra llamada; el aviso dice lo mismo en prosa.
					result["omitted_step_ids"] = omitted
					result["notice"] = fmt.Sprintf(
						"Se puede obtener el contenido completo de %d pasos como máximo por llamada; se devolvieron los %d primeros (%v) y quedaron %d sin obtener: %v. "+
							"Si con esto ya puedes ubicar lo que buscas, no hace falta pedir los demás; si de verdad necesitas seguir, vuelve a llamar con estos step_id.",
						maxStepIDs, len(ids), ids, len(omitted), omitted)
				}
				if intentNode.Inherited {
					inheritedMap(result, intentNode.SourceTaskID)
				}
				return jsonResult(result)
			}
			// ①/② flujo de resúmenes, con filtro opcional por palabra clave; resúmenes de 100 caracteres.
			var acts []db.Activity
			var err error
			if strings.TrimSpace(a.Q) != "" {
				acts, err = t.ts.ActivityTraceSearchWithSources(id, a.Q, a.Limit)
			} else {
				acts, err = t.ts.ActivityTraceWithSources(id, a.Limit)
			}
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			result := map[string]any{"intent_id": id, "steps": traceSteps(acts)}
			if intentNode.Inherited {
				inheritedMap(result, intentNode.SourceTaskID)
			}
			return jsonResult(result)
		})
}

// searchAllWorkerTraces busca por palabra clave en el proceso de TODOS los works de esta tarea, para
// encontrar lo que un worker vio pero nunca registró como hecho. Devuelve solo los resúmenes
// coincidentes (≤100 caracteres), cada uno etiquetado con su intent_id para profundizar después.
func (t *ToolSet) searchAllWorkerTraces() actool.CoreTool {
	return t.readExpTool("search_all_worker_traces",
		"[Normalmente no se recomienda, porque el sistema ya te da la mayor parte de la información] Busca por palabra clave (q) en el [proceso de ejecución de otros work de esta tarea]; sirve para recuperar algo que un worker vio pero no escribió en un fact (una ruta, un token, un error, etc.). "+
			"Excluye automáticamente los pasos de tu propia intención (ya están en tu contexto). "+
			"Devuelve solo los resúmenes (summary de ≤100 caracteres) de los pasos que coinciden, cada uno con su intent_id; con eso obtén el contenido completo con get_worker_trace(intent_id, step_ids=[...]).",
		obj(map[string]any{
			"q":     str("Palabra clave (se busca en el resumen + la salida completa de los pasos de todos los work)"),
			"limit": intp("Límite de resultados, 100 por defecto (opcional)"),
		}, "q"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Q     string `json:"q"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Q) == "" {
				return actool.Errorf("q es obligatorio"), nil
			}
			// Excluye los pasos de la propia intención de quien llama (la traza propia del worker ya está en su contexto).
			acts, err := t.ts.ActivityTraceSearchAllWithSources(t.ownerNode, a.Q, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			hits := make([]map[string]any, 0, len(acts))
			for i := range acts {
				var intent int64
				if acts[i].NodeID != nil {
					intent = *acts[i].NodeID
				}
				hit := map[string]any{
					"intent_id": intent, "step_id": acts[i].ID, "worker": acts[i].Worker,
					"kind": acts[i].Kind, "tool": acts[i].Tool, "is_error": acts[i].IsError,
					"summary": firstLine(acts[i].Summary, 100),
				}
				if acts[i].Inherited {
					inheritedMap(hit, acts[i].SourceTaskID)
				}
				hits = append(hits, hit)
			}
			return jsonResult(map[string]any{"query": a.Q, "hits": hits})
		})
}

// listWorkerTraces le da a un worker (que no tiene graph_overview y no puede ver el grafo de
// intenciones) un índice ligero de los works de esta tarea (intent_id + resumen de una línea +
// state) para que pueda DESCUBRIR qué works inspeccionar con get_worker_trace. Sin esto, un worker
// solo conoce los intent_ids que aparecen en las coincidencias de search_all_worker_traces. Excluye
// las intenciones que siguen open (aún no se ejecutaron → no hay proceso que inspeccionar).
func (t *ToolSet) listWorkerTraces() actool.CoreTool {
	return t.readExpTool("list_worker_traces",
		"[Normalmente no se recomienda, porque el sistema ya te da la mayor parte de la información] Lista el índice de los [work (intenciones) ya ejecutados] en esta tarea: intent_id + rumbo en una frase (summary) + estado. "+
			"Tú (worker) no ves el grafo de exploración; úsala para saber qué work vale la pena revisar y después mira sus pasos con get_worker_trace(intent_id) y el detalle con get_worker_trace(intent_id, step_ids=[...]). "+
			"Solo lista los ejecutados (running/done/exhausted/blocked/stopped), no los open que todavía no corrieron. Atención: el límite de tu trabajo sigue siendo la intención que tomaste; mirar otros work solo sirve para reutilizar observaciones y no repetir trabajo.",
		obj(map[string]any{
			"q":     str("Filtra por palabra clave del summary (opcional)"),
			"limit": intp("Límite de resultados, 50 por defecto (opcional)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Q     string `json:"q"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			limit := a.Limit
			if limit <= 0 {
				limit = 50
			}
			all, err := t.ts.ListByKindWithSources(db.KindIntent, 500)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			q := strings.ToLower(strings.TrimSpace(a.Q))
			out := make([]map[string]any, 0, limit)
			for _, n := range all {
				if n.Inherited && n.State == "running" {
					continue
				}
				switch n.State {
				case "running", "done", "exhausted", "blocked", "stopped": // ya se ejecutó → tiene proceso
				default:
					continue
				}
				var p map[string]any
				_ = json.Unmarshal(n.Payload, &p)
				summary, _ := p["summary"].(string)
				if q != "" && !strings.Contains(strings.ToLower(summary), q) {
					continue
				}
				item := map[string]any{"intent_id": n.ID, "summary": summary, "state": n.State}
				if n.Inherited {
					inheritedMap(item, n.SourceTaskID)
				}
				out = append(out, item)
				if len(out) >= limit {
					break
				}
			}
			return jsonResult(map[string]any{"works": out})
		})
}

// PlannerTools es el conjunto de herramientas de lectura + generación de intenciones + evaluación de objetivos.
func (t *ToolSet) PlannerTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverview(), t.listFindings(), t.listFacts(), t.nodeDetail(),
		// cold-digest §6.1: restaura nodos fríos plegados (cuerpo del resumen → miembros → detalle).
		t.expandDigest(),
		t.getWorkerOutput(), t.getWorkerTrace(), t.searchAllWorkerTraces(), t.listGoals(), t.addIntent(), t.proveGoal(), t.goalMet(),
		t.killWorkTool(), t.steerWorkTool(),
		// report_finding: si al evaluar la situación el propio planner ya confirmó una vulnerabilidad, puede
		// registrarla directamente (misma herramienta que el worker).
		t.addFinding(),
		// list_companies: muestra la lista de empresas + scope + número de activos (para obtener company_id / entender
		// el alcance de pertenencia).
		t.listCompanies(),
		// list_assets: al planificar, busca por DSL en todo el inventario de activos (complementa la perspectiva de
		// «no probados dentro del alcance» de list_untested_assets con la capacidad de «buscar en todo el inventario
		// por condiciones como dominio/huella/puerto/código de estado»).
		t.listAssets(),
		// add_company_scope: al planificar, permite incluir dominio/IP/CIDR/ICP/palabra clave en el alcance de activos
		// de una empresa (reclama automáticamente los activos que coincidan).
		t.addCompanyScope(),
		// add_task_scope: incluye de forma activa un dominio raíz completo/una empresa completa/un subdominio/una IP
		// en el alcance de prueba de esta tarea (denominador de la cobertura).
		t.addTaskScope(),
		// list_untested_assets: consulta según se necesite los activos sin probar dentro del alcance de esta tarea
		// (tipo + paginación) y decide por su cuenta qué pruebas agregar.
		t.listUntestedAssets(),
	}
}
