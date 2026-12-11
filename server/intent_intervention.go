package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

const maxWorkerMessageBytes = 64 << 10

func validWorkerMessageRequestID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

// sendWorkerMessage continúa una intención de Worker en pausa con un mensaje escrito por una persona.
// El mensaje se inyecta como entrada del turno siguiente por el mismo camino de reanudación desde la
// transcripción que usa el worker en una reanudación normal (ExecuteWithMessage), así que reutiliza el
// mecanismo existente de pausa y reanudación en lugar de un protocolo a medida.
// La ejecución ocurre en una goroutine dedicada fuera del pool de workers (runDetachedIntent), de modo que
// el mensaje se atiende de inmediato aunque todos los lugares del pool estén ocupados, igual que el
// manejador de chat del agente principal inicia su ejecución directamente. Solo en memoria: si el proceso
// se reinicia, la intención se vuelve a ejecutar desde su transcripción sin el mensaje, lo cual es
// aceptable para esta acción poco frecuente de interrumpir y continuar.
func (s *Server) sendWorkerMessage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "La tarea no existe")
		return
	}
	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || iid <= 0 {
		writeErr(w, http.StatusBadRequest, "El id de la intención no es válido")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkerMessageBytes)
	var req struct {
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "El cuerpo de la solicitud es demasiado grande")
			return
		}
		writeErr(w, http.StatusBadRequest, "JSON no válido: "+err.Error())
		return
	}
	message := strings.TrimSpace(req.Message)
	requestID := strings.TrimSpace(req.RequestID)
	if message == "" {
		writeErr(w, http.StatusBadRequest, "El mensaje no puede estar vacío")
		return
	}
	if len([]rune(message)) > 4000 {
		writeErr(w, http.StatusBadRequest, "El mensaje no puede superar los 4000 caracteres")
		return
	}
	if !validWorkerMessageRequestID(requestID) {
		writeErr(w, http.StatusBadRequest, "request_id debe tener entre 1 y 128 letras, números, -, _, . o :")
		return
	}

	// Rechaza de entrada los estados de la tarea que no permiten ejecutar, para que quien llama reciba un
	// motivo claro en lugar de una operación que no hace nada en silencio. La propia intención debe estar en
	// pausa: el flujo de la interfaz es primero interrumpir (pausar) y después enviar.
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, http.StatusConflict, "La tarea se está eliminando; no se pueden enviar mensajes al Worker")
		return
	}
	lifecycle := t.lifecycleSnapshot()
	switch {
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		writeErr(w, http.StatusConflict, "La tarea está en pausa; reanúdala antes de enviar mensajes al Worker")
		return
	case lifecycle.Queued:
		writeErr(w, http.StatusConflict, "No se pueden enviar mensajes al Worker de una tarea en cola")
		return
	case isTerminalStatus(lifecycle.Status):
		writeErr(w, http.StatusConflict, "No se pueden enviar mensajes al Worker de una tarea en estado final")
		return
	case s.engine.isSettling(t.ID):
		writeErr(w, http.StatusConflict, "La tarea está en la fase de cierre; no se pueden enviar mensajes al Worker")
		return
	}

	node, err := t.Store.GetNode(iid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if node == nil {
		if inherited, sourceErr := t.Store.GetNodeWithSources(iid); sourceErr == nil && inherited != nil && inherited.Inherited {
			writeErr(w, http.StatusConflict, "La intención heredada es de solo lectura; no se pueden enviar mensajes al Worker")
			return
		}
		writeErr(w, http.StatusNotFound, "La intención no existe")
		return
	}
	if node.Kind != db.KindIntent {
		writeErr(w, http.StatusConflict, "El nodo no es una intención")
		return
	}
	if node.State != "paused" {
		writeErr(w, http.StatusConflict, "Solo se pueden enviar mensajes a un Worker en pausa; páusalo primero")
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, message)
	if !ok {
		return
	}

	// runDetachedIntent hace la transición paused->running, emite el turno del usuario e inicia una ejecución
	// dedicada. La ejecución cuelga de s.ctx para que un navegador desconectado no pueda dejarla varada,
	// mientras que pausar o borrar la tarea o apagar el servidor sí la detienen.
	if err := s.engine.runDetachedIntent(s.ctx, t, iid, requestID, message, agentMessage); err != nil {
		switch {
		case errors.Is(err, db.ErrIntentStateConflict):
			writeErr(w, http.StatusConflict, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         iid,
		"state":      "running",
		"accepted":   true,
		"request_id": requestID,
	})
}
