package agent

import (
	"strings"

	"github.com/Autumn-27/norma/harness"
)

// Prompt de cierre (wrap-up / settlement prompt): cuando un agente termina porque agotó los pasos
// (MaxTurns) o por tiempo límite (run_seconds/MaxDuration), la fase settlement del SDK inyecta este
// texto para que el agente primero guarde lo que ya identificó y aún no escribió, y después emita una
// frase de resumen, evitando dejar el trabajo a medias.
//
// El prompt de cierre de cada agente se puede sustituir según se necesite desde el panel de
// administración (se guarda en agents.wrapup_prompt); si queda vacío se usa el valor integrado de aquí.
// Solo el texto del prompt es editable; qué herramientas se desactivan y cuántas rondas de presupuesto
// tiene el propio cierre son política fija del código.

// WrapupOverride, si está definido, devuelve el prompt de cierre almacenado para una clave de agente y
// si existe uno no vacío. El servidor lo conecta a la tabla agents (igual que PromptOverride para los
// system prompts). nil / vacío → se usa el valor integrado.
var WrapupOverride func(agentKey string) (string, bool)

// WrapupMaxTurnsOverride, si está definido, devuelve el presupuesto de turnos configurado por el
// administrador para la fase de cierre de un agente y si existe uno positivo. Conectado a la tabla
// agents. nil / ≤0 → se usa el valor integrado por agente (wrapupTurnDefaults).
var WrapupMaxTurnsOverride func(agentKey string) (int, bool)

// Prompts de cierre integrados, indexados por clave de agente. worker reutiliza el settleWrapUpPrompt
// que históricamente estaba fijo en el código (definido en worker.go); planner/mainagent tienen cada uno
// su versión; los que no coinciden (agentes personalizados) usan el respaldo genérico.
var wrapupDefaults = map[string]string{
	"worker":    settleWrapUpPrompt,
	"planner":   plannerWrapUpDefault,
	"mainagent": mainAgentWrapUpDefault,
}

// wrapupTurnDefaults: valor integrado del presupuesto de rondas de la PROPIA fase de cierre de cada
// agente (se puede sustituir desde el panel con un valor >0).
// A todos se les dan 10 rondas, para garantizar que la fase de cierre tenga pasos suficientes para
// guardar. Los que no coinciden usan genericWrapupTurns.
var wrapupTurnDefaults = map[string]int{
	"worker":    10,
	"planner":   10,
	"mainagent": 10,
}

const genericWrapupTurns = 10

const plannerWrapUpDefault = "Los pasos de esta ronda de planificación están por agotarse. Ojo: solo termina [esta ronda]; el sistema te volverá a activar cuando cambie la situación, la tarea no termina y no tienes que cerrar toda la planificación aquí. Registra las conclusiones que ya tengas claras para que la ronda no se pierda, pero [no inventes intenciones para cerrar] (0 intenciones sigue siendo un resultado completamente normal): (1) si ya determinaste rumbos que [deben enviarse ahora], envíalos en lote con una sola llamada a add_intent (no te guardes lo que ya pensaste); (2) para los objetivos que un hallazgo/hecho ya demuestra, llama a prove_goal y márcalos met (no los olvides); (3) si identificaste una cadena de explotación en serie que va por pasos, anótala con TodoWrite para continuar en la próxima activación. Al terminar, cierra la ronda sin escribir un resumen."

const mainAgentWrapUpDefault = "Tus pasos están por agotarse y esta interacción va a terminar. No inicies exploraciones ni operaciones nuevas. **En una sola frase aparte de texto plano y en español**, resume al usuario el avance actual, las conclusiones clave y el siguiente paso recomendado."

const genericWrapUpDefault = "Estás a punto de ser detenido porque se agotó el presupuesto. Guarda primero los resultados terminados que todavía no registraste y después, **en una sola frase aparte de texto plano y en español**, resume qué hiciste y qué conclusiones clave obtuviste (esa frase se mostrará como resultado de la ejecución)."

// WrapupDefault devuelve el prompt de cierre integrado para una clave de agente; la interfaz de
// administración lo usa como valor de «restaurar predeterminado» y como placeholder del campo vacío.
func WrapupDefault(agentKey string) string {
	if d, ok := wrapupDefaults[agentKey]; ok {
		return d
	}
	return genericWrapUpDefault
}

// WrapupTurnsDefault devuelve el presupuesto de turnos de cierre integrado para una clave de agente; la
// interfaz de administración lo usa para la indicación «0 = N por defecto».
func WrapupTurnsDefault(agentKey string) int {
	if n, ok := wrapupTurnDefaults[agentKey]; ok {
		return n
	}
	return genericWrapupTurns
}

// resolveWrapup devuelve el prompt de cierre efectivo: la sustitución de la BD (si está definida y no
// está vacía) por encima del valor integrado.
func resolveWrapup(agentKey string) string {
	if WrapupOverride != nil {
		if t, ok := WrapupOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return WrapupDefault(agentKey)
}

// resolveWrapupTurns devuelve el presupuesto de turnos de cierre efectivo: una sustitución positiva de
// la BD por encima del valor integrado por agente.
func resolveWrapupTurns(agentKey string) int {
	if WrapupMaxTurnsOverride != nil {
		if v, ok := WrapupMaxTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return WrapupTurnsDefault(agentKey)
}

// wrapupSettlement construye la configuración de cierre para la ejecución de un agente. El administrador
// puede editar el prompt y el presupuesto de turnos por agente; las herramientas desactivadas son
// política del código, para que un usuario no pueda eliminar al editar la protección de «deja de
// probar». Se resuelve de nuevo en cada ejecución (lee la BD en vivo), así que los cambios se aplican en
// la siguiente ejecución sin reiniciar.
func wrapupSettlement(agentKey string, disabledTools []string) *harness.Settlement {
	return &harness.Settlement{
		Prompt:        resolveWrapup(agentKey),
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
}

// ---------- Prompt de cierre por vencimiento de la tarea ----------
//
// Es un conjunto APARTE de los prompts de cierre por ejecución: el de por ejecución significa «se agotó
// el presupuesto de esta ejecución tuya»; el de vencimiento de la tarea, «venció la tarea completa y
// está por terminar». Su sentido suele ser opuesto (sobre todo en planner: por ejecución dice «no te
// detengas, sigue planificando» y por vencimiento de la tarea dice «se acabó el tiempo, deja de
// planificar y haz la evaluación final»). Solo se configura para worker/planner.

// WrapupTaskTimeoutOverride / …TurnsOverride: sustitución en la BD del prompt de cierre por vencimiento
// de la tarea y de su número de rondas (conectada a agents.task_timeout_wrapup_prompt / _max_turns, solo
// worker/planner).
var (
	WrapupTaskTimeoutOverride      func(agentKey string) (string, bool)
	WrapupTaskTimeoutTurnsOverride func(agentKey string) (int, bool)
)

var taskTimeoutWrapupDefaults = map[string]string{
	"worker":  workerTaskTimeoutDefault,
	"planner": plannerTaskTimeoutDefault,
}

const workerTaskTimeoutDefault = "**La tarea completa llegó a su límite de tiempo y está por terminar** (no es el presupuesto de esta ejecución: se acabó el tiempo de toda la exploración). Es la última oportunidad: (1) registra [todo] lo que ya identificaste y todavía no guardaste: activos nuevos con insert_assets, conclusiones/hechos de exploración con record_fact, vulnerabilidades confirmadas con report_finding; (2) no inicies más comandos ni pruebas; (3) **por último, en una sola frase aparte de texto plano y en español**, resume tus conclusiones clave sobre esta intención."

const plannerTaskTimeoutDefault = "**La tarea completa llegó a su límite de tiempo y está por terminar** (no es esta ronda: termina toda la tarea). Con [todos] los hechos y hallazgos actuales, haz la última evaluación de objetivos: para los que ya estén demostrados por evidencia, llama a prove_goal y márcalos met (no los olvides). **No generes ninguna intención nueva** (ya no se ejecutaría). Termina en cuanto acabes la evaluación, sin escribir un resumen."

// TaskTimeoutWrapupDefault devuelve el prompt de cierre integrado por vencimiento de la tarea de un
// agente (para el placeholder/restaurar predeterminado en el panel de administración).
func TaskTimeoutWrapupDefault(agentKey string) string {
	return taskTimeoutWrapupDefaults[agentKey] // si no está configurado (mainagent/chat), devuelve cadena vacía
}

// resolveTaskTimeoutWrapup: sustitución de la BD (no vacía) > valor integrado. La cadena vacía indica
// que el agente no tiene prompt de vencimiento de tarea (no es worker/planner); en ese caso quien llama
// debe recurrir al prompt por ejecución.
func resolveTaskTimeoutWrapup(agentKey string) string {
	if WrapupTaskTimeoutOverride != nil {
		if t, ok := WrapupTaskTimeoutOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return TaskTimeoutWrapupDefault(agentKey)
}

func resolveTaskTimeoutTurns(agentKey string) int {
	if WrapupTaskTimeoutTurnsOverride != nil {
		if v, ok := WrapupTaskTimeoutTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return resolveWrapupTurns(agentKey) // por defecto usa las mismas rondas que por ejecución
}

// wrapupSettlementForTask construye el cierre para una ejecución de worker/planner que tiene en cuenta
// el deadline de la tarea. Ver §5 del documento de diseño:
//   - clamped=true  → esta ejecución fue acotada por el deadline de la tarea: cierre por Timeout =
//     venció la tarea → prompt de vencimiento de tarea; cierre por MaxTurns = los pasos se agotaron
//     primero dentro de la ventana acotada y a la tarea aún le quedan unos minutos → vuelve al prompt
//     por ejecución.
//   - clamped=false → a la tarea le queda tiempo: ambos reason usan el prompt por ejecución (es decir,
//     se reduce a wrapupSettlement).
//
// Se deja que el PromptByReason del harness elija en el momento del cierre según el reason REAL, sin
// desajustes por haberlo decidido en el build.
func wrapupSettlementForTask(agentKey string, disabledTools []string, clamped bool) *harness.Settlement {
	perRun := resolveWrapup(agentKey)
	st := &harness.Settlement{
		Prompt:        perRun, // respaldo (y valor de ambos reason cuando no hay clamped)
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
	if clamped {
		if tt := resolveTaskTimeoutWrapup(agentKey); tt != "" {
			st.PromptByReason = map[harness.TerminalReason]string{
				harness.ReasonTimeout:  tt,     // venció la tarea
				harness.ReasonMaxTurns: perRun, // los pasos se agotaron primero y a la tarea aún le queda tiempo
			}
			st.MaxTurns = resolveTaskTimeoutTurns(agentKey)
		}
	}
	return st
}
