package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/jackc/pgx/v5/pgconn"
)

// isFKViolation informa si err es una violación de clave foránea de Postgres (SQLSTATE
// 23503), p. ej. insertar una actividad cuyo exploration_id no tiene fila padre.
func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// dropReason clasifica por qué se descartó una escritura de actividad, para poder
// agrupar/analizar el log por causa y no por el texto del error en bruto.
func dropReason(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return "fk_violation(23503, el exploration padre no existe)"
		case "23505":
			return "unique_violation(23505)"
		default:
			return "pg_error(" + pgErr.Code + ")"
		}
	}
	return "write_error"
}

// bumpDrop incrementa y devuelve el conteo acumulado de registros de actividad descartados
// (imposibles de persistir) de una tarea. Aquí compiten las emisiones concurrentes de planner +
// worker, por eso el contador es un atómico dentro de sync.Map. El conteo en el log muestra de un
// vistazo la magnitud de la pérdida, sin obligar a buscar con grep y contar.
func (e *Engine) bumpDrop(taskID string) int64 {
	v, _ := e.dropCnt.LoadOrStore(taskID, new(int64))
	return atomic.AddInt64(v.(*int64), 1)
}

// preview compacta los saltos de línea y recorta s a un fragmento corto, seguro por runas, para
// escribir el log en una línea (evita volcar en el log un summary/detail de varios KB).
func preview(s string, n int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// Un work que cierra con model_error (fallo del provider/API: se agotaron los reintentos transitorios
// de la capa LLM, o el stream se cortó a la mitad después de empezar) no es «se intentó y no se
// terminó» ni un fallo real, sino una inestabilidad externa. Tratarlo por defecto como blocked
// permanente perdería una intención en vano, así que aquí ese estado final se vuelve a ejecutar unas
// cuantas veces, con una espera entre cada una para darle tiempo al provider de recuperarse; si
// durante los reintentos se pausa/termina/cancela, se cede el paso de inmediato a la rama
// correspondiente.
const (
	modelErrorRetries      = 2               // número de reintentos adicionales tras cerrar con model_error
	modelErrorRetryBackoff = 3 * time.Second // espera antes de cada reintento
	workControlWaitTimeout = 30 * time.Second
)

var errWorkControlConflict = errors.New("work control conflict")

// retryableWorkerModelError excluye los errores que ya maneja el enrutador de tareas. En
// particular, un error de cuota después de un stream parcial avanza el cursor de la tarea para la
// siguiente llamada al LLM, pero no debe repetir toda esta intención en el perfil de respaldo.
func retryableWorkerModelError(reason harness.TerminalReason, err error) bool {
	return reason == harness.ReasonModelError && !isTaskLLMRuntimeError(err)
}

// Engine impulsa el bucle de exploración basado en eventos con agentes LLM reales
// (docs §4.3/§4.4): cuando cambia el grafo de activos/exploración (con debounce) despierta al
// planner, que lee la ruta, consulta activos, juzga objetivos y emite intenciones; N agentes work
// concurrentes toman intenciones y las ejecutan. No hay modo de simulación: se requiere un proveedor
// LLM. El planner/worker se puede (re)instalar en tiempo de ejecución (LLM configurado desde la
// interfaz); los bucles siempre corren, pero quedan inactivos hasta que se define un LLM.
type Engine struct {
	plannerRetry time.Duration // primera espera tras una ronda de planificación fallida

	m        *Manager
	debounce time.Duration

	bc *Broadcaster // pub/sub de actividad en vivo (SSE)

	started  sync.Map // taskID -> bool, para que Run sea idempotente por tarea
	lastAct  sync.Map // taskID -> int64 unix, última actividad de planner/worker (latido)
	llmCalls sync.Map // taskID -> *int64, llamadas LLM reales de planner/worker/agente principal
	paused   sync.Map // taskID -> bool, pausada por el usuario (planner + workers inactivos, pero los bucles siguen vivos)
	deleting sync.Map // taskID -> bool, barrera de borrado (sin nuevas escrituras propias de la tarea)
	dropCnt  sync.Map // taskID -> *int64, conteo acumulado de registros de actividad descartados (imposibles de persistir)

	// deleteMu hace atómicos, entre sí, la instalación de la barrera de borrado y el registro de una
	// nueva operación de la tarea. Cuando BeginDelete retorna, todo escritor admitido está reflejado en
	// inflight y todo escritor posterior se rechaza.
	deleteMu sync.RWMutex

	// Cada goroutine de larga duración de la tarea (planner, workers y coordinador de plazo) corre bajo
	// un mismo contexto con alcance de tarea. Un borrado exitoso cancela ese contexto, espera a todas las
	// goroutines y luego libera todas las referencias a nivel de tarea en Engine.
	runtimeMu sync.Mutex
	runtimes  map[string]*taskRuntime

	// contexto de ejecución por tarea: cada planner.Plan / worker.Execute corre bajo él, así que pausar
	// puede CANCELAR una ejecución en curso (no solo saltarse la siguiente). Se recrea al reanudar,
	// porque la cancelación es de un solo uso. Cada cancelación lleva una causa con nombre para que la
	// traza de actividad pueda identificar la ruta de control que la inició.
	execMu     sync.Mutex
	execCancel map[string]context.CancelCauseFunc
	execCtx    map[string]context.Context

	// El control por work permite que el planner mate un worker y que la interfaz pause/cancele una
	// intención sin pausar toda la tarea. El canal done se cierra solo después de que runWorkerStep dejó
	// de escribir y confirmó su estado final.
	workMu sync.Mutex
	work   map[int64]*workExecution

	// steerBox encola las correcciones de rumbo del planner para un work en ejecución (con el id de la
	// intención como clave). El hook PreToolUse del worker lo vacía antes de su siguiente llamada a una
	// herramienta y le entrega el mensaje al modelo (bloqueando esa llamada) para que replantee su plan,
	// sin necesidad de matarlo.
	steerMu  sync.Mutex
	steerBox map[int64][]string

	plannerRound sync.Map // taskID -> int, contador de rondas del planner (para los separadores de ronda de la interfaz)

	// Tiempo límite a nivel de tarea:
	settling     sync.Map // taskID -> bool, la tarea ya entró en la secuencia de cierre (deja de asignar/tomar nuevas intenciones)
	deadline     sync.Map // taskID -> int64 unix, plazo límite absoluto (se registra en la primera ejecución; 0/ausente = sin límite)
	stamped      sync.Map // taskID -> bool, si first_run_at ya se registró (solo una vez en este proceso)
	inflight     sync.Map // taskID -> *int64, conteo de planner.Plan + worker.Execute en ejecución (para el drain)
	coordStarted sync.Map // taskID -> bool, si el coordinador de plazo ya arrancó (evita duplicados en Run/reload)

	// resolve devuelve el planner/worker dedicado de una tarea (lo conecta el servidor como enrutador de
	// tareas autoritativo). nil,nil significa que esta tarea está deliberadamente no disponible (por
	// ejemplo, una cadena de conmutación agotada): no hay respaldo a un par global.
	resolve              func(t *Task) (*agent.Planner, *agent.Worker)
	resolveAuthoritative bool
	// readiness informa si hay un proveedor LLM global configurado: es la señal detrás de
	// Ready()/el indicador llm_configured. Se conecta una vez al arrancar; nil → no está listo.
	readiness func() bool
}

type taskRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type workExecution struct {
	cancel context.CancelCauseFunc
	done   chan error
	action string // acción del usuario: pause | cancel
}

// nextPlannerRound devuelve el siguiente número de ronda del planner de una tarea (empieza en 1).
func (e *Engine) nextPlannerRound(taskID string) int {
	v, _ := e.plannerRound.LoadOrStore(taskID, 0)
	n := v.(int) + 1
	e.plannerRound.Store(taskID, n)
	return n
}

// Pause detiene una tarea: la marca como pausada Y cancela cualquier ejecución en curso de su
// planner/worker (de lo contrario, un worker.Execute largo seguiría hasta terminar).
func (e *Engine) Pause(taskID string, cause error) {
	e.paused.Store(taskID, true)
	e.cancelExec(taskID, cause)
}

// BeginDelete instala una barrera de ejecución antes de eliminar los datos/archivos de la tarea. La
// pausa temporal no es una pausa del usuario. El servidor serializa esta transición con la admisión
// del ciclo de vida y le indica a AbortDelete si la tarea persistida está pausada/en cola cuando
// falla la limpieza.
func (e *Engine) BeginDelete(taskID string) bool {
	e.deleteMu.Lock()
	if _, loaded := e.deleting.LoadOrStore(taskID, true); loaded {
		e.deleteMu.Unlock()
		return false
	}
	e.paused.Store(taskID, true)
	e.deleteMu.Unlock()
	e.cancelExec(taskID, agent.AbortTaskDeleted)
	return true
}

func (e *Engine) AbortDelete(taskID string, keepPaused bool) {
	e.deleteMu.Lock()
	if !e.IsDeleting(taskID) {
		e.deleteMu.Unlock()
		return
	}
	e.deleting.Delete(taskID)
	if !keepPaused {
		e.paused.Delete(taskID)
	}
	e.deleteMu.Unlock()
	if !keepPaused && e.m != nil {
		if t, ok := e.m.Task(taskID); ok {
			t.Notify()
		}
	}
}

func (e *Engine) IsDeleting(taskID string) bool {
	_, ok := e.deleting.Load(taskID)
	return ok
}

// registerTaskRoutines reserva count goroutines en el runtime de la tarea. Quienes llaman retienen
// deleteMu en modo lectura, para que StopTask no genere una carrera entre WaitGroup.Add y Wait.
func (e *Engine) registerTaskRoutines(parent context.Context, taskID string, count int) *taskRuntime {
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	rt := e.runtimes[taskID]
	if rt == nil {
		ctx, cancel := context.WithCancel(parent)
		rt = &taskRuntime{ctx: ctx, cancel: cancel}
		e.runtimes[taskID] = rt
	}
	rt.wg.Add(count)
	return rt
}

func runTaskRoutine(rt *taskRuntime, fn func(context.Context)) {
	go func() {
		defer rt.wg.Done()
		fn(rt.ctx)
	}()
}

// StopTask detiene de forma permanente todas las goroutines de larga duración y elimina todo el
// estado de Engine de una tarea eliminada con éxito. La barrera de borrado sigue instalada hasta que
// termina la limpieza, así que ninguna operación nueva de la tarea puede competir con el desmontaje.
func (e *Engine) StopTask(taskID string) {
	e.deleteMu.Lock()
	e.deleting.Store(taskID, true)
	e.deleteMu.Unlock()

	e.cancelExec(taskID, agent.AbortTaskDeleted)
	e.runtimeMu.Lock()
	rt := e.runtimes[taskID]
	if rt != nil {
		rt.cancel()
	}
	e.runtimeMu.Unlock()
	if rt != nil {
		rt.wg.Wait()
	}

	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(agent.AbortTaskDeleted)
	}
	delete(e.execCancel, taskID)
	delete(e.execCtx, taskID)
	e.execMu.Unlock()

	e.runtimeMu.Lock()
	if e.runtimes[taskID] == rt {
		delete(e.runtimes, taskID)
	}
	e.runtimeMu.Unlock()

	e.started.Delete(taskID)
	e.lastAct.Delete(taskID)
	e.llmCalls.Delete(taskID)
	e.paused.Delete(taskID)
	e.dropCnt.Delete(taskID)
	e.plannerRound.Delete(taskID)
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.inflight.Delete(taskID)
	e.coordStarted.Delete(taskID)
	e.deleteMu.Lock()
	e.deleting.Delete(taskID)
	e.deleteMu.Unlock()
}

// cancelExec cancela el contexto de ejecución actual de una tarea (cualquier planner.Plan /
// worker.Execute en curso), si existe. Lo comparten Pause y el drain forzado de última instancia de
// la secuencia de cierre.
func (e *Engine) cancelExec(taskID string, cause error) {
	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(cause)
	}
	e.execMu.Unlock()
}

// Resume quita la pausa de una tarea y propicia una nueva ronda de planificación. La siguiente
// ejecución de la tarea recibe un contexto nuevo (sin cancelar).
func (e *Engine) Resume(t *Task) {
	// BeginDelete es dueño de la barrera de pausa una vez que empieza el borrado. Un resume concurrente
	// nunca debe quitarla y dejar que un planner/worker vuelva a entrar mientras la limpieza espera a
	// que se vacíen las operaciones de la tarea.
	if t == nil {
		return
	}
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(t.ID) {
		return
	}
	e.paused.Delete(t.ID)
	t.Notify()
}

// execContextFor devuelve un contexto vivo por tarea derivado de parent, y lo recrea si una
// pausa anterior lo canceló.
func (e *Engine) execContextFor(parent context.Context, taskID string) context.Context {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	if e.IsPaused(taskID) {
		// nunca entregar un contexto vivo mientras está en pausa (protege de la carrera claim→Execute)
		c, cancel := context.WithCancelCause(parent)
		cancel(agent.AbortPausedRaceGuard)
		return c
	}
	if c := e.execCtx[taskID]; c != nil && c.Err() == nil {
		return c
	}
	c, cancel := context.WithCancelCause(parent)
	e.execCtx[taskID] = c
	e.execCancel[taskID] = cancel
	return c
}

// IsPaused informa si el usuario pausó una tarea.
func (e *Engine) IsPaused(taskID string) bool {
	v, ok := e.paused.Load(taskID)
	return ok && v.(bool)
}

// Started informa si los bucles del motor están en ejecución para una tarea.
func (e *Engine) Started(taskID string) bool {
	_, ok := e.started.Load(taskID)
	return ok
}

// LastActivity devuelve la hora unix de la última actividad de planner/worker de una
// tarea (0 si todavía no hay ninguna).
func (e *Engine) LastActivity(taskID string) int64 {
	if v, ok := e.lastAct.Load(taskID); ok {
		return v.(int64)
	}
	return 0
}

// BeginLLMCall/EndLLMCall contabilizan las llamadas reales al proveedor por separado del contador de
// operaciones de tarea del planificador. Una tarea puede tener bucles vivos mientras todos esperan
// un disparador; ese estado debe seguir viéndose inactivo en la interfaz.
func (e *Engine) BeginLLMCall(taskID string) {
	v, _ := e.llmCalls.LoadOrStore(taskID, new(int64))
	atomic.AddInt64(v.(*int64), 1)
}

func (e *Engine) EndLLMCall(taskID string) {
	if v, ok := e.llmCalls.Load(taskID); ok {
		p := v.(*int64)
		if atomic.AddInt64(p, -1) <= 0 {
			atomic.StoreInt64(p, 0)
		}
	}
}

func (e *Engine) ActiveLLMCalls(taskID string) int64 {
	if v, ok := e.llmCalls.Load(taskID); ok {
		return atomic.LoadInt64(v.(*int64))
	}
	return 0
}

func (e *Engine) touch(taskID string) { e.lastAct.Store(taskID, time.Now().Unix()) }

func NewEngine(m *Manager) *Engine {
	return &Engine{m: m, plannerRetry: plannerRetryBase, debounce: 800 * time.Millisecond, bc: NewBroadcaster(),
		execCancel: map[string]context.CancelCauseFunc{}, execCtx: map[string]context.Context{},
		work: map[int64]*workExecution{}, steerBox: map[int64][]string{},
		runtimes: map[string]*taskRuntime{}}
}

// registerWork registra la función de cancelación del work que está ejecutando intentID.
func (e *Engine) registerWork(intentID int64, cancel context.CancelCauseFunc) {
	e.workMu.Lock()
	e.work[intentID] = &workExecution{cancel: cancel, done: make(chan error, 1)}
	e.workMu.Unlock()
}

// detachWork quita el identificador de control vivo cuando Execute ya retornó. Se debe llamar a
// complete después de escribir el estado final de la intención, para que un manejador de cancelación
// en espera pueda eliminar con seguridad la salida del worker en la pizarra, sin competir con una
// escritura tardía.
func (e *Engine) detachWork(intentID int64) (action string, complete func(error)) {
	e.workMu.Lock()
	run := e.work[intentID]
	if run != nil {
		delete(e.work, intentID)
		action = run.action
		run.cancel(agent.AbortWorkFinished) // libera recursos (no hace nada si ya se canceló)
	}
	e.workMu.Unlock()
	e.steerMu.Lock()
	delete(e.steerBox, intentID) // descarta las correcciones de rumbo sin entregar de un work terminado
	e.steerMu.Unlock()
	if run == nil {
		return action, func(error) {}
	}
	return action, func(err error) { run.done <- err }
}

// ControlWork solicita una pausa o cancelación visible para el usuario y espera hasta que el worker
// dejó de escribir por completo. La limpieza de la cancelación la hace el manejador de la API cuando
// esto retorna; el estado de pausa lo confirma el propio runWorkerStep.
func (e *Engine) ControlWork(ctx context.Context, intentID int64, action string) error {
	if action != "pause" && action != "cancel" {
		return fmt.Errorf("unsupported work action %q", action)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.workMu.Lock()
	run := e.work[intentID]
	if run == nil {
		e.workMu.Unlock()
		return fmt.Errorf("%w: la intención %d no tiene un work en ejecución (puede que haya terminado o que nadie la haya tomado)", errWorkControlConflict, intentID)
	}
	if run.action != "" {
		e.workMu.Unlock()
		return fmt.Errorf("%w: la intención %d está ejecutando la operación %s", errWorkControlConflict, intentID, run.action)
	}
	run.action = action
	done := run.done
	cause := error(agent.AbortWorkPausedByUser)
	if action == "cancel" {
		cause = agent.AbortWorkCancelledByUser
	}
	run.cancel(cause)
	e.workMu.Unlock()

	timer := time.NewTimer(workControlWaitTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf("esperando el cierre de la intención %d (%s): %w", intentID, action, ctx.Err())
	case <-timer.C:
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf("esperando el cierre de la intención %d (%s): %w", intentID, action, context.DeadlineExceeded)
	}
}

// releaseWorkControl suelta solo la reserva de quien llama cuando se cancela su espera. El contexto
// del work sigue cancelado; runWorkerStep reconoce la causa de cancelación con nombre y deja la
// intención en el estado recuperable paused, aunque quien hizo la llamada HTTP ya no esté.
func (e *Engine) releaseWorkControl(intentID int64, run *workExecution, action string) {
	e.workMu.Lock()
	if current := e.work[intentID]; current == run && current.action == action {
		current.action = ""
	}
	e.workMu.Unlock()
}

func transitionIntentState(store *db.ExplorationStore, intentID int64, expected, state string) error {
	changed, err := store.CompareAndSetIntentState(intentID, expected, state)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: la intención %d ya no está en estado %s", db.ErrIntentStateConflict, intentID, expected)
	}
	return nil
}

// SteerWork encola una corrección de rumbo a mitad de la ejecución para el work que ejecuta intentID
// (la herramienta steer_work del planner). El worker la entrega antes de su siguiente llamada a una
// herramienta y replantea su plan, sin matarlo. Da error si ningún work está ejecutando esa
// intención en ese momento.
func (e *Engine) SteerWork(intentID int64, msg string) error {
	if strings.TrimSpace(msg) == "" {
		return fmt.Errorf("El mensaje de corrección no puede estar vacío")
	}
	e.workMu.Lock()
	running := e.work[intentID] != nil
	e.workMu.Unlock()
	if !running {
		return fmt.Errorf("La intención %d no tiene un work en ejecución (puede que haya terminado o que nadie la haya tomado)", intentID)
	}
	e.steerMu.Lock()
	e.steerBox[intentID] = append(e.steerBox[intentID], msg)
	e.steerMu.Unlock()
	return nil
}

// drainSteer saca el mensaje de corrección en cola más antiguo de intentID (FIFO), si hay alguno.
func (e *Engine) drainSteer(intentID int64) (string, bool) {
	e.steerMu.Lock()
	defer e.steerMu.Unlock()
	q := e.steerBox[intentID]
	if len(q) == 0 {
		return "", false
	}
	msg := q[0]
	if len(q) == 1 {
		delete(e.steerBox, intentID)
	} else {
		e.steerBox[intentID] = q[1:]
	}
	return msg, true
}

// steerHooks envuelve el ejecutor de hooks del guard para que el planner pueda corregir el rumbo de
// un work en ejecución: antes de cada llamada a una herramienta saca una corrección en cola (si hay)
// y bloquea la llamada, devolviéndole el mensaje al modelo, que replantea su siguiente paso en vez de
// ejecutar la herramienta. Sin mensaje en cola → el guard se comporta exactamente como antes.
// También se encarga de continuar los «turnos en vacío»; ver Stop.
type steerHooks struct {
	inner harness.HookRunner
	drain func() (string, bool)
	// nudges es el número de continuaciones por turno en vacío ya inyectadas en esta intención, con tope
	// limit. Es un puntero: harness guarda una copia por valor de steerHooks, y el conteo debe ser el
	// mismo para todas.
	nudges *atomic.Int64
	// limit es el tope de continuaciones por turno en vacío; Engine.emptyTurnNudgeLimit() lo obtiene del
	// «número de reintentos por respuesta vacía». <=0 = no intervenir (el usuario desactivó esta capa de
	// forma explícita).
	limit int
	// label tiene la forma "worker-1 · #42"; solo se usa en los logs.
	label string
}

// Valor por defecto del número de continuaciones por turno en vacío (solo hay razonamiento, sin texto
// ni llamadas a herramientas). Coincide con el valor integrado de los reintentos por respuesta vacía
// del SDK (emptyResponseRetries en norma/llm/openai.go): ambas capas comparten el mismo ajuste, así
// que su comportamiento sin configurar también debe coincidir. Cómo se resuelve: ver
// Engine.emptyTurnNudgeLimit.
//
// Ojo: este número es «el total de una intención», no «cuántas veces seguidas». El propio
// stopHookActive de harness ya limita a un solo empujón los turnos en vacío consecutivos: si la ronda
// que sigue al empujón vuelve a quedar en vacío, el hook Stop no se llama otra vez y la ejecución
// termina ahí; la cuota solo se renueva cuando de verdad hubo un turno con herramientas
// (norma/harness/query.go:534). Así que esta barrera frena ciclos patológicos como «herramienta →
// vacío → empujón → herramienta → vacío», para que no agoten el presupuesto de la intención.
const defaultEmptyTurnNudges = 2

// emptyTurnNudge es la instrucción de continuación que se inyecta en un turno en vacío.
//
// Para harness, un turno así es un final natural (stop_reason=end_turn y sin tool_use), y no aplica
// ninguna de las cinco capas de reintento del LLM: no es un error, es que el modelo «terminó de
// pensar pero no actuó». El reintento por respuesta vacía del SDK tampoco llega: decide si está vacía
// según «si hizo yield de algún evento», y los incrementos de razonamiento ya son eventos
// (SEThinkingDelta en norma/llm/openai.go), así que thinking-only no cuenta como vacío. Además, esa
// capa reenvía todo el prompt tal cual; para un turno en vacío causado por la forma del contexto,
// reenviarlo solo haría que el modelo lo piense otra vez. Aquí, en cambio, se agrega una instrucción
// para que continúe con el razonamiento ya producido: solo si cambia la entrada hay razón para
// esperar un comportamiento distinto.
const emptyTurnNudge = "[Aviso de turno vacío] En el turno anterior solo produjiste razonamiento: no diste una respuesta en texto ni llamaste a ninguna herramienta, " +
	"así que el turno no produjo nada. Ejecuta directamente el siguiente paso que ya habías pensado: llama a una herramienta o escribe la conclusión. No repitas el razonamiento."

// isThinkingOnlyTurn informa si el último turno del asistente no produjo ni texto ni una
// llamada a herramienta, es decir, si el modelo gastó toda la ronda razonando.
func isThinkingOnlyTurn(messages []llm.Message) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != llm.RoleAssistant {
			continue
		}
		return strings.TrimSpace(m.Text()) == "" && len(m.ToolUses()) == 0
	}
	return false
}

func (h steerHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	if msg, ok := h.drain(); ok {
		return true, "[Corrección en vivo del planificador] " + msg +
			"\n(Es una indicación inmediata del planificador para esta intención; esta llamada a herramienta no se ejecutó: ajusta el siguiente paso. Si contradice lo que ibas a hacer, prevalece esta indicación.)", nil
	}
	if h.inner != nil {
		return h.inner.PreToolUse(ctx, name, input)
	}
	return false, "", nil
}

func (h steerHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

// Stop agrega a la semántica original del guard una capa de continuación para los «turnos en vacío»:
// cuando el modelo solo emitió razonamiento, sin texto ni llamadas a herramientas, harness lo toma
// como un final natural y cierra con un summary vacío (ReasonCompleted + asst.Text() en query.go), y
// una intención que aún no estaba terminada se corta a medio camino. En ese caso se inyecta una
// instrucción de continuación para que el modelo siga adelante con el razonamiento que ya tiene.
func (h steerHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	var (
		prevent  bool
		blocking []string
		msg      string
	)
	if h.inner != nil {
		prevent, blocking, msg = h.inner.Stop(ctx, messages)
	}
	// inner ya decidió detenerse por completo, o ya va a inyectar su propio mensaje de continuación → se
	// respeta y no se suma otro. limit<=0 = el usuario configuró «número de reintentos por respuesta
	// vacía» en -1, es decir, desactivó esta capa de forma explícita.
	if prevent || len(blocking) > 0 || h.nudges == nil || h.limit <= 0 || !isThinkingOnlyTurn(messages) {
		return prevent, blocking, msg
	}
	n := h.nudges.Add(1)
	if n > int64(h.limit) {
		log.Printf("[work %s] turnos vacíos (solo razonamiento, sin texto ni herramientas): se alcanzó el límite de continuaciones %d; se permite el cierre", h.label, h.limit)
		return prevent, blocking, msg
	}
	log.Printf("[work %s] turno vacío (solo razonamiento, sin texto ni herramientas): se inyecta la orden de continuar (%d/%d)", h.label, n, h.limit)
	return false, []string{emptyTurnNudge}, ""
}

// KillWork cancela el work en curso que ejecuta intentID (herramienta kill_work del planner).
// La sesión agent-core del work respeta la cancelación de ctx y aborta enseguida.
func (e *Engine) KillWork(intentID int64) error {
	e.workMu.Lock()
	run := e.work[intentID]
	e.workMu.Unlock()
	if run == nil {
		return fmt.Errorf("La intención %d no tiene un work en ejecución (puede que haya terminado o que nadie la haya tomado)", intentID)
	}
	run.cancel(agent.AbortKilledByPlanner)
	return nil
}

// Broadcaster expone el pub/sub de actividad en vivo del motor (lo usa el manejador SSE).
func (e *Engine) Broadcaster() *Broadcaster { return e.bc }

// emitActivity persiste un paso capturado Y lo distribuye a los suscriptores en vivo desde un solo
// punto, para que el almacenamiento y el stream SSE nunca diverjan.
func (e *Engine) emitActivity(t *Task, r db.Activity) db.Activity {
	id, err := e.appendActivity(t, r)
	if err != nil {
		// YA NO ES SILENCIOSO: descartar un registro rompe la correspondencia comando↔resultado en la traza:
		// un tool_use cuyo tool_result se perdió aparece «En ejecución» para siempre, y un registro
		// 'result'/'round' perdido deja la sesión sin resumen («Sin resumen»). Todo lo necesario para
		// analizar la causa raíz va en UNA línea de nivel error: clase del motivo, vista previa del summary,
		// conteo acumulado de descartes de esta tarea y, en el caso de FK, una comprobación en vivo de POR QUÉ
		// la exploración padre no es accesible.
		n := e.bumpDrop(t.ID)
		diag := ""
		// En un fallo por el padre de la FK (23503), consulta la BD en vivo para que el log registre POR QUÉ
		// la exploración no es accesible (la fila ya no existe / expID incorrecto) y no solo que no lo es.
		if isFKViolation(err) {
			storeID := t.Store.ID()
			if exists, refs, maxID, dErr := e.m.pg.ExplorationDiag(storeID); dErr != nil {
				diag = fmt.Sprintf(" | falló la consulta de diagnóstico FK (store.expID=%d task.ExpID=%d): %v", storeID, t.ExpID, dErr)
			} else {
				diag = fmt.Sprintf(" | diagnóstico FK: store.expID=%d task.ExpID=%d exploration existe=%v tareas que lo referencian=%d MAX(exploration.id)=%d",
					storeID, t.ExpID, exists, refs, maxID)
			}
		}
		log.Printf("[activity] task %s: se descartó un registro de actividad (n.º %d acumulado en la tarea) worker=%s kind=%s tool=%s tuid=%s reason=%s summary=%q: %v%s",
			t.ID, n, r.Worker, r.Kind, r.Tool, r.ToolUseID, dropReason(err), preview(r.Summary, 80), err, diag)
		e.touch(t.ID)
		return r
	}
	r.ID = id
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	e.bc.Publish(t.ID, r)
	e.touch(t.ID)
	return r
}

// appendActivity persiste una fila de actividad y reintenta brevemente si falla la escritura.
// Las inserciones concurrentes de planner + worker en el registro de actividad de la misma
// exploración fallan de vez en cuando; un par de reintentos rápidos recupera la mayoría. Lo más
// importante: ahora cada fallo se REGISTRA en el log (antes lo ocultaba un `if err == nil`), así que
// por fin se ve el error de fondo de la BD para poder diagnosticarlo.
func (e *Engine) appendActivity(t *Task, r db.Activity) (int64, error) {
	var id int64
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		if id, err = t.Store.AppendActivity(r); err == nil {
			if attempt > 1 {
				log.Printf("[activity] task %s: la escritura funcionó en el reintento %d (worker=%s kind=%s tool=%s)",
					t.ID, attempt, r.Worker, r.Kind, r.Tool)
			}
			return id, nil
		}
		log.Printf("[activity] task %s: falló la escritura (intento %d/3, worker=%s kind=%s tool=%s expID=%d): %v",
			t.ID, attempt, r.Worker, r.Kind, r.Tool, t.Store.ID(), err)
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
	}
	return 0, err
}

// SetReadiness conecta el predicado global «hay un proveedor LLM configurado» (lo leen
// Ready() / el indicador llm_configured). Se llama una vez al arrancar.
func (e *Engine) SetReadiness(fn func() bool) { e.readiness = fn }

// SetAgentResolver instala un resolver de planner/worker por tarea (lo conecta el servidor). Se llama
// una vez al arrancar, antes de que corra cualquier bucle de tarea, así que las lecturas no necesitan
// lock.
func (e *Engine) SetAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = false
}

// SetAuthoritativeAgentResolver instala un resolver cuyo resultado nil no debe recurrir al proveedor
// global. Las cadenas de conmutación a nivel de tarea lo usan para que una cadena totalmente agotada
// no pueda saltarse en silencio el límite que tiene configurado.
func (e *Engine) SetAuthoritativeAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = true
}

// snapshotFor devuelve el planner/worker con el que debe correr una tarea, según el resolver del
// enrutador de tareas. nil,nil significa que la tarea está deliberadamente no disponible (p. ej. una
// cadena de conmutación agotada); no hay respaldo a un par global.
func (e *Engine) snapshotFor(t *Task) (*agent.Planner, *agent.Worker) {
	if e.resolve != nil {
		p, w := e.resolve(t)
		if (p != nil && w != nil) || e.resolveAuthoritative {
			return p, w
		}
	}
	return nil, nil
}

// Ready informa si hay un proveedor LLM global configurado (mediante el predicado readiness
// conectado al arrancar).
func (e *Engine) Ready() bool {
	return e.readiness != nil && e.readiness()
}

// ReadyFor informa si una tarea concreta puede resolver un par planner/worker. Una cadena explícita
// de perfiles de la tarea puede ser ejecutable aunque no haya un proveedor global por defecto
// configurado, así que el estado de la tarea no debe depender solo de Ready.
func (e *Engine) ReadyFor(t *Task) bool {
	p, w := e.snapshotFor(t)
	return p != nil && w != nil
}

// Run inicia el bucle del planner + N bucles de worker de una tarea. Los bucles siempre corren, pero
// no hacen nada hasta que se configura un LLM (así, una tarea creada mientras está inactivo arranca
// automáticamente cuando se define el LLM desde la interfaz).
func (e *Engine) Run(ctx context.Context, t *Task) {
	workers := e.m.Workers()
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.started.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		t.Notify() // ya está en ejecución: solo propicia una ronda de planificación
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1+workers)
	e.deleteMu.RUnlock()
	e.touch(t.ID)
	runTaskRoutine(rt, func(loopCtx context.Context) { e.plannerLoop(loopCtx, t) })
	for i := 0; i < workers; i++ {
		name := fmt.Sprintf("work#%d", i+1)
		runTaskRoutine(rt, func(loopCtx context.Context) { e.workerLoop(loopCtx, t, name) })
	}
	e.startDeadlineCoordinator(ctx, t) // temporizador del tiempo límite de la tarea (solo con timeout>0; sin duplicados)
	// Se lanza la primera ronda de planificación solo si «no hay ninguna intención activa (open+running)».
	// En tareas con intención semilla, esta ya está en open, o un worker recién iniciado arriba se adelantó
	// con claim y la dejó en running: ambos casos cuentan como «hay trabajo», así que se omite la primera
	// ronda del planner, el worker toma directamente la intención semilla y empieza, y al terminar
	// NotifyDone/el latido despiertan al planner.
	// ⚠️ No se puede usar Frontier (solo cuenta open): la toma del worker (open→running) compite con esta
	// comprobación y lanzaría la ronda por error. En la recuperación automática tras un reinicio también
	// puede que solo queden intenciones running, e igualmente se debe omitir.
	if has, _ := t.Store.HasActiveIntent(); !has {
		t.Notify() // lanza la primera ronda de planificación (se atiende cuando el LLM está listo)
	}
}

// plannerHeartbeatInterval obtiene el intervalo de latido del planner de la tarea. db.CreateTask ya lo
// normaliza (todo lo menor que 600 sube a 600); aquí se vuelve a asegurar el mínimo, por si hay
// valores anómalos en memoria.
func plannerHeartbeatInterval(t *Task) time.Duration {
	sec := t.PlanHeartbeatSeconds
	if sec < db.MinPlanHeartbeatSeconds { // mínimo = valor por defecto = 600 (10 min)
		sec = db.MinPlanHeartbeatSeconds
	}
	return time.Duration(sec) * time.Second
}

// resetPlannerTimer rearma de forma segura un Timer que quizá ya se disparó (patrón estándar Stop→drain→Reset).
func resetPlannerTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

// Espera progresiva entre rondas de planificación después de una fallida (proveedor caído, límite de
// velocidad…). Cada motor copia plannerRetryBase al construirse.
var plannerRetryBase = 15 * time.Second

const plannerRetryMax = 5 * time.Minute

// plannerRetryDelay es la espera tras el n-ésimo fallo consecutivo (n ≥ 1),
// a partir de base.
func plannerRetryDelay(base time.Duration, n int) time.Duration {
	d := base
	for ; n > 1 && d < plannerRetryMax; n-- {
		d *= 2
	}
	return min(d, plannerRetryMax)
}

func (e *Engine) plannerLoop(ctx context.Context, t *Task) {
	interval := plannerHeartbeatInterval(t)
	failures := 0  // rondas consecutivas que terminaron en error
	retry := false // el último despertar terminó en error: se vuelve antes del latido
	// El temporizador de latido se arma al entrar al loop = cuenta desde el start de la tarea: incluso en
	// una tarea seed que omite la primera ronda del planner (en Run, con frontier no vacía no se lanza la
	// primera ronda) y que se queda bloqueada aquí, el latido dispara la primera ronda de planificación en
	// «start de la tarea + interval». Después, cada despertar (por evento/latido) lo rearma = tiempo
	// transcurrido desde el último disparo de cualquier planificación.
	heartbeat := time.NewTimer(interval)
	defer heartbeat.Stop()

	// runRound ejecuta una ronda de planificación (incluye la fusión por debounce + los guards). src solo
	// se usa en el log para distinguir el origen del disparo.
	runRound := func(src string) {
		retry = false
		// debounce: agrupa una ráfaga de cambios en una sola ronda de planificación
		timer := time.NewTimer(e.debounce)
	drain:
		for {
			select {
			case <-t.notify:
			case <-timer.C:
				break drain
			}
		}
		planner, _ := e.snapshotFor(t)
		if planner == nil {
			return // inactivo hasta que se configure un LLM
		}
		if e.IsPaused(t.ID) {
			return // pausada por el usuario: no planificar
		}
		if e.IsDeleting(t.ID) {
			return
		}
		// tarea en estado final (todos los objetivos cumplidos → done, o failed): la ejecución terminó. Un
		// resume/aviso, p. ej. la reanudación automática de la tarea activa al reiniciar, NO debe volver a
		// planificar (gastaría una ronda de LLM y volvería a confirmar un resultado ya resuelto).
		if isTerminalStatus(t.lifecycleSnapshot().Status) {
			return
		}
		// La tarea está en cierre por su tiempo límite: se descartan los despertares normales; ni la escritura
		// de cierre del worker ni el Notify de Resume vuelven a disparar una ronda de planificación normal. La
		// ronda final la dirige directamente el coordinador (settleTask) y no pasa por aquí.
		if e.isSettling(t.ID) {
			return
		}
		// Rama goalless (envío manual directo): cuando la tarea ya no tiene objetivos open, el planner no
		// corre; si corriera, volvería a juzgar met→cancelExec y mataría la intención que el usuario envió
		// directamente mediante el agente principal. La finalización la decide frontier: si quedan intenciones
		// open/running → sigue en running y espera en silencio; si ya se agotaron todas → pasa a done.
		// Todo este bloque es Go puro: no dispara ninguna llamada al LLM ni escribe el marker de ronda de
		// planificación.
		if open, err := t.Store.HasOpenGoal(); err == nil && !open {
			t.drainTriggers() // descarta los disparos done/finding acumulados, para no crecer sin límite en una sesión goalless larga
			if active, err := t.Store.HasActiveIntent(); err == nil && !active {
				// frontier vacía y sin intenciones en ejecución → cierre. Se usa la versión Guarded para hacer CAS y
				// no pisar transiciones de estado concurrentes de pause/delete/cierre por tiempo límite.
				if won, err := e.m.SetTaskStatusGuarded(t.ID, "done"); err != nil {
					log.Printf("[goalless] task %s: falló el cierre al guardar done: %v", t.ID, err)
				} else if won {
					e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
						Summary: "Se cumplieron todos los objetivos y terminaron las intenciones enviadas directamente; la tarea finalizó"})
				}
			}
			return // la rama goalless nunca entra en planner.Plan
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		defer e.decInflight(t.ID)
		e.stampFirstRun(t) // primera planificación real → registra first_run_at + calcula deadline (solo tareas con timeout)
		e.touch(t.ID)
		emit := func(r db.Activity) { e.emitActivity(t, r) }
		ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false) // Pause lo puede cancelar; lleva el deadline de la tarea
		if ectx.Err() != nil || e.IsDeleting(t.ID) {
			return
		}
		log.Printf("[planner] task %s planificando… (activado por %s)", t.ID, src)
		// marcador de ronda: cada Plan() es una ronda del planner; se emite un límite para que la
		// interfaz pueda separar las rondas en la transcripción (kind='round').
		e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
			Summary: fmt.Sprintf("Ronda de planificación %d", e.nextPlannerRound(t.ID))})
		// qué disparó esta ronda (worker terminado / hallazgo; pueden ser varios, porque el debounce
		// agrupa una ráfaga; vacío en despertares por tiempo/latido).
		triggers := t.drainTriggers()
		taskIDInt, _ := strconv.ParseInt(t.ID, 10, 64)
		e.BeginLLMCall(t.ID)
		met, reason, err := planner.Plan(ectx, taskIDInt, e.m.assets, t.Store, t.Goal, triggers, emit)
		e.EndLLMCall(t.ID)
		if !met && (err != nil || ectx.Err() != nil) {
			// La ronda no se completó, así que nadie atendió estos cambios: se conservan para la siguiente
			// (el reintento de abajo, o el despertar después de un resume).
			t.requeueTriggers(triggers)
		}
		if err == nil {
			failures = 0
		}
		switch {
		case err != nil && ectx.Err() == nil:
			failures++
			retry = true
			log.Printf("[planner] task %s: error de planificación (se reintenta en %s): %v", t.ID, min(plannerRetryDelay(e.plannerRetry, failures), interval), err)
		case met:
			log.Printf("[planner] task %s: objetivo cumplido: %s", t.ID, reason)
			// Todos los objetivos cumplidos → se persiste el estado de la tarea como done (el DTO del frontend
			// da prioridad a mostrar ese estado final).
			if err := e.m.SetTaskStatus(t.ID, "done"); err != nil {
				log.Printf("[planner] task %s: falló al guardar la marca de finalización: %v", t.ID, err)
			}
			// La tarea ya se juzgó completa → se cancelan de inmediato los workers en ejecución: el resultado de
			// la intención que tienen entre manos ya no tiene sentido. En la siguiente vuelta, el bucle del worker
			// choca con la compuerta de estado final y no toma nuevas intenciones; las que se cancelan aquí van por
			// la rama «la tarea ya terminó» de abajo y se clasifican como stopped (no blocked).
			e.cancelExec(t.ID, agent.AbortGoalMet)
		default:
			log.Printf("[planner] task %s: planificación terminada", t.ID)
		}
		e.touch(t.ID)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.notify:
			runRound("edge") // worker terminado / finding / kill / resume / primera ronda de seed
		case <-heartbeat.C:
			// Respaldo periódico: salida ante interbloqueos + despertar para supervisar workers en curso
			// (steer/kill) + revisión periódica.
			if retry {
				runRound("retry")
			} else {
				runRound("heartbeat")
			}
		}
		// Tras cada despertar (por evento o latido) se rearma el latido: cualquier disparo de planificación
		// reinicia la cuenta de este periodo de inactividad.
		// Tras una ronda fallida se vuelve antes, con espera creciente.
		next := interval
		if retry {
			next = min(plannerRetryDelay(e.plannerRetry, failures), interval)
		}
		resetPlannerTimer(heartbeat, next)
	}
}

func (e *Engine) workerLoop(ctx context.Context, t *Task, name string) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, worker := e.snapshotFor(t)
		if worker == nil {
			if sleepCtx(ctx, 1500*time.Millisecond) {
				return
			}
			continue
		}
		if e.IsPaused(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // pausada por el usuario: no tomar ni ejecutar intenciones
		}
		if e.IsDeleting(t.ID) {
			return
		}
		if e.isSettling(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // tarea en cierre por tiempo límite: no toma nuevas intenciones (las que corren cierran solas; el coordinador espera su drain)
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // tarea ya en estado final (done/failed/timeout): deja de tomar intenciones pendientes, para no recorrer frontier en vano tras terminar
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		claimed := e.runWorkerStep(ctx, t, name, worker)
		e.decInflight(t.ID)
		if !claimed && sleepCtx(ctx, 800*time.Millisecond) {
			return
		}
	}
}

// runWorkerStep toma una intención de la frontera y la resuelve por completo mediante runIntent.
// Devuelve false cuando no había nada que tomar. El bucle de workers del pool es el único que lo
// llama.
func (e *Engine) runWorkerStep(ctx context.Context, t *Task, name string, worker *agent.Worker) bool {
	intent := e.claimNext(t, name)
	if intent == nil {
		return false
	}
	log.Printf("[worker %s] task %s tomó la intención #%d", name, t.ID, intent.ID)
	return e.runIntent(ctx, t, name, worker, intent, "", "")
}

// runIntent ejecuta y resuelve por completo una intención ya tomada (state=running). La llaman tanto
// el bucle de workers del pool (mediante runWorkerStep) como el manejador de mensajes humanos
// (mediante runDetachedIntent, una goroutine dedicada fuera del pool de workers), así que la lógica de
// ejecución/reintento/escritura de estado está en un solo lugar. Un message no vacío se inyecta como
// entrada de este turno a través de ExecuteWithMessage; requestID es la clave del marcador de la
// transcripción que evita inyectarlo de nuevo en los reintentos por model_error. Quien llama ya debe
// tener una admisión de operación de tarea para toda la secuencia, de modo que un borrado no pueda
// observar inactividad entre el retorno del LLM y las escrituras finales en la BD.
func (e *Engine) runIntent(ctx context.Context, t *Task, name string, worker *agent.Worker, intent *db.Node, requestID, message string) bool {
	hasChatMessage := message != ""
	e.stampFirstRun(t) // primera ejecución real → registra first_run_at + calcula deadline (solo tareas con timeout)
	e.touch(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false) // Pause lo puede cancelar; lleva el deadline de la tarea
	if ectx.Err() != nil || e.IsDeleting(t.ID) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s intención #%d: falló la reversión después de tomarla: %v", name, t.ID, intent.ID, err)
		}
		return true
	}
	// contexto hijo por work, para que kill_work del planner pueda detener solo este work.
	workCtx, workCancel := context.WithCancelCause(ectx)
	e.registerWork(intent.ID, workCancel)
	// envuelve los hooks del guard para que steer_work pueda inyectar una corrección de rumbo a mitad de
	// la ejecución para ESTA intención (se entrega antes de la siguiente llamada del worker a una
	// herramienta).
	iid := intent.ID
	taskEmit := func(a db.Activity) {
		nid := iid
		a.NodeID, a.Worker = &nid, name
		emit(a)
	}
	label := fmt.Sprintf("%s · #%d", name, iid)
	workCtx = intercept.WithTaskContext(workCtx, t.ID, label, taskEmit)
	// nudges se crea a propósito fuera del bucle de reejecución por model_error: el tope de continuaciones
	// por turno en vacío es el total de «esta intención», y una reejecución no debe poner la cuota en cero.
	hooks := steerHooks{
		inner:  t.Guard.Hooks(),
		drain:  func() (string, bool) { return e.drainSteer(iid) },
		nudges: &atomic.Int64{},
		limit:  e.emptyTurnNudgeLimit(),
		label:  label,
	}
	wTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	e.BeginLLMCall(t.ID)
	var reason harness.TerminalReason
	var wrote agent.WriteCounts
	var err error
	if hasChatMessage {
		reason, wrote, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message)
	} else {
		reason, wrote, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding)
	}
	e.EndLLMCall(t.ID)
	// Cierre con model_error → se vuelve a ejecutar unas cuantas veces más (reintentando tras una espera).
	// Solo se reintenta si la intención sigue perteneciendo a este work y la tarea no está
	// pausada/terminada/cancelada NI ha entrado en cierre; si no, se cede el paso a la rama
	// correspondiente (durante el cierre no se reintenta, para que la espera no le quite tiempo a la
	// ventana de cierre ordenado de los demás workers).
	maxRetries, retryBackoff := e.modelErrorRetryPolicy()
	for attempt := 1; attempt <= maxRetries &&
		retryableWorkerModelError(reason, err) &&
		workCtx.Err() == nil && ectx.Err() == nil && !e.IsPaused(t.ID) && !e.isSettling(t.ID); attempt++ {
		log.Printf("[worker %s] task %s intención #%d terminó con model_error; reintento en %v (%d/%d)",
			name, t.ID, intent.ID, retryBackoff, attempt, maxRetries)
		if sleepCtx(workCtx, retryBackoff) {
			break // cancelado durante la espera (terminación/pausa) → lo maneja la rama de abajo
		}
		e.BeginLLMCall(t.ID)
		if hasChatMessage {
			reason, wrote, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message)
		} else {
			reason, wrote, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding)
		}
		e.EndLLMCall(t.ID)
	}
	// Captura el estado de kill antes de que detachWork cancele workCtx. kill = se canceló el ctx de este
	// work (kill_work del planner) mientras el ctx de la TAREA seguía activo; una pausa, en cambio,
	// cancela el ctx de la tarea (ectx). Comprobar workCtx.Err() DESPUÉS de quitar el registro siempre
	// daría true (quitar el registro lo cancela) → todo work completado se marcaría por error como stopped.
	workCause := context.Cause(workCtx)
	killed := workCtx.Err() != nil && ectx.Err() == nil
	action, completeWork := e.detachWork(intent.ID)
	// Quien llama puede dejar de esperar y soltar su reserva en memoria antes de que el agente respete la
	// cancelación. La causa con nombre del contexto sigue siendo la autoritativa y aun así deja la
	// ejecución detenida en un estado recuperable.
	if action == "" {
		switch {
		case errors.Is(workCause, agent.AbortWorkPausedByUser):
			action = "pause"
		case errors.Is(workCause, agent.AbortWorkCancelledByUser):
			action = "cancel"
		}
	}
	var controlErr error
	defer func() { completeWork(controlErr) }()
	if action == "pause" {
		controlErr = transitionIntentState(t.Store, intent.ID, "running", "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar el estado de pausa: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s intención #%d en pausa", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	if action == "cancel" {
		// Deja la ejecución detenida en paused antes de entregarle la limpieza a la API. Si la solicitud se
		// desconecta después de la cancelación, la intención sigue siendo recuperable y una cancelación
		// posterior puede terminar la limpieza, en lugar de dejar una fila running fantasma.
		controlErr = transitionIntentState(t.Store, intent.ID, "running", "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar la barrera de cancelación: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s intención #%d detenida, a la espera de la limpieza de la cancelación", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// si una pausa canceló esta ejecución a la mitad, devuelve la intención a la frontera para que se
	// vuelva a tomar al reanudar: el worker retoma la conversación LLM anterior desde su transcripción en
	// lugar de empezar de cero.
	if ectx.Err() != nil && taskExecutionPaused(context.Cause(ectx)) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s intención #%d: falló la reversión por pausa de la tarea: %v", name, t.ID, intent.ID, err)
		}
		return true
	}
	// El cancel forzado de última instancia del cierre por tiempo límite de la tarea (no es pause ni kill)
	// canceló esta ejecución → se clasifica como exhausted (ya cerrada); no se debe marcar por error como
	// blocked. A estas alturas, el worker normalmente ya escribió sus resultados en la etapa de settlement.
	if ectx.Err() != nil && e.isSettling(t.ID) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "exhausted"); err != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar el estado del cierre por límite de tiempo: %v", name, t.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s intención #%d terminó por el cierre por límite de tiempo de la tarea (exhausted); se guardaron %s", name, t.ID, intent.ID, wrote)
		e.touch(t.ID)
		return true
	}
	// La tarea ya se juzgó completa (done por la ruta normal) → el cancelExec de arriba canceló esta
	// ejecución. El resultado de la intención ya no tiene sentido: se marca stopped (no blocked), para no
	// contaminar el estado de las intenciones de una tarea terminada.
	if ectx.Err() != nil && isTerminalStatus(e.m.TaskStatus(t.ID)) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar la detención por estado final: %v", name, t.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s intención #%d cancelada porque la tarea ya terminó (stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// matado por el planner: se marca stopped (no se escriben resultados ni se vuelve a tomar automáticamente).
	if killed {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar la detención pedida por el planner: %v", name, t.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s intención #%d terminada (stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		t.Notify()
		return true
	}
	if err != nil {
		log.Printf("[worker %s] intent %d: %v", name, intent.ID, err)
	}
	// Clasificación del final: llegar al límite de pasos ≠ completar. max_turns→exhausted (así el
	// planificador sabe que esta dirección se intentó pero no se terminó de verdad y hay que cambiar de
	// ángulo, en vez de darla por cubierta y omitirla para siempre); error→blocked; normal→done.
	state := "done"
	switch {
	case err != nil:
		state = "blocked"
	case reason == harness.ReasonMaxTurns:
		state = "exhausted"
		log.Printf("[worker %s] intent %d llegó al límite de pasos (exhausted); esta vez se guardaron %s", name, intent.ID, wrote)
	case reason == harness.ReasonTimeout:
		state = "exhausted"
		log.Printf("[worker %s] intent %d agotó su tiempo (exhausted); tras el cierre se guardaron %s", name, intent.ID, wrote)
	}
	if state == "blocked" && isTaskLLMChainExhausted(err) {
		_ = t.Store.SetIntentBlockedReason(intent.ID, db.IntentBlockedLLMQuota)
	} else {
		if stateErr := transitionIntentState(t.Store, intent.ID, "running", state); stateErr != nil {
			log.Printf("[worker %s] task %s intención #%d: falló al guardar el estado final %s: %v", name, t.ID, intent.ID, state, stateErr)
		}
	}
	log.Printf("[worker %s] task %s intención #%d terminó: %s (se guardaron %s)", name, t.ID, intent.ID, state, wrote)
	e.touch(t.ID)
	t.NotifyDone(intent.ID) // los resultados cambiaron el grafo -> despierta al planner (con el id de la intención recién terminada)
	return true
}

// runDetachedIntent ejecuta una intención pausada FUERA del pool de workers, en su propia goroutine:
// es la ruta de los mensajes humanos. Hace ella misma la transición paused->running de la intención
// (nunca a través de 'open'), así que el pool, que solo toma 'open', nunca puede competir con ella; el
// invariante «como máximo una ejecución por intención» se sigue cumpliendo, porque ganar el CAS es la
// única entrada y work[intentID] se limpió cuando la pausa quedó resuelta. Como no compite por un
// lugar de la frontera, un mensaje del usuario continúa el worker de inmediato aunque todos los
// lugares del pool estén ocupados (igual que el manejador del chat del agente principal inicia su
// ejecución directamente). La goroutine lanzada es dueña de una admisión de operación de tarea durante
// toda la ejecución y deriva su contexto de ctx (hay que pasar la raíz del servidor, nunca la
// solicitud HTTP, para que una desconexión no deje la ejecución abandonada y, a la vez, la
// pausa/el borrado de la tarea/el apagado la sigan deteniendo). Devuelve un error si no se pudo iniciar
// la ejecución; en ese caso la intención queda intacta.
func (e *Engine) runDetachedIntent(ctx context.Context, t *Task, intentID int64, requestID, message, agentMessage string) error {
	if !e.beginTaskOperation(t.ID) {
		return fmt.Errorf("la tarea se está eliminando")
	}
	release := true
	defer func() {
		if release {
			e.decInflight(t.ID)
		}
	}()
	_, worker := e.snapshotFor(t)
	if worker == nil {
		return fmt.Errorf("El worker todavía no está listo")
	}
	node, err := t.Store.GetNode(intentID)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != db.KindIntent {
		return fmt.Errorf("intent not found")
	}
	changed, err := t.Store.CompareAndSetIntentState(intentID, "paused", "running")
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: la intención ya no está en estado paused", db.ErrIntentStateConflict)
	}
	node.State, node.Owner = "running", "chat"
	// Registra el turno humano como una actividad visible ANTES de que empiece la ejecución, para que
	// quede ordenado antes de cualquier paso del worker y nunca aparezca sin que la ejecución ocurra.
	// El texto de la interfaz se mantiene breve; ExecuteWithMessage escribe en la transcripción de la
	// intención la copia de las referencias resuelta por el servidor, como entrada del LLM.
	uid := intentID
	e.emitActivity(t, db.Activity{NodeID: &uid, Worker: "user", Kind: "user", Summary: message, Detail: message})
	release = false // la propiedad de la admisión pasa a la goroutine
	go func() {
		defer e.decInflight(t.ID)
		e.runIntent(ctx, t, "chat", worker, node, requestID, agentMessage)
	}()
	return nil
}

func taskExecutionPaused(cause error) bool {
	var abort *agent.AbortCause
	if !errors.As(cause, &abort) {
		return false
	}
	switch abort.Code {
	case "paused_by_user", "paused_by_orchestrator", "paused_on_reload", "paused_race_guard",
		"queued_for_admission", "llm_unavailable_queued", "task_deleted":
		return true
	default:
		return false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) (done bool) {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

func (e *Engine) claimNext(t *Task, name string) *db.Node {
	fr, _ := t.Store.Frontier(20)
	for _, in := range fr {
		if ok, _ := t.Store.ClaimIntent(in.ID, name); ok {
			return in
		}
	}
	return nil
}
