package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Autumn-27/norma/harness"
)

// runTrace conserva la última llamada a herramienta para que una ejecución interrumpida pueda identificar
// la operación que todavía estaba en curso.
type runTrace struct {
	startedAt time.Time
	id        string
	name      string
	input     string
	at        time.Time
	pending   bool
}

func (t *runTrace) start(id, name, input string) {
	t.id, t.name, t.input, t.at, t.pending = id, name, input, time.Now(), true
}

func (t *runTrace) done(id string) {
	if id == t.id {
		t.pending = false
	}
}

var reasonHint = map[harness.TerminalReason]string{
	harness.ReasonCompleted:         "El modelo terminó el turno normalmente pero no dejó un resumen en texto; los hechos y activos son los que figuran en las llamadas a herramientas de este turno",
	harness.ReasonMaxTurns:          "Se alcanzó el límite de pasos (MaxTurns): el SDK hizo el cierre y guardó los hechos y activos; la intención se marca como exhausted para que el planificador continúe por otro rumbo, no como fallida",
	harness.ReasonTimeout:           "Se alcanzó el presupuesto de tiempo de una ejecución (MaxDuration): al cumplirse se interrumpe la herramienta en ejecución y se pasa al cierre, se guardan los hechos y activos identificados y la intención se marca como exhausted",
	harness.ReasonModelError:        "Falló el modelo o la llamada a la API (red, autenticación, límite de velocidad, 5xx del proveedor, etc.); al agotar los reintentos la intención se marca como blocked: por un fallo de transporte, esta intención prácticamente no se exploró; revisa su ejecución (get_worker_trace) antes de reenviarla o cambiar de método",
	harness.ReasonBlockingLimit:     "La longitud del contexto llegó al límite y la solicitud se bloqueó antes de enviarse; conviene acotar la intención o comprimir lo que devuelven las herramientas",
	harness.ReasonPromptTooLong:     "Las instrucciones son demasiado largas y se agotaron los reintentos de compresión del contexto; no se puede continuar",
	harness.ReasonImageError:        "El modelo actual no admite el contenido multimodal de este turno; cambia a un modelo con visión o evita que las herramientas devuelvan imágenes",
	harness.ReasonStopHookPrevented: "El hook Stop impidió terminar el turno y después no se pudo continuar; revisa si las reglas de Guard de la tarea son demasiado estrictas",
	harness.ReasonHookStopped:       "Una herramienta o un hook detuvo la ejecución, por ejemplo por un objetivo fuera de alcance o un comando prohibido; revisa la explicación del bloqueo en el último tool_result",
	harness.ReasonAbortedStreaming:  "La ejecución se canceló mientras el modelo generaba la respuesta",
	harness.ReasonAbortedTools:      "La ejecución se canceló mientras se ejecutaba una herramienta",
}

// terminalText convierte un evento terminal sin texto final en un resumen compacto y un bloque de detalle
// en Markdown.
func terminalText(ctx context.Context, term *harness.Terminal, tr *runTrace) (string, string) {
	reason := term.Reason
	aborted := reason == harness.ReasonAbortedStreaming || reason == harness.ReasonAbortedTools
	// Prompt puede devolver ctx.Err directamente, sin un evento terminal. Se conserva la causa de la
	// cancelación en lugar de recurrir a un motivo terminal vacío o desconocido.
	if reason == "" && ctx.Err() != nil {
		aborted = true
	}

	var sum string
	if aborted {
		_, short, _, ok := AbortReason(ctx)
		if !ok {
			short = "No se pudo obtener el motivo de la cancelación"
		}
		stage := "durante la ejecución"
		switch reason {
		case harness.ReasonAbortedStreaming:
			stage = "en la fase de respuesta del modelo"
		case harness.ReasonAbortedTools:
			stage = "en la fase de ejecución de herramientas"
		}
		sum = "(Ejecución interrumpida: " + short + "; se detuvo " + stage + progressSuffix(term, tr) + ", sin terminar)"
	} else if reason == harness.ReasonMaxTurns || reason == harness.ReasonTimeout {
		sum = "(Se alcanzó el límite del presupuesto de ejecución (" + string(reason) + "); se hizo el cierre y se guardaron los hechos" + progressSuffix(term, tr) + "; esta vez sin resumen en texto)"
	} else {
		hint := terminalReasonHint(reason)
		sum = "(Sin resumen en texto; estado final " + terminalReasonLabel(reason) + ": " + firstLine(hint, 160) + ")"
	}

	var b strings.Builder
	b.WriteString(sum)
	b.WriteString("\n\n")
	displayReason := terminalReasonLabel(reason)
	fmt.Fprintf(&b, "- **Estado final**: `%s` - %s\n", displayReason, terminalReasonHint(reason))
	if aborted {
		code, _, why, ok := AbortReason(ctx)
		if ok {
			fmt.Fprintf(&b, "- **Motivo de la interrupción** (`%s`): %s\n", code, why)
		} else {
			b.WriteString("- **Motivo de la interrupción**: no disponible; es posible que quien canceló no adjuntara un motivo con nombre mediante context.WithCancelCause\n")
		}
	}
	if term.Err != nil {
		fmt.Fprintf(&b, "- **Error subyacente**: `%v`\n", term.Err)
	}
	if aborted && strings.TrimSpace(term.Text) != "" {
		b.WriteString("- **Salida parcial generada antes de la cancelación**:\n\n")
		b.WriteString(term.Text)
		b.WriteString("\n\n")
	}
	if term.Turns > 0 {
		fmt.Fprintf(&b, "- **Ejecutado**: %d turnos del modelo\n", term.Turns)
	}
	if !tr.startedAt.IsZero() {
		fmt.Fprintf(&b, "- **Duración de esta ejecución**: %s\n", roundDur(time.Since(tr.startedAt)))
	}
	if u := term.Usage; u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens > 0 {
		fmt.Fprintf(&b, "- **Tokens acumulados**: entrada %d / salida %d / lectura de caché %d / escritura de caché %d\n",
			u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens)
	}
	if tr.name == "" {
		b.WriteString("- **Llamadas a herramientas**: la ejecución terminó antes de hacer ninguna\n")
	} else if tr.pending {
		fmt.Fprintf(&b, "- **Herramienta en ejecución al interrumpirse**: `%s` (llevaba %s, **sin devolver resultado**)\n\n  ```json\n  %s\n  ```\n",
			tr.name, roundDur(time.Since(tr.at)), firstLine(tr.input, 300))
	} else {
		fmt.Fprintf(&b, "- **Última herramienta antes de la interrupción**: `%s` (respondió normalmente)\n", tr.name)
	}
	return sum, b.String()
}

func terminalReasonLabel(reason harness.TerminalReason) string {
	if reason == "" {
		return "context_canceled"
	}
	return string(reason)
}

func terminalReasonHint(reason harness.TerminalReason) string {
	if hint := reasonHint[reason]; hint != "" {
		return hint
	}
	if reason == "" {
		return "El context de la ejecución se canceló, pero la capa inferior no generó un evento Terminal"
	}
	return "Estado final desconocido; es posible que el harness haya agregado un TerminalReason nuevo: complétalo en reasonHint"
}

func progressSuffix(term *harness.Terminal, tr *runTrace) string {
	var parts []string
	if term.Turns > 0 {
		parts = append(parts, fmt.Sprintf("%d turnos", term.Turns))
	}
	if !tr.startedAt.IsZero() {
		parts = append(parts, roundDur(time.Since(tr.startedAt)))
	}
	if len(parts) == 0 {
		return ""
	}
	return ", llevaba " + strings.Join(parts, " / ")
}

func roundDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	case d < time.Hour:
		return d.Round(time.Second).String()
	default:
		return d.Round(time.Minute).String()
	}
}
