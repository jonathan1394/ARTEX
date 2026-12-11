package agent

import (
	"bytes"
	"text/template"
	"time"
)

// PromptOverride, si está definido, devuelve la plantilla guardada del prompt de sistema para una clave
// de agente y si existe. El servidor lo conecta a la tabla PG agent_prompts. Cuando es nil o no existe
// un reemplazo, los agentes usan su prompt integrado por defecto, así que el comportamiento es idéntico
// hasta que un usuario edita un prompt en la interfaz.
var PromptOverride func(agentKey string) (string, bool)

// Structs de variables de prompt: los campos reflejan el catálogo de cada agente (docs §5a) para que una
// plantilla de usuario que haga referencia a una variable del catálogo se renderice; si hace referencia a
// cualquier otra cosa, falla la ejecución de la plantilla y se recurre al valor integrado por defecto.
type PlannerVars struct{ Goal, Scope, AssetSummary, DataDir, Now string }
type WorkerVars struct{ ProxyAddr, WorkerName, DataDir, Now string }
type MainVars struct{ Goal, AssetSummary, FindingsSummary, DataDir, Now string }
type GoalsVars struct{ EngagementDescription, DataDir, Now string }

// nowStr es la cadena con la hora local del servidor que se expone como la variable de prompt universal
// {{.Now}}. renderSystem corre en cada turno/ronda del agente, así que está actualizada en cada
// ejecución: un prompt puede restarle una marca de inicio fija para razonar sobre el tiempo transcurrido
// (p. ej., la ventana de las «últimas N horas» de un benchmark con tiempo).
func nowStr() string { return time.Now().Format("2006-01-02 15:04:05 MST") }

// renderSystem devuelve el CUERPO renderizado del prompt de sistema (segmento [A]) para agentKey.
// Precedencia: la plantilla guardada en la DB (si hay) sobre la plantilla integrada por defecto (def).
// AMBAS son ahora plantillas de Go: la integrada por defecto se siembra tal cual en la DB, así que las
// dos rutas se renderizan igual hasta que un usuario edita el prompt. El renderizado siempre se ejecuta
// (antes def era texto plano ya sustituido; ahora es una plantilla {{.Var}} como la de la DB). Ante
// cualquier error de renderizado se recurre a la plantilla por defecto y luego a la cadena por defecto sin
// procesar: un agente nunca arranca con un prompt a medio renderizar. Quienes llaman agregan el final
// controlado por el código (trafficTool / norma para los productos intermedios) DESPUÉS de esto, para que
// no se pueda eliminar editando el cuerpo en la DB.
func renderSystem(agentKey, def string, vars any) string {
	tmpl := def
	if PromptOverride != nil {
		if t, ok := PromptOverride(agentKey); ok && t != "" {
			tmpl = t
		}
	}
	if out, err := renderTmpl(tmpl, vars); err == nil {
		return out
	}
	// La plantilla de la DB falló (p. ej., hace referencia a una variable fuera del catálogo) → valor por
	// defecto del código.
	if out, err := renderTmpl(def, vars); err == nil {
		return out
	}
	return def
}

func renderTmpl(tmpl string, vars any) (string, error) {
	t, err := template.New("p").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, vars); err != nil {
		return "", err
	}
	return b.String(), nil
}
