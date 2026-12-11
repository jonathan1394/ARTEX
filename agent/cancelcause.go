package agent

import (
	"context"
	"errors"
	"fmt"
)

// AbortCause indica por qué se canceló el contexto de la ejecución de un agente. Todo punto de
// cancelación debe adjuntar una para que la traza de actividad pueda informar el iniciador real.
type AbortCause struct {
	Code  string
	Short string
	Text  string
}

func (c *AbortCause) Error() string { return c.Text }

func cause(code, short, text string) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: text}
}

// Causef construye una causa que incluye detalles propios del momento de ejecución.
func Causef(code, short, format string, args ...any) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: fmt.Sprintf(format, args...)}
}

var (
	// Contexto de ejecución a nivel de tarea.
	AbortPausedByUser = cause("paused_by_user", "El usuario pausó la tarea",
		"El usuario pausó la tarea mediante la interfaz de control de tareas (POST /api/tasks/{id}/control, action=pause). Esta ejecución del Planner/Worker se canceló de forma deliberada; las intenciones en ejecución vuelven al frontier (open) y, al reanudar la tarea, se toman de nuevo y se ejecutan desde el principio")
	AbortPausedByOrchestrator = cause("paused_by_orchestrator", "El agente de orquestación pausó la tarea",
		"El agente de orquestación llamó a la herramienta pause_task para pausar esta tarea. Esta ejecución del Planner/Worker se canceló de forma deliberada; las intenciones en ejecución vuelven al frontier (open) y se ejecutan de nuevo al reanudar")
	AbortTaskDeleted = cause("task_deleted", "La tarea fue eliminada",
		"La tarea se está eliminando (DELETE /api/tasks/{id}); la barrera de eliminación canceló el Planner, los Workers y el agente principal que estaban en ejecución en esta tarea; los resultados de esta ejecución ya no se usarán")
	AbortPausedOnReload = cause("paused_on_reload", "El servidor restauró el estado de pausa de la tarea",
		"Al iniciar, el servidor restauró la pausa de la tarea según el estado guardado en la base de datos. Esta ejecución se canceló; normalmente no hay agentes en ejecución durante la restauración")
	AbortGoalMet = cause("goal_met", "El planificador determinó que el objetivo de la tarea se cumplió",
		"El planificador determinó que el objetivo de la tarea se cumplió, marcó la tarea como done y canceló los Workers que seguían en ejecución; esas intenciones se marcan como stopped, no como fallidas")
	AbortSettleDrainTimeout = cause("settle_drain_timeout", "Se agotó el tiempo de espera para el cierre por límite de tiempo de la tarea",
		"Al llegar la tarea a timeout se esperó a que los Workers en ejecución cerraran de forma ordenada, pero el margen de drenaje de 90 segundos no alcanzó, así que se canceló de forma forzada; las intenciones se marcan como exhausted y se conservan los hechos y activos ya escritos durante el cierre")

	// Contexto por trabajo.
	AbortKilledByPlanner = cause("killed_by_planner", "El planificador terminó esta intención",
		"El planificador llamó a kill_work para terminar esta intención, lo que suele indicar que el rumbo se desvió o que ya no tenía valor continuar; la intención se marca como stopped y no se vuelve a tomar automáticamente")
	AbortWorkPausedByUser = cause("work_paused_by_user", "El usuario pausó esta intención del Worker",
		"El usuario pausó el Worker en ejecución. Esta llamada se canceló y la intención pasó a paused; las intenciones, los hechos, las vulnerabilidades y los registros de actividad ya guardados se conservan, y al reanudar se ejecuta de nuevo desde el principio")
	AbortWorkCancelledByUser = cause("work_cancelled_by_user", "El usuario eliminó esta intención del Worker",
		"El usuario eliminó el Worker en ejecución. Esta llamada se canceló; cuando el Worker sale de la zona de escritura, el servidor procesa la intención según el modo de eliminación elegido: la eliminación lógica solo la marca como eliminada y conserva toda su producción; la eliminación real borra en cascada la intención y los nodos posteriores que dependían únicamente de ella")
	AbortWorkFinished = cause("work_finished", "El Worker terminó normalmente y liberó su context",
		"El Worker terminó normalmente y el motor liberó su context en detachWork. No es una interrupción de la ejecución; si aparece en un mensaje de interrupción, hubo una condición de carrera entre la cancelación y el evento de cierre")
	AbortPausedRaceGuard = cause("paused_race_guard", "Se rechazó iniciar una nueva ejecución porque la tarea está en pausa",
		"Con la tarea en pausa, el motor rechaza emitir nuevos context de ejecución para evitar que una condición de carrera entre la toma y la pausa siga iniciando Workers; las intenciones ya tomadas vuelven al frontier")

	// Contextos del agente principal y de las conversaciones independientes.
	AbortChatStoppedByUser = cause("chat_stopped_by_user", "El usuario detuvo este turno de la conversación",
		"El usuario hizo clic en detener e interrumpió esta ejecución del agente principal o del agente de la conversación. Los registros de actividad ya generados se conservan y puedes enviar el siguiente mensaje")
	AbortChatPausedWithTask = cause("chat_paused_with_task", "La tarea se pausó y se interrumpió la conversación con el agente principal",
		"Cuando el usuario pausó la tarea también se canceló la conversación en curso con el agente principal. Los registros de actividad ya generados se conservan; al reanudar la tarea no se repite automáticamente el mensaje de este turno")
	AbortChatTurnFinished = cause("chat_turn_finished", "El turno de conversación terminó normalmente y liberó su context",
		"El turno de conversación terminó normalmente y el servidor está liberando su context. No es una interrupción de la ejecución; si aparece en un mensaje de interrupción, hubo una condición de carrera entre la cancelación y el evento de cierre")

	// Tope de seguridad estricto a nivel de proceso y por ejecución.
	AbortShutdown = cause("shutdown", "El proceso del servidor se está cerrando",
		"El proceso del servidor recibió SIGINT o SIGTERM y se está reiniciando, actualizando o cerrando. Se cancelan todos los agentes en ejecución; tras el reinicio, las intenciones que quedaron en running vuelven a open y se ejecutan de nuevo")
	AbortRunHardTimeout = cause("run_hard_timeout", "Se activó el límite de tiempo máximo de una ejecución",
		"La ejecución superó el presupuesto de tiempo y el margen adicional: la solicitud al modelo o alguna herramienta no respondió durante mucho tiempo y no se pudo hacer el cierre normal al final del turno. Revisa sobre todo la última llamada a herramienta que no había respondido antes de la interrupción")
)

// AbortReason obtiene la causa con nombre adjunta al contexto de una ejecución cancelada.
func AbortReason(ctx context.Context) (code, short, text string, ok bool) {
	c := context.Cause(ctx)
	if c == nil {
		return "", "", "", false
	}
	var ac *AbortCause
	if errors.As(c, &ac) {
		return ac.Code, ac.Short, ac.Text, true
	}
	switch {
	case errors.Is(c, context.DeadlineExceeded):
		return "deadline_exceeded", "El context de origen llegó a su deadline",
			"El context de origen llegó a su deadline, pero quien lo configuró no adjuntó un motivo con nombre mediante WithTimeoutCause: " + c.Error(), true
	case errors.Is(c, context.Canceled):
		return "canceled_no_cause", "Quien canceló no adjuntó un motivo con nombre",
			"El context de origen se canceló, pero quien lo hizo no adjuntó un motivo con nombre mediante context.WithCancelCause; registra el motivo en agent/cancelcause.go y conéctalo en ese punto de cancelación", true
	default:
		return "other", firstLine(c.Error(), 80), c.Error(), true
	}
}
