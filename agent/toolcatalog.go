package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

// Este archivo convierte las «herramientas integradas» de puro código en un catálogo enumerable que la DB
// puede sobrescribir:
//   - BuiltinToolSeeds(): expande los conjuntos de herramientas integradas de los tres agentes de
//     ejecución en registros semilla (key + descripción + schema de parámetros + agentes vinculados por
//     defecto), para que el servidor los siembre de forma idempotente en la tabla tools al iniciar.
//   - Hook ToolResolve: en ejecución aplica a las herramientas ya ensambladas, según las filas de tools
//     en la DB, «filtrado por agente + reemplazo de descripción/schema + inyección de valores por defecto
//     de los parámetros». key/handler siguen en el código; la DB solo cambia «la prosa y los valores por
//     defecto».
// El handler (comportamiento de Call) siempre viene del código: la DB no puede cambiarlo, solo puede
// modificar la explicación que ve el modelo y los argumentos por defecto.

// ToolSeed es una instantánea sembrable de una herramienta integrada: key es CoreTool.Name() (atada al
// handler, de solo lectura en la interfaz), Desc/Schema salen de la definición de la herramienta en el
// código y Agents indica a qué agentes se la da el código por defecto.
type ToolSeed struct {
	Key    string         // = CoreTool.Name(), clave primaria, no se puede cambiar
	Desc   string         // descripción de nivel superior (se puede sobrescribir en la interfaz)
	Schema map[string]any // JSON-Schema de los parámetros (estructura de solo lectura; description/default se pueden cambiar en la interfaz)
	Agents []string       // keys de los agentes vinculados por defecto (worker/planner/mainagent)
}

// builtinToolsByAgent construye con un ToolSet «cascarón de solo lectura» (stores nil) el conjunto de
// herramientas de dominio de cada agente de ejecución. Los constructores de herramientas solo guardan
// closures en Spec y no desreferencian el store al construirse, por eso nil es seguro: aquí estas
// herramientas solo sirven para leer Name()/Description()/InputSchema(), nunca para Call.
//
// [No incluye] a propósito las herramientas genéricas del SDK actool.DefaultTools()
// (Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash): todos los agentes las tienen siempre, no hay que
// decidir «a quién vincularlas», y casi toda su explicación está en Prompt() (esta tabla solo
// sobrescribe Description(), lo que dejaría un reemplazo a medias y confuso). Sin semilla → sin fila en
// la DB → ToolResolve las deja pasar tal cual, sin sobrescribir, con el mismo comportamiento de siempre.
// Solo las herramientas de dominio propias de artex entran en la tabla y se pueden administrar.
func builtinToolsByAgent() map[string][]actool.CoreTool {
	ts := NewToolSet(nil, "")
	return map[string][]actool.CoreTool{
		"mainagent": ts.MainAgentTools(),
		"planner":   ts.PlannerTools(),
		"worker":    ts.WorkerTools(),
		// goals (descomponedor de objetivos) vincula por defecto set_goals + set_constraints: con ellas escribe en
		// la base los objetivos descompuestos y las restricciones de operación extraídas. Comparte la misma
		// herramienta administrada con mainagent; desde la web se puede cambiar la descripción/schema y marcarla
		// por agente.
		"goals": {ts.setGoals(), ts.setConstraints()},
		// auto vincula por defecto las herramientas de reporte de vulnerabilidades + gestión de activos; las demás
		// herramientas de dominio se pueden marcar en la interfaz según se necesite.
		// En bases nuevas las escribe esta seed; las bases antiguas las migra seedAutoDefaultBindings.
		"auto": {ts.addFinding(), ts.insertAssets(), ts.addCompanyScope(), ts.listAssets(), ts.listCompanies()},
		// pentest (agente de pentesting independiente) vincula por defecto: consultar activos / insertar activos /
		// reportar vulnerabilidades / consultar vulnerabilidades / consultar empresas.
		// En bases nuevas las escribe esta seed; las bases antiguas las migra seedPentestDefaultBindings.
		"pentest": {ts.listAssets(), ts.insertAssets(), ts.addFinding(), ts.listFindings(), ts.listCompanies()},
	}
}

// defaultUnbound: estas herramientas system entran al catálogo como siempre (visibles en la web y se pueden
// marcar a mano por agente), pero por defecto [no se vinculan a ningún agente]: ToolResolve descarta para
// todos los agentes cualquier herramienta con vinculación vacía, así que requieren un opt-in explícito.
// Siguen en el conjunto de herramientas base de algún agente (como goal_met en PlannerTools) por dos
// motivos: para que la seed pueda construirlas y obtener desc/schema, y para que, si el usuario las vuelve
// a vincular a mano, existan en base durante la ejecución y ToolResolve pueda conservarlas.
//
// goal_met: se salta los prove_goal uno por uno y declara de forma global que [toda la tarea está
// terminada]; tiene mucho peso y riesgo de juicio erróneo, y además duplica «prove_goal marca el último
// objetivo → finalización automática», por eso no se da por defecto a ningún agente y se vincula a mano
// cuando haga falta.
var defaultUnbound = map[string]bool{"goal_met": true}

// BuiltinToolSeeds combina sin duplicados los conjuntos de herramientas integradas de los agentes en una
// lista de semillas: las herramientas con el mismo nombre (como list_assets, que tienen varios agentes) se
// unen en un solo registro cuyo Agents es la unión; las de defaultUnbound quedan con vinculación vacía de
// forma forzada.
func BuiltinToolSeeds() []ToolSeed {
	byAgent := builtinToolsByAgent()
	order := []string{"mainagent", "goals", "planner", "worker", "auto", "pentest"}

	type acc struct {
		tool   actool.CoreTool
		agents []string
	}
	m := map[string]*acc{}
	var keys []string
	for _, ak := range order {
		for _, t := range byAgent[ak] {
			a, ok := m[t.Name()]
			if !ok {
				a = &acc{tool: t}
				m[t.Name()] = a
				keys = append(keys, t.Name())
			}
			a.agents = append(a.agents, ak)
		}
	}

	out := make([]ToolSeed, 0, len(keys))
	for _, k := range keys {
		a := m[k]
		agents := a.agents
		if defaultUnbound[k] {
			agents = []string{} // entra al catálogo y se puede vincular a mano, pero por defecto no se da a ningún agente (guarda [] en vez de null, igual que las demás herramientas)
		}
		out = append(out, ToolSeed{
			Key:    k,
			Desc:   a.tool.Description(),
			Schema: a.tool.InputSchema(),
			Agents: agents,
		})
	}
	return out
}

// ToolResolve, si está definido, posprocesa la lista de herramientas ya ensamblada de un agente según
// la tabla tools de la DB: descarta las que no están vinculadas a este agente (o están desactivadas
// globalmente) y envuelve el resto para que el modelo vea la descripción/schema sobrescritos en la DB y se
// inyecten los argumentos por defecto. Las herramientas sin fila correspondiente en la DB (de MCP/skill/host,
// como traffic) pasan sin cambios. nil = herramientas sin cambios. Se conecta en server/assembly.go.
var ToolResolve func(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool

// DecorateTool envuelve t para que Description()/InputSchema() informen los valores sobrescritos en la DB
// y Call() inyecte los valores por defecto de los parámetros escalares (de las props "default" del schema)
// cuando el modelo los omitió. Las marcas de Name/Prompt/permisos/planificador se delegan en t, así que la
// identidad y el manejador de la herramienta no cambian. Si desc/schema están vacíos, se usan los de t.
func DecorateTool(t actool.CoreTool, desc string, schema map[string]any) actool.CoreTool {
	if desc == "" {
		desc = t.Description()
	}
	if len(schema) == 0 {
		schema = t.InputSchema()
	}
	return &overriddenTool{CoreTool: t, desc: desc, schema: schema}
}

// overriddenTool es un decorador de CoreTool: incrusta el original (así se delegan todos los métodos de
// comportamiento: Prompt/IsReadOnly/IsConcurrencySafe/CheckPermissions/Name) y solo sobrescribe la
// descripción/schema que ve el modelo, además de inyectar los valores por defecto.
type overriddenTool struct {
	actool.CoreTool
	desc   string
	schema map[string]any
}

func (o *overriddenTool) Description() string         { return o.desc }
func (o *overriddenTool) InputSchema() map[string]any { return o.schema }

func (o *overriddenTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	return o.CoreTool.Call(ctx, injectDefaults(in, o.schema), tc)
}

// injectDefaults completa en el JSON de entrada los valores por defecto de los parámetros escalares
// declarados en el schema (posiblemente editado) cuando el modelo omitió el campo o lo dejó vacío/
// null. La estructura (nombres/tipos/required) no se toca: solo se incorporan los valores por defecto.
func injectDefaults(in json.RawMessage, schema map[string]any) json.RawMessage {
	defs := scalarDefaults(schema)
	if len(defs) == 0 {
		return in
	}
	m := map[string]json.RawMessage{}
	if len(in) > 0 {
		if err := json.Unmarshal(in, &m); err != nil {
			return in // la entrada no es un objeto: no se toca
		}
	}
	changed := false
	for k, dv := range defs {
		if cur, ok := m[k]; !ok || isEmptyJSON(cur) {
			m[k] = dv
			changed = true
		}
	}
	if !changed {
		return in
	}
	b, err := json.Marshal(m)
	if err != nil {
		return in
	}
	return b
}

// scalarDefaults extrae properties[k]["default"] de los parámetros escalares (string/
// integer/number/boolean). Los valores por defecto de tipo array/object se omiten: combinarlos es
// ambiguo y no compensa la sorpresa.
func scalarDefaults(schema map[string]any) map[string]json.RawMessage {
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return nil
	}
	out := map[string]json.RawMessage{}
	for name, raw := range props {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		dv, ok := p["default"]
		if !ok || dv == nil {
			continue
		}
		switch p["type"] {
		case "string", "integer", "number", "boolean":
			if b, err := json.Marshal(dv); err == nil {
				out[name] = b
			}
		}
	}
	return out
}

func isEmptyJSON(raw json.RawMessage) bool {
	s := string(raw)
	return s == "null" || s == `""`
}
