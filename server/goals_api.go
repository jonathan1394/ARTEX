package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// Interfaz CRUD manual de «Gestión de objetivos» en la vista general. Escribe el mismo conjunto de nodos
// goal que la herramienta set_goals del lado del agente, pero el punto de entrada es una persona que
// agrega, borra o modifica directamente en la interfaz; tras agregar o modificar se reutiliza la lógica de
// «revivir la tarea» (admitTask resume: estado final→running, quitar la pausa y encolar si hace falta); el
// borrado no la revive (decisión de producto). Cada handler que modifica pasa por
// beginTaskOperation/decInflight para evitar condiciones de carrera con el borrado de la tarea (igual que
// el CRUD de intenciones).

// listGoals devuelve todos los objetivos de esta tarea (con text/vulnclass/state ya separados) para que
// los muestre la tarjeta de gestión de objetivos.
func (s *Server) listGoals(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	goals, err := t.Store.ListByKind(db.KindGoal, 10000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"goals": goalDTOs(goals)})
}

// addGoal agrega un objetivo a mano: lo guarda en la BD (colgado de la raíz de la tarea con spawns) →
// registra un disparador «se agregó un objetivo» que despierta al planner → revive la tarea para que el
// planificador vuelva a evaluar, según el objetivo nuevo, si ya se cumplió.
func (s *Server) addGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden agregar objetivos")
		return
	}
	defer s.engine.decInflight(t.ID)

	var body struct {
		Text      string `json:"text"`
		VulnClass string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "El contenido del objetivo no puede estar vacío")
		return
	}
	payload := map[string]any{"text": text}
	if vc := strings.TrimSpace(body.VulnClass); vc != "" {
		payload["vulnclass"] = vc
	}
	id, err := t.Store.AddGoal(payload, "human")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if of, _ := t.Store.OriginFactID(); of > 0 && id > 0 {
		_ = t.Store.Link(of, db.RelSpawns, id) // goal desciende de la raíz de la tarea (hecho de origen)
	}
	t.NotifyGoal([]string{text}) // registra el disparador «la persona agregó un objetivo: …» y despierta al planner
	s.reviveTask(t)              // devuelve a ejecución una tarea terminada o en pausa para que siga
	node, _ := t.Store.GetNode(id)
	if node == nil {
		writeErr(w, 500, "No se pudo leer el objetivo después de guardarlo")
		return
	}
	writeJSON(w, 200, goalDTO(node))
}

// editGoal modifica a mano el texto (y vulnclass) de un objetivo: actualiza la BD → registra el disparador
// «el usuario cambió el objetivo de old a new» que despierta al planner → revive la tarea para que el
// planificador ajuste el rumbo según el objetivo nuevo.
func (s *Server) editGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden modificar objetivos")
		return
	}
	defer s.engine.decInflight(t.ID)

	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeErr(w, 400, "El id del objetivo no es válido")
		return
	}
	var body struct {
		Text      string `json:"text"`
		VulnClass string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "El contenido del objetivo no puede estar vacío")
		return
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if node == nil || node.Kind != db.KindGoal {
		writeErr(w, 404, "El objetivo no existe")
		return
	}
	oldText := goalDTO(node).Text
	if err := t.Store.UpdateGoalPayload(gid, text, strings.TrimSpace(body.VulnClass)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	t.NotifyGoalEdited(oldText, text) // registra el disparador «la persona cambió el objetivo de old a new» y despierta al planner
	s.reviveTask(t)                   // igual que al agregar: revive la tarea para reevaluarla según el objetivo nuevo
	updated, _ := t.Store.GetNode(gid)
	if updated == nil {
		writeErr(w, 500, "No se pudo leer el objetivo después de actualizarlo")
		return
	}
	writeJSON(w, 200, goalDTO(updated))
}

// deleteGoal borra a mano un objetivo (borrado físico, con borrado en cascada de aristas y anclas): lo
// borra de la BD → registra el disparador «el usuario eliminó el objetivo X» y despierta al planner para
// que reevalúe los objetivos restantes. Por decisión de producto, el borrado [NO] revive la tarea.
func (s *Server) deleteGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden eliminar objetivos")
		return
	}
	defer s.engine.decInflight(t.ID)

	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeErr(w, 400, "El id del objetivo no es válido")
		return
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if node == nil || node.Kind != db.KindGoal {
		writeErr(w, 404, "El objetivo no existe")
		return
	}
	text := goalDTO(node).Text
	if err := t.Store.DeleteGoal(gid); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	t.NotifyGoalDeleted(text) // registra el disparador «la persona eliminó este objetivo: …» y despierta al planner (no revive la tarea)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
