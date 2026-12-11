package server

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// Coordinador del tiempo límite a nivel de tarea.
// Reloj de pared absoluto: cada tarea con timeout tiene una goroutine temporizadora que, al llegar la
// hora, dirige la secuencia ordenada de cierre:
//   ① settling → ② el worker deja de tomar nuevas intenciones / ③ el planner descarta los notify normales
//   ④ espera el drain de los workers en ejecución (limitado por grace) → ⑤ una ronda final de
//   evaluación del planner → ⑥ fija el estado final (con guarda)

const (
	settleDrainGrace     = 90 * time.Second // tope de espera para que los workers en ejecución cierren de forma ordenada; si se supera, cancel forzado
	deadlinePollInterval = 2 * time.Second  // intervalo de consulta mientras el deadline no está registrado o el LLM no está listo
	deadlineMaxSleep     = 30 * time.Second // duración máxima de una sola espera (para revisar periódicamente el estado final)
)

// ---------- estado settling ----------

func (e *Engine) isSettling(taskID string) bool {
	v, _ := e.settling.Load(taskID)
	b, _ := v.(bool)
	return b
}

// markSettling activa settling; devuelve true solo para quien llama primero.
func (e *Engine) markSettling(taskID string) bool {
	_, loaded := e.settling.LoadOrStore(taskID, true)
	return !loaded
}

// ---------- conteo en ejecución (worker.Execute + planner.Plan), para el drain ----------

func (e *Engine) inflightCounter(taskID string) *int64 {
	v, _ := e.inflight.LoadOrStore(taskID, new(int64))
	return v.(*int64)
}

// beginTaskOperation registra de forma atómica una operación propia de la tarea, salvo que el borrado
// ya haya instalado su barrera. Así, el manejador de borrado puede esperar a inflight==0 sin que una
// carrera entre comprobar e iniciar vuelva a crear archivos después de la limpieza.
func (e *Engine) beginTaskOperation(taskID string) bool {
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(taskID) {
		return false
	}
	atomic.AddInt64(e.inflightCounter(taskID), 1)
	return true
}

func (e *Engine) decInflight(taskID string) { atomic.AddInt64(e.inflightCounter(taskID), -1) }
func (e *Engine) inflightCount(taskID string) int64 {
	return atomic.LoadInt64(e.inflightCounter(taskID))
}

// ---------- deadline ----------

// taskDeadline devuelve el plazo límite absoluto de la tarea (unix). Prefiere el mapa del proceso
// (registrado en esta sesión); si no, recurre al valor cargado de la BD (reinicio) y llena el mapa
// con él. 0 = sin tiempo límite / todavía sin registrar.
func (e *Engine) taskDeadline(t *Task) int64 {
	if v, ok := e.deadline.Load(t.ID); ok {
		return v.(int64)
	}
	deadlineAt := t.lifecycleSnapshot().DeadlineAt
	if deadlineAt > 0 {
		e.deadline.Store(t.ID, deadlineAt)
		return deadlineAt
	}
	return 0
}

// resetTimeoutRevival limpia solo el estado del tiempo límite por ejecución, después de que PostgreSQL
// confirmó de forma atómica timeout -> running y restableció first_run_at/deadline_at. El
// TimeoutSeconds configurado permanece en Task, así que la siguiente ejecución real de Planner/Worker
// registra un presupuesto completo nuevo. coordStarted se restablece porque el coordinador que produjo
// el timeout ya terminó (o está en su tramo final de retorno).
func (e *Engine) resetTimeoutRevival(taskID string) {
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.coordStarted.Delete(taskID)
}

// stampFirstRun registra first_run_at + deadline_at en la PRIMERA ejecución real (LLM listo) de una
// tarea con tiempo límite, una vez por proceso. No hace nada cuando la tarea no tiene tiempo límite.
func (e *Engine) stampFirstRun(t *Task) {
	if t.TimeoutSeconds <= 0 {
		return
	}
	if _, loaded := e.stamped.LoadOrStore(t.ID, true); loaded {
		return
	}
	dl, err := e.m.StampTaskFirstRun(t.ID)
	if err != nil {
		log.Printf("[deadline] task %s: falló al registrar first_run: %v", t.ID, err)
		e.stamped.Delete(t.ID) // permite reintentarlo la próxima vez
		return
	}
	if dl > 0 {
		e.deadline.Store(t.ID, dl)
		log.Printf("[deadline] task %s: primera ejecución, vence a las %s", t.ID, time.Unix(dl, 0).Format("2006-01-02 15:04:05"))
	}
}

// clockCtx agrega el TaskClock de la tarea (plazo límite absoluto) al contexto de una ejecución, para
// que worker/planner puedan acotar su presupuesto de reloj de pared y elegir entre las palabras de
// cierre por ejecución y las de tiempo límite de la tarea. final marca la ronda terminal del planner
// que dirige el coordinador.
func (e *Engine) clockCtx(base context.Context, t *Task, final bool) context.Context {
	dl := e.taskDeadline(t)
	if dl <= 0 && !final {
		return base // sin tiempo límite → comportamiento sin cambios
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, Final: final})
}

// ---------- coordinador ----------

// startDeadlineCoordinator inicia una sola vez el temporizador de plazo de la tarea (idempotente).
// Se llama desde Run() y desde la ruta de recarga tras un reinicio, para que las tareas con tiempo
// límite que no están activas igual se cierren después de su plazo, aun sin bucles vivos de
// planner/worker.
func (e *Engine) startDeadlineCoordinator(ctx context.Context, t *Task) {
	if t == nil || t.TimeoutSeconds <= 0 {
		return
	}
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.coordStarted.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1)
	e.deleteMu.RUnlock()
	runTaskRoutine(rt, func(loopCtx context.Context) { e.deadlineCoordinator(loopCtx, t) })
}

// deadlineCoordinator espera hasta el plazo límite absoluto de la tarea y luego ejecuta la secuencia
// de cierre. Reloj de pared absoluto: sigue contando durante las pausas.
func (e *Engine) deadlineCoordinator(ctx context.Context, t *Task) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			return // ya terminó (objetivos cumplidos / failed): no hay nada a lo que aplicar el tiempo límite
		}
		dl := e.taskDeadline(t)
		if dl <= 0 {
			if sleepCtx(ctx, deadlinePollInterval) { // todavía sin registrar (la tarea no se ha ejecutado de verdad)
				return
			}
			continue
		}
		if remaining := time.Until(time.Unix(dl, 0)); remaining > 0 {
			nap := remaining
			if nap > deadlineMaxSleep {
				nap = deadlineMaxSleep
			}
			if sleepCtx(ctx, nap) {
				return
			}
			continue
		}
		e.settleTask(ctx, t)
		return
	}
}

// settleTask ejecuta una vez la secuencia ordenada de cierre (§4, pasos ①–⑥).
func (e *Engine) settleTask(ctx context.Context, t *Task) {
	if !e.markSettling(t.ID) {
		return
	}
	log.Printf("[deadline] task %s llegó al límite de tiempo y entra en la secuencia de cierre", t.ID)

	// ④ Espera el drain de worker/planner en ejecución (cada ejecución entra sola en cierre por su
	// MaxDuration acotado); si pasado grace aún no se vacía → cancel forzado del exec ctx de la tarea (las
	// ramas que reconocen settling lo clasifican correctamente).
	hardStop := time.Now().Add(settleDrainGrace)
	for e.inflightCount(t.ID) > 0 {
		if time.Now().After(hardStop) {
			log.Printf("[deadline] task %s: se agotó el drain (%s); se cancelan de forma forzada las ejecuciones en curso", t.ID, settleDrainGrace)
			e.cancelExec(t.ID, agent.AbortSettleDrainTimeout)
			_ = sleepCtx(ctx, 3*time.Second) // da un poco de tiempo a la rama del worker para guardar en la BD/clasificar
			break
		}
		if sleepCtx(ctx, 500*time.Millisecond) {
			return // apagado completo del motor
		}
	}

	// ⑤ Una ronda final del planner (texto de tiempo límite de la tarea, evaluación final de objetivos,
	// sin producir nuevas intenciones).
	met := e.runFinalPlannerRound(ctx, t)
	if !e.beginTaskOperation(t.ID) {
		return
	}
	defer e.decInflight(t.ID)

	// ⑥ Fija el estado final (con guarda): met → done (completed); si no, timeout. Si la ruta normal ya
	// guardó done, la guarda (SetTaskStatusGuarded) rechaza la sobrescritura y se conserva la semántica de
	// completed.
	status := "timeout"
	if met {
		status = "done"
	}
	won, err := e.m.SetTaskStatusGuarded(t.ID, status)
	switch {
	case err != nil:
		log.Printf("[deadline] task %s: falló al guardar el estado final: %v", t.ID, err)
	case won:
		log.Printf("[deadline] task %s: cierre terminado, estado final=%s", t.ID, status)
	default:
		log.Printf("[deadline] task %s ya estaba en un estado final durante el cierre; se conserva", t.ID)
	}
}

// runFinalPlannerRound dirige exactamente UNA ronda terminal del planner con el texto de planner para
// el tiempo límite de la tarea (evaluación final de objetivos; sin nuevas intenciones). Espera a que
// el LLM esté listo (acotado por ctx) para que una tarea que se puede completar no se juzgue por error
// como timeout.
func (e *Engine) runFinalPlannerRound(ctx context.Context, t *Task) (met bool) {
	if e.IsDeleting(t.ID) {
		return false
	}
	planner, _ := e.snapshotFor(t)
	for planner == nil {
		if sleepCtx(ctx, deadlinePollInterval) {
			return false
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			return false
		}
		if e.IsDeleting(t.ID) {
			return false
		}
		planner, _ = e.snapshotFor(t)
	}
	// ctx independiente (no cuelga de execCancel, para que una pausa/cancel forzado no interrumpa esta
	// última ronda), con Final para inyectar el texto de tiempo límite de la tarea.
	fctx := e.clockCtx(ctx, t, true)
	if !e.beginTaskOperation(t.ID) {
		return false
	}
	defer e.decInflight(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
		Summary: fmt.Sprintf("Cierre por límite de tiempo · evaluación final (ronda %d)", e.nextPlannerRound(t.ID))})
	tTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	e.BeginLLMCall(t.ID)
	met, reason, err := planner.Plan(fctx, tTaskID, e.m.assets, t.Store, t.Goal, t.drainTriggers(), emit)
	e.EndLLMCall(t.ID)
	if err != nil {
		log.Printf("[deadline] task %s: error en la planificación final: %v", t.ID, err)
	} else if met {
		log.Printf("[deadline] task %s: la evaluación final determinó que se cumplió el objetivo: %s", t.ID, reason)
	}
	return met
}
