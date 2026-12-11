package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// Endpoints CRUD manuales de «Restricciones de operación» en la pestaña Resumen, más la lectura de
// los interruptores del alcance de inyección. Las restricciones de operación (allow/deny) se
// escriben en la misma tabla task_constraints que usa la herramienta set_constraints del lado del
// agente; aquí es una persona quien agrega, edita o elimina directamente en la interfaz. Las
// restricciones son solo contexto del prompt: después de agregar, editar o eliminar NO se notifica
// al planner; la siguiente ronda de planificación lee la BD y las aplica de forma natural (decisión
// de producto). Cada manejador de cambios pasa por beginTaskOperation/decInflight para evitar la
// condición de carrera con el borrado de la tarea (igual que el CRUD de objetivos/intenciones).

// Claves de settings de los interruptores del alcance de inyección, todos activados por defecto
// (segundo parámetro de GetBool = true).
const (
	settingConstraintsInjectPlanner = "constraints_inject_planner"
	settingConstraintsInjectWorker  = "constraints_inject_worker"
)

// constraintInjectPlanner / constraintInjectWorker informan si las restricciones de operación se
// inyectan en el prompt de sistema del agente correspondiente (activado por defecto). Se pasan al
// planner/worker como resolver y se leen en cada ronda → cambiar el interruptor surte efecto de
// inmediato.
func (s *Server) constraintInjectPlanner() bool {
	return s.m.pg.GetBool(settingConstraintsInjectPlanner, true)
}

func (s *Server) constraintInjectWorker() bool {
	return s.m.pg.GetBool(settingConstraintsInjectWorker, true)
}

// listConstraints devuelve todas las restricciones de operación de esta tarea (allow primero, deny después).
func (s *Server) listConstraints(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	rows, err := t.Store.ListConstraints()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"constraints": constraintDTOs(rows)})
}

// addConstraint agrega manualmente una restricción de operación (kind=allow|deny). No notifica al planner.
func (s *Server) addConstraint(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden agregar restricciones")
		return
	}
	defer s.engine.decInflight(t.ID)

	var body struct {
		Text string `json:"text"`
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "El contenido de la restricción no puede estar vacío")
		return
	}
	kind := normalizeConstraintKind(body.Kind)
	if kind == "" {
		writeErr(w, 400, "kind debe ser allow o deny")
		return
	}
	id, err := t.Store.AddConstraint(kind, text, "human")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, ConstraintDTO{ID: strconv.FormatInt(id, 10), Kind: kind, Text: text, Origin: "human"})
}

// editConstraint modifica manualmente una restricción (kind + text). No notifica al planner.
func (s *Server) editConstraint(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden modificar restricciones")
		return
	}
	defer s.engine.decInflight(t.ID)

	cid, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || cid <= 0 {
		writeErr(w, 400, "El id de la restricción no es válido")
		return
	}
	var body struct {
		Text string `json:"text"`
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "El contenido de la restricción no puede estar vacío")
		return
	}
	kind := normalizeConstraintKind(body.Kind)
	if kind == "" {
		writeErr(w, 400, "kind debe ser allow o deny")
		return
	}
	if err := t.Store.UpdateConstraint(cid, kind, text); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, ConstraintDTO{ID: strconv.FormatInt(cid, 10), Kind: kind, Text: text})
}

// deleteConstraint elimina manualmente una restricción. No notifica al planner.
func (s *Server) deleteConstraint(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "La tarea no existe")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando; no se pueden eliminar restricciones")
		return
	}
	defer s.engine.decInflight(t.ID)

	cid, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || cid <= 0 {
		writeErr(w, 400, "El id de la restricción no es válido")
		return
	}
	if err := t.Store.DeleteConstraint(cid); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// normalizeConstraintKind pasa a minúsculas y valida el tipo; "" si no es válido.
func normalizeConstraintKind(k string) string {
	k = strings.TrimSpace(strings.ToLower(k))
	if k == "allow" || k == "deny" {
		return k
	}
	return ""
}

// constraintDTOs convierte las filas de la BD al formato del frontend.
func constraintDTOs(in []db.Constraint) []ConstraintDTO {
	out := make([]ConstraintDTO, 0, len(in))
	for _, c := range in {
		out = append(out, ConstraintDTO{
			ID:     strconv.FormatInt(c.ID, 10),
			Kind:   c.Kind,
			Text:   c.Text,
			Origin: c.Origin,
			TS:     rfc3339(c.CreatedAt),
		})
	}
	return out
}
