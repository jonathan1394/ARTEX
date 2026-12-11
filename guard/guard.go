// Package guard implementa la capa de límites de seguridad (docs §11): un log de
// auditoría, la evaluación de las reglas de intercepción configuradas por el usuario y la
// atribución de fallos Observer/G5. Cada llamada a herramienta pasa por el hook PreToolUse
// antes de ejecutarse.
// (El mecanismo de alcance de autorización RoE se eliminó; más adelante se podría agregar
// un reemplazo.) El control de acciones destructivas o de exfiltración ya no está escrito
// de forma fija aquí: vive en las reglas de intercepción de la base de datos (sembradas
// como reglas [Integrada] comunes, para que los usuarios puedan desactivarlas o eliminarlas) y
// se evalúa mediante applyIntercept.
package guard

import (
	"context"
	"encoding/json"
	"regexp"
	"sync"
	"time"

	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/hook"
)

// AuditEntry registra una llamada a herramienta sometida a control.
type AuditEntry struct {
	TS      int64  `json:"ts"`
	Tool    string `json:"tool"`
	Action  string `json:"action"` // allow|block
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

// Guard aplica la política de efectos secundarios mediante los hooks de agent-core.
type Guard struct {
	mu          sync.Mutex
	audit       []AuditEntry
	attrib      map[string]int // contadores de atribución de fallos (Observer / G5)
	reg         *hook.Registry
	interceptor *intercept.Interceptor // opcional; nil desactiva las reglas configuradas por el usuario
}

// New crea un Guard sin reglas de intercepción configuradas por el usuario (se usa para
// tareas de pentest en las que el Interceptor todavía no está disponible).
func New() *Guard { return newGuard(nil) }

// NewWithInterceptor crea un Guard con reglas de intercepción configuradas por el usuario.
func NewWithInterceptor(ic *intercept.Interceptor) *Guard { return newGuard(ic) }

func newGuard(ic *intercept.Interceptor) *Guard {
	g := &Guard{attrib: map[string]int{}, interceptor: ic}
	g.reg = hook.NewRegistry().
		On(hook.PreToolUse, g.preToolUse).
		On(hook.PostToolUse, g.postToolUse)
	return g
}

// Hooks devuelve el registro de hooks que se adjunta a una sesión de agente.
func (g *Guard) Hooks() *hook.Registry { return g.reg }

func (g *Guard) preToolUse(ctx context.Context, ev hook.Event) hook.Result {
	// Extraer la superficie de comandos de shell para el log de auditoría: Bash + las
	// herramientas de shell interactivo (el command de shell_open, el text de shell_send). El
	// control de acciones destructivas o de exfiltración ya no está escrito de forma fija aquí:
	// ahora vive en las reglas de intercepción de la base de datos, evaluadas por applyIntercept
	// más abajo. Las demás herramientas registran un comando vacío.
	var cmd string
	switch ev.ToolName {
	case "Bash", "shell_open":
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(ev.Input, &in)
		cmd = in.Command
	case "shell_send":
		var in struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(ev.Input, &in)
		cmd = in.Text
	}
	g.record(ev.ToolName, "allow", "", cmd)
	return g.applyIntercept(ctx, ev)
}

// applyIntercept evalúa las reglas de intercepción configuradas por el usuario frente a la
// llamada a la herramienta. Tanto las reglas como el juez de respaldo reciben la entrada
// completa de la herramienta.
func (g *Guard) applyIntercept(ctx context.Context, ev hook.Event) hook.Result {
	if g.interceptor == nil {
		return hook.Result{}
	}
	if !g.interceptor.IsToolEnabled(ev.ToolName) {
		return hook.Result{}
	}
	ctx = intercept.WithCall(ctx, ev.ToolName, ev.Input)
	dec, matched := g.interceptor.Match(ev.ToolName, ev.Input)
	if !matched {
		// Ninguna regla coincidió. Consultar al juez LLM de respaldo (si está activado); cuando
		// está desactivado o no está conectado, se mantiene el comportamiento actual y se permite.
		d, judged := g.interceptor.Judge(ctx, ev.ToolName, ev.Input)
		if !judged {
			return hook.Result{}
		}
		dec = d
	}
	switch dec.Action {
	case "deny":
		// Observabilidad: una coincidencia deny no se bloquea a la espera de aprobación; se registra
		// directamente como denied (visible en el historial y en la página de intercepciones de la
		// tarea).
		g.interceptor.Log(ctx, intercept.ConvIDFromContext(ctx), dec, ev.ToolName, ev.Input, "denied")
		return g.block(ev.ToolName, systemBlockMessage(dec.Message), "")
	case "allow":
		// Registrar las aprobaciones explícitas de reglas y del modelo para que los detalles de la
		// revisión sigan siendo auditables.
		g.interceptor.Log(ctx, intercept.ConvIDFromContext(ctx), dec, ev.ToolName, ev.Input, "allowed")
		return hook.Result{}
	case "ask":
		// Si el contexto del worker ya está cancelado (tarea detenida / terminada), bloquear de
		// inmediato sin crear un registro pendiente: evita entradas huérfanas en la base de datos y
		// hace que execOne termine rápido, lo que reduce la condición de carrera con drainSynthetic.
		if ctx.Err() != nil {
			return g.block(ev.ToolName, systemBlockMessage("El trabajo se canceló; el control de seguridad de la plataforma impidió la ejecución"), "")
		}
		convID := intercept.ConvIDFromContext(ctx)
		if !g.interceptor.HandleAsk(ctx, convID, dec, ev.ToolName, ev.Input) {
			return g.block(ev.ToolName, systemBlockMessage("No se obtuvo la aprobación humana (el usuario la rechazó o se agotó el tiempo)"), "")
		}
		return hook.Result{}
	}
	return hook.Result{}
}

// systemBlockMessage presenta un bloqueo de intercepción como una decisión de gobernanza de
// la plataforma ARTEX, para que el agente no lo confunda con una defensa del objetivo.
//
// Los motivos sin contexto («Prohibido ejecutar esta herramienta» / «Rechazado por el
// usuario») se leen exactamente como un WAF/403 del objetivo, así que el instinto de un
// agente de pentest es evadirlos: reescribir el comando, cambiar el payload, recodificar,
// reintentar. Eso es inútil (la plataforma bloquea la clase de acción, no una cadena
// concreta) y además incorrecto (es una decisión de política, no un obstáculo que haya que
// vencer). Este prefijo dice claramente que el bloqueo viene de la plataforma, que no es la
// protección del objetivo y que la operación está prohibida, para que el agente pase a otro
// enfoque en lugar de evadirlo. Las filas de auditoría/historial conservan el motivo
// original (ver Interceptor.Log); solo el tool_result que ve el modelo lleva este marco.
func systemBlockMessage(reason string) string {
	return "[Control de la plataforma ARTEX · no es una defensa del objetivo] La plataforma interceptó esta llamada. " +
		"Motivo: " + reason + ". Esta operación está prohibida."
}

var reBlocked = regexp.MustCompile(`(?i)\b(403|forbidden|waf|blocked|rate.?limit|429|captcha|denied)\b`)

// postToolUse es el hook de atribución de fallos Observer (G5): clasifica los resultados de
// las herramientas en blocked / error / ok para que el planner pueda cambiar de estrategia
// en lugar de rendirse ante un WAF.
func (g *Guard) postToolUse(_ context.Context, ev hook.Event) hook.Result {
	if ev.ToolName != "Bash" {
		return hook.Result{}
	}
	class := "ok"
	switch {
	case reBlocked.Match(ev.Result):
		class = "blocked"
	case ev.IsError:
		class = "error"
	}
	g.mu.Lock()
	g.attrib[class]++
	g.mu.Unlock()
	return hook.Result{}
}

// Attributions devuelve los contadores de atribución de fallos (Observer / G5).
func (g *Guard) Attributions() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int, len(g.attrib))
	for k, v := range g.attrib {
		out[k] = v
	}
	return out
}

func (g *Guard) block(tool, reason, cmd string) hook.Result {
	g.record(tool, "block", reason, cmd)
	return hook.Result{Decision: "block", Message: reason}
}

func (g *Guard) record(tool, action, reason, cmd string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.audit = append(g.audit, AuditEntry{TS: time.Now().Unix(), Tool: tool, Action: action, Reason: reason, Command: cmd})
	if len(g.audit) > 2000 {
		g.audit = g.audit[len(g.audit)-2000:]
	}
}

// Audit devuelve un snapshot de las llamadas controladas recientes (la más reciente al final).
func (g *Guard) Audit() []AuditEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]AuditEntry, len(g.audit))
	copy(out, g.audit)
	return out
}
