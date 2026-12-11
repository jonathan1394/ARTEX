// Package llmrec implementa un decorador de grabación para llm.Provider. Intercepta cada
// llamada a Stream, captura la petición completa y la respuesta acumulada, y las persiste en
// PostgreSQL para inspeccionarlas después.
package llmrec

import (
	"context"
	"encoding/json"
	"iter"
	"log"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

type taskIDContextKey struct{}
type workerContextKey struct{}

// WithTaskID asocia a una llamada al LLM el id de registro de la tarea dueña. Los ids de
// sesión se basan en ids de exploración, que no son intercambiables con los ids de tarea.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ctx
	}
	return context.WithValue(ctx, taskIDContextKey{}, taskID)
}

// TaskIDFrom devuelve el id de registro de tarea explícito que asoció el runtime de tareas.
func TaskIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	taskID, _ := ctx.Value(taskIDContextKey{}).(string)
	return strings.TrimSpace(taskID)
}

// WithWorker reemplaza la etiqueta de carril del agente ("worker") de una llamada al LLM. El
// carril normalmente se obtiene del id de sesión de la transcripción (exp<N>-<role>); las
// llamadas hechas fuera de las sesiones de worker/planner del motor (p. ej. el juez de
// respaldo de intercepción) no llevan esa sesión, así que aquí asocian su carril de forma
// explícita. Esto permite que el registro de uso aísle ese gasto (worker='judge') para la
// página de configuración.
func WithWorker(ctx context.Context, worker string) context.Context {
	worker = strings.TrimSpace(worker)
	if worker == "" {
		return ctx
	}
	return context.WithValue(ctx, workerContextKey{}, worker)
}

// workerFrom devuelve el carril definido explícitamente, o "" cuando no hay ninguno.
func workerFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	worker, _ := ctx.Value(workerContextKey{}).(string)
	return strings.TrimSpace(worker)
}

// Recorder envuelve un llm.Provider y graba cada llamada de completion.
type Recorder struct {
	inner llm.Provider
	pg    *db.DB
	model string // nombre del modelo (de la configuración, no está en CompletionRequest)
	prof  string // nombre del perfil LLM (de llm_profiles)
	// thinkingType / reasoningEffort son los parámetros de pensamiento a nivel de configuración
	// (interruptor de pensamiento / intensidad de pensamiento). buildBody() de norma los inyecta
	// desde la configuración del proveedor en el HTTP body real y no aparecen en
	// CompletionRequest, por lo que Recorder debe llevar aquí su propia copia y escribirla en la
	// grabación al serializar.
	thinkingType    string
	reasoningEffort string
	enabled         func() bool // indica si la grabación está activada en este momento; nil = grabar siempre
}

// Wrap devuelve un Provider que graba las llamadas en pg cuando enabled() devuelve true.
// profName es el nombre del perfil LLM (p. ej. "default"); puede estar vacío. thinkingType /
// reasoningEffort son los parámetros de pensamiento a nivel de configuración que realmente se
// envían a la API (vacío = no se envía). Un predicado enabled nil graba sin condiciones.
func Wrap(inner llm.Provider, pg *db.DB, model, profName, thinkingType, reasoningEffort string, enabled func() bool) *Recorder {
	return &Recorder{
		inner: inner, pg: pg, model: model, prof: profName,
		thinkingType: thinkingType, reasoningEffort: reasoningEffort, enabled: enabled,
	}
}

// parseSession extrae el id de tarea y el rol del worker de cadenas de sesión como
// "exp1-worker-i3" → ("1", "worker") o "exp2-planner" → ("2", "planner").
func parseSession(s string) (taskID, worker string) {
	// formato: exp<N>-<role>[-suffix]
	if !strings.HasPrefix(s, "exp") {
		return "", ""
	}
	rest := s[3:] // después de "exp"
	// separar el número de tarea
	i := strings.IndexByte(rest, '-')
	if i < 0 {
		return rest, ""
	}
	taskID = rest[:i]
	rest = rest[i+1:]
	// el rol del worker llega hasta el siguiente '-' (p. ej. "worker" de "worker-i3")
	if j := strings.IndexByte(rest, '-'); j >= 0 {
		worker = rest[:j]
	} else {
		worker = rest
	}
	return taskID, worker
}

// Stream implementa llm.Provider. Delega en el proveedor interno, acumula los eventos
// transmitidos para reconstruir la respuesta y graba el intercambio completo.
//
// El identificador de sesión (p. ej. "exp1-worker-i3") lo lleva ctx, puesto por el harness de
// norma mediante transcript.WithSessionID; leerlo en cada llamada no genera condiciones de
// carrera aunque el planner y varios workers compartan una misma instancia de Recorder.
func (r *Recorder) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	// La grabación de cuerpos (la traza de depuración pesada: petición/respuesta completas)
	// depende del ajuste llm_record. La medición ligera de uso siempre se ejecuta: alimenta las
	// estadísticas de tokens y debe estar completa incluso en ejecuciones interrumpidas o
	// fallidas, así que NO depende de ese ajuste. Cuando está desactivado solo se omiten la
	// serialización de cuerpos y la acumulación de la respuesta.
	recordBodies := r.enabled == nil || r.enabled()
	start := time.Now()
	session := transcript.SessionIDFrom(ctx)
	parsedID, worker := parseSession(session)
	if ov := workerFrom(ctx); ov != "" {
		worker = ov
	}
	expID := db.ParseExpID(parsedID)
	taskID := TaskIDFrom(ctx)
	if taskID == "" {
		// Compatibilidad hacia atrás para quienes llaman sin tarea. En las llamadas de tareas, el
		// runtime de tareas siempre aporta el id de registro de forma explícita.
		taskID = parsedID
	}

	// Serializar la petición solo cuando se guardan los cuerpos (es la parte costosa).
	// Junto con eso, se asocia un Capture para que el transporte HTTP pueda devolver los cuerpos
	// intactos de la red: la vista normalizada de abajo no puede reconstruirlos (se descartan los
	// esquemas de herramientas, los bloques tool_use nunca llegan a esta capa y el encuadre SSE
	// ya está decodificado). Ver capture.go.
	reqBody := ""
	var capt *Capture
	if recordBodies {
		reqBody = r.serializeRequest(req)
		ctx, capt = NewCapture(ctx)
	}

	return func(yield func(llm.StreamEvent, error) bool) {
		var (
			textBuf     strings.Builder
			thinkingBuf strings.Builder
			usage       llm.Usage
			stopReason  string
			streamErr   error
		)

		finished := false
		finish := func(err error) {
			if finished {
				return
			}
			finished = true
			status := "ok"
			if err != nil {
				status = "error"
			}
			// Fila de medición ligera: se escribe siempre.
			r.recordUsage(taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
			// Fila de traza pesada: solo cuando está activada la grabación de cuerpos.
			if recordBodies {
				r.record(req, session, taskID, worker, reqBody, capt, start, textBuf.String(), thinkingBuf.String(), usage, stopReason, err)
			}
		}
		defer func() { finish(ctx.Err()) }()

		for ev, err := range r.inner.Stream(ctx, req) {
			if err != nil {
				streamErr = err
				finish(streamErr)
				if !yield(ev, err) {
					return
				}
				return
			}
			// Registrar siempre el uso (es barato); acumular text/thinking solo para los cuerpos.
			// Anthropic (y los demás proveedores) reparten el uso de tokens entre eventos:
			// message_start lleva SOLO el lado de entrada (entrada + caché) y message_delta SOLO la
			// salida. Se deben COMBINAR con Add: sobrescribir en delta pondría en cero la entrada que ya
			// se contó en start (replica el llm.Accumulator del propio SDK; ver
			// norma/llm/accumulate.go).
			switch ev.Type {
			case llm.SETextDelta:
				if recordBodies {
					textBuf.WriteString(ev.Text)
				}
			case llm.SEThinkingDelta:
				if recordBodies {
					thinkingBuf.WriteString(ev.Text)
				}
			case llm.SEMessageStart:
				usage.Add(ev.Usage)
			case llm.SEMessageDelta:
				if ev.StopReason != "" {
					stopReason = ev.StopReason
				}
				usage.Add(ev.Usage)
			}
			if !yield(ev, err) {
				return
			}
		}

		// El stream terminó con normalidad.
		finish(streamErr)
	}
}

// Complete implementa la vía de completion atómica y conserva la misma medición de uso,
// grabación de cuerpos normalizados y captura en crudo de la red que Stream.
func (r *Recorder) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	recordBodies := r.enabled == nil || r.enabled()
	start := time.Now()
	session := transcript.SessionIDFrom(ctx)
	parsedID, worker := parseSession(session)
	if ov := workerFrom(ctx); ov != "" {
		worker = ov
	}
	expID := db.ParseExpID(parsedID)
	taskID := TaskIDFrom(ctx)
	if taskID == "" {
		taskID = parsedID
	}

	reqBody := ""
	var capt *Capture
	if recordBodies {
		reqBody = r.serializeRequest(req)
		ctx, capt = NewCapture(ctx)
	}

	msg, stopReason, usage, err := r.inner.Complete(ctx, req)
	status := "ok"
	if err != nil {
		status = "error"
	}
	r.recordUsage(taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
	if recordBodies {
		r.record(req, session, taskID, worker, reqBody, capt, start, msg.Text(), thinkingText(msg), usage, stopReason, err)
	}
	return msg, stopReason, usage, err
}

func thinkingText(msg llm.Message) string {
	var b strings.Builder
	for _, block := range msg.Content {
		if block.Type == llm.BlockThinking && block.Thinking != "" {
			b.WriteString(block.Thinking)
		}
	}
	return b.String()
}

// recordUsage agrega una fila de medición ligera a llm_usage (sin cuerpos). Omite las
// llamadas con cero tokens y sin modelo, que no aportan nada que valga la pena medir.
func (r *Recorder) recordUsage(taskID string, expID int64, worker string, usage llm.Usage, latencyMs int, status string) {
	if r.pg == nil {
		return
	}
	if r.model == "" && usage.InputTokens == 0 && usage.OutputTokens == 0 &&
		usage.CacheReadTokens == 0 && usage.CacheWriteTokens == 0 {
		return
	}
	err := r.pg.InsertLLMUsage(&db.LLMUsage{
		TaskID:        taskID,
		ExplorationID: expID,
		Worker:        worker,
		Model:         r.model,
		ProfileName:   r.prof,
		LatencyMs:     latencyMs,
		InputTokens:   usage.InputTokens,
		OutputTokens:  usage.OutputTokens,
		CacheRead:     usage.CacheReadTokens,
		CacheWrite:    usage.CacheWriteTokens,
		Status:        status,
	})
	if err != nil {
		log.Printf("[llmusage] insert: %v", err)
	}
}

// record persiste una llamada al LLM en PostgreSQL antes de que retorne el stream del
// proveedor. Mantener la escritura dentro de la operación de la tarea dueña permite que el
// borrado de la tarea espere a que terminen las llamadas y luego elimine los registros, sin
// que una inserción asíncrona tardía vuelva a crear uno.
func (r *Recorder) record(req llm.CompletionRequest, session, taskID, worker, reqBody string, capt *Capture, start time.Time, text, thinking string, usage llm.Usage, stopReason string, streamErr error) {
	latency := int(time.Since(start).Milliseconds())
	status := "ok"
	errMsg := ""
	if streamErr != nil {
		status = "error"
		errMsg = streamErr.Error()
	}

	// Construir el JSON del cuerpo de la respuesta.
	resp := map[string]any{
		"text":        text,
		"stop_reason": stopReason,
		"usage": map[string]int{
			"input_tokens":       usage.InputTokens,
			"output_tokens":      usage.OutputTokens,
			"cache_read_tokens":  usage.CacheReadTokens,
			"cache_write_tokens": usage.CacheWriteTokens,
		},
	}
	if thinking != "" {
		resp["thinking"] = thinking
	}
	respBody, _ := json.Marshal(resp)

	model := ""
	if len(req.System) > 0 {
		// model no está en CompletionRequest; usar el nombre de modelo configurado
	}
	model = r.model

	rec := &db.LLMRecord{
		SessionID:    session,
		TaskID:       taskID,
		Worker:       worker,
		Model:        model,
		ProfileName:  r.prof,
		LatencyMs:    latency,
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		CacheRead:    usage.CacheReadTokens,
		CacheWrite:   usage.CacheWriteTokens,
		Status:       status,
		Error:        errMsg,
		RequestBody:  reqBody,
		ResponseBody: string(respBody),
		// Cuerpos en crudo de la red; vacíos cuando el transporte no llenó el Capture (p. ej. un
		// proveedor que se conecta con un cliente sin el hook de captura, o una llamada que falló
		// antes de que saliera alguna petición HTTP).
		RawRequest:  capt.RawRequest(),
		RawResponse: capt.RawResponse(),
	}

	if err := r.pg.InsertLLMRecord(rec); err != nil {
		log.Printf("[llmrec] insert: %v", err)
	}
}

// serializeRequest construye una representación JSON de la petición de completion.
func (r *Recorder) serializeRequest(req llm.CompletionRequest) string {
	m := map[string]any{
		"system":     req.System,
		"messages":   req.Messages,
		"max_tokens": req.MaxTokens,
	}
	// Registrar los parámetros de pensamiento que esta llamada envió realmente. type usa el
	// «valor efectivo»: el reemplazo por petición req.Thinking tiene prioridad sobre el
	// thinkingType de la configuración (igual que el criterio de buildBody de norma; p. ej., el
	// resumen de compaction fuerza disabled). effort no tiene reemplazo por petición y se toma
	// directamente de la configuración. Si ambos están vacíos, no se escribe el campo thinking.
	effType := r.thinkingType
	if req.Thinking != "" {
		effType = req.Thinking
	}
	if effType != "" || r.reasoningEffort != "" {
		m["thinking"] = map[string]string{"type": effType, "effort": r.reasoningEffort}
	}
	if len(req.Tools) > 0 {
		// Guardar solo los nombres de las herramientas (los esquemas completos son enormes).
		names := make([]string, len(req.Tools))
		for i, t := range req.Tools {
			names[i] = t.Name
		}
		m["tools"] = names
		m["tools_count"] = len(req.Tools)
	}
	if req.Temperature != nil {
		m["temperature"] = *req.Temperature
	}
	if len(req.Stop) > 0 {
		m["stop"] = req.Stop
	}
	b, _ := json.Marshal(m)
	return string(b)
}
