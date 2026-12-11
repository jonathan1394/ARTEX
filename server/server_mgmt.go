package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/skill"
)

// validSkillName verifica las restricciones de nombre de agentskills.io, ampliadas para que un skill
// también pueda tener nombre en chino (o en cualquier otra escritura): el ASCII debe seguir siendo
// alfanumérico en minúsculas + guiones, mientras que las letras/dígitos no ASCII se aceptan tal cual.
// De 1 a 64 runas, debe empezar con una letra, sin guiones iniciales/finales/consecutivos.
// El nombre también sirve como nombre de directorio bajo skillDir, así que no se deja pasar nada que
// pueda formar una ruta (separadores, puntos, espacios, caracteres de control).
func validSkillName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	rs := []rune(name)
	if len(rs) > 64 {
		return false
	}
	isLetter := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r > unicode.MaxASCII && unicode.IsLetter(r))
	}
	if !isLetter(rs[0]) || rs[len(rs)-1] == '-' {
		return false
	}
	for _, r := range rs {
		switch {
		case isLetter(r), r >= '0' && r <= '9', r == '-':
		case r > unicode.MaxASCII && unicode.IsDigit(r):
		default:
			return false
		}
	}
	return !strings.Contains(name, "--")
}

// reAgentKey replica la verificación de agents.key en la base de datos: empieza con letra minúscula y
// sigue con letras minúsculas / dígitos / guiones bajos.
var reAgentKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// pgReady devuelve el handle de PG, o escribe un 503 y devuelve nil si no está disponible.
func (s *Server) pg(w http.ResponseWriter) *db.DB {
	if s.m.pg == nil {
		writeErr(w, 503, "La fuente de datos de administración (PostgreSQL) no está conectada")
		return nil
	}
	return s.m.pg
}

func pathInt(r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n, err == nil
}

func decode(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

// ---------- tareas (eliminar) ----------

const taskDeleteDrainTimeout = 10 * time.Second

func canonicalTaskID(raw string) (string, bool) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

// beginTaskDelete serializa la barrera de eliminación con la pausa, la reanudación, la admisión y la
// reconciliación FIFO. Todas las rutas del ciclo de vida vuelven a verificar deleting después de tomar
// concMu, así que ninguna puede confirmar un estado contradictorio una vez que esto regresa.
func (s *Server) beginTaskDelete(taskID string) bool {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	if s.engine.IsDeleting(taskID) {
		return false
	}
	return s.engine.BeginDelete(taskID)
}

// abortTaskDelete restaura la barrera de ejecución a partir de la fila de tarea confirmada, no del
// estado en memoria observado antes de iniciar la eliminación. Mantener la tarea pausada cuando la fila
// no se puede leer es lo conservador: una reanudación explícita posterior puede recuperarla de forma
// segura sin permitir que el trabajo escape de una eliminación incierta.
func (s *Server) abortTaskDelete(taskID string) {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	keepPaused := true
	if id, err := strconv.ParseInt(taskID, 10, 64); err == nil && s.m != nil && s.m.pg != nil {
		if persisted, getErr := s.m.pg.GetTask(id); getErr == nil && persisted != nil {
			keepPaused = persisted.Paused || persisted.Queued
		} else if task, ok := s.m.Task(taskID); ok {
			state := task.lifecycleSnapshot()
			keepPaused = state.Paused || state.Queued
			if getErr != nil {
				log.Printf("[task-delete] task %s: falló la lectura del estado guardado; la barrera se restaura con el estado en memoria: %v", taskID, getErr)
			}
		} else if getErr == nil {
			// La solicitud apuntaba a una tarea que no existe. No se conserva una entrada de pausa sintética
			// después de liberar su barrera temporal de eliminación.
			keepPaused = false
		}
	}
	s.engine.AbortDelete(taskID, keepPaused)
}

func (s *Server) pgDeleteTask(w http.ResponseWriter, r *http.Request) {
	id, ok := canonicalTaskID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "El id de la tarea no es válido")
		return
	}
	var opts DeleteTaskOptions
	if err := decode(r, &opts); err != nil && err != io.EOF {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if !s.beginTaskDelete(id) {
		writeErr(w, http.StatusConflict, "La tarea se está eliminando")
		return
	}
	deleted := false
	defer func() {
		if !deleted {
			s.abortTaskDelete(id)
		}
	}()

	// Las ejecuciones del agente principal usan un contexto separado del de planner/workers. Se cancela y
	// se espera a que ambos dominios de ejecución hayan regresado antes de eliminar las transcripciones.
	s.cancelTaskChat(id, agent.AbortTaskDeleted)
	drainCtx, cancelDrain := context.WithTimeout(r.Context(), taskDeleteDrainTimeout)
	defer cancelDrain()
	if err := s.waitTaskQuiescent(drainCtx, id); err != nil {
		writeErr(w, http.StatusConflict, "La tarea todavía tiene agentes en ejecución; se canceló la eliminación")
		return
	}

	if err := s.drainTaskSideQuestions(drainCtx, id); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	result, err := s.m.DeleteTask(id, opts)
	if err != nil {
		var committed *taskDeleteCommittedError
		if errors.As(err, &committed) {
			// PostgreSQL ya no la tiene. Se completa el desmontaje en ejecución y se devuelven los conteos
			// auditables junto con la advertencia de la limpieza posterior a la confirmación.
			s.engine.StopTask(id)
			s.taskAgentMu.Lock()
			delete(s.taskAgents, id)
			s.taskAgentMu.Unlock()
			deleted = true
			writeCommittedTaskDelete(w, result, err)
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	// El Manager ya quitó la tarea del registro, así que ninguna operación nueva de la API puede
	// resolverla. Ahora se detienen y se esperan todas las goroutines del Engine que pertenecen a la tarea
	// y se limpian sus mapas de ciclo de vida antes de liberar la barrera de eliminación.
	s.engine.StopTask(id)
	s.taskAgentMu.Lock()
	delete(s.taskAgents, id)
	s.taskAgentMu.Unlock()
	deleted = true
	writeJSON(w, 200, result)
}

func writeCommittedTaskDelete(w http.ResponseWriter, result DeleteTaskResult, err error) {
	result.CleanupWarning = err.Error()
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) waitTaskQuiescent(ctx context.Context, taskID string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.chatMu.Lock()
		chatBusy := s.chatBusy[taskID]
		s.chatMu.Unlock()
		if s.engine.inflightCount(taskID) == 0 && !chatBusy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ---------- agentes ----------

func (s *Server) pgListAgents(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ags, err := pg.ListAgents()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	dtos := agentDTOs(ags)
	// superpone los conteos de asignaciones por agente (mcp/skill por id, tools por key); es de mejor
	// esfuerzo.
	if mcp, skill, tools, err := pg.AgentBindingCounts(); err == nil {
		for i := range dtos {
			dtos[i].McpCount = mcp[ags[i].ID]
			dtos[i].SkillCount = skill[ags[i].ID]
			dtos[i].ToolCount = tools[ags[i].Key]
		}
	}
	writeJSON(w, 200, map[string]any{"agents": dtos})
}

// pgCreateAgent crea un agente conversacional PERSONALIZADO (builtin=false, rol 'assistant') y le
// siembra un prompt inicial para que su editor no aparezca en blanco.
func (s *Server) pgCreateAgent(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct{ Key, Name, Description string }
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.Key, req.Name = strings.TrimSpace(req.Key), strings.TrimSpace(req.Name)
	if !reAgentKey.MatchString(req.Key) {
		writeErr(w, 400, "key debe empezar con minúscula y contener solo minúsculas, números y guion bajo")
		return
	}
	if req.Name == "" {
		writeErr(w, 400, "El nombre no puede estar vacío")
		return
	}
	if exist, _ := pg.GetAgentByKey(req.Key); exist != nil {
		writeErr(w, 409, "Esa key ya existe")
		return
	}
	a, err := pg.CreateAgent(req.Key, req.Name, req.Description)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// prompt inicial para que el editor muestre algo editable desde el comienzo.
	if err := pg.SeedPromptIfEmpty(a.ID, agent.DefaultAssistantPrompt); err != nil {
		log.Printf("[agents] falló seed starter prompt de %s: %v", a.Key, err)
	}
	writeJSON(w, 200, agentDTO(a))
}

// pgUpdateAgent actualiza el nombre y la descripción de un agente personalizado (los integrados se
// rechazan).
func (s *Server) pgUpdateAgent(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	if a.Builtin {
		writeErr(w, 400, "No se puede modificar el nombre ni la descripción de un agente integrado")
		return
	}
	var req struct{ Name, Description string }
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, 400, "El nombre no puede estar vacío")
		return
	}
	if err := pg.UpdateAgentMeta(a.Key, req.Name, req.Description); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgDeleteAgent elimina un agente personalizado (los integrados se rechazan). Los
// prompts/vars/visibilidad se eliminan en cascada por FK; la limpieza de asignaciones de herramientas
// es de mejor esfuerzo.
func (s *Server) pgDeleteAgent(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	if a.Builtin {
		writeErr(w, 400, "No se puede eliminar un agente integrado")
		return
	}
	if err := pg.DeleteAgent(a.Key); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := pg.RemoveAgentFromToolBindings(a.Key); err != nil {
		log.Printf("[agents] falló la limpieza de las herramientas vinculadas a %s: %v", a.Key, err)
	}
	if err := pg.DeleteTriggersForAgent(a.Key); err != nil {
		log.Printf("[agents] falló la limpieza de los activadores de %s: %v", a.Key, err)
	}
	writeJSON(w, 200, map[string]any{"deleted": a.Key})
}

func (s *Server) agentByKey(w http.ResponseWriter, r *http.Request) (*db.DB, *db.Agent, bool) {
	pg := s.pg(w)
	if pg == nil {
		return nil, nil, false
	}
	a, err := pg.GetAgentByKey(r.PathValue("key"))
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil, nil, false
	}
	if a == nil {
		writeErr(w, 404, "El agente no existe")
		return nil, nil, false
	}
	return pg, a, true
}

// pgSaveAgentConfig actualiza la configuración de ejecución de un agente (actualmente max_turns) y
// vuelve a aplicar el LLM en uso para que el cambio surta efecto de inmediato.
func (s *Server) pgSaveAgentConfig(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	// Todos los campos son opcionales (punteros), para que un patch parcial (p. ej. la pestaña de
	// disparadores, que envía solo los campos trigger_*) deje intactos los demás ajustes en lugar de
	// restablecer max_turns/run_seconds a 0.
	var req struct {
		MaxTurns         *int  `json:"max_turns"`
		RunSeconds       *int  `json:"run_seconds"`
		WebSearch        *bool `json:"web_search"`
		InteractiveShell *bool `json:"interactive_shell"`
		// llm_profile_id tiene tres estados: campo ausente = no se toca; null explícito = se quita la
		// asignación (sigue a la tarea o al global); número = se asigna ese perfil.
		LLMProfileID json.RawMessage `json:"llm_profile_id"`
		// Estrategia de procesamiento tras un disparo P3 (los tres son opcionales en conjunto: enviar
		// cualquiera escribe el grupo completo; si no se envía ninguno, no se toca).
		TriggerRunMode     *string `json:"trigger_run_mode"`
		TriggerMergeMode   *string `json:"trigger_merge_mode"`
		TriggerMaxParallel *int    `json:"trigger_max_parallel"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	profileChanged := false
	if req.LLMProfileID != nil { // clave presente (número o null)
		var id *int64
		if err := json.Unmarshal(req.LLMProfileID, &id); err != nil {
			writeErr(w, 400, "El formato de llm_profile_id no es válido")
			return
		}
		if id != nil { // asignación: verifica que el perfil de destino sea válido
			if _, ok := s.loadProfileConfig(*id); !ok {
				writeErr(w, 400, "La configuración de LLM indicada no existe o no es válida")
				return
			}
		}
		if err := pg.SetAgentLLMProfile(a.Key, id); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		profileChanged = true
	}
	if req.MaxTurns != nil {
		mt := *req.MaxTurns
		if mt < 0 {
			mt = 0
		}
		if err := pg.SetAgentMaxTurns(a.Key, mt); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.RunSeconds != nil {
		rs := *req.RunSeconds
		if rs < 0 {
			rs = 0
		}
		if err := pg.SetAgentRunSeconds(a.Key, rs); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.WebSearch != nil {
		if err := pg.SetAgentWebSearch(a.Key, *req.WebSearch); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.InteractiveShell != nil {
		if err := pg.SetAgentInteractiveShell(a.Key, *req.InteractiveShell); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// Estrategia de disparo P3: los tres se escriben como grupo (SetAgentTriggerBehavior escribe las tres
	// columnas de una vez); los campos que faltan se completan con el valor guardado actual, para que
	// enviar uno solo no sobrescriba los otros dos con el predeterminado.
	if req.TriggerRunMode != nil || req.TriggerMergeMode != nil || req.TriggerMaxParallel != nil {
		runMode, mergeMode, maxPar := a.TriggerRunMode, a.TriggerMergeMode, a.TriggerMaxParallel
		if req.TriggerRunMode != nil {
			runMode = *req.TriggerRunMode
		}
		if req.TriggerMergeMode != nil {
			mergeMode = *req.TriggerMergeMode
		}
		if req.TriggerMaxParallel != nil {
			maxPar = *req.TriggerMaxParallel
		}
		if err := pg.SetAgentTriggerBehavior(a.Key, runMode, mergeMode, maxPar); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// cambiar la asignación de LLM de un agente también invalida las cachés de tareas fijadas y por perfil,
	// para que en su siguiente ronda se vuelva a resolver el modelo asignado a cada agente.
	if profileChanged {
		s.invalidateProfileAgents()
	}
	// Los paquetes de tareas capturan ajustes operativos del agente (presupuestos de turnos/tiempo,
	// herramientas, búsqueda web). Se reconstruyen aunque no haya un perfil global configurado.
	s.invalidateTaskAgents()
	// reconstruye los agentes en uso para que los nuevos max_turns/run_seconds/asignación se apliquen sin
	// reiniciar.
	s.cfgMu.Lock()
	cfg, on := s.llmCfg, s.llmOn
	s.cfgMu.Unlock()
	if on {
		_ = s.applyLLM(cfg)
	}
	resp := map[string]any{"ok": true}
	if req.MaxTurns != nil {
		resp["max_turns"] = *req.MaxTurns
	}
	if req.RunSeconds != nil {
		resp["run_seconds"] = *req.RunSeconds
	}
	writeJSON(w, 200, resp)
}

func (s *Server) pgGetAgent(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	cur, _ := pg.CurrentPrompt(a.ID)
	vars, _ := pg.PromptVars(a.ID)
	vars = withGlobalVars(vars)
	vers, _ := pg.ListPromptVersions(a.ID)
	if vers == nil {
		vers = []db.PromptVersion{}
	}
	mcp, _ := pg.AgentVisible(a.ID, "mcp")
	sk, _ := pg.AgentSkillNames(a.ID)
	if sk == nil {
		sk = []string{}
	}
	// Lista de configuraciones de LLM disponibles (id/name/model/si es la predeterminada) para que el
	// frontend muestre el selector de "modelo predeterminado"; la asignación actual está en
	// agent.llm_profile_id.
	profs, _ := pg.ListProfiles()
	llmProfiles := make([]map[string]any, 0, len(profs))
	for _, p := range profs {
		llmProfiles = append(llmProfiles, map[string]any{
			"id": p.ID, "name": p.Name, "model": p.Model, "is_default": p.IsDefault,
		})
	}
	writeJSON(w, 200, map[string]any{
		"agent": agentDTO(a), "prompt": cur, "variables": vars, "versions": vers,
		"visibility":   map[string]any{"mcp": mcp, "skill": sk},
		"llm_profiles": llmProfiles, // configuraciones de LLM que se pueden asignar

		"wrapup_prompt":            a.WrapupPrompt,                  // prompt de cierre guardado (vacío = usa el integrado)
		"wrapup_default":           agent.WrapupDefault(a.Key),      // valor integrado (para el marcador de posición o para restaurar el predeterminado)
		"wrapup_max_turns":         a.WrapupMaxTurns,                // turnos de cierre guardados (0 = usa el valor integrado)
		"wrapup_max_turns_default": agent.WrapupTurnsDefault(a.Key), // turnos integrados predeterminados (para el aviso "0 = predeterminado N")
		// Prompt de cierre por tiempo límite a nivel de tarea (solo worker/planner tienen un valor integrado;
		// con task_timeout_supported el frontend decide si muestra esa sección)
		"task_timeout_wrapup_supported":         agent.TaskTimeoutWrapupDefault(a.Key) != "",
		"task_timeout_wrapup_prompt":            a.TaskTimeoutWrapupPrompt,
		"task_timeout_wrapup_default":           agent.TaskTimeoutWrapupDefault(a.Key),
		"task_timeout_wrapup_max_turns":         a.TaskTimeoutWrapupMaxTurns,
		"task_timeout_wrapup_max_turns_default": agent.WrapupTurnsDefault(a.Key),
	})
}

func (s *Server) pgSavePrompt(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	var body struct{ Template, Note string }
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	vars, _ := pg.PromptVars(a.ID)
	if bad := validateTemplate(body.Template, withGlobalVars(vars)); bad != "" {
		writeErr(w, 400, bad)
		return
	}
	ver, err := pg.SavePrompt(a.ID, body.Template, body.Note, "ui")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"version": ver})
}

// pgResetPrompt restaura el cuerpo del prompt de un agente al valor integrado en el código (sección
// [A]). Solo los agentes integrados tienen un valor en el código; los personalizados no tienen ninguno.
func (s *Server) pgResetPrompt(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	tmpl, has := agent.BuiltinPromptSeeds()[a.Key]
	if !has {
		writeErr(w, 400, "Este agente no tiene un prompt predeterminado integrado; no se puede restaurar")
		return
	}
	ver, err := pg.ResetPromptToDefault(a.ID, tmpl)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"version": ver})
}

// pgSaveWrapup guarda el prompt de cierre (liquidación) de un agente: el texto que se inyecta al
// agotarse el tiempo límite o los pasos. Un cuerpo vacío borra el reemplazo → valor integrado.
func (s *Server) pgSaveWrapup(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	// MaxTurns es opcional (puntero): si se omite, no se toca el presupuesto de turnos guardado.
	var body struct {
		Prompt   string `json:"prompt"`
		MaxTurns *int   `json:"max_turns"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetAgentWrapupPrompt(a.Key, body.Prompt); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if body.MaxTurns != nil {
		n := *body.MaxTurns
		if n < 0 {
			n = 0
		}
		if err := pg.SetAgentWrapupMaxTurns(a.Key, n); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgResetWrapup borra el prompt de cierre que reemplaza al de un agente para que se vuelva a usar el
// integrado en el código.
func (s *Server) pgResetWrapup(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	if err := pg.SetAgentWrapupPrompt(a.Key, ""); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := pg.SetAgentWrapupMaxTurns(a.Key, 0); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":                       true,
		"wrapup_default":           agent.WrapupDefault(a.Key),
		"wrapup_max_turns_default": agent.WrapupTurnsDefault(a.Key),
	})
}

// pgSaveTaskTimeoutWrapup guarda el prompt de cierre por TIEMPO LÍMITE DE TAREA + el presupuesto de
// turnos de un agente (solo worker/planner). Un prompt vacío / 0 turnos borra el reemplazo → valor
// integrado.
func (s *Server) pgSaveTaskTimeoutWrapup(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	var body struct {
		Prompt   string `json:"prompt"`
		MaxTurns *int   `json:"max_turns"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	turns := a.TaskTimeoutWrapupMaxTurns // si no se envía, se conserva el valor original
	if body.MaxTurns != nil {
		turns = *body.MaxTurns
		if turns < 0 {
			turns = 0
		}
	}
	if err := pg.SetAgentTaskTimeoutWrapup(a.Key, body.Prompt, turns); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgResetTaskTimeoutWrapup borra el reemplazo del cierre por tiempo límite de tarea → valor integrado.
func (s *Server) pgResetTaskTimeoutWrapup(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	if err := pg.SetAgentTaskTimeoutWrapup(a.Key, "", 0); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":                                    true,
		"task_timeout_wrapup_default":           agent.TaskTimeoutWrapupDefault(a.Key),
		"task_timeout_wrapup_max_turns_default": agent.WrapupTurnsDefault(a.Key),
	})
}

func (s *Server) pgListPromptVersions(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	vers, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"versions": vers})
}

func (s *Server) pgPromptVars(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	vars, err := pg.PromptVars(a.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"variables": withGlobalVars(vars)})
}

func (s *Server) pgPreviewPrompt(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	var body struct {
		Template string            `json:"template"`
		Sample   map[string]string `json:"sample"`
	}
	_ = decode(r, &body)
	vars, _ := pg.PromptVars(a.ID)
	if body.Template == "" {
		body.Template, _ = pg.CurrentPrompt(a.ID)
	}
	rendered, err := renderPrompt(body.Template, withGlobalVars(vars), body.Sample)
	if err != nil {
		writeJSON(w, 200, map[string]any{"rendered": "", "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"rendered": rendered})
}

func (s *Server) pgGetAgentVisibility(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	mcp, _ := pg.AgentVisible(a.ID, "mcp")
	sk, _ := pg.AgentSkillNames(a.ID)
	if sk == nil {
		sk = []string{}
	}
	writeJSON(w, 200, map[string]any{"mcp": mcp, "skill": sk})
}

func (s *Server) pgSetAgentVisibility(w http.ResponseWriter, r *http.Request) {
	pg, a, ok := s.agentByKey(w, r)
	if !ok {
		return
	}
	var body struct {
		MCP   []int64  `json:"mcp"`
		Skill []string `json:"skill"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetAgentVisibilityKind(a.ID, "mcp", body.MCP); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := pg.SetAgentSkillVisibility(a.ID, body.Skill); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- herramientas (catálogo de herramientas integradas) ----------

func (s *Server) pgListTools(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ts, err := pg.ListTools()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if ts == nil {
		ts = []*db.Tool{}
	}
	// El uso es un adorno de mejor esfuerzo. La resolución de herramientas en ejecución sigue usando la
	// consulta simple del catálogo, así que el armado de los agentes nunca paga el costo de esta
	// agregación.
	counts, countErr := pg.ToolUsageCounts()
	if countErr != nil {
		log.Printf("[tools] falló la lectura de las estadísticas de uso: %v", countErr)
	} else {
		for _, tool := range ts {
			tool.Calls = counts[tool.Key]
		}
	}
	writeJSON(w, 200, map[string]any{"tools": ts})
}

// pgUpdateTool guarda los campos de una herramienta integrada que se pueden editar en la página:
// descripción, schema de parámetros (se espera que la estructura no cambie: solo varían la descripción
// y el valor predeterminado de cada parámetro), asignación a agentes y enabled. key se toma de la ruta
// y nunca cambia (está soldada al handler de Go).
func (s *Server) pgUpdateTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	cur, err := pg.GetTool(key)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if cur == nil {
		writeErr(w, 404, "La herramienta no existe: "+key)
		return
	}
	var body struct {
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"schema"`
		Agents      []string        `json:"agents"`
		Enabled     bool            `json:"enabled"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	agents, _ := json.Marshal(body.Agents)
	if err := pg.UpdateTool(key, body.Description, body.Schema, agents, body.Enabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgResetTool sobrescribe la fila de una herramienta con los valores definidos en el código
// (descripción, schema, asignación a agentes) y la vuelve a habilitar: es la acción explícita
// "Restaurar predeterminado", ya que la siembra del inicio solo inserta la primera vez y nunca
// sobrescribe ediciones.
func (s *Server) pgResetTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	for _, sd := range agent.BuiltinToolSeeds() {
		if sd.Key != key {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		agents, _ := json.Marshal(sd.Agents)
		if err := pg.UpsertToolForce(sd.Key, sd.Desc, schema, agents); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	// herramientas de orquestación/plataforma (agente auto): se asignan a "auto" de forma predeterminada.
	autoAgents, _ := json.Marshal([]string{"auto"})
	for _, t := range append(s.orchestrationTools(), s.platformTools()...) {
		if t.Name() != key {
			continue
		}
		schema, _ := json.Marshal(t.InputSchema())
		if err := pg.UpsertToolForce(t.Name(), t.Description(), schema, autoAgents); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeErr(w, 404, "No es una herramienta integrada o no existe: "+key)
}

// ---------- mcp ----------

func (s *Server) pgListMCP(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ms, err := pg.ListMCP()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if ms == nil {
		ms = []*db.MCPServer{}
	}
	writeJSON(w, 200, map[string]any{"servers": ms})
}

func (s *Server) pgSaveMCP(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var m db.MCPServer
	if err := decode(r, &m); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	isNew := m.ID == 0
	id, err := pg.SaveMCP(&m)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Al agregarlo por primera vez, descubre y guarda en caché la lista de herramientas para que la
	// interfaz la muestre enseguida (con tiempo acotado, para que un servidor lento o dañado no deje
	// colgada la solicitud). Se omite en las actualizaciones simples (p. ej. al habilitar/deshabilitar)
	// para no volver a lanzar el servidor cada vez.
	if isNew && m.Enabled {
		m.ID = id
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		if derr := s.discoverAndCacheMCP(ctx, &m); derr != nil {
			log.Printf("[mcp] %s: falló el descubrimiento de herramientas después de agregarlo: %v", m.Name, derr)
		}
		cancel()
	}
	writeJSON(w, 200, map[string]any{"id": id})
}

func (s *Server) pgDeleteMCP(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	if err := pg.DeleteMCP(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": id})
}

// pgRefreshMCP vuelve a descubrir bajo demanda las herramientas de un MCP y las guarda otra vez en
// caché, para que un cambio de configuración o un fallo de descubrimiento anterior se pueda corregir
// sin reiniciar.
func (s *Server) pgRefreshMCP(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	all, err := pg.ListMCP()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var target *db.MCPServer
	for _, m := range all {
		if m.ID == id {
			target = m
			break
		}
	}
	if target == nil {
		writeErr(w, 404, "El MCP no existe")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.discoverAndCacheMCP(ctx, target); err != nil {
		writeErr(w, 502, "Falló el descubrimiento de herramientas: "+err.Error())
		return
	}
	tools, _ := pg.MCPToolsDetailed(id)
	writeJSON(w, 200, map[string]any{"tools": tools})
}

// pgMCPTools devuelve las herramientas en caché de un MCP (nombre + descripción) para la vista de
// detalle.
func (s *Server) pgMCPTools(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	tools, err := pg.MCPToolsDetailed(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if tools == nil {
		tools = []db.MCPTool{}
	}
	writeJSON(w, 200, map[string]any{"tools": tools})
}

// ---------- skills (sistema de archivos) ----------

type skillFileNode struct {
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	License       string   `json:"license,omitempty"`
	Compatibility string   `json:"compatibility,omitempty"`
	MCPs          []string `json:"mcps,omitempty"`
	Files         []string `json:"files"`
	// Registro de uso (db/skill_usage.go). Calls es 0 y LastUsed es nil para un skill que nunca se invocó:
	// el registro solo tiene filas de los skills que los agentes cargaron de verdad.
	Calls    int        `json:"calls"`
	Tasks    int        `json:"tasks"`
	Agents   []string   `json:"usage_agents"`
	LastUsed *time.Time `json:"last_used,omitempty"`
}

func (s *Server) fsListSkills(w http.ResponseWriter, r *http.Request) {
	_ = os.MkdirAll(s.skillDir, 0o755)
	allReg, _ := skill.LoadDir(s.skillDir)
	metaByDir := map[string]skill.Skill{}
	if allReg != nil {
		for _, sk := range allReg.List() {
			if sk.Dir != "" {
				metaByDir[filepath.Base(sk.Dir)] = sk
			}
		}
	}
	entries, err := os.ReadDir(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// El uso es un adorno de mejor esfuerzo: si falla la lectura del registro, los conteos quedan en cero
	// en lugar de hacer fallar la propia lista de skills.
	statBySkill := map[string]db.SkillStat{}
	if s.m.pg != nil {
		stats, err := s.m.pg.SkillStats()
		if err != nil {
			log.Printf("[skills] falló la lectura de las estadísticas de uso: %v", err)
		}
		for _, st := range stats {
			statBySkill[st.Skill] = st
		}
	}
	nodes := []skillFileNode{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		node := skillFileNode{Name: dirName, Agents: []string{}}
		if st, ok := statBySkill[dirName]; ok {
			node.Calls, node.Tasks, node.Agents, node.LastUsed = st.Calls, st.Tasks, st.Agents, st.LastUsed
		}
		if meta, ok := metaByDir[dirName]; ok {
			node.Description = meta.Description
			node.License = meta.License
			node.Compatibility = meta.Compatibility
			node.MCPs = meta.MCPs
		}
		node.Files, _ = walkSkillFiles(filepath.Join(s.skillDir, dirName))
		if node.Files == nil {
			node.Files = []string{}
		}
		nodes = append(nodes, node)
	}
	writeJSON(w, 200, map[string]any{"skills": nodes})
}

// fsSkillUsage devuelve las invocaciones recientes de un skill, de lo más nuevo a lo más antiguo (panel
// de detalle).
func (s *Server) fsSkillUsage(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "Nombre de skill no válido")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	calls, err := pg.RecentSkillCalls(name, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"calls": calls})
}

// fsMissingSkills lista los nombres de skills que los agentes pidieron y no existen: la lista de
// faltantes, es decir, qué procedimientos vale la pena escribir a continuación.
func (s *Server) fsMissingSkills(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	missing, err := pg.MissingSkillStats(limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"missing": missing})
}

// cleanStrs recorta los espacios de cada cadena y descarta las vacías.
func cleanStrs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s *Server) fsCreateSkill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string   `json:"name"`
		Description   string   `json:"description"`   // obligatorio según la especificación de agentskills.io
		License       string   `json:"license"`       // opcional
		Compatibility string   `json:"compatibility"` // opcional
		MCPs          []string `json:"mcps"`          // opcional; servidores MCP que este skill desbloquea
		Instructions  string   `json:"instructions"`  // opcional; si está vacío se genera una plantilla
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !validSkillName(body.Name) {
		writeErr(w, 400, "El nombre del skill debe tener entre 1 y 64 minúsculas, números o guiones, sin empezar ni terminar con guion ni repetirlos")
		return
	}
	if strings.TrimSpace(body.Description) == "" {
		writeErr(w, 400, "La descripción es obligatoria")
		return
	}
	skillPath := filepath.Join(s.skillDir, body.Name)
	if _, err := os.Stat(skillPath); err == nil {
		writeErr(w, 409, "Ya existe el skill")
		return
	}
	if err := os.MkdirAll(skillPath, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Arma un SKILL.md conforme a la especificación (formato agentskills.io):
	//   Frontmatter YAML: name (obligatorio), description (obligatorio),
	//                     license, compatibility (opcionales)
	//   Cuerpo Markdown:  instrucciones paso a paso
	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "name: %s\n", body.Name)
	fmt.Fprintf(&sb, "description: %s\n", body.Description)
	if body.License != "" {
		fmt.Fprintf(&sb, "license: %s\n", body.License)
	}
	if body.Compatibility != "" {
		fmt.Fprintf(&sb, "compatibility: %s\n", body.Compatibility)
	}
	// mcps: servidores MCP que este skill desbloquea al cargarse (herramientas diferidas condicionadas al
	// skill).
	if mcps := cleanStrs(body.MCPs); len(mcps) > 0 {
		fmt.Fprintf(&sb, "mcps: %s\n", strings.Join(mcps, ", "))
	}
	sb.WriteString("---\n")
	if strings.TrimSpace(body.Instructions) != "" {
		sb.WriteString(body.Instructions)
	} else {
		// genera un cuerpo Markdown mínimo para que el archivo sirva de inmediato
		fmt.Fprintf(&sb, "## %s\n\n", body.Name)
		sb.WriteString("<!-- Describe step-by-step instructions in Markdown. -->\n\n")
		sb.WriteString("1. \n2. \n3. \n")
	}
	if err := os.WriteFile(filepath.Join(skillPath, "SKILL.md"), []byte(sb.String()), 0o644); err != nil {
		_ = os.RemoveAll(skillPath)
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"name": body.Name})
}

// fsUpdateSkillMeta reescribe los campos del frontmatter de SKILL.md que se pueden cambiar sin riesgo y
// sin tocar el cuerpo de instrucciones: mcps, license, compatibility, description. Solo se actualizan
// los campos presentes en el cuerpo de la solicitud; los omitidos quedan como están (el frontmatter
// completo se reconstruye a partir de los valores interpretados, así que la escritura es un reemplazo
// limpio y no un parche por líneas).
func (s *Server) fsUpdateSkillMeta(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	var body struct {
		MCPs          *[]string `json:"mcps"`
		Description   *string   `json:"description"`
		License       *string   `json:"license"`
		Compatibility *string   `json:"compatibility"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	root, err := os.OpenRoot(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer root.Close()
	skillMD := filepath.Join(name, "SKILL.md")
	raw, err := root.ReadFile(skillMD)
	if err != nil {
		writeErr(w, 404, "El skill no existe")
		return
	}
	updated, err := rewriteSkillFrontmatter(raw, body.MCPs, body.Description, body.License, body.Compatibility)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := root.WriteFile(skillMD, updated, 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// rewriteSkillFrontmatter interpreta el frontmatter YAML de SKILL.md y reemplaza los campos recibidos
// como punteros no nil. El cuerpo de instrucciones (después del --- de cierre) se conserva
// literalmente. Devuelve un error si el archivo no tiene un frontmatter reconocible.
func rewriteSkillFrontmatter(content []byte, mcps *[]string, description, license, compatibility *string) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "---" {
		return nil, fmt.Errorf("SKILL.md has no YAML frontmatter")
	}
	fmEnd := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			fmEnd = i
			break
		}
	}
	if fmEnd < 0 {
		return nil, fmt.Errorf("SKILL.md frontmatter is not closed")
	}
	// Reúne los pares clave → valor existentes del frontmatter (conserva las claves desconocidas)
	type kv struct{ k, v string }
	var pairs []kv
	for _, l := range lines[1:fmEnd] {
		if idx := strings.IndexByte(l, ':'); idx >= 0 {
			pairs = append(pairs, kv{strings.TrimSpace(l[:idx]), strings.TrimSpace(l[idx+1:])})
		} else if strings.TrimSpace(l) != "" {
			pairs = append(pairs, kv{"", l}) // conserva literalmente las líneas que no son claves
		}
	}
	// Aplica las actualizaciones (puntero nil = sin cambios)
	applyStr := func(key string, val *string) {
		if val == nil {
			return
		}
		for i, p := range pairs {
			if p.k == key {
				pairs[i].v = strings.TrimSpace(*val)
				return
			}
		}
		pairs = append(pairs, kv{key, strings.TrimSpace(*val)})
	}
	applyStr("description", description)
	applyStr("license", license)
	applyStr("compatibility", compatibility)
	if mcps != nil {
		cleaned := cleanStrs(*mcps)
		// Elimina la línea mcps existente
		filtered := pairs[:0]
		for _, p := range pairs {
			if p.k != "mcps" {
				filtered = append(filtered, p)
			}
		}
		pairs = filtered
		if len(cleaned) > 0 {
			pairs = append(pairs, kv{"mcps", strings.Join(cleaned, ", ")})
		}
	}
	// Reconstruye
	var sb strings.Builder
	sb.WriteString("---\n")
	for _, p := range pairs {
		if p.k == "" {
			sb.WriteString(p.v)
		} else {
			fmt.Fprintf(&sb, "%s: %s", p.k, p.v)
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("---\n")
	// Cuerpo (líneas después del --- de cierre)
	if fmEnd+1 < len(lines) {
		sb.WriteString(strings.Join(lines[fmEnd+1:], "\n"))
	}
	return []byte(sb.String()), nil
}

// topes de seguridad para la carga de zip (contra bombas zip / archivos desbordados).
const (
	maxSkillZipBytes   = 20 << 20  // 20MB de cuerpo comprimido de la solicitud
	maxSkillTotalBytes = 100 << 20 // 100MB en total sin comprimir
	maxSkillFileBytes  = 20 << 20  // 20MB por archivo extraído
	maxSkillEntries    = 4000      // máximo de archivos en el zip
)

// skillNameFromFrontmatter extrae el valor de `name:` del frontmatter YAML de un SKILL.md (el bloque
// entre las dos primeras líneas `---`). "" si no está.
func skillNameFromFrontmatter(md []byte) string {
	lines := strings.Split(string(md), "\n")
	inFM := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "---" {
			if !inFM {
				inFM = true
				continue
			}
			break // fin del frontmatter
		}
		if inFM && strings.HasPrefix(t, "name:") {
			v := strings.TrimSpace(strings.TrimPrefix(t, "name:"))
			return strings.Trim(v, `"'`) // también reconoce name: "中文技能"
		}
	}
	return ""
}

// fsUploadSkill instala un skill a partir de un .zip subido. El archivo debe contener un SKILL.md (en
// la raíz o bajo un único directorio de primer nivel); el nombre del skill se toma del frontmatter
// `name:` de ese archivo (y, en su defecto, del directorio de primer nivel o del nombre del zip).
// El zip-slip se impide validando la ruta de cada entrada con skillRelPath, y un conjunto de topes de
// tamaño y cantidad protege contra bombas zip. POST ?overwrite=true reemplaza un skill existente con el
// mismo nombre.
func (s *Server) fsUploadSkill(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSkillZipBytes)
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "Falta el archivo (campo file del formulario) o supera el límite de tamaño")
		return
	}
	defer file.Close()
	buf, err := io.ReadAll(file)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	zr, err := newSkillZipReader(buf)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// entries lleva los nombres decodificados a UTF-8 (también se pueden leer paquetes en GBK) y excluye
	// los archivos basura de los compresores.
	entriesAll := skillZipEntries(zr)
	if err := checkSkillZipMethods(entriesAll); err != nil {
		writeErr(w, 400, err.Error())
		return
	}

	// ubica el SKILL.md menos profundo → su directorio es la raíz del skill dentro del zip.
	var skillMD *skillZipEntry
	for i := range entriesAll {
		e := &entriesAll[i]
		if path.Base(e.name) != "SKILL.md" {
			continue
		}
		if skillMD == nil || strings.Count(e.name, "/") < strings.Count(skillMD.name, "/") {
			skillMD = e
		}
	}
	if skillMD == nil {
		writeErr(w, 400, "No se encontró SKILL.md en el archivo comprimido")
		return
	}
	root := path.Dir(skillMD.name) // "." cuando SKILL.md está en la raíz del zip
	prefix := ""
	if root != "." {
		prefix = root + "/"
	}

	// obtiene y valida el nombre del skill a partir del frontmatter de SKILL.md.
	md, err := readZipEntry(skillMD.f)
	if err != nil {
		writeErr(w, 400, "No se pudo leer SKILL.md: "+err.Error())
		return
	}
	name := skillNameFromFrontmatter(md)
	if name == "" && prefix != "" {
		name = path.Base(strings.TrimSuffix(prefix, "/"))
	}
	if name == "" {
		base := path.Base(filepath.ToSlash(hdr.Filename))
		name = strings.TrimSuffix(base, path.Ext(base))
	}
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido (se toma del campo name de SKILL.md): "+name+
			" (≤64 caracteres, empieza con una letra; solo minúsculas/números/guiones o letras no ASCII como ñ o á; sin espacios, puntos ni separadores de ruta)")
		return
	}

	skillPath := filepath.Join(s.skillDir, name)
	overwrite := r.URL.Query().Get("overwrite") == "true"
	if _, err := os.Stat(skillPath); err == nil && !overwrite {
		writeErr(w, 409, "Ya existe el skill: "+name+" (confirma e inténtalo de nuevo si quieres sobrescribirlo)")
		return
	}

	// extrae primero en un directorio temporal y luego lo intercambia de forma atómica: una entrada
	// inválida aborta toda la carga sin dejar un skill a medio escribir.
	_ = os.MkdirAll(s.skillDir, 0o755)
	tmp, err := os.MkdirTemp(s.skillDir, ".upload-*")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer os.RemoveAll(tmp) // no hace nada después de un renombrado exitoso

	var total int64
	entries := 0
	for _, e := range entriesAll {
		f := e.f
		// solo los archivos bajo la raíz del skill; omite todo lo que esté fuera.
		if prefix != "" && !strings.HasPrefix(e.name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(e.name, prefix)
		if rel == "" {
			continue
		}
		clean, msg := skillRelPath(rel)
		if msg != "" {
			writeErr(w, 400, "El archivo comprimido contiene una ruta no válida "+e.name+": "+msg)
			return
		}
		if entries++; entries > maxSkillEntries {
			writeErr(w, 400, "El archivo comprimido contiene demasiados archivos")
			return
		}
		if f.UncompressedSize64 > maxSkillFileBytes {
			writeErr(w, 400, "El archivo es demasiado grande: "+rel)
			return
		}
		dst := filepath.Join(tmp, clean)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		rc, err := f.Open()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out, err := os.Create(dst)
		if err != nil {
			rc.Close()
			writeErr(w, 500, err.Error())
			return
		}
		n, err := io.Copy(out, io.LimitReader(rc, maxSkillFileBytes+1))
		out.Close()
		rc.Close()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		total += n
		if total > maxSkillTotalBytes {
			writeErr(w, 400, "El contenido descomprimido es demasiado grande")
			return
		}
	}
	if _, err := os.Stat(filepath.Join(tmp, "SKILL.md")); err != nil {
		writeErr(w, 400, "Falta SKILL.md después de descomprimir")
		return
	}

	if overwrite {
		_ = os.RemoveAll(skillPath)
	}
	if err := os.Rename(tmp, skillPath); err != nil {
		writeErr(w, 500, "No se pudo instalar: "+err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"name": name, "files": entries})
}

// readZipEntry lee los bytes de una sola entrada (con tope). Recibe el *zip.File y no un nombre porque
// zr.Open rechaza los nombres que no son UTF-8 válido (archivos con nombres en GBK).
func readZipEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxSkillFileBytes))
}

func (s *Server) fsDeleteSkill(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	if err := pg.DeleteSkillVisibility(name); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := os.RemoveAll(filepath.Join(s.skillDir, name)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": name})
}

// skillPathBlocked lista los caracteres ASCII que una ruta relativa de un skill no puede contener.
// '\' es un separador de Windows; '%' evita que sobrevivan los trucos de doble codificación de URL
// (net/http de Go decodifica PathValue una vez, %2F→/ %2e→., así que un atacante que envía %252e%252e
// llega aquí como el literal "%2e%2e" y se rechaza por el '%'); '#' y '?' truncarían la ruta cuando
// vuelva a viajar en una URL; los demás están reservados en los sistemas de archivos de Windows.
const skillPathBlocked = `\%#?*:"<>|`

// skillPathRune indica si r puede aparecer en una ruta de skill enviada por el cliente.
// Es una lista negra sobre Unicode y no una lista blanca ASCII, para que funcionen los nombres de
// archivo en chino (y en cualquier otra escritura), mientras se sigue rechazando todo lo que complica
// la validación de rutas: caracteres de control/formato, espacios en blanco de apariencia engañosa,
// separadores.
func skillPathRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r == utf8.RuneError:
		return false // NUL y caracteres de control, UTF-8 inválido
	case strings.ContainsRune(skillPathBlocked, r):
		return false
	case unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), unicode.Is(unicode.Cs, r):
		return false // uniones de ancho cero, anulaciones bidi (nombres de archivo disfrazados con RLO), uso privado
	case r != ' ' && unicode.IsSpace(r):
		return false // NBSP, espacio de ancho completo y similares: parecen espacios, pero no lo son
	}
	return true
}

// maxSkillPathLen limita la longitud de una ruta relativa para que un nombre patológico no pueda llegar
// a la llamada al sistema.
const maxSkillPathLen = 512

// skillRelPath valida una ruta relativa de archivo enviada por el cliente.
// Si todo está bien, devuelve la ruta limpia y una cadena de error vacía.
// El orden de la validación importa: primero la verificación de caracteres (antes de Clean), para que
// los trucos de codificación no puedan sobrevivir a la normalización.
func skillRelPath(file string) (string, string) {
	// 1. Verificación de caracteres, antes de la normalización. Impide bytes nulos, barra invertida,
	//    '%', caracteres de control y caracteres unicode parecidos; los nombres CJK pasan.
	if file == "" || len(file) > maxSkillPathLen {
		return "", "invalid path: empty or too long"
	}
	if !utf8.ValidString(file) {
		return "", "invalid path: not valid UTF-8"
	}
	for _, r := range file {
		if !skillPathRune(r) {
			return "", "invalid path: illegal character " + strconv.QuoteRune(r)
		}
	}
	// 2. Rechaza ".." de forma explícita. Con la lista blanca de arriba, eludirlo por codificación ya es
	//    imposible, pero se conserva esta verificación para que la intención sea obvia al revisar.
	if strings.Contains(file, "..") {
		return "", "invalid path: '..' not allowed"
	}
	// 3. Rechaza la barra inicial y los segmentos vacíos (doble barra).
	//    Una barra inicial sobreviviría a filepath.Clean como ruta absoluta.
	if strings.HasPrefix(file, "/") || strings.Contains(file, "//") {
		return "", "invalid path: must be relative with no empty segments"
	}
	// 4. Normaliza y hace una última verificación de seguridad después de Clean.
	//    filepath.Clean quita los separadores redundantes y resuelve los puntos simples.
	clean := filepath.Clean(file)
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", "invalid path"
	}
	return clean, ""
}

// walkSkillFiles devuelve todos los archivos bajo root (relativos a root), ordenados, incluidos los de
// subdirectorios (scripts/, references/, assets/, etc.).
// walkSkillFiles devuelve todas las entradas bajo root, relativas a root.
// Los directorios se incluyen con una "/" final para que el frontend pueda distinguirlos de los
// archivos y mostrar las carpetas vacías en el árbol.
func walkSkillFiles(root string) ([]string, error) {
	var entries []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // omite las entradas ilegibles
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			entries = append(entries, rel+"/")
		} else {
			entries = append(entries, rel)
		}
		return nil
	})
	return entries, err
}

func (s *Server) fsListFiles(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	dirPath := filepath.Join(s.skillDir, name)
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		writeErr(w, 404, "El skill no existe")
		return
	}
	files, err := walkSkillFiles(dirPath)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if files == nil {
		files = []string{}
	}
	writeJSON(w, 200, map[string]any{"files": files})
}

func (s *Server) fsReadFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	file, errMsg := skillRelPath(r.PathValue("file"))
	if errMsg != "" {
		writeErr(w, 400, errMsg)
		return
	}
	root, err := os.OpenRoot(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer root.Close()
	fullPath := filepath.Join(name, file)
	if fi, err := root.Stat(fullPath); err == nil && !fi.Mode().IsRegular() {
		writeErr(w, 400, "No es un archivo regular")
		return
	}
	data, err := root.ReadFile(fullPath)
	if os.IsNotExist(err) {
		writeErr(w, 404, "El archivo no existe")
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"content": string(data), "file": file})
}

func (s *Server) fsWriteFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	file, errMsg := skillRelPath(r.PathValue("file"))
	if errMsg != "" {
		writeErr(w, 400, errMsg)
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	root, err := os.OpenRoot(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer root.Close()
	skillPath := name
	if _, err := root.Stat(skillPath); os.IsNotExist(err) {
		writeErr(w, 404, "El skill no existe")
		return
	}
	fullPath := filepath.Join(skillPath, file)
	// crea el subdirectorio padre si hace falta (p. ej. scripts/, references/, assets/)
	if err := root.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := root.WriteFile(fullPath, []byte(body.Content), 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) fsCreateDir(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	dir, errMsg := skillRelPath(body.Path)
	if errMsg != "" {
		writeErr(w, 400, errMsg)
		return
	}
	root, err := os.OpenRoot(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer root.Close()
	skillPath := name
	if _, err := root.Stat(skillPath); os.IsNotExist(err) {
		writeErr(w, 404, "El skill no existe")
		return
	}
	if err := root.MkdirAll(filepath.Join(skillPath, dir), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"dir": dir})
}

func (s *Server) fsDeletePath(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validSkillName(name) {
		writeErr(w, 400, "El nombre del skill no es válido")
		return
	}
	file, errMsg := skillRelPath(r.PathValue("file"))
	if errMsg != "" {
		writeErr(w, 400, errMsg)
		return
	}
	root, err := os.OpenRoot(s.skillDir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer root.Close()
	fullPath := filepath.Join(name, file)
	if _, err := root.Lstat(fullPath); os.IsNotExist(err) {
		writeErr(w, 404, "No encontrado")
		return
	}
	if err := root.RemoveAll(fullPath); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": file})
}

// ---------- visibilidad de skills ----------

func (s *Server) pgSkillVisibility(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	agents, err := pg.SkillAgents(r.PathValue("name"))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"agents": idStrings(agents)})
}

func (s *Server) pgToggleSkillVisibility(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		AgentID   int64  `json:"agent_id,string"`
		SkillName string `json:"skill_name"`
		Visible   bool   `json:"visible"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.ToggleSkillVisibility(body.AgentID, body.SkillName, body.Visible); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- visibilidad (lado del recurso MCP + interruptor) ----------

func (s *Server) pgResourceVisibility(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	agents, err := pg.ResourceAgents(r.PathValue("kind"), id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"agents": idStrings(agents)})
}

func (s *Server) pgToggleVisibility(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		AgentID    int64  `json:"agent_id,string"`
		Kind       string `json:"kind"`
		ResourceID int64  `json:"resource_id"`
		Visible    bool   `json:"visible"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.ToggleVisibility(body.AgentID, body.Kind, body.ResourceID, body.Visible); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- perfiles de llm ----------

func (s *Server) pgListProfiles(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ps, err := pg.ListProfiles()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"profiles": llmProfileDTOs(ps)})
}

func (s *Server) pgSaveProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	// APIKey tiene json:"-" en db.LLMProfile para que nunca se filtre a la interfaz al leer; aquí se acepta
	// mediante un campo hermano para crear/actualizar. Streaming es un *bool que oculta el json:"streaming"
	// embebido: un campo ausente debe tomar streaming (true) como valor predeterminado, algo que el valor
	// cero de un bool simple (false = sin streaming) haría mal; los clientes antiguos o parciales que nunca
	// lo envían siguen con streaming.
	var body struct {
		db.LLMProfile
		APIKey    string `json:"api_key"`
		Streaming *bool  `json:"streaming"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	p := body.LLMProfile
	p.APIKey = body.APIKey
	p.Streaming = body.Streaming == nil || *body.Streaming
	// Límite de salida: los valores negativos no tienen sentido y se llevan a cero (= no se envía el
	// campo). El selector del nombre del campo solo le sirve a Chat Completions: anthropic y
	// openai-responses tienen cada uno su nombre fijo, y guardarlo solo confundiría a quien lo lea después,
	// así que se vacía en todo formato que no sea openai. Los valores desconocidos también se vacían, para
	// no arrojarle al usuario el error del CHECK de la base de datos.
	if p.MaxTokens < 0 {
		p.MaxTokens = 0
	}
	if p.Format != "openai" || p.MaxTokensField != llm.MaxTokensFieldCompletion {
		p.MaxTokensField = ""
	}
	id, err := pg.SaveProfile(&p)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Editar un perfil reconstruye en su siguiente ronda cualquier tarea fijada a él. También se vuelve a
	// aplicar el perfil activo: el respaldo global y las cadenas explícitas de tareas deben volver a llenar
	// la misma entrada de la caché de proveedores y, por lo tanto, compartir un solo limitador.
	s.invalidateProfileAgents()
	// Se aplica en caliente. No solo cuando cambió el perfil ACTIVO: con la conmutación por error activada,
	// editar la clave/modelo/priority/pool_exclude de cualquier perfil cambia la forma de la cadena, así
	// que el proveedor del motor debe reconstruirse en ambos casos.
	s.reapplyActiveProfile()
	writeJSON(w, 200, map[string]any{"id": id})
}

// pgGetLLMRetryPolicy devuelve la política global de reintentos (cantidad + intervalo de cada una de
// las cinco capas). Si nunca se configuró → todo en cero, y el frontend muestra el cero como
// «Predeterminado».
func (s *Server) pgGetLLMRetryPolicy(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	writeJSON(w, 200, pg.LLMRetryPolicy())
}

// pgSaveLLMRetryPolicy guarda la política global de reintentos. Las tres capas que «dependen del
// endpoint» (conexión/respuesta vacía/ventana segura con el mismo proveedor) son parámetros de
// construcción o de llamada del proveedor, así que al cambiarlas hay que reconstruir los proveedores en
// caché; los parámetros del cortacircuitos se envían directamente al Registry del proceso.
func (s *Server) pgSaveLLMRetryPolicy(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var pol db.LLMRetryPolicy
	if err := decode(r, &pol); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetLLMRetryPolicy(pol); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.applyRetryPolicy()
	s.invalidateProfileAgents()
	s.reapplyActiveProfile()
	writeJSON(w, 200, pg.LLMRetryPolicy())
}

func (s *Server) pgDeleteProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, _ := pathInt(r, "id")
	if err := pg.DeleteProfileContext(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, db.ErrActiveLLMProfileDelete):
			writeErr(w, 409, "No se puede eliminar la configuración de LLM activa; activa otra primero")
		case errors.Is(err, db.ErrLLMProfileReferencesChanged):
			writeErr(w, 409, "Una tarea o conversación está modificando la configuración de LLM; inténtalo de nuevo")
		case errors.Is(err, context.DeadlineExceeded):
			writeErr(w, 409, "Se agotó el tiempo de espera para liberar las referencias a la configuración de LLM; inténtalo de nuevo")
		case errors.Is(err, db.ErrLLMProfileNotFound):
			writeErr(w, 404, err.Error())
		default:
			writeErr(w, 500, err.Error())
		}
		return
	}
	s.invalidateProfileAgents() // descarta los agentes en caché del perfil eliminado
	s.llmHealth.Reset(id)       // el estado de su cortacircuitos ya no tiene sentido (la fila se elimina en cascada por FK)
	s.restoreTasksAfterProfileDelete(pg)
	// La invalidación de la caché también quitó la entrada de proveedor compartida del perfil activo.
	// Se vuelve a aplicar después de sincronizar el estado de las tareas para que el aviso de reactivación
	// observe la cadena posterior a la eliminación.
	s.reapplyActiveProfile()
	writeJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) restoreTasksAfterProfileDelete(pg *db.DB) {
	for _, task := range s.m.List() {
		if taskID, err := strconv.ParseInt(task.ID, 10, 64); err == nil {
			if pt, err := pg.GetTask(taskID); err == nil && pt != nil {
				s.syncTaskLLMState(pt)
				// Eliminar la entrada activa puede hacer avanzar la tarea a una sucesora lista, o vaciar la cadena
				// explícita y restaurar su respaldo de agente/global.
				// Solo se reanudan las intenciones que quedaron bloqueadas por la cadena agotada; una tarea pausada
				// sigue pausada y las tareas en estado terminal siguen inmutables.
				if !isTerminalStatus(task.lifecycleSnapshot().Status) && s.taskRuntimeAvailable(task, "planner", "worker") {
					if _, reopenErr := task.Store.ReopenIntentsByBlockedReason(db.IntentBlockedLLMQuota); reopenErr != nil {
						log.Printf("[llm-profile] task %s reopen quota-blocked intents after profile delete: %v", task.ID, reopenErr)
					}
				}
				task.Notify()
			}
		}
	}
}

func (s *Server) pgActivateProfile(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		ID int64 `json:"id"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.SetActiveProfile(body.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.invalidateProfileAgents() // cambiar el activo puede afectar el respaldo de las tareas fijadas
	s.reapplyActiveProfile()    // cambia el motor en ejecución al perfil recién activado
	writeJSON(w, 200, map[string]any{"ok": true})
}

// pgLLMPoolStatus informa los interruptores de la conmutación por error ("rotación"), el orden resuelto
// de la cadena y el estado del cortacircuitos de cada perfil: lo que la página de LLM muestra como la
// franja "Orden de rotación" y las insignias de salud de cada tarjeta.
func (s *Server) pgLLMPoolStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	writeJSON(w, 200, s.llmPoolStatus())
}

// pgLLMPoolReset cierra el cortacircuitos de un perfil que se abrió para que la siguiente llamada lo
// vuelva a probar de inmediato ("Restablecer ahora"). id=0 lo hace con todos los perfiles.
func (s *Server) pgLLMPoolReset(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		ID int64 `json:"id"` // 0 / omitido = todos
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if body.ID > 0 {
		s.llmHealth.Reset(body.ID)
	} else {
		for id := range s.llmHealth.Snapshot() {
			s.llmHealth.Reset(id)
		}
	}
	writeJSON(w, 200, s.llmPoolStatus())
}

// pgListModels obtiene los modelos disponibles del endpoint de la API del proveedor.
// Admite el formato OpenAI (GET /models) y el formato Anthropic (GET /v1/models); para terceros
// compatibles con Anthropic (p. ej. DeepSeek) cuya lista de modelos existe solo en la ruta OpenAI,
// recurre al endpoint OpenAI sobre la raíz recortada.
func (s *Server) pgListModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider  string `json:"provider"` // "openai" | "anthropic"
		BaseURL   string `json:"base_url"`
		APIKey    string `json:"api_key"`
		Proxy     string `json:"proxy"`
		ProfileID *int64 `json:"profile_id"` // respaldo: usa la clave guardada en este perfil
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Resuelve la clave de API: lo ingresado en el formulario > la clave guardada en el perfil.
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" && req.ProfileID != nil {
		if p, err := s.m.pg.ProfileByID(*req.ProfileID); err == nil && p != nil {
			apiKey = p.APIKey
		}
	}
	if apiKey == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "No se proporcionó la API Key"})
		return
	}

	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	provider := strings.TrimSpace(req.Provider)

	// Endpoints candidatos que se prueban en orden. Algunos proveedores compatibles con Anthropic (p. ej.
	// DeepSeek) implementan /v1/messages bajo una ruta /anthropic pero exponen la lista de modelos solo en
	// su ruta con formato OpenAI; por eso, para anthropic se recurre al endpoint OpenAI sobre la raíz
	// recortada.
	type candidate struct {
		url string
		hdr http.Header
	}
	bearerHdr := func() http.Header {
		h := http.Header{}
		h.Set("Authorization", "Bearer "+apiKey)
		return h
	}
	anthropicHdr := func() http.Header {
		h := http.Header{}
		h.Set("x-api-key", apiKey)
		h.Set("anthropic-version", "2023-06-01")
		return h
	}

	var candidates []candidate
	switch provider {
	case "openai", "openai-responses":
		// Responses API comparte la lista de modelos de OpenAI en /v1/models; tolera una URL de endpoint
		// completa en cualquiera de los dos formatos.
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		b := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(baseURL, "/chat/completions"), "/responses"), "/")
		candidates = append(candidates, candidate{b + "/models", bearerHdr()})
	default: // anthropic
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		b := strings.TrimRight(strings.TrimSuffix(baseURL, "/v1/messages"), "/")
		candidates = append(candidates, candidate{b + "/v1/models", anthropicHdr()})
		// Respaldo para terceros compatibles con Anthropic cuya lista de modelos está en la ruta OpenAI: quita
		// un /anthropic final y prueba el endpoint OpenAI.
		if root := strings.TrimRight(strings.TrimSuffix(b, "/anthropic"), "/"); root != b {
			candidates = append(candidates,
				candidate{root + "/models", bearerHdr()},
				candidate{root + "/v1/models", bearerHdr()},
			)
		}
	}

	// Construye el cliente HTTP con un proxy opcional.
	transport := &http.Transport{}
	if p := strings.TrimSpace(req.Proxy); p != "" {
		if pu, err := url.Parse(p); err == nil {
			transport.Proxy = http.ProxyURL(pu)
		}
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}

	// Prueba cada candidato; devuelve el primero que entregue una lista de modelos no vacía.
	var lastErr string
	emptyOK := false
	for _, c := range candidates {
		httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.url, nil)
		if err != nil {
			lastErr = "No se pudo preparar la solicitud: " + err.Error()
			continue
		}
		httpReq.Header = c.hdr
		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = "Falló la solicitud: " + err.Error()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Sprintf("La API devolvió %d: %s", resp.StatusCode, string(body[:min(len(body), 512)]))
			continue
		}
		// Tanto OpenAI como Anthropic devuelven {"data": [{"id": "..."},...]}.
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			lastErr = "No se pudo interpretar la respuesta: " + err.Error()
			continue
		}
		models := make([]string, 0, len(parsed.Data))
		for _, m := range parsed.Data {
			if m.ID != "" {
				models = append(models, m.ID)
			}
		}
		if len(models) > 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "models": models})
			return
		}
		emptyOK = true // 200 pero sin ids de modelos: sigue probando los demás candidatos
	}
	if emptyOK {
		writeJSON(w, 200, map[string]any{"ok": true, "models": []string{}})
		return
	}
	if lastErr == "" {
		lastErr = "No se obtuvo la lista de modelos"
	}
	writeJSON(w, 200, map[string]any{"ok": false, "error": lastErr})
}

// --- funciones auxiliares de plantillas de prompt (Go text/template + lista blanca del catálogo) ---

// globalPromptVars son las variables de ejecución disponibles para TODOS los agentes (integrados y
// personalizados), sin importar el catálogo de cada uno. La ruta de renderizado de cada agente las
// completa (ver agent.nowStr, que se genera de nuevo en cada turno), así que un prompt siempre puede
// hacer referencia a {{.Now}}; por ejemplo, para restarle una marca de inicio fija y razonar sobre el
// tiempo transcurrido.
var globalPromptVars = []db.PromptVar{
	{Name: "Now", Description: "Hora actual del servidor (se actualiza en cada ejecución; restándole una hora de inicio fija se sabe cuánto tiempo pasó)", Example: "2026-08-11 14:30:00 CST", Source: "runtime"},
	{Name: "DataDir", Description: "Directorio raíz de datos del servidor (raíz de los productos de todas las tareas/conversaciones; cada agente escribe en un subdirectorio, p. ej., <DataDir>/<taskID>)", Example: "/app/data", Source: "runtime"},
}

// withGlobalVars agrega las variables de ejecución universales al catálogo propio de un agente, para
// que la validación, la lista de variables de la interfaz y la vista previa reconozcan {{.Now}}, etc.
// Se descarta una entrada del catálogo guardado que choque con un nombre global: la variable global de
// ejecución es la autoritativa (es la que de verdad resuelve la ruta de renderizado), y así la lista
// devuelta no repite nombres y la interfaz nunca ve claves duplicadas.
func withGlobalVars(vars []db.PromptVar) []db.PromptVar {
	globalNames := make(map[string]bool, len(globalPromptVars))
	for _, g := range globalPromptVars {
		globalNames[g.Name] = true
	}
	out := make([]db.PromptVar, 0, len(vars)+len(globalPromptVars))
	for _, v := range vars {
		if globalNames[v.Name] {
			continue // oculta por la variable global de ejecución, que es la autoritativa
		}
		out = append(out, v)
	}
	return append(out, globalPromptVars...)
}

// validateTemplate interpreta la plantilla y rechaza cualquier {{.Var}} que no esté en el catálogo.
// Devuelve "" si es válida; de lo contrario, un mensaje de error.
func validateTemplate(tmpl string, catalog []db.PromptVar) string {
	t, err := template.New("p").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "Error de sintaxis en la plantilla: " + err.Error()
	}
	allowed := map[string]bool{}
	for _, v := range catalog {
		allowed[v.Name] = true
	}
	for _, name := range templateFields(t) {
		if !allowed[name] {
			return "La variable {{." + name + "}} no está en la lista permitida de este agente"
		}
	}
	return ""
}

// renderPrompt renderiza con valores de ejemplo (sample reemplaza al ejemplo del catálogo).
func renderPrompt(tmpl string, catalog []db.PromptVar, sample map[string]string) (string, error) {
	t, err := template.New("p").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	data := map[string]any{}
	for _, v := range catalog {
		data[v.Name] = v.Example
	}
	for k, val := range sample {
		data[k] = val
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// templateFields devuelve los nombres distintos de campos {{.X}} de primer nivel a los que hace
// referencia la plantilla (se usa para validar contra la lista blanca del catálogo).
func templateFields(t *template.Template) []string {
	seen := map[string]bool{}
	var out []string
	collect := func(p *parse.PipeNode) {
		if p == nil {
			return
		}
		for _, cmd := range p.Cmds {
			for _, arg := range cmd.Args {
				if f, ok := arg.(*parse.FieldNode); ok && len(f.Ident) > 0 && !seen[f.Ident[0]] {
					seen[f.Ident[0]] = true
					out = append(out, f.Ident[0])
				}
			}
		}
	}
	var walk func(n parse.Node)
	walk = func(n parse.Node) {
		switch x := n.(type) {
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c)
			}
		case *parse.ActionNode:
			collect(x.Pipe)
		case *parse.IfNode:
			collect(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.RangeNode:
			collect(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		case *parse.WithNode:
			collect(x.Pipe)
			walk(x.List)
			walk(x.ElseList)
		}
	}
	if t.Tree != nil {
		walk(t.Tree.Root)
	}
	return out
}
