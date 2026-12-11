package server

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

type goalSpec struct {
	Text      string
	VulnClass string
}

// launchTask ejecuta la secuencia compartida posterior a la creación para una tarea creada por CUALQUIER
// camino (createTask por HTTP o spawn_task de la orquestación), y evita copiar y pegar en dos lugares:
//  1. siembra los activos raíz, que alimentan el loop dirigido por eventos;
//  2. de forma opcional, siembra una intención para que el worker arranque sin esperar la primera ronda del planner;
//  3. descompone los objetivos de forma asíncrona en segundo plano (emite la ronda «descomposición de objetivos
//     de la ronda 0» + los pasos de descomposición del LLM + cada goal uno por uno, visibles en la página) y,
//     al terminar, llama a engine.Run: el motor arranca solo cuando los nodos goal están listos, para evitar
//     la condición de carrera en la que el planner se adelanta y corre antes que los goal.
//
// Es asíncrono (goroutine), por lo que quien llama retorna de inmediato y los dos caminos se comportan
// igual: la tarea se crea al instante y los objetivos se descomponen en segundo plano.
func (s *Server) launchTask(t *Task, seedText string, seedFirstIntent bool) {
	if !s.engine.beginTaskOperation(t.ID) {
		return
	}
	s.seed(t, seedText)
	if seedFirstIntent {
		s.seedFirstIntent(t)
	}
	s.engine.decInflight(t.ID)
	if _, err := s.admitTask(t, "bootstrap"); err != nil {
		log.Printf("[concurrency] task %s: falló el inicio: %v", t.ID, err)
	}
}

func (s *Server) startTaskEngine(t *Task) {
	ctx := s.engine.execContextFor(s.ctx, t.ID)
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
		Summary: "Ronda 0 · descomposición de objetivos"})
	goals := s.createGoals(ctx, t, func(r db.Activity) {
		s.engine.emitActivity(t, r)
	})
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	for _, g := range goals {
		summary := g.Text
		if g.VulnClass != "" {
			summary = fmt.Sprintf("[%s] %s", g.VulnClass, g.Text)
		}
		s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	s.engine.Run(s.ctx, t)
}

func (s *Server) occupiesConcurrencySlot(t *Task) bool {
	if t == nil {
		return false
	}
	lifecycle := t.lifecycleSnapshot()
	if lifecycle.Queued || lifecycle.Paused || isTerminalStatus(lifecycle.Status) {
		return false
	}
	// El borrado pausa temporalmente el Engine, pero todavía no está confirmado. Conserva el lugar de la
	// tarea hasta que el borrado en PostgreSQL tenga éxito; de lo contrario, una promoción FIFO durante la
	// ventana de drenaje podría admitir de más si el borrado se aborta después y se restaura la tarea
	// persistida como running.
	if s.engine.IsDeleting(t.ID) {
		return true
	}
	return !s.engine.IsPaused(t.ID) && (s.engine.ReadyFor(t) || s.engine.ActiveLLMCalls(t.ID) > 0)
}

func (s *Server) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.m.List() {
		if task.ID != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// admitTask es el único camino de admisión para trabajo nuevo, reanudado, reejecutado o de seguimiento.
// De forma atómica, inicia la tarea o la agrega a la cola FIFO persistente. mode es bootstrap para una
// tarea recién creada y resume en los demás casos.
func (s *Server) admitTask(t *Task, mode string) (queued bool, err error) {
	return s.admitTaskWhen(t, mode, false)
}

// admitPausedTask es el camino de reanudación del control de tareas. La precondición de estar en pausa
// se comprueba bajo el mismo lock del planificador que la admisión, para que una pausa, una salida de la
// cola o una promoción FIFO concurrentes no puedan dejar divergentes el estado de la BD y el del Engine.
func (s *Server) admitPausedTask(t *Task) (queued bool, err error) {
	return s.admitTaskWhen(t, "resume", true)
}

func (s *Server) admitTaskWhen(t *Task, mode string, requirePaused bool) (queued bool, err error) {
	if t == nil {
		return false, fmt.Errorf("La tarea no existe")
	}
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.concMu.Lock()
	defer s.concMu.Unlock()
	// El borrado también instala su barrera bajo concMu. Vuelve a resolver la tarea después de tomar el
	// lock, para que una solicitud que capturó un puntero a la tarea antes de un borrado exitoso no pueda
	// revivir esa referencia obsoleta después de que StopTask limpie sus mapas del Engine.
	current, exists := s.m.Task(t.ID)
	if !exists || current != t || s.engine.IsDeleting(t.ID) {
		return false, fmt.Errorf("la tarea se está eliminando")
	}
	if !s.engine.beginTaskOperation(t.ID) {
		return false, fmt.Errorf("la tarea se está eliminando")
	}
	defer s.engine.decInflight(t.ID)
	lifecycle := t.lifecycleSnapshot()
	if requirePaused {
		if isTerminalStatus(lifecycle.Status) {
			return false, fmt.Errorf("Una tarea en estado final no se puede reanudar")
		}
		if !lifecycle.Paused {
			return false, fmt.Errorf("Solo se pueden reanudar las tareas en pausa")
		}
		mode = s.resumeAdmissionMode(t)
	}
	wasTerminal := isTerminalStatus(lifecycle.Status)
	wasPaused := lifecycle.Paused || s.engine.IsPaused(t.ID)
	wasQueued := lifecycle.Queued
	engineWasPaused := s.engine.IsPaused(t.ID)
	enabled, limit := s.m.ConcurrencyLimit()
	ready := s.engine.ReadyFor(t)

	// El trabajo agregado a una tarea ya admitida solo necesita despertarla. Esto importa cuando el límite
	// configurado se bajó por debajo de la cantidad actual en ejecución: una tarea existente no debe
	// marcarse de pronto a sí misma como en cola mientras su planner y sus workers siguen vivos. Aun así,
	// compara y confirma el estado persistido: una transición concurrente a un estado final debe ganar, en
	// lugar de informarse en silencio como una admisión de seguimiento exitosa.
	if !wasTerminal && !wasPaused && !wasQueued && s.engine.Started(t.ID) && (!enabled || ready) {
		if err := s.m.ApplyTaskAdmission(t.ID, lifecycle.Status, lifecycle.Status, false, "resume", false); err != nil {
			return false, err
		}
		s.startAdmittedTask(t, "resume")
		return false, nil
	}

	// Conserva el modo original de la primera ejecución a lo largo de admisiones repetidas. Las filas en
	// cola antiguas tienen queue_mode vacío, así que bootstrap se infiere a partir de su grafo.
	if wasQueued {
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode = s.resumeAdmissionMode(t)
		}
	}

	readyBacklog := enabled && s.hasReadyQueuedTask(t.ID)
	atCapacity := enabled && s.runningTaskCount(t.ID) >= limit
	shouldQueue := enabled && (!ready || readyBacklog || atCapacity)

	// Instala la barrera de ejecución antes de revivir una tarea en estado final o en pausa. Sin este orden,
	// sus loops de worker que ya están corriendo pueden tomar la intención recién abierta en el intervalo
	// entre status=running y queued=true.
	if shouldQueue || wasTerminal || wasPaused || wasQueued {
		s.engine.Pause(t.ID, agent.Causef("queued_for_admission", "La tarea espera la admisión para ejecutarse",
			"La tarea espera en la cola de concurrencia o a que se confirme su admisión y esta ejecución se detuvo; volverá a tomar intenciones cuando obtenga un espacio de ejecución"))
	}

	status := lifecycle.Status
	if wasTerminal {
		status = "running"
	}
	if err := s.m.ApplyTaskAdmission(t.ID, lifecycle.Status, status, shouldQueue, mode, wasQueued); err != nil {
		if !engineWasPaused && !wasPaused && !wasQueued {
			s.engine.Resume(t)
		}
		return false, err
	}
	if lifecycle.Status == "timeout" && status == "running" {
		// ApplyTaskAdmission reinició el reloj persistido de esta ejecución que agotó su tiempo límite. Limpia
		// las compuertas correspondientes del Engine antes de dejarla en la FIFO o de iniciar trabajo; de lo
		// contrario, la marca settling anterior haría que todos los workers se saltaran el trabajo para siempre.
		s.engine.resetTimeoutRevival(t.ID)
	}
	if shouldQueue {
		if !wasQueued {
			summary := fmt.Sprintf("En cola: se alcanzó el límite de concurrencia %d; empezará automáticamente cuando haya un espacio", limit)
			switch {
			case !ready:
				summary = "En cola: no hay una configuración de LLM utilizable; empezará automáticamente cuando se restablezca"
			case readyBacklog:
				summary = "En cola: hay tareas anteriores esperando; empezará automáticamente por orden de llegada (FIFO)"
			}
			s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *Server) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if task.ID != excludeID && lifecycle.Queued && !lifecycle.Paused && !isTerminalStatus(lifecycle.Status) && s.engine.ReadyFor(task) {
			return true
		}
	}
	return false
}

func (s *Server) startAdmittedTask(t *Task, mode string) {
	if mode == "bootstrap" {
		if !s.engine.beginTaskOperation(t.ID) {
			return
		}
		// Una tarea en su primera ejecución pudo conservar la barrera de pausa del Engine mientras esperaba en
		// la cola de concurrencia. Quítala solo después de admitir la operación, o la primera llamada de
		// startTaskEngine a execContextFor devolvería un contexto cancelado y dejaría varada en silencio la
		// tarea sacada de la cola.
		if s.engine.IsPaused(t.ID) {
			s.engine.Resume(t)
		}
		go func() {
			defer s.engine.decInflight(t.ID)
			s.startTaskEngine(t)
		}()
		return
	}
	s.engine.Run(s.ctx, t)
	s.engine.Resume(t)
	// Run retorna antes de tiempo para una tarea ya iniciada. Asegura explícitamente que exista un
	// coordinador del tiempo límite después de reanudar; resetTimeoutRevival limpió la marca del coordinador
	// terminado y la próxima llamada real fijará una fecha límite nueva.
	s.engine.startDeadlineCoordinator(s.ctx, t)
}

func (s *Server) reconcileConcurrency() {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	enabled, limit := s.m.ConcurrencyLimit()

	// Una tarea cuya cadena de proveedores deja de estar disponible no puede hacer trabajo útil y no debe
	// reservar para siempre un lugar limitado de ejecución. Estaciónala de forma persistente para que una
	// edición del perfil o una recuperación posterior pueda reingresar por el mismo camino FIFO.
	if enabled {
		for _, task := range s.m.List() {
			lifecycle := task.lifecycleSnapshot()
			if lifecycle.Queued || lifecycle.Paused || s.engine.IsPaused(task.ID) || s.engine.IsDeleting(task.ID) ||
				isTerminalStatus(lifecycle.Status) || s.engine.ReadyFor(task) || s.engine.ActiveLLMCalls(task.ID) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.engine.Pause(task.ID, agent.Causef("llm_unavailable_queued", "LLM no disponible; la tarea pasa a la cola de espera",
				"No se encontró un LLM utilizable para el Planner/Worker de la tarea y se liberó su espacio de ejecución; continuará por orden de cola cuando se restablezca la configuración"))
			if err := s.m.EnqueueTask(task.ID, mode); err != nil {
				s.engine.Resume(task)
				log.Printf("[concurrency] task %s: falló al ponerla en cola por falta de LLM: %v", task.ID, err)
				continue
			}
			s.engine.emitActivity(task, db.Activity{Worker: "system", Kind: "text",
				Summary: "En cola: no hay una configuración de LLM utilizable; empezará automáticamente cuando se restablezca"})
		}
	}

	type queuedTask struct {
		task      *Task
		lifecycle taskLifecycleState
	}
	queued := []queuedTask{}
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			queued = append(queued, queuedTask{task: task, lifecycle: lifecycle})
		}
	}
	sort.SliceStable(queued, func(i, j int) bool {
		left, right := queued[i].lifecycle.QueuedAt, queued[j].lifecycle.QueuedAt
		if left == 0 {
			left = queued[i].task.CreatedAt * int64(1e9)
		}
		if right == 0 {
			right = queued[j].task.CreatedAt * int64(1e9)
		}
		if left != right {
			return left < right
		}
		// Las filas antiguas pueden no tener queued_at, y las marcas de creación de las tareas se guardan en
		// memoria solo con precisión de segundos. Los id de tarea son monótonos, así que ofrecen un respaldo
		// determinista, de la más antigua a la más nueva, para esos empates.
		leftID, leftErr := strconv.ParseInt(queued[i].task.ID, 10, 64)
		rightID, rightErr := strconv.ParseInt(queued[j].task.ID, 10, 64)
		if leftErr == nil && rightErr == nil {
			return leftID < rightID
		}
		return queued[i].task.ID < queued[j].task.ID
	})
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, entry := range queued {
		if slots <= 0 {
			break
		}
		task := entry.task
		lifecycle := task.lifecycleSnapshot()
		// Mantén el orden FIFO, pero no consumas un lugar de concurrencia para una tarea cuya cadena explícita
		// o cuyo proveedor global no está disponible. Se reintentará después de que el usuario configure o
		// restablezca su cadena de LLM.
		if lifecycle.Paused || (enabled && !s.engine.ReadyFor(task)) {
			continue
		}
		mode := lifecycle.QueueMode
		if mode != "bootstrap" && mode != "resume" {
			mode = s.resumeAdmissionMode(task)
		}
		if mode != "bootstrap" {
			mode = "resume"
		}
		if !s.engine.beginTaskOperation(task.ID) {
			continue
		}
		if err := s.m.ApplyTaskAdmission(task.ID, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
			s.engine.decInflight(task.ID)
			continue
		}
		s.startAdmittedTask(task, mode)
		s.engine.decInflight(task.ID)
		slots--
	}
}

// reviveTask vuelve a poner en marcha una tarea detenida: devuelve a running un estado final
// (done/failed/timeout), quita la pausa y (re)inicia el loop del motor + lo despierta. Para una tarea que
// ya está en running y sin pausa solo queda el Notify que hace Run, casi sin efectos secundarios. Se usa
// en dos lugares: «el agente principal agrega objetivos con set_goals» y «reejecutar una intención blocked».
//
// Por qué hay que revivirla explícitamente: la compuerta de estado final de los loops de planner/worker
// (engine.go) se traga un notify común, así que cambiar el grafo + Notify no basta para despertar una
// tarea ya dada por terminada; además, tras un reinicio, las goroutines de una tarea en estado final
// pueden ya no existir, por lo que también hace falta Run.
func (s *Server) reviveTask(t *Task) {
	if t == nil {
		return
	}
	if _, err := s.admitTask(t, "resume"); err != nil {
		log.Printf("[revive] task %s: falló la recuperación: %v", t.ID, err)
	}
}

// createGoals materializa los nodos goal bajo la raíz de la tarea (rel objective).
// La descomposición la hace POR COMPLETO el LLM (el proyecto exige un LLM). No hay un separador de
// respaldo basado en reglas: solo producía basura (URL despedazadas, divisiones en dos sin sentido). Si
// el LLM no entrega nada (un error), el objetivo de la tarea sin procesar se usa tal cual como único
// objetivo, para que la tarea siga teniendo algo contra qué evaluarse.
// Devuelve las especificaciones sembradas para que quien llama pueda emitir sus registros de actividad.
// emit, si no es nil, se reenvía a DecomposeGoals para que los pasos del LLM sean visibles en la interfaz.
func (s *Server) createGoals(ctx context.Context, t *Task, emit func(db.Activity)) []goalSpec {
	if t == nil {
		return nil
	}
	// Usa el MISMO LLM con el que corre la tarea (su perfil fijado o, si no, el perfil activo), NO
	// agent.FromEnv(): el LLM se configura desde la interfaz (perfil en la BD), no con variables de entorno,
	// así que FromEnv devolvía vacío y todas las tareas caían en silencio en el tosco separador por reglas
	// (que despedazaba URL y hacía divisiones en dos sin sentido).
	var specs []goalSpec
	var as *db.AssetStore
	if s.m != nil {
		as = s.m.Assets()
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	s.engine.BeginLLMCall(t.ID)
	goalRuntime := s.agentsForTask(t).runtime
	decomposed := agent.DecomposeGoalsWithProvider(ctx, goalRuntime, s.m.dir, t.Goal, t.Description, as, t.Store, taskID, goalRuntime.nonStreaming(), goalRuntime.maxTokens(), emit)
	s.engine.EndLLMCall(t.ID)
	for _, g := range decomposed {
		if strings.TrimSpace(g.Text) != "" {
			specs = append(specs, goalSpec{Text: g.Text, VulnClass: g.VulnClass})
		}
	}
	if len(specs) == 0 {
		// No hay objetivos descompuestos (error del LLM o sin proveedor): usa tal cual el objetivo sin procesar
		// de la tarea como único objetivo, para que siga teniendo algo contra qué evaluarse. Este es el único
		// camino que escribe aquí; los objetivos descompuestos ya los guardó la herramienta.
		if g := strings.TrimSpace(t.Goal); g != "" {
			log.Printf("[goals] task %s: el LLM no produjo una descomposición de objetivos; se usa el “objetivo original como objetivo único”", t.ID)
			origin, _ := t.Store.OriginFactID()
			id, _ := t.Store.AddNode(db.KindGoal, map[string]any{"text": g}, 0, "open", "system", nil)
			if origin > 0 && id > 0 {
				_ = t.Store.Link(origin, db.RelSpawns, id) // goal desciende de la raíz de la tarea (hecho de origen)
			}
			specs = []goalSpec{{Text: g}}
		}
	}
	return specs
}
