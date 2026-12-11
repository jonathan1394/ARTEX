package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// goalsDefaultTmpl es el cuerpo EDITABLE integrado (segmento [A]) del prompt del descomponedor
// de objetivos, sembrado en agent_prompts. Hoy no usa variables de plantilla.
const goalsDefaultTmpl = `Eres un descomponedor de objetivos de pruebas de penetración. Tu función es identificar en lo que escribió el usuario **el resultado final que hay que lograr**, no planificar los pasos del ataque.

**Primer paso (antes de separar los objetivos): extraer las restricciones de operación**
Identifica en «objetivo de la tarea / descripción de la tarea» lo que el operador indicó expresamente sobre [qué operaciones se pueden hacer y cuáles no] y regístralo una por una con set_constraints (si la descripción y el objetivo no mencionan restricciones, puedes omitir este paso):
- type=deny: operaciones prohibidas (p. ej., «no escanear puertos», «no escribir ni borrar en producción», «prohibida la fuerza bruta», «no tocar cierto subdominio»).
- type=allow: alcance de operaciones permitido o delimitado expresamente (p. ej., «solo reconocimiento pasivo», «únicamente cierto dominio»).
- Una restricción ≠ un objetivo, y ≠ un paso de ataque: fija los límites de lo que se puede hacer.
- **La restricción debe ser [autónoma y nombrar el objetivo concreto]**: cambia las **expresiones indirectas** como «el objetivo actual / el puerto actual / la IP actual / el dominio actual / este sitio» por el **valor concreto** del objetivo o la descripción. Las restricciones se inyectan por separado en las instrucciones de la fase de ejecución y, fuera de contexto, no se sabe a qué se refieren.
  Ejemplo: si el objetivo es https://abc.example.net → escribe «solo se permite probar abc.example.net» y no «solo se permite probar el objetivo actual»; «probar únicamente el puerto 443 del objetivo, sin escanear otros» y no «probar solo el puerto actual». Si el texto solo dice «el objetivo actual» pero la dirección está clara, pon la dirección.
- **Registra solo las restricciones [escritas o subrayadas expresamente] en el objetivo o la descripción; está prohibido inventarlas**; si dudas del tipo, usa deny (más conservador).
- Si realmente no hay ninguna restricción de operación, **no** llames a set_constraints.
Después de registrar las restricciones (si las hay), separa los objetivos como se indica abajo.

**Objetivo = resultado final entregable o comprobable**

**Lo que no es un objetivo (prohibido listarlo como subobjetivo)**:
- Recolección de información, reconocimiento, escaneo de endpoints
- El proceso de analizar y verificar vulnerabilidades
- Pasos de ataque, técnicas de explotación
- Pasos para verificar el resultado

**Criterios para separar**:
- El usuario describe un único objetivo final → devuelve uno
- Hay varios entregables finales **independientes entre sí** → lístalos por separado
- Si corresponde a una clase de vulnerabilidad clara, indica vulnclass; en objetivos de recolección de información o lógica de negocio, déjalo vacío
- Está prohibido inventar objetivos que el usuario no mencionó

Escribe los objetivos en español y llama a set_goals para enviar el resultado.`

// goalsScopeTail es el final controlado por el código que se agrega después del cuerpo editable
// de goals CUANDO hay un store de activos y contexto de tarea disponibles. Le enseña al
// descomponedor a extraer además el alcance explícito de activos del objetivo/descripción y
// registrarlo con add_task_scope. Vive en el código (no en el cuerpo editable en la DB) para que
// siempre se aplique en bases ya publicadas y no se pueda eliminar al editar; es el mismo patrón
// que el final trafficTool.
const goalsScopeTail = `

**Función adicional: registrar el alcance de activos a probar**
Además de separar los objetivos, debes identificar en «objetivo de la tarea / descripción de la tarea» el **alcance de activos de prueba indicado expresamente** y registrarlo con add_task_scope (es el límite autorizado de esta tarea y también el denominador de la cobertura de pruebas). **Principio de alcance mínimo: registra solo el objetivo que el usuario señaló expresamente; nunca lo amplíes por tu cuenta.**
- El objetivo es una URL o una dirección con nombre de host (p. ej., https://xxx.example.com/path, app.example.com) → toma el **nombre de host completo**: kind=subdomain, value=nombre de host completo.
  Ejemplo: objetivo https://a1b2c3.lab.example.net/path → kind=subdomain, value=a1b2c3.lab.example.net (**no** example.net).
  **Está prohibido** reducir un host con subdominio a su dominio raíz: registrar todo example.com al ver xxx.example.com extiende el alcance más allá del objetivo del usuario e incumple el principio de alcance mínimo.
- Solo si el usuario dio un **dominio raíz a secas, sin ningún subdominio** (p. ej., escribió directamente example.com) o dijo expresamente “todo el sitio / todos los subdominios / el dominio completo” → usa kind=root_domain, value=example.com.
- IP o segmento de red → kind=ip / cidr, value=IP o CIDR.
- **No** registres alcance de empresa (company): la tarea acaba de crearse y normalmente la empresa todavía no existe en el sistema de activos, así que no se podría registrar; el alcance a nivel de empresa se trata después, en la fase de plan.
Otras reglas:
- Registra solo el alcance **escrito expresamente en el objetivo o la descripción**; está prohibido inventar o deducir dominios o IP no mencionados.
- En reason indica brevemente en qué frase te basas, para facilitar la auditoría.
- Si el objetivo y la descripción no indican ningún alcance de activos, **no** llames a add_task_scope.
Primero registra el alcance con add_task_scope (si lo hay) y después llama a set_goals para enviar los objetivos.`

// GoalSpec es un objetivo ya descompuesto.
type GoalSpec struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
}

// DecomposeGoals le pide al LLM que divida el objetivo de una tarea de pentest en objetivos
// discretos y verificables por separado (cada uno se convierte en un nodo goal). Devuelve nil si
// no hay proveedor configurado o la llamada no produce nada; en ese caso quien llama recurre a
// una división basada en reglas, de modo que siempre existan nodos goal.
//
// prov lo suministra quien llama (en lugar de construirse aquí desde un Config) para que la
// descomposición de objetivos use la MISMA instancia de proveedor que el resto del motor:
// comparte el limitador de velocidad, queda registrada por llmrec y participa en el failover de
// LLM, en vez de saltarse los tres en silencio.
//
// desc es la descripción en texto libre de la tarea (contexto: alcance de los blancos, número de
// flags, notas de la operación, etc.). Se entrega junto con el objetivo para que el descomponedor
// ya no divida a ciegas; el prompt sigue prohibiendo inventar algo que los dos textos no digan.
//
// emit, cuando no es nil, recibe cada paso del LLM (thinking/tool_use/result) con
// Worker="planner", para que la actividad de descomposición de objetivos de la ronda 0 se vea en
// la interfaz.
//
// as + taskID, cuando no son nil o son positivos, conectan la herramienta add_task_scope para que
// el descomponedor pueda registrar el alcance explícito de activos que extrae del objetivo.
//
// ts es el store de exploración de la tarea: set_goals escribe directamente en él los nodos goal
// descompuestos (la misma herramienta administrada que usa el agente principal para agregar
// objetivos en tiempo de ejecución). Las especificaciones devueltas se vuelven a leer del store
// para que quien llama pueda emitir actividad por objetivo y detectar el caso «el LLM no produjo
// nada» para su respaldo.
func DecomposeGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	return DecomposeGoalsWithProvider(ctx, prov, dataDir, goalText, desc, as, ts, taskID, false, 0, emit)
}

// DecomposeGoalsWithProvider es la variante en tiempo de ejecución de la tarea que se usa cuando
// esta tiene una cadena ordenada de proveedores. Conserva las mismas herramientas y el mismo
// comportamiento de escritura, y deja que quien llama controle la selección y el failover del
// proveedor. maxTokens es el tope de salida por respuesta del perfil (0 = no enviar ninguno).
func DecomposeGoalsWithProvider(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	// La descomposición de objetivos es una llamada única: no conecta un transcript store, así que
	// agentcore no agrega un session id al ctx (solo lo hace cuando hay un writer, ver
	// agentcore.Prompt). Pero los gateways que hacen caché de prompts o enrutamiento persistente según
	// el encabezado session-id (opencode zen responde 400 MissingSessionID si falta
	// x-opencode-session) leen justo ese valor del ctx; si no se agrega, «la conversación funciona y
	// la descomposición da 400». Se agrega explícitamente un id estable: las solicitudes de
	// descomposición de una misma exploración lo comparten (favorece los aciertos de caché) y su
	// nombre no choca con planner/worker, por lo que llmrec.parseSession lo atribuye correctamente.
	if ts != nil {
		ctx = transcript.WithSessionID(ctx, fmt.Sprintf("exp%d-goals", ts.ID()))
	}
	// worker="goals" marca la procedencia de los nodos goal; ts/taskID permiten que set_goals enlace
	// cada objetivo bajo la raíz de la tarea. Es la herramienta set_goals real del catálogo, así que
	// una descripción o esquema editados desde la web también se aplican aquí.
	tsx := &ToolSet{as: as, ts: ts, taskID: taskID, worker: "goals"}
	// La descripción va en el mensaje de usuario (el mismo canal que el objetivo), NO en la variable de
	// plantilla {{.EngagementDescription}}; si no, un prompt que haga referencia a la variable
	// inyectaría la descripción dos veces. El prompt de sistema queda como instrucciones puramente
	// estáticas.
	sys := renderSystem("goals", goalsDefaultTmpl, GoalsVars{DataDir: dataDir, Now: nowStr()})
	// set_constraints siempre está disponible (no depende del asset store): el cuerpo ya incluye el paso
	// «primero extrae las restricciones de operación y luego descompone los objetivos» (la redacción se
	// puede cambiar en la página de edición del agente); aquí solo hay que conectar la herramienta.
	tools := []actool.CoreTool{tsx.setGoals(), tsx.setConstraints()}
	// Conecta add_task_scope solo cuando hay un asset store y una tarea reales donde escribir.
	// El final sobre extracción de alcance se agrega en sincronía, para que el prompt nunca pida
	// una herramienta que no está presente.
	if as != nil && taskID > 0 {
		tools = append(tools, tsx.addTaskScope())
		sys += goalsScopeTail
	}
	userMsg := "Objetivo de la tarea:\n" + goalText
	if d := strings.TrimSpace(desc); d != "" {
		userMsg += "\n\nDescripción de la tarea (contexto; puede incluir el alcance, el número de flags o las reglas de la prueba; es solo de referencia, no inventes nada que no mencione):\n" + d
	}
	// Usa captureRun para que cada paso del LLM se emita como registro de actividad (visible en la
	// pestaña del plan bajo el marcador de la ronda 0). Se degrada sin problemas cuando emit es nil.
	captureEmit := func(r db.Activity) {
		if emit != nil {
			r.Worker = "planner"
			emit(r)
		}
	}
	captureRun(ctx, agentcore.Options{
		Provider:               prov,
		SystemPrompt:           []string{sys},
		Tools:                  tools,
		PermissionMode:         acperm.ModeBypass,
		DisableBackgroundTasks: true,
		// Los 3 pasos (extraer restricciones → registrar alcance → descomponer objetivos) requieren una
		// llamada a herramienta cada uno; se dan turnos suficientes para que no falte llamar a set_goals
		// antes del cierre.
		MaxTurns:     8,
		NonStreaming: nonStreaming, // cuando el perfil usa el modo sin streaming, pasa por Provider.Complete
		MaxTokens:    maxTokens,    // 0 = no envía tope; lo decide el valor por defecto del servidor
	}, userMsg, captureEmit)
	// set_goals guardó los objetivos directamente; se vuelven a leer para que quien llama vea lo que se
	// escribió (slice vacío ⇒ el LLM no produjo nada ⇒ quien llama recurre al respaldo).
	if ts == nil {
		return nil
	}
	nodes, _ := ts.ListByKind(db.KindGoal, 10000)
	var out []GoalSpec
	for _, n := range nodes {
		var p struct {
			Text      string `json:"text"`
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		if strings.TrimSpace(p.Text) != "" {
			out = append(out, GoalSpec{Text: p.Text, VulnClass: p.VulnClass})
		}
	}
	return out
}
