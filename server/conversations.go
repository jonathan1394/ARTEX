package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sidequestion"
)

const (
	maxConversationRequestBytes  = 64 << 10
	maxConversationAgentKeyRunes = 120
	maxConversationTitleRunes    = 200
)

func decodeConversationRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxConversationRequestBytes)
	if err := decode(r, value); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "El cuerpo de la solicitud es demasiado grande")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return false
	}
	return true
}

// ---------- conversaciones (página de chat) ----------
//
// Una conversación es un hilo al estilo ChatGPT vinculado a una clave de agente, independiente del
// grafo de la tarea de pentesting. Los turnos corren en ChatAgent; los pasos se persisten en
// conversation_activities y el navegador CONSULTA periódicamente ?since=cursor para recibir
// actualizaciones en vivo (no hace falta un Broadcaster SSE por conversación).

type conversationListItem struct {
	*db.Conversation
	Running bool `json:"running"`
}

func (s *Server) pgListConversations(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	cs, err := pg.ListConversations()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := make([]conversationListItem, 0, len(cs))
	s.chatMu.Lock()
	for _, c := range cs {
		items = append(items, conversationListItem{Conversation: c, Running: s.chatBusy[s.convBusyKey(c.ID)]})
	}
	s.chatMu.Unlock()
	writeJSON(w, 200, map[string]any{"conversations": items})
}

func (s *Server) pgCreateConversation(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		AgentKey     string `json:"agent_key"`
		Title        string `json:"title"`
		LLMProfileID *int64 `json:"llm_profile_id"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	req.AgentKey = strings.TrimSpace(req.AgentKey)
	if req.AgentKey == "" {
		writeErr(w, 400, "agent_key no puede estar vacío")
		return
	}
	if utf8.RuneCountInString(req.AgentKey) > maxConversationAgentKeyRunes {
		writeErr(w, 400, fmt.Sprintf("agent_key admite %d caracteres como máximo", maxConversationAgentKeyRunes))
		return
	}
	a, err := pg.GetAgentByKey(req.AgentKey)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if a == nil {
		writeErr(w, 404, "El agente no existe")
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "La configuración de LLM indicada no existe o no tiene API Key")
			return
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Nueva conversación"
	}
	if utf8.RuneCountInString(title) > maxConversationTitleRunes {
		writeErr(w, 400, fmt.Sprintf("El título admite %d caracteres como máximo", maxConversationTitleRunes))
		return
	}
	c, err := pg.CreateConversation(req.AgentKey, title, req.LLMProfileID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) pgUpdateConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		LLMProfileID *int64 `json:"llm_profile_id"` // null quita la sobrescritura
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "La configuración de LLM indicada no existe o no tiene API Key")
			return
		}
	}
	if err := pg.UpdateConversationProfile(c.ID, req.LLMProfileID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// convByID resuelve el valor de ruta {id} a una conversación (404 si no existe).
func (s *Server) convByID(w http.ResponseWriter, r *http.Request) (*db.DB, *db.Conversation, bool) {
	pg := s.pg(w)
	if pg == nil {
		return nil, nil, false
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "El id de la conversación no es válido")
		return nil, nil, false
	}
	c, err := pg.GetConversation(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil, nil, false
	}
	if c == nil {
		writeErr(w, 404, "La conversación no existe")
		return nil, nil, false
	}
	return pg, c, true
}

func (s *Server) pgRenameConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title  *string `json:"title"`
		Pinned *bool   `json:"pinned"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.Title == nil && req.Pinned == nil {
		writeErr(w, 400, "Se debe indicar al menos title o pinned")
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeErr(w, 400, "El título no puede estar vacío")
			return
		}
		if utf8.RuneCountInString(title) > maxConversationTitleRunes {
			writeErr(w, 400, fmt.Sprintf("El título admite %d caracteres como máximo", maxConversationTitleRunes))
			return
		}
		req.Title = &title
	}
	updated, err := pg.UpdateConversation(c.ID, db.ConversationPatch{Title: req.Title, Pinned: req.Pinned})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if updated == nil {
		writeErr(w, 404, "La conversación no existe")
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) pgDeleteConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	s.cancelConversation(c.ID)
	s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == c.ID })
	if err := pg.DeleteConversation(c.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": c.ID})
}

const maxConversationDeleteBatch = 100

type conversationDeleteItem struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (s *Server) cancelConversation(id int64) {
	busyKey := s.convBusyKey(id)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel != nil {
		cancel(agent.AbortChatStoppedByUser)
	}
}

// pgDeleteConversationsBatch elimina hasta 100 conversaciones seleccionadas en una sola sentencia
// de base de datos. Los ids inexistentes se informan por elemento, para que una lista
// desactualizada no oculte lo que realmente se eliminó.
func (s *Server) pgDeleteConversationsBatch(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var request struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeConversationRequest(w, r, &request) {
		return
	}
	ids := make([]int64, 0, len(request.IDs))
	seen := make(map[int64]struct{}, len(request.IDs))
	for _, id := range request.IDs {
		if id <= 0 {
			writeErr(w, http.StatusBadRequest, "El id de la conversación no es válido")
			return
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 || len(ids) > maxConversationDeleteBatch {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("ids debe tener entre 1 y %d elementos", maxConversationDeleteBatch))
		return
	}
	for _, id := range ids {
		s.cancelConversation(id)
		s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == id })
	}
	deleted, err := pg.DeleteConversations(ids)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	deletedSet := make(map[int64]struct{}, len(deleted))
	for _, id := range deleted {
		deletedSet[id] = struct{}{}
	}
	items := make([]conversationDeleteItem, 0, len(ids))
	for _, id := range ids {
		_, ok := deletedSet[id]
		item := conversationDeleteItem{ID: id, OK: ok}
		if !ok {
			item.Error = "conversation not found"
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) convBusyKey(id int64) string { return "conv-" + strconv.FormatInt(id, 10) }

// pgConversationMessages devuelve los pasos posteriores a ?since=cursor y si todavía hay un turno
// en ejecución (para que el cliente sepa si debe seguir consultando). Los elementos tienen la misma
// forma que el stream de actividad de la tarea, así que el renderizador de transcripciones del
// frontend se reutiliza tal cual.
func (s *Server) pgConversationMessages(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := atoiDefault(q.Get("limit"), 200)
	s.chatMu.Lock()
	running := s.chatBusy[s.convBusyKey(c.ID)]
	s.chatMu.Unlock()

	// Cola incremental: ?since=N devuelve los pasos posteriores al id N (ASC); la usan la consulta
	// periódica en vivo y la lectura posterior al envío. El tope es amplio para que una ráfaga nunca
	// se pierda.
	if sv := q.Get("since"); sv != "" {
		since, _ := strconv.ParseInt(sv, 10, 64)
		items, cursor, err := pg.ConvActivityList(c.ID, since, max(limit, 1000))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": false})
		return
	}

	// Página de historial (paginación inversa): sin ?since → la página más reciente; ?before=N → la
	// página de pasos más antiguos que termina antes del id N. hasMore permite que el cliente deje de
	// cargar historial anterior al llegar al inicio del hilo.
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	items, hasMore, err := pg.ConvActivityPage(c.ID, before, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	cursor := before
	if n := len(items); n > 0 {
		cursor = items[n-1].ID
	}
	writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": hasMore})
}

// pgConversationMsgDetail devuelve de forma diferida el contenido completo del detalle de un paso.
func (s *Server) pgConversationMsgDetail(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	seq, ok := pathInt(r, "seq")
	if !ok {
		writeErr(w, 400, "El valor de seq no es válido")
		return
	}
	detail, err := pg.ConvActivityDetail(c.ID, seq)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"detail": detail})
}

// pgStopConversation aborta la ejecución en curso de una conversación (detención manual: el botón
// ejecutar/detener de la interfaz de chat). Cancela solo la ejecución del agente de ESTA sesión; la
// cola de disparadores P3 no se toca, así que el siguiente disparo en cola del agente arranca igual.
func (s *Server) pgStopConversation(w http.ResponseWriter, r *http.Request) {
	_, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel == nil {
		writeJSON(w, 200, map[string]any{"status": "idle"}) // no hay nada en ejecución
		return
	}
	cancel(agent.AbortChatStoppedByUser)
	writeJSON(w, 200, map[string]any{"status": "stopping"})
}

// pgSendConversationMessage persiste el turno humano y luego ejecuta el agente en segundo plano
// (los pasos se van escribiendo en conversation_activities, que el cliente consulta). Un solo turno
// en curso por conversación.
func (s *Server) pgSendConversationMessage(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Message     string           `json:"message"`
		Attachments []chatAttachment `json:"attachments,omitempty"` // archivos cargados con el método 1 (rutas relativas al directorio de trabajo de la sesión)
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" && len(req.Attachments) == 0 {
		writeErr(w, 400, "El mensaje no puede estar vacío")
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, msg)
	if !ok {
		return
	}
	// Misma resolución que el ejecutor en segundo plano: se respeta la vinculación del agente / el
	// perfil elegido en esta conversación antes de recurrir a la configuración global, para que una
	// conversación que eligió un LLM válido no se rechace solo porque no hay una configuración global
	// activa.
	if s.resolveChatAgent(c) == nil {
		writeErr(w, 503, s.chatUnavailableReason())
		return
	}

	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	if s.chatBusy[busyKey] {
		s.chatMu.Unlock()
		writeErr(w, 409, "La conversación está procesando el mensaje anterior; espera un momento")
		return
	}
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()

	// persiste el turno humano y lo muestra; titula automáticamente el hilo con el primer mensaje.
	// Worker es la clave del agente (no "user") para que la transcripción siga siendo un solo carril
	// (sin etiquetas de worker); kind='user' ya lo alinea a la derecha como burbuja humana.
	// Con adjuntos, Detail lleva el JSON {text, attachments} para que la transcripción muestre las
	// tarjetas de adjuntos; sin ellos, Detail es el texto completo (Summary está truncado, así que la
	// transcripción carga Detail de forma diferida para mostrar el mensaje sin truncar).
	ua := userActivityWithAttachments(c.AgentKey, msg, req.Attachments)
	ua.Summary = firstLine(msg, 200)
	if ua.Detail == "" {
		ua.Detail = msg
	}
	if _, err := pg.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "Nueva conversación" || c.Title == "新对话" {
		title := firstLine(msg, 40)
		if title == "" {
			title = "Mensaje con adjuntos"
		}
		_ = pg.RenameConversation(c.ID, title)
	}
	_ = pg.TouchConversation(c.ID)

	// Agrega las rutas ABSOLUTAS de los archivos cargados para que ChatAgent los abra con sus
	// herramientas Read/Bash. baseDir = el CWD por sesión del agente (<workDir>/sessions/
	// conv-<id>/), que coincide con el directorio donde los deja chatUpload y con sessionWorkDir de
	// agent/chat.go: busyKey == convBusyKey(c.ID) == "conv-<id>" == ese id de sesión.
	baseDir := filepath.Join(s.m.dir, "sessions", busyKey)
	s.runConversation(c, composeAgentMessage(agentMessage, req.Attachments, baseDir), busyKey, msg)
	writeJSON(w, 202, map[string]any{"status": "accepted"})
}

// runConversation ejecuta UN turno del agente en una conversación, en una goroutine de segundo
// plano (cada conversación es independiente → en paralelo). Los pasos se van escribiendo en
// conversation_activities. Lo comparten el manejador HTTP del chat y el planificador P3.
// busyKey se limpia cuando termina la ejecución (marcador de en curso, de mejor esfuerzo).
func (s *Server) runConversation(c *db.Conversation, msg, busyKey string, userMessage ...string) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	// Solo el manejador de mensajes humanos llena este campo, antes de agregar la lista de
	// adjuntos. Los prompts del planificador o de revalidación no deben etiquetarse como de usuario.
	if len(userMessage) == 1 {
		ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: userMessage[0]})
	}
	go s.runConversationTurn(ctx, cancel, c, msg, busyKey)
}

// runConversationSync ejecuta UN turno del agente en una conversación y BLOQUEA hasta que termina
// la ejecución (limpiando busyKey). runConversation lo envuelve en una goroutine para el chat, que
// lanza y no espera; la cola de disparadores P3 lo llama directamente para poder esperar a que
// termine antes de iniciar el siguiente disparo en cola del mismo agente.
func (s *Server) runConversationSync(c *db.Conversation, msg, busyKey string) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	s.runConversationTurn(ctx, cancel, c, msg, busyKey)
}

// Registra la cancelación antes de devolver 202, para que una detención/eliminación inmediata no
// pase por alto una goroutine de segundo plano que todavía no arrancó.
func (s *Server) conversationRunContext(id int64, busyKey string) (context.Context, context.CancelCauseFunc) {
	// Contexto cancelable por ejecución, para que una detención manual (pgStopConversation) pueda
	// abortar solo esta sesión. Se registra bajo chatMu para que el manejador de detención lo encuentre.
	ctx, cancel := context.WithCancelCause(intercept.WithConvID(s.ctx, id))
	s.chatMu.Lock()
	s.chatCancel[busyKey] = cancel
	s.chatMu.Unlock()
	return ctx, cancel
}

func (s *Server) runConversationTurn(ctx context.Context, cancel context.CancelCauseFunc, c *db.Conversation, msg, busyKey string) {
	defer func() {
		cancel(agent.AbortChatTurnFinished)
		s.chatMu.Lock()
		delete(s.chatBusy, busyKey)
		delete(s.chatCancel, busyKey)
		s.chatMu.Unlock()
	}()
	// Solo el primer turno ejecuta una revalidación histórica. Los turnos de seguimiento de la
	// conversación pueden explicar el resultado sellado; la herramienta de resultado se niega a
	// sobrescribirlo.
	finishStatus, finishReason := "failed", "No se pudo iniciar la revalidación"
	if c.AgentKey == db.FindingRetestAgentKey {
		// Lee sin la cancelación de la ejecución, para que una detención inmediata igual selle lo pendiente.
		r, err := s.m.pg.FindingRetestForConversation(context.Background(), c.ID)
		if err != nil {
			// El defer de sellado de más abajo necesita r.ID, que aquí no tenemos. Se sella por
			// conversación; de lo contrario, la fila se queda en 'pending' para siempre.
			log.Printf("[conv %d] load retest: %v", c.ID, err)
			if err := s.m.pg.FailPendingRetestForConversation(c.ID, "No se pudo leer el estado de la revalidación; vuelve a iniciarla"); err != nil {
				log.Printf("[conv %d] seal retest: %v", c.ID, err)
			}
			return
		}
		if r != nil && r.Status == "pending" {
			defer func() {
				if ctx.Err() != nil {
					finishStatus, finishReason = "stopped", "La revalidación se detuvo o el servicio se cerró"
				}
				s.finishRetest(r.ID, finishStatus, finishReason)
			}()
			if ctx.Err() != nil {
				return
			}
			started, err := s.m.pg.StartFindingRetest(ctx, r.ID)
			if err != nil {
				finishReason = err.Error()
				return
			}
			if !started {
				return
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	// precedencia: la vinculación propia del agente de la conversación → el perfil fijado en esta conversación → global.
	ca := s.resolveChatAgent(c)
	if ca == nil {
		finishReason = s.chatUnavailableReason()
		return
	}
	pg := s.m.pg
	maxTurns := s.agentMaxTurns(c.AgentKey)
	maxDuration := time.Duration(s.agentRunSeconds(c.AgentKey)) * time.Second
	webSearch := false
	if a, err := pg.GetAgentByKey(c.AgentKey); err == nil && a != nil {
		webSearch = a.WebSearch
	}
	sessionID := s.convBusyKey(c.ID) // sesión de transcripción "conv-<id>"
	emit := func(rec db.Activity) {
		if _, err := pg.AppendConvActivity(c.ID, rec); err != nil {
			log.Printf("[conv %d] append activity failed: %v", c.ID, err)
		}
	}
	// En una detención manual, ctx queda cancelado; Chat ya emite un paso limpio de «Detenido
	// manualmente», así que se omite la entrada con el error en bruto: solo se muestran los fallos
	// reales.
	if _, err := ca.Chat(ctx, c.AgentKey, sessionID, msg, maxTurns, maxDuration, webSearch, emit); err != nil {
		finishReason = err.Error()
		if ctx.Err() == nil {
			_, _ = pg.AppendConvActivity(c.ID, db.Activity{Worker: c.AgentKey, Kind: "text", IsError: true,
				Summary: "(Error: " + err.Error() + ")", Detail: err.Error()})
		}
	} else {
		finishStatus, finishReason = "completed", ""
	}
	_ = pg.TouchConversation(c.ID)
}

// triggerBehavior es la estrategia de posprocesamiento de disparadores P3 de un agente, en caché
// (ver las columnas trigger_* de la tabla agents). Se lee una vez por disparo en StartTriggeredRun
// para que la bomba de la cola nunca toque la BD mientras retiene queueMu.
type triggerBehavior struct {
	runMode     string // serial | parallel
	mergeMode   string // by_task | all | none (lo usa serial; parallel lo ignora: cada disparo tiene su propia sesión)
	maxParallel int    // límite de concurrencia por agente que usa parallel; <=0 = sin límite
}

// readTriggerBehavior carga la estrategia de un agente y recurre a valores seguros por defecto
// (serial / all / 5) ante cualquier error o valor de enumeración desconocido.
func (s *Server) readTriggerBehavior(agentKey string) triggerBehavior {
	b := triggerBehavior{runMode: "serial", mergeMode: "all", maxParallel: 5}
	if s.m.pg == nil {
		return b
	}
	a, err := s.m.pg.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return b
	}
	if a.TriggerRunMode == "parallel" {
		b.runMode = "parallel"
	}
	switch a.TriggerMergeMode {
	case "by_task", "all", "none":
		b.mergeMode = a.TriggerMergeMode
	}
	b.maxParallel = a.TriggerMaxParallel
	return b
}

// StartTriggeredRun pone en cola un disparo P3 para agentKey y bombea la cola. La estrategia del
// agente decide la concurrencia y la fusión: serial → se ejecuta de a uno (con fusión opcional por
// tarea / todos / ninguno); parallel → cada disparo corre en su propia conversación concurrente
// hasta trigger_max_parallel. Los agentes distintos siempre corren en paralelo.
func (s *Server) StartTriggeredRun(agentKey, title, message string, taskID int64, mergeable bool, taskDesc, taskGoal string) {
	if s.m.pg == nil || s.chatAgentRef() == nil {
		return
	}
	cfg := s.readTriggerBehavior(agentKey) // lectura de la BD ANTES del lock (nunca bajo queueMu)
	s.queueMu.Lock()
	s.triggerCfg[agentKey] = cfg
	s.triggerQ[agentKey] = append(s.triggerQ[agentKey], triggeredRun{agentKey: agentKey, title: title, message: message, taskID: taskID, taskDesc: taskDesc, taskGoal: taskGoal, mergeable: mergeable})
	s.pumpLocked(agentKey)
	s.queueMu.Unlock()
}

// pumpLocked lanza los disparos en cola de un agente hasta su límite de concurrencia y luego
// retorna. Serial → límite 1; parallel → límite = maxParallel (<=0 → sin límite). Cada ejecución
// lanzada vuelve a bombear al terminar (runAndPump) para ocupar el lugar liberado. Quien llama
// retiene queueMu.
func (s *Server) pumpLocked(agentKey string) {
	if s.ctx.Err() != nil {
		return
	}
	cfg := s.triggerCfg[agentKey]
	limit := 1
	if cfg.runMode == "parallel" {
		if cfg.maxParallel <= 0 {
			limit = math.MaxInt
		} else {
			limit = cfg.maxParallel
		}
	}
	for s.triggerActive[agentKey] < limit && len(s.triggerQ[agentKey]) > 0 {
		item := s.nextTriggerRun(agentKey, cfg)
		s.triggerActive[agentKey]++
		go s.runAndPump(agentKey, item)
	}
}

// runAndPump ejecuta un disparo hasta el final, luego decrementa el contador de activos y vuelve a
// bombear para ocupar el lugar liberado (limpia los mapas del agente cuando queda totalmente
// inactivo).
func (s *Server) runAndPump(agentKey string, item triggeredRun) {
	s.runTriggeredRun(item)
	s.queueMu.Lock()
	s.triggerActive[agentKey]--
	if s.triggerActive[agentKey] <= 0 && len(s.triggerQ[agentKey]) == 0 {
		delete(s.triggerActive, agentKey)
		delete(s.triggerQ, agentKey)
		delete(s.triggerCfg, agentKey)
	} else {
		s.pumpLocked(agentKey)
	}
	s.queueMu.Unlock()
}

// nextTriggerRun saca la siguiente ejecución de la cola del agente según el modo de fusión:
//
//	parallel / none → un elemento de la cabeza, sin fusión
//	by_task         → la cabeza + todos los disparos fusionables en cola de la misma tarea, en uno
//	all             → TODA la cola fusionada en una ejecución (sin importar tarea/tipo)
//
// Quien llama retiene queueMu.
func (s *Server) nextTriggerRun(agentKey string, cfg triggerBehavior) triggeredRun {
	q := s.triggerQ[agentKey]
	if cfg.runMode == "parallel" || cfg.mergeMode == "none" {
		s.triggerQ[agentKey] = q[1:]
		return q[0]
	}
	if cfg.mergeMode == "all" {
		s.triggerQ[agentKey] = q[:0:0]
		return mergeAllRuns(q)
	}
	// by_task: la cabeza + los disparos fusionables de la misma tarea.
	head := q[0]
	if !head.mergeable || head.taskID == 0 {
		s.triggerQ[agentKey] = q[1:]
		return head
	}
	group := []triggeredRun{head}
	rest := q[:0:0] // conserva en orden los elementos que no coinciden
	for _, it := range q[1:] {
		if it.mergeable && it.taskID == head.taskID {
			group = append(group, it)
		} else {
			rest = append(rest, it)
		}
	}
	s.triggerQ[agentKey] = rest
	return mergeTriggeredRuns(group)
}

// taskContextHeader genera una sola vez la descripción/el objetivo de una tarea. Los disparos de la
// misma tarea comparten este bloque, así que el planificador ya no lo repite por evento (un objetivo
// de tarea largo multiplicado por N disparos era la causa principal del exceso de tamaño). Devuelve
// "" para los disparadores interval/none (taskID==0, sin contexto de tarea). desc/goal se truncan
// para que incluso una sola copia quede acotada.
func taskContextHeader(taskID int64, desc, goal string) string {
	if desc == "" && goal == "" {
		// No hay contexto de tarea que mostrar (disparo interval/none, o una ejecución fusionada que ya
		// incluyó sus encabezados por tarea y vació estos campos).
		return ""
	}
	if goal != "" {
		return fmt.Sprintf("[Tarea #%d %s (objetivo: %s)]", taskID, trunc(desc, 200), trunc(goal, 500))
	}
	return fmt.Sprintf("[Tarea #%d %s]", taskID, trunc(desc, 200))
}

// finalTriggerMessage genera el mensaje que realmente se envía al agente para un solo disparo (sin
// fusionar): el encabezado de contexto de la tarea (escrito una vez) seguido del cuerpo del evento.
// Las ejecuciones fusionadas incluyen sus encabezados por tarea en el texto y vacían
// taskDesc/taskGoal, así que aquí se devuelve su mensaje sin cambios.
func finalTriggerMessage(item triggeredRun) string {
	if h := taskContextHeader(item.taskID, item.taskDesc, item.taskGoal); h != "" {
		return h + "\n" + item.message
	}
	return item.message
}

// mergeTriggeredRuns pliega varios disparos de eventos de la misma tarea en una ejecución: el
// encabezado de contexto compartido escrito UNA vez y luego el cuerpo de cada evento, para que el
// agente atienda la ráfaga de la tarea en una sola conversación sin repetir por evento la
// descripción/el objetivo de la tarea (que pueden ser largos).
func mergeTriggeredRuns(items []triggeredRun) triggeredRun {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	var b strings.Builder
	fmt.Fprintf(&b, "[Esta conversación reúne eventos de la tarea #%d: %d activaciones; trátalas en conjunto]\n", first.taskID, len(items))
	if h := taskContextHeader(first.taskID, first.taskDesc, first.taskGoal); h != "" {
		fmt.Fprintf(&b, "%s\n", h) // misma tarea → el contexto de la tarea aparece una vez
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n── Activación %d ──\n%s\n", i+1, it.message)
	}
	return triggeredRun{
		agentKey:  first.agentKey,
		title:     fmt.Sprintf("Activación combinada · task#%d · %d eventos", first.taskID, len(items)),
		message:   b.String(),
		taskID:    first.taskID,
		mergeable: true,
		// taskDesc/taskGoal quedan vacíos: el encabezado ya se incluyó arriba.
	}
}

// mergeAllRuns pliega TODA la ráfaga en cola en una sola ejecución (merge_mode='all'), sin importar
// el tipo. Los eventos se agrupan por tarea (las tareas en orden de primera aparición, los eventos
// en su orden original dentro de la tarea), así que el encabezado de contexto de cada tarea, con su
// descripción/objetivo posiblemente largos, se escribe exactamente UNA vez aunque en la cola se
// intercalen disparos de tareas distintas. No se conserva la cronología entre tareas (los cuerpos de
// los eventos no llevan marcas de tiempo, así que al agente le resulta más fácil leerlos agrupados
// por tarea).
func mergeAllRuns(items []triggeredRun) triggeredRun {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	order := []int64{}
	groups := map[int64][]triggeredRun{}
	for _, it := range items {
		if _, seen := groups[it.taskID]; !seen {
			order = append(order, it.taskID)
		}
		groups[it.taskID] = append(groups[it.taskID], it)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Esta conversación reúne %d activaciones de la cola (%d tareas en total); trátalas en conjunto]\n", len(items), len(order))
	seq := 0
	for _, tid := range order {
		g := groups[tid]
		if h := taskContextHeader(tid, g[0].taskDesc, g[0].taskGoal); h != "" {
			fmt.Fprintf(&b, "\n%s\n", h) // misma tarea → el contexto aparece una vez, aunque esté intercalada
		}
		for _, it := range g {
			seq++
			fmt.Fprintf(&b, "\n── Activación %d (task#%d) ──\n%s\n", seq, tid, it.message)
		}
	}
	return triggeredRun{
		agentKey:  first.agentKey,
		title:     fmt.Sprintf("Activación combinada · Todo · %d eventos", len(items)),
		message:   b.String(),
		taskID:    first.taskID,
		mergeable: true,
		// taskDesc/taskGoal quedan vacíos: los encabezados por tarea ya se incluyeron arriba.
	}
}

// runTriggeredRun crea la conversación de un disparo en cola, registra el turno humano y lo
// ejecuta de forma síncrona (bloquea hasta que termina la ejecución). recover evita que un panic
// mate el bucle de vaciado y deje atascada la cola del agente.
func (s *Server) runTriggeredRun(item triggeredRun) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", item.agentKey, r)
		}
	}()
	pg := s.m.pg
	c, err := pg.CreateConversation(item.agentKey, firstLine(item.title, 60), nil)
	if err != nil {
		log.Printf("[trigger] create conversation for %s failed: %v", item.agentKey, err)
		return
	}
	msg := finalTriggerMessage(item) // antepone el encabezado de contexto de la tarea en disparos individuales (sin fusionar)
	if _, err := pg.AppendConvActivity(c.ID, db.Activity{Worker: item.agentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg}); err != nil {
		log.Printf("[trigger] append msg failed: %v", err)
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()
	s.runConversationSync(c, msg, busyKey)
}

// firstLine devuelve una vista previa de una sola línea y longitud limitada (compartida con los resúmenes).
func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}
