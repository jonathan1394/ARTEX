package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

const maxFindingFollowUpRunes = 4000

func findingPaginationParam(raw string, fallback, upperBound int) int {
	value := atoiDefault(raw, fallback)
	if value <= 0 {
		value = fallback
	}
	if upperBound > 0 && value > upperBound {
		value = upperBound
	}
	return value
}

// findingFilterFromQuery construye el filtro compartido de hallazgos a partir del query string de una
// solicitud. La lista, los grupos, el árbol de activos y la exportación usan este mismo análisis; para
// agregar un criterio de filtrado basta con cambiarlo aquí.
func findingFilterFromQuery(q url.Values) db.FindingFilter {
	return db.FindingFilter{
		Severity:  normFilter(q.Get("severity")),
		Status:    normFilter(q.Get("status")),
		VulnClass: normFilter(q.Get("vulnclass")),
		// task_id (independiente del parámetro task, que cambia a la rama «por nodo de tarea»): filtra por
		// tarea la tabla global.
		TaskID:     normFilter(q.Get("task_id")),
		Query:      q.Get("q"),
		Sort:       q.Get("sort"),
		AssetScope: strings.TrimSpace(q.Get("asset_scope")),
	}
}

// findingAssetTree entrega el árbol del lado izquierdo de la vista «por activo»: todos los activos que
// tienen al menos un hallazgo coincidente, más los ancestros necesarios para ubicarlos.
func (s *Server) findingAssetTree(w http.ResponseWriter, r *http.Request) {
	tree, err := s.m.pg.BuildFindingAssetTree(findingFilterFromQuery(r.URL.Query()))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, tree)
}

// findingGroups entrega la página de grupos por tarea que usa la vista global de hallazgos.
// Los hallazgos dentro de un grupo siguen usando el endpoint plano de hallazgos que ya existe, lo que
// mantiene compatibles a los clientes del panel y de exportación y da a cada grupo expandido su propio
// cursor de página independiente.
func (s *Server) findingGroups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := findingPaginationParam(q.Get("page"), 1, 0)
	limit := findingPaginationParam(q.Get("limit"), 10, 100)
	groups, total, findingTotal, err := s.m.pg.ListFindingGroups(findingFilterFromQuery(q), page, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// PostgreSQL es el dueño de la persistencia de paused/queued. El motor en vivo agrega la misma vista
	// derivada running/idle que usan los DTO de tarea, para que los grupos de hallazgos no queden atrasados
	// respecto de la lista de tareas mientras un Agent está ejecutándose.
	if s.engine != nil {
		for i := range groups {
			if groups[i].TaskID == nil {
				continue
			}
			if task, ok := s.m.Task(i64s(*groups[i].TaskID)); ok {
				groups[i].TaskStatus = s.resolvedTaskStatus(task)
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"items":         groups,
		"total":         total,
		"finding_total": findingTotal,
		"page":          page,
		"page_size":     limit,
	})
}

// deepenFinding crea una intención humana de alta prioridad para un Worker bajo la tarea original del
// hallazgo. La escritura en la BD valida y enlaza el nodo vivo del hallazgo; después, la admisión de
// tareas reactiva la tarea o la pone en cola por el camino de concurrencia compartido.
func (s *Server) deepenFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "El id de la vulnerabilidad no es válido")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req struct {
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "El cuerpo de la solicitud es demasiado grande")
		} else {
			writeErr(w, http.StatusBadRequest, "JSON no válido: "+err.Error())
		}
		return
	}
	description := strings.TrimSpace(req.Description)
	switch {
	case description == "":
		writeErr(w, 400, "La descripción es obligatoria")
		return
	case utf8.RuneCountInString(description) > maxFindingFollowUpRunes:
		writeErr(w, 400, fmt.Sprintf("description must be at most %d characters", maxFindingFollowUpRunes))
		return
	}

	finding, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if finding == nil {
		writeErr(w, 404, "La vulnerabilidad no existe")
		return
	}
	if finding.TaskID == nil || finding.NodeID == nil {
		writeErr(w, 409, "La tarea o el nodo de origen de la vulnerabilidad ya no está disponible")
		return
	}
	t, ok := s.m.Task(i64s(*finding.TaskID))
	if !ok || t == nil {
		writeErr(w, 409, "La tarea de origen de la vulnerabilidad ya no está disponible")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "La tarea se está eliminando")
		return
	}
	defer s.engine.decInflight(t.ID)

	audit := db.Activity{
		Worker:  "system",
		Kind:    "text",
		Summary: "Intención de explotación en profundidad enviada manualmente",
		Detail:  description,
	}
	intentID, audit, err := t.Store.AddFindingFollowUpIntent(id, *finding.NodeID, description, audit)
	if errors.Is(err, db.ErrFindingOriginUnavailable) {
		writeErr(w, 409, "La tarea o el nodo de origen de la vulnerabilidad ya no está disponible")
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	queued, err := s.admitTask(t, "resume")
	if err != nil {
		if rollbackErr := t.Store.DiscardOpenIntent(intentID); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("discard follow-up intent %d: %w", intentID, rollbackErr))
		}
		writeErr(w, 500, err.Error())
		return
	}
	// La fila de auditoría se confirmó de forma atómica junto con la intención. Publica exactamente esa
	// fila; emitActivity insertaría una segunda copia y rompería la correspondencia entre BD y SSE.
	s.engine.Broadcaster().Publish(t.ID, audit)
	s.engine.touch(t.ID)
	// La admisión puede despertar a un Worker de inmediato. Informa el estado persistido de la intención
	// observado al momento de responder, en lugar de afirmar siempre que sigue open. La marca queued a
	// nivel de tarea se mantiene separada porque una tarea en cola conserva a propósito su intención de
	// Worker en open hasta recibir un lugar de concurrencia.
	state := "open"
	if current, stateErr := t.Store.GetNode(intentID); stateErr == nil && current != nil {
		state = current.State
	}
	writeJSON(w, 200, map[string]any{
		"task_id":   t.ID,
		"intent_id": i64s(intentID),
		"state":     state,
		"queued":    queued,
	})
}
