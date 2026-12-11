package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// jsonResult serializa v como resultado JSON de una herramienta.
func jsonResult(v any) (actool.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

// Este archivo implementa P2, el «conjunto de herramientas de orquestación entre tareas». Son
// herramientas del host: necesitan acceder a Manager (el Store de cualquier tarea), a Engine (pausar) y al flujo
// de creación de tareas, por eso viven en la capa server.
// Las de lectura redirigen «las herramientas por tarea existentes» para que corran sobre el store de la tarea
// indicada (crean un ToolSet temporal y hacen Call de la herramienta correspondiente), con lo que reutilizan
// exactamente la misma lógica; las de control (spawn/pause) llaman directamente a Manager/Engine.
// Igual que las herramientas de tráfico, se siembran en la tabla tools y se vinculan por agente (solo son visibles
// si se vinculan al agente de orquestación).

// hostTools es el proveedor en tiempo de ejecución de herramientas del host que alimenta a ToolAugment:
// herramientas de tráfico (sujetas a la captura) + herramientas de orquestación entre tareas + herramientas
// personalizadas definidas por el usuario.
// El segundo valor devuelto son los nombres de las herramientas personalizadas marcadas como `deferred` (se
// retiene su schema y se enrutan con SearchExtraTools/ExecuteExtraTool). La vinculación por agente sigue
// decidiendo quién ve realmente cada una.
//
//nolint:unused // used as the hostTools provider in wireAgentAugment
func (s *Server) hostTools() ([]actool.CoreTool, map[string][]string) {
	tools := append(s.m.HostTools(), s.orchestrationTools()...)
	tools = append(tools, s.findingRetestTools()...)
	tools = append(tools, s.platformTools()...) // herramientas de operación de la plataforma (crear/modificar skills, herramientas y MCP; para Auto)
	custom, err := s.customTools()
	if err != nil {
		log.Printf("[custom-tool] falló la carga: %v", err)
		return tools, nil
	}
	tools = append(tools, custom...)
	// herramientas personalizadas deferred → nombre -> claves de los agentes a los que está vinculada. ToolAugment
	// convierte un nombre en entrada deferred solo para los agentes a los que realmente está vinculada (así no
	// anunciamos una herramienta que la vinculación por agente va a descartar del conjunto invocable).
	deferred := map[string][]string{}
	rows, _ := s.m.pg.ListCustomTools()
	for _, t := range rows {
		if t.Deferred && t.Enabled {
			deferred[t.Key] = t.Agents
		}
	}
	return tools, deferred
}

// orchestrationTools devuelve el conjunto de herramientas entre tareas. Se vinculan por agente mediante la tabla
// tools (de forma predeterminada no hay vinculación: se activan a pedido para los agentes de orquestación).
func (s *Server) orchestrationTools() []actool.CoreTool {
	return []actool.CoreTool{
		s.toolListTasks(),
		s.toolListLLMProfiles(),
		s.toolSpawnTask(),
		s.toolPauseTask(),
		s.toolGetTaskGraph(),
		s.toolListTaskFindings(),
		s.toolAddHint(),
		s.toolGetWorkerTrace(),
		s.toolListWorkerTraces(),
		s.toolSearchWorkerTraces(),
		s.toolGetTaskNodeDetail(),
		s.toolUpdateFindingReport(),
		s.toolGetFindingTraffic(),
		s.toolBindFindingTraffic(),
	}
}

// --- funciones auxiliares de schema ---

func strParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// parseProfileID lee el id de un perfil de LLM de un argumento de herramienta que puede llegar como número JSON
// (5) o como string numérico ("5"); devuelve 0 cuando falta o no se puede interpretar.
func parseProfileID(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(str), 10, 64)
		return v
	}
	return 0
}

func objSchema(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		req := make([]any, len(required))
		for i, r := range required {
			req[i] = r
		}
		m["required"] = req
	}
	return m
}

func roTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

func wrTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// delegateToTask resuelve el `task_id` de la entrada, construye un ToolSet vinculado al store de esa tarea, quita
// task_id y llama a la herramienta por tarea elegida; así, la lectura entre tareas reutiliza exactamente la lógica
// interna de la tarea sobre otra tarea.
func (s *Server) delegateToTask(ctx context.Context, in json.RawMessage, pick func(*agent.ToolSet) actool.CoreTool) (actool.Result, error) {
	var head struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(in, &head)
	if strings.TrimSpace(head.TaskID) == "" {
		return actool.Errorf("task_id es obligatorio"), nil
	}
	t, ok := s.m.Task(head.TaskID)
	if !ok {
		return actool.Errorf("La task no existe: " + head.TaskID), nil
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(in, &m)
	delete(m, "task_id")
	inner, _ := json.Marshal(m)
	tsx := agent.NewToolSet(t.Store, "orchestrator")
	if s.m.Assets() != nil {
		tsx.SetAssetStore(s.m.Assets(), s.m.Assets().Companies())
	}
	tsx.SetNotify(t.Notify)         // despertar genérico (lo usan las escrituras sin callback propio; en las herramientas de lectura es un no-op)
	tsx.SetNotifyHint(t.NotifyHint) // add_hint → registra un disparador «la persona agregó N pistas estratégicas: …» y despierta al planner
	return pick(tsx).Call(ctx, inner, nil)
}

// --- herramientas ---

func (s *Server) toolListTasks() actool.CoreTool {
	return roTool("list_tasks",
		"Lista todas las tareas (id/descripción/objetivo/estado/duración/tarea padre/configuración de LLM); el agente de orquestación la usa para tener el panorama, ver qué tareas llevan demasiado tiempo atascadas y qué LLM usa cada una. Duración: en ejecución = creación→ahora; estado final = creación→última actividad (segundos). llm_profile: nombre de la configuración que usan el planner/worker de la tarea; (configuración activa) = sigue la activa global.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			lastAct, _ := s.m.PG().LastActivityAll()
			// id -> nombre, para resolver el perfil de LLM fijado en cada tarea.
			profName := map[int64]string{}
			if profs, err := s.m.pg.ListProfiles(); err == nil {
				for _, p := range profs {
					profName[p.ID] = p.Name
				}
			}
			out := make([]map[string]any, 0)
			for _, t := range s.m.List() {
				status := s.deriveTaskStatus(t)
				end := lastAct[t.ExpID]
				if live := s.engine.LastActivity(t.ID); live > end {
					end = live
				}
				dur := int64(0)
				if status == "running" {
					dur = time.Now().Unix() - t.CreatedAt
				} else if end > t.CreatedAt {
					dur = end - t.CreatedAt
				}
				row := map[string]any{"id": t.ID, "description": t.Description, "goal": t.Goal, "status": status, "run_seconds": dur}
				if t.ParentRef != "" {
					row["parent_ref"] = t.ParentRef
				}
				llmState := t.llmStateSnapshot()
				if llmState.ProfileID == nil {
					row["llm_profile"] = "(configuración activa)"
				} else if n, ok := profName[*llmState.ProfileID]; ok {
					row["llm_profile"] = n
				} else {
					row["llm_profile"] = fmt.Sprintf("#%d (eliminada)", *llmState.ProfileID)
				}
				out = append(out, row)
			}
			return jsonResult(out)
		})
}

// toolListLLMProfiles lista los perfiles de LLM disponibles (nombre/modelo/activo) para que un agente de
// orquestación pueda elegir uno para el llm_profile de spawn_task. Nunca filtra las keys.
func (s *Server) toolListLLMProfiles() actool.CoreTool {
	return roTool("list_llm_profiles",
		"Lista las configuraciones de LLM disponibles (profile): id, nombre, modelo, formato y si es la activa. Usa el id en el parámetro llm_profile_id de spawn_task para asignar un LLM propio a la subtarea (p. ej., un modelo económico para reconocimiento y uno potente para explotación). No incluye la API Key.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			profs, err := s.m.pg.ListProfiles()
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := make([]map[string]any, 0, len(profs))
			for _, p := range profs {
				out = append(out, map[string]any{
					"id": p.ID, "name": p.Name, "model": p.Model, "format": p.Format, "is_active": p.IsDefault,
				})
			}
			return jsonResult(map[string]any{"profiles": out})
		})
}

func (s *Server) toolSpawnTask() actool.CoreTool {
	return wrTool("spawn_task",
		"Crea una subtarea, inicia el motor de exploración y devuelve task_id. Sirve para asignar algo (p. ej., un reto o un objetivo) como tarea independiente. parent_ref es opcional: el id de la tarea padre asociada a la orquestación actual.",
		objSchema(map[string]any{
			"description":            strParam("Descripción de la tarea (título breve)"),
			"goal":                   strParam("Objetivo de la tarea (qué hay que lograr)"),
			"parent_ref":             strParam("Opcional: id de la tarea padre (relación padre-hijo)"),
			"source_task_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": fmt.Sprintf("Opcional: lista de id de tareas de origen que se heredan en solo lectura (máximo %d). La subtarea puede citar en solo lectura los activos/conclusiones ya averiguados por ellas como punto de partida; a diferencia de parent_ref, que es solo un puntero padre-hijo, esto hereda contenido.", db.MaxTaskSourceCount)},
			"llm_profile_id":         map[string]any{"type": "integer", "description": "Opcional: id de la configuración de LLM que usarán el planner/worker de esta subtarea (ver list_llm_profiles); vacío = hereda la de la tarea padre y, si no hay, la activa global"},
			"timeout_seconds":        map[string]any{"type": "integer", "description": "Opcional: límite de tiempo de la tarea (segundos). Al cumplirse se inicia el cierre ordenado y pasa al estado final timeout; vacío o 0 = sin límite"},
			"plan_heartbeat_seconds": map[string]any{"type": "integer", "description": "Opcional: intervalo del heartbeat del planner (segundos). Si pasa ese tiempo desde el final de la última ronda o el inicio de la tarea sin activaciones → activa una ronda de planificación (evita bloqueos y lo despierta para supervisar a los workers en marcha). Vacío o 0 = 600 por defecto (10 min); "},
			"seed_first_intent":      map[string]any{"type": "boolean", "description": "Opcional: se puede activar en tareas sencillas; al crearla envía directamente una intención inicial (contenido = descripción + objetivo) para que el worker empiece a probar sin esperar la primera ronda del planner; false por defecto (flujo normal: primero planifica y después ejecuta)."},
		}, "description", "goal"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Description          string          `json:"description"`
				Goal                 string          `json:"goal"`
				ParentRef            string          `json:"parent_ref"`
				SourceTaskIDs        []string        `json:"source_task_ids"`
				LLMProfileID         json.RawMessage `json:"llm_profile_id"`
				TimeoutSeconds       int             `json:"timeout_seconds"`
				PlanHeartbeatSeconds int             `json:"plan_heartbeat_seconds"`
				SeedFirstIntent      bool            `json:"seed_first_intent"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Description) == "" {
				a.Description = "Tarea sin nombre"
			}
			if strings.TrimSpace(a.Goal) == "" {
				return actool.Errorf("goal es obligatorio"), nil
			}
			if a.TimeoutSeconds < 0 {
				a.TimeoutSeconds = 0
			}
			// Herencia en solo lectura de las tareas de origen: límite de cantidad + cada id válido, sin duplicados y
			// existente; las reglas de validación son las mismas que al crear una tarea por HTTP.
			if len(a.SourceTaskIDs) > db.MaxTaskSourceCount {
				return actool.Errorf(fmt.Sprintf("Se pueden seleccionar %d tareas vinculadas como máximo", db.MaxTaskSourceCount)), nil
			}
			sourceIDs := make([]int64, 0, len(a.SourceTaskIDs))
			seenSources := map[int64]bool{}
			for _, raw := range a.SourceTaskIDs {
				id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
				if err != nil || id <= 0 || seenSources[id] {
					return actool.Errorf("El id de una tarea vinculada no es válido o está repetido"), nil
				}
				if _, ok := s.m.Task(strconv.FormatInt(id, 10)); !ok {
					return actool.Errorf(fmt.Sprintf("La tarea vinculada #%d no existe", id)), nil
				}
				seenSources[id] = true
				sourceIDs = append(sourceIDs, id)
			}
			// Resolución del perfil de LLM: id explícito > heredar el fijado en la tarea padre > activo (nil).
			var pin *int64
			if id := parseProfileID(a.LLMProfileID); id > 0 {
				if _, ok := s.loadProfileConfig(id); !ok {
					return actool.Errorf(fmt.Sprintf("La configuración de LLM #%d no existe o no tiene API Key", id)), nil
				}
				pin = &id
			} else if a.ParentRef != "" {
				if pt, ok := s.m.Task(a.ParentRef); ok {
					pin = pt.LLMProfileID
				}
			}
			var llmIDs []int64
			if pin != nil {
				llmIDs = []int64{*pin}
			}
			t, err := s.m.CreateTaskWithOptions(a.Description, a.Goal, db.TaskCreateOptions{
				SourceTaskIDs:        sourceIDs,
				LLMProfileIDs:        llmIDs,
				TimeoutSeconds:       a.TimeoutSeconds,
				PlanHeartbeatSeconds: a.PlanHeartbeatSeconds,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if a.ParentRef != "" {
				t.ParentRef = a.ParentRef
				if id, e := strconv.ParseInt(t.ID, 10, 64); e == nil {
					_ = s.m.PG().SetParentRef(id, a.ParentRef)
				}
			}
			// Flujo compartido posterior a la creación; reutiliza el mismo launchTask que la creación de tareas por HTTP
			// (createTask en server.go): siembra + descomposición de objetivos visible en segundo plano (ronda 0 / pasos del
			// LLM / cada goal uno por uno) + engine.Run.
			// seed_first_intent es false de forma predeterminada (lo normal es planificar primero y ejecutar después); en
			// tareas sencillas se puede activar para enviar directamente un work de prueba.
			s.launchTask(t, a.Description+" "+a.Goal, a.SeedFirstIntent)
			return actool.Text(fmt.Sprintf("task created: %s", t.ID)), nil
		})
}

func (s *Server) toolPauseTask() actool.CoreTool {
	return wrTool("pause_task", "Pausa la tarea indicada (detiene el ciclo de su planner/worker).",
		objSchema(map[string]any{"task_id": strParam("id de la tarea por pausar")}, "task_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TaskID string `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			t, ok := s.m.Task(a.TaskID)
			if !ok {
				return actool.Errorf("La task no existe: " + a.TaskID), nil
			}
			if _, err := s.applyTaskControlWithCause(t, "pause", agent.AbortPausedByOrchestrator); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("task paused: " + a.TaskID), nil
		})
}

func (s *Server) toolGetTaskGraph() actool.CoreTool {
	return roTool("get_task_graph", "Lee el resumen del grafo de exploración de la tarea indicada (igual que graph_overview: conteo de activos/frontier/hallazgos/cobertura, etc.); task_id indica la tarea.",
		objSchema(map[string]any{"task_id": strParam("id de la tarea")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GraphOverviewTool)
		})
}

func (s *Server) toolListTaskFindings() actool.CoreTool {
	return roTool("list_task_findings", "Lee las vulnerabilidades confirmadas de la tarea indicada (con flag/PoC; cada una con id/task_id/intent_id/vulnclass/severity/resumen/estado); task_id indica la tarea.",
		objSchema(map[string]any{"task_id": strParam("id de la tarea")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListFindingsTool)
		})
}

func (s *Server) toolAddHint() actool.CoreTool {
	return wrTool("add_task_hint", "Inyecta pistas estratégicas en la tarea indicada (el planner de esa tarea las lee en la siguiente ronda, al generar intenciones).\n"+
		"★Mejor por lotes: pon varias pistas en el arreglo hints y envíalas de una vez (devuelve el arreglo ids, con la misma longitud y orden que hints; id=0 en las que fallan); para una sola, omite hints y usa directamente text en el nivel superior.",
		objSchema(map[string]any{
			"task_id":      strParam("id de la tarea"),
			"hints":        map[string]any{"type": "array", "description": "[Opción preferida] Arreglo de pistas; cada elemento tiene los mismos campos que el nivel superior (text/asset_ids/traffic_refs).", "items": objSchema(map[string]any{"text": strParam("Contenido de la pista"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": agent.HintTrafficSchema()})},
			"text":         strParam("[Una sola] Contenido de la pista"),
			"traffic_refs": agent.HintTrafficSchema(),
			"asset_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "id de los activos a los que se ancla (opcional, 0/1/varios; id de activos de esa tarea)"},
		}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).AddHintTool)
		})
}

func (s *Server) toolGetWorkerTrace() actool.CoreTool {
	return roTool("get_task_worker_trace",
		"Muestra la ejecución de un work (intención) de la tarea indicada: get_task_worker_trace(task_id, intent_id) da el resumen de los pasos; con step_ids=[...] obtienes el contenido completo de esos pasos (máximo 5 por llamada; si envías más, devuelve los 5 primeros).",
		objSchema(map[string]any{
			"task_id":   strParam("id de la tarea"),
			"intent_id": map[string]any{"type": "integer", "description": "id de la intención (work de esa tarea)"},
			"step_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Opcional: id de los pasos cuyo contenido completo quieres (máximo 5 por llamada; si envías más, devuelve los 5 primeros y lista el resto en omitted_step_ids)"},
		}, "task_id", "intent_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GetWorkerTraceTool)
		})
}

func (s *Server) toolListWorkerTraces() actool.CoreTool {
	return roTool("list_task_worker_traces", "Lista qué work (intenciones) se ejecutaron en la tarea indicada y cuántos pasos tuvo cada uno, para saber cuáles vale la pena revisar (después con get_task_worker_trace).",
		objSchema(map[string]any{"task_id": strParam("id de la tarea")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListWorkerTracesTool)
		})
}

func (s *Server) toolSearchWorkerTraces() actool.CoreTool {
	return roTool("search_task_worker_traces", "Busca por palabra clave en la ejecución de todos los work de la tarea indicada (devuelve el resumen de los pasos que coinciden + intent_id).",
		objSchema(map[string]any{"task_id": strParam("id de la tarea"), "q": strParam("Palabra clave de búsqueda")}, "task_id", "q"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).SearchWorkerTracesTool)
		})
}

func (s *Server) toolGetTaskNodeDetail() actool.CoreTool {
	return roTool("get_task_node_detail",
		"Lee el contenido completo de un nodo del grafo de exploración de la tarea indicada (hallazgo/hecho/intención/objetivo: resumen + detalle/evidencia/PoC). id es el del nodo de exploración (p. ej., el que devuelve report_finding o el id de list_task_findings). Úsala antes de redactar un informe de vulnerabilidad para obtener toda su evidencia.",
		objSchema(map[string]any{
			"task_id": strParam("id de la tarea"),
			"id":      map[string]any{"type": "integer", "description": "id del nodo del grafo de exploración (no es un id de activo)"},
		}, "task_id", "id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).NodeDetailTool)
		})
}

// toolUpdateFindingReport escribe o sobrescribe el informe detallado en Markdown de un hallazgo.
// finding_id es el id que devolvió report_finding ("finding recorded: <id>", el id del nodo del hallazgo). La
// escritura (SetFindingReportByNodeID) usa node_id como clave y no depende de la tarea, así que esta herramienta
// del host no necesita task_id ni el almacén de exploración.
func (s *Server) toolUpdateFindingReport() actool.CoreTool {
	return wrTool("update_finding_report",
		"Escribe o actualiza el [informe detallado] de una vulnerabilidad registrada (texto Markdown completo; sobrescribe todo el contenido anterior). finding_id es el id que devuelve report_finding (el número en \"finding recorded: <id>\"). El informe debería incluir: resumen de la vulnerabilidad, impacto y riesgo, pasos de reproducción, evidencia/PoC y recomendaciones de corrección.",
		objSchema(map[string]any{
			"finding_id":       map[string]any{"type": "integer", "description": "id de la vulnerabilidad (el que devuelve report_finding)"},
			"report":           strParam("Texto completo del informe detallado, en formato Markdown"),
			"evidence_version": map[string]any{"type": "integer", "description": "version de la evidencia que devuelve get_finding_traffic; evita que el informe pise cambios nuevos en la evidencia"},
		}, "finding_id", "report"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				EvidenceVersion *int64          `json:"evidence_version"`
				FindingID       json.RawMessage `json:"finding_id"`
				Report          string          `json:"report"`
			}
			_ = json.Unmarshal(in, &a)
			nodeID := parseProfileID(a.FindingID) // reutiliza la interpretación de «número o string numérico»
			if nodeID <= 0 {
				return actool.Errorf("finding_id no es válido"), nil
			}
			n, err := s.m.pg.SetFindingReportVersionByNodeID(ctx, nodeID, a.Report, a.EvidenceVersion)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == 0 {
				return actool.Errorf(fmt.Sprintf("No se encontró el registro de vulnerabilidad de finding_id=%d (regístrala primero con report_finding)", nodeID)), nil
			}
			return actool.Text(fmt.Sprintf("finding %d report updated (%d chars)", nodeID, len(a.Report))), nil
		})
}

// deriveTaskStatus replica la derivación de estado de listTasks para la herramienta list_tasks.
func (s *Server) deriveTaskStatus(t *Task) string {
	lifecycle := t.lifecycleSnapshot()
	switch {
	case isTerminalStatus(lifecycle.Status):
		return lifecycle.Status
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return "paused"
	case s.engine.ReadyFor(t) && s.engine.Started(t.ID):
		return "running"
	}
	return "created"
}

// orchestrationToolSeeds siembra las herramientas entre tareas en la tabla tools para que se puedan vincular por
// agente (de forma predeterminada no se vinculan a ninguno: se activan a pedido para los agentes de
// orquestación). Solo actúa en la primera inserción, como las semillas de tráfico.
func (s *Server) seedOrchestrationTools() {
	// Las herramientas de operación de tareas + de plataforma se vinculan de forma predeterminada al agente integrado
	// Auto (que existe justamente para operar la plataforma). SeedTool tiene efecto en la primera inserción; a las
	// filas ya sembradas en BD antiguas les agrega la vinculación seedAutoDefaultBindings.
	autoAgents, _ := json.Marshal([]string{"auto"})
	for _, t := range s.orchestrationTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings := autoAgents
		if t.Name() == "bind_finding_traffic" {
			bindings = json.RawMessage(`["reporter"]`)
		}
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, bindings)
	}
	for _, t := range s.platformTools() {
		schema, _ := json.Marshal(t.InputSchema())
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, autoAgents)
	}
	s.refreshBuiltinToolSchemas()
	s.seedAutoDefaultBindings()
	s.seedPlannerDefaultBindings()
	s.seedPlannerListAssetsBinding()
	s.seedCompanyScopeRebind()
	s.seedWorkerReadToolsUnbind() // desvincula list_facts/list_companies/list_worker_traces de los predeterminados de worker (una sola vez)
	s.seedWorkerReadbackRebind()  // corrige un borrado erróneo de una migración: revincula search_all_worker_traces/get_worker_trace/node_detail a worker (una sola vez)
	s.seedAutoReportFindingBinding()
	s.unbindGoalMetDefault()
	s.reseedGoalsPrompt()             // el prompt goals suma el paso «extraer restricciones de operación» → agrega una versión predeterminada nueva a las BD antiguas (una sola vez)
	s.reseedMainAgentPrompt()         // el prompt mainagent suma «tras cumplir los objetivos, al usar add_intent preguntar si se crea un objetivo» (una sola vez)
	s.reseedPlannerPrompt()           // prompt planner: reescribe los motivos válidos de «0 intenciones» + agrega verificación cuantitativa de aceptación (una sola vez)
	s.reseedWorkerPrompt()            // prompt worker: agrega el umbral de evidencia para conclusiones negativas (una sola vez)
	s.seedReporterAgent()             // preinstala el agente de «redacción de informes» + vinculación de herramientas + disparador de finding (una sola vez)
	s.upgradeReporterTriggerMessage() // migración adicional para BD antiguas: hace que reporter devuelva evidence_version (una sola vez)
	s.seedFindingTrafficTools()       // agrega parámetros opcionales de evidencia y la herramienta de evidencia de solo lectura; conserva la configuración del usuario
	s.seedFindingWorkflowTools()
	// Nota: las vinculaciones predeterminadas de herramientas de pentest no necesitan migración: en una
	// inicialización desde cero, BuiltinToolSeeds ya siembra list_assets/insert_assets/report_finding/list_findings/
	// list_companies junto con pentest (el proyecto todavía no tiene BD antiguas, así que no se migra).
}

// refreshBuiltinToolSchemas propaga UNA VEZ por cada marca de versión los cambios de schema/descripción hechos en
// el código de las herramientas de orquestación + plataforma a las filas ya sembradas: SeedTool solo actúa en la
// primera inserción, así que, de otro modo, un parámetro nuevo (p. ej., llm_profile de spawn_task) nunca llega a
// una BD antigua. Conserva la vinculación con agentes + la marca de habilitado de cada herramienta.
// Incrementa la marca cada vez que cambien en el código los schemas o las descripciones de estas herramientas.
func (s *Server) refreshBuiltinToolSchemas() {
	const flag = "tool_schema_refresh_v7_list_facts_paging"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	tools := append(s.orchestrationTools(), s.platformTools()...)
	for _, t := range tools {
		schema, _ := json.Marshal(t.InputSchema())
		if err := s.m.pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[tools] refresh %s schema failed: %v", t.Name(), err)
		}
	}
	// Además, lleva algunas herramientas integradas de los agentes a los valores predeterminados del código:
	//   - goal_met: la descripción sembrada en las BD antiguas incluía la frase engañosa «terminar la planificación de
	//     esta ronda», que hacía que el planner la tomara como un medio para «terminar una ronda vacía» y diera por
	//     completada toda la tarea apenas empezaba.
	//   - insert_assets: suma el parámetro de entrada related (marca si el activo está relacionado con la tarea actual
	//     y decide si cuenta para la cobertura); como SeedTool solo actúa en la primera inserción, el schema ya
	//     sembrado en las BD antiguas no recibiría este parámetro nuevo.
	//   - list_facts: pasa a ser paginada y suma los parámetros limit/before/q; de otro modo, el schema vacío ya
	//     sembrado en las BD antiguas aparece como «sin parámetros» en la página de gestión de herramientas y el modelo
	//     tampoco recibe la explicación de estos parámetros.
	refreshBuiltin := map[string]bool{"goal_met": true, "insert_assets": true, "list_facts": true}
	for _, sd := range agent.BuiltinToolSeeds() {
		if !refreshBuiltin[sd.Key] {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[tools] refresh %s desc failed: %v", sd.Key, err)
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
	log.Printf("[tools] los schema de las herramientas orchestration/platform se actualizaron a los del código (una sola vez)")
}

// unbindGoalMetDefault quita UNA SOLA VEZ la vinculación predeterminada "planner" de goal_met (protegido por una
// marca en settings), para que las BD existentes coincidan con el nuevo valor predeterminado de NINGÚN agente.
// goal_met se salta el prove_goal de cada objetivo para declarar terminada toda la tarea: es potente y riesgoso, y
// redundante con el camino prove_goal→auto-complete, por eso viene sin vincular; los usuarios pueden volver a
// vincularlo por agente en la interfaz. Una vinculación propia del usuario con otro agente no se toca (solo
// quitamos planner).
func (s *Server) unbindGoalMetDefault() {
	const flag = "goal_met_unbind_default_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("planner", "goal_met"); err != nil {
		log.Printf("[tools] falló al desvincular goal_met del planner: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// reseedGoalsPrompt lleva el prompt de goals, el descomponedor de objetivos, al [valor predeterminado actual del
// código]: el texto predeterminado suma el paso «primero extraer las restricciones de operación
// (set_constraints) y después separar los objetivos», y como SeedPromptIfEmpty solo actúa en la primera inserción,
// la version 1 que ya existe en las BD antiguas no recibe ese paso. Aquí se usa la gestión de versiones para
// [agregar una versión nueva] y pasar a ella (ResetPromptToDefault); la versión anterior se conserva en el
// historial y, si el usuario la había personalizado, puede recuperarla desde el registro de versiones. Protegido
// por un flag en settings → se hace una sola vez; si el valor predeterminado vuelve a cambiar, se incrementa este
// flag. Las BD nuevas no necesitan tratamiento (SeedPromptIfEmpty ya sembró el predeterminado más reciente).
func (s *Server) reseedGoalsPrompt() {
	const flag = "goals_prompt_constraint_step_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez, tenga éxito o no
	a, err := s.m.pg.GetAgentByKey("goals")
	if err != nil || a == nil {
		return // si una BD nueva aún no tiene la fila del agente, seedPrompts siembra directamente el predeterminado más reciente; esta migración no hace falta
	}
	tmpl := agent.BuiltinPromptSeeds()["goals"]
	if tmpl == "" {
		return
	}
	// En una BD nueva, seedPrompts ya sembró el predeterminado más reciente → la versión actual ya es igual al valor
	// predeterminado del código, así que no hace falta agregar otra versión repetida.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] falló al actualizar el prompt de goals al nuevo predeterminado: %v", err)
		return
	}
	log.Printf("[prompts] se agregó la nueva versión predeterminada del prompt de goals (con el paso para extraer restricciones de operación; una sola vez)")
}

// reseedMainAgentPrompt lleva el prompt mainagent al [valor predeterminado actual del código]: el texto
// predeterminado suma la indicación «cuando ya se cumplieron todos los objetivos y se envía directamente una
// intención con add_intent, preguntar a la persona si se registra como objetivo formal», y como SeedPromptIfEmpty
// solo actúa en la primera inserción, la versión que ya existe en las BD antiguas no la recibe. Se usa la gestión
// de versiones para [agregar una versión nueva] y pasar a ella (ResetPromptToDefault); la versión anterior se
// conserva en el historial y, si el usuario la había personalizado, puede recuperarla desde el registro de
// versiones. Protegido por un flag en settings → se hace una sola vez. Las BD nuevas no necesitan tratamiento
// (SeedPromptIfEmpty ya sembró el predeterminado más reciente). Es totalmente isomorfo a reseedGoalsPrompt.
func (s *Server) reseedMainAgentPrompt() {
	const flag = "mainagent_prompt_goalless_intent_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez, tenga éxito o no
	a, err := s.m.pg.GetAgentByKey("mainagent")
	if err != nil || a == nil {
		return // si una BD nueva aún no tiene la fila del agente, seedPrompts siembra directamente el predeterminado más reciente; esta migración no hace falta
	}
	tmpl := agent.BuiltinPromptSeeds()["mainagent"]
	if tmpl == "" {
		return
	}
	// En una BD nueva, seedPrompts ya sembró el predeterminado más reciente → la versión actual ya es igual al valor
	// predeterminado del código, así que no hace falta agregar otra versión repetida.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] falló al actualizar el prompt de mainagent al nuevo predeterminado: %v", err)
		return
	}
	log.Printf("[prompts] se agregó la nueva versión predeterminada del prompt de mainagent (pregunta si crear un objetivo después de cumplirlos; una sola vez)")
}

// reseedPlannerPrompt lleva el prompt planner al [valor predeterminado actual del código]: el texto predeterminado
// se reestructuró y simplificó, y además degrada la «moderación» a solo evitar duplicados, suma «la profundidad va
// antes que la cobertura» y «línea mínima firme: si el objetivo no se cumplió y no hay intenciones en marcha, hay
// que producir», y pone un límite superior a la revisión de conclusiones negativas.
// Cada vez que el valor predeterminado cambia de forma sustancial, se incrementa el flag de abajo (actualmente v2)
// para actualizar otra vez las BD antiguas existentes. SeedPromptIfEmpty solo actúa en la primera inserción y la
// versión que ya existe en las BD antiguas no recibe el cambio, así que se usa la gestión de versiones para
// [agregar una versión nueva] y pasar a ella (ResetPromptToDefault); la versión anterior se conserva en el
// historial y, si el usuario la había personalizado, puede recuperarla desde el registro de versiones. Protegido
// por un flag en settings → se hace una sola vez. Las BD nuevas no necesitan tratamiento (SeedPromptIfEmpty ya
// sembró el predeterminado más reciente). Es totalmente isomorfo a reseedGoalsPrompt.
func (s *Server) reseedPlannerPrompt() {
	const flag = "planner_prompt_compact_realistic_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez, tenga éxito o no
	a, err := s.m.pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		return // si una BD nueva aún no tiene la fila del agente, seedPrompts siembra directamente el predeterminado más reciente; esta migración no hace falta
	}
	tmpl := agent.BuiltinPromptSeeds()["planner"]
	if tmpl == "" {
		return
	}
	// En una BD nueva, seedPrompts ya sembró el predeterminado más reciente → la versión actual ya es igual al valor
	// predeterminado del código, así que no hace falta agregar otra versión repetida.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] falló al actualizar el prompt de planner al nuevo predeterminado: %v", err)
		return
	}
	log.Printf("[prompts] se agregó la nueva versión predeterminada del prompt de planner (reorganización más breve + moderación solo contra duplicados + profundidad primero + límite de revisiones de negativos; una sola vez)")
}

// reseedWorkerPrompt lleva el prompt worker al [valor predeterminado actual del código]: en la sección record_fact
// del texto predeterminado se eliminó la frase completa «en las conclusiones negativas, escribir la observación +
// una lectura tentativa» y se desacopló confidence (observed/inferred) de «si se agotaron los medios de esta
// intención» (ambas cosas podían confundir al planificador); además, la separación en elementos del array facts se
// restringió a las contadas excepciones «totalmente independientes entre sí e imposibles de agrupar». El flag sube
// a v3 para actualizar otra vez las BD antiguas existentes.
// SeedPromptIfEmpty solo actúa en la primera inserción y la versión que ya existe en las BD antiguas no recibe el
// cambio, así que se usa la gestión de versiones para [agregar una versión nueva] y pasar a ella; la versión
// anterior se conserva en el historial y se puede recuperar.
// Protegido por un flag en settings → se hace una sola vez. Las BD nuevas no necesitan tratamiento. Es totalmente
// isomorfo a reseedGoalsPrompt.
func (s *Server) reseedWorkerPrompt() {
	const flag = "worker_prompt_compact_v4"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez, tenga éxito o no
	a, err := s.m.pg.GetAgentByKey("worker")
	if err != nil || a == nil {
		return // si una BD nueva aún no tiene la fila del agente, seedPrompts siembra directamente el predeterminado más reciente; esta migración no hace falta
	}
	tmpl := agent.BuiltinPromptSeeds()["worker"]
	if tmpl == "" {
		return
	}
	// En una BD nueva, seedPrompts ya sembró el predeterminado más reciente → la versión actual ya es igual al valor
	// predeterminado del código, así que no hace falta agregar otra versión repetida.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] falló al actualizar el prompt de worker al nuevo predeterminado: %v", err)
		return
	}
	log.Printf("[prompts] se agregó la nueva versión predeterminada del prompt de worker (la sección de consulta de contexto se reduce a list_assets/list_findings, sin list_facts/node_detail/asset_neighbors; una sola vez)")
}

// reporterToolCallMessage debe exigir sin condiciones que primero se lea get_finding_traffic y después se escriba
// el informe. Esa herramienta es de solo lectura y «no depende del interruptor de captura»: con la vinculación
// automática activada o no, puede leer la evidencia vinculada a mano. Si aquí se escribiera «leer solo si la
// vinculación automática está activada», con la configuración predeterminada (desactivada) reporter no enviaría
// evidence_version, SetFindingReportVersionByNodeID escribiría -1 según la semántica legacy, y el detalle de la
// vulnerabilidad y la exportación a Markdown mostrarían para siempre «la evidencia cambió; el informe está
// pendiente de actualización», sin ninguna opción en la interfaz para quitarlo.
const reporterToolCallMessage = "Se acaba de registrar una vulnerabilidad con report_finding. Lee en el JSON devuelto finding_id (ID del registro independiente de la vulnerabilidad) y finding_node_id (ID del nodo de exploración), " +
	"y usa primero get_finding_traffic(finding_id) para leer la lista actual de evidencia y su version (una lista vacía es normal: redacta el informe igual); " +
	"si las instrucciones de ejecución activan la vinculación automática, verifica y vincula el tráfico de esta vulnerabilidad antes de leerla. El detalle del nodo usa finding_node_id. " +
	"Por último, llama a update_finding_report(finding_id=finding_node_id, report, evidence_version=version realmente leída) para guardar; " +
	"evidence_version es obligatorio: sin él, el informe queda marcado para siempre como pendiente de actualización. No mezcles los dos números."

// Mensaje de disparo de la versión anterior (0.3.8 y previas). La migración solo sobrescribe los registros que
// siguen siendo idénticos a él carácter por carácter; los que el usuario modificó quedan como están.
const reporterToolCallMessageV1 = "上面刚有一个漏洞被 report_finding 登记。请从触发上下文里取出 finding_id" +
	"（工具返回 \"finding recorded: <id>\" 里的数字）与任务 id，按你的职责撰写该漏洞的详细报告，" +
	"最后调用 update_finding_report(finding_id, report) 保存。"

// upgradeReporterTriggerMessage lleva a la versión nueva los mensajes de disparo de reporter que en las BD antiguas
// siguen con el texto predeterminado. seedReporterAgent está protegido por reporter_agent_seed_v1 y solo escribe el
// disparador al crear el agente, así que las BD que vienen de una actualización no reciben el texto nuevo:
// seedFindingTrafficTools ya completó evidence_version en el schema de la herramienta, pero nada le dice a reporter
// que lo use. Es de una sola vez y solo sobrescribe el texto que no se modificó.
func (s *Server) upgradeReporterTriggerMessage() {
	const flag = "reporter_trigger_evidence_version_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez
	triggers, err := s.m.pg.ListTriggersFor("reporter")
	if err != nil {
		log.Printf("[reporter] falló la lectura de los activadores: %v", err)
		return
	}
	for _, t := range triggers {
		if !t.OnToolCall || t.ToolCallMessage != reporterToolCallMessageV1 {
			continue // lo modificó el usuario o no es el disparador de finding: no se toca.
		}
		t.ToolCallMessage = reporterToolCallMessage
		if err := s.m.pg.UpdateTrigger(t); err != nil {
			log.Printf("[reporter] falló la actualización del mensaje del activador: %v", err)
			return
		}
		log.Printf("[reporter] el mensaje del activador ahora lee y devuelve evidence_version")
	}
}

// seedReporterAgent preinstala un agente personalizado de «redacción de informes» (builtin=false, se puede editar o
// eliminar en la interfaz): le vincula update_finding_report + herramientas de consulta de tareas, y le asocia un
// disparador que «se activa en cuanto se llama a report_finding»: cada vez que se registra una vulnerabilidad, lo
// despierta para escribir el informe detallado. Es de una sola vez (protegido por un flag en settings): si el
// usuario lo elimina, no se vuelve a crear.
// Dependencia: las herramientas de orchestration ya se guardaron en la BD con SeedTool más arriba en esta función,
// por eso se pueden vincular.
func (s *Server) seedReporterAgent() {
	const flag = "reporter_agent_seed_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // se intenta una sola vez, tenga éxito o no

	if exist, _ := s.m.pg.GetAgentByKey("reporter"); exist != nil {
		return // la key ya está ocupada (el usuario lo creó a mano): no se sobrescribe
	}
	a, err := s.m.pg.CreateAgent("reporter", "Redacción de informes",
		"Redacta el informe detallado de las vulnerabilidades: se activa automáticamente al encontrar una, consulta la evidencia y la ejecución, escribe el informe en Markdown y lo guarda.")
	if err != nil {
		log.Printf("[reporter] falló la creación del agente: %v", err)
		return
	}
	if err := s.m.pg.SeedPromptIfEmpty(a.ID, agent.ReporterDefaultPrompt); err != nil {
		log.Printf("[reporter] falló seed prompt: %v", err)
	}
	// Política de ejecución del disparador: parallel + none: un informe por vulnerabilidad, y varios finding
	// concurrentes escriben cada uno el suyo.
	// merge debe ser none: de lo contrario (all, el predeterminado), una oleada de finding se fusionaría en una sola
	// ejecución y el paralelismo no tendría sentido.
	// maxParallel=5: como máximo 5 sesiones de informe a la vez, para evitar demasiadas llamadas al LLM en un instante.
	if err := s.m.pg.SetAgentTriggerBehavior("reporter", "parallel", "none", 5); err != nil {
		log.Printf("[reporter] falló la configuración de la política de activación: %v", err)
	}
	// Vincula las herramientas que necesita: escribir el informe + leer la evidencia, el proceso de ejecución y la situación.
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{
		"update_finding_report", "get_task_node_detail", "list_task_findings",
		"get_task_worker_trace", "list_task_worker_traces", "search_task_worker_traces",
		"get_task_graph",
	}); err != nil {
		log.Printf("[reporter] falló la vinculación de herramientas: %v", err)
	}
	// Disparador: se activa en cuanto se llama a report_finding (la herramienta devuelve "finding recorded: <id>" con el
	// finding_id, y el id de la tarea también está en el mensaje de disparo).
	if _, err := s.m.pg.CreateTrigger(&db.AgentTrigger{
		AgentKey:        "reporter",
		Enabled:         true,
		OnToolCall:      true,
		ToolNames:       []string{"report_finding"},
		ToolCallMessage: reporterToolCallMessage,
	}); err != nil {
		log.Printf("[reporter] falló la creación del activador: %v", err)
	}
	log.Printf("[reporter] se preconfiguró el agente «Redacción de informes» + activador de finding")
}

// seedAutoReportFindingBinding agrega "auto" a la vinculación de report_finding UNA SOLA VEZ, para que los agentes
// con contexto de conversación puedan llamarla sin necesitar un intent_id.
func (s *Server) seedAutoReportFindingBinding() {
	const flag = "auto_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("auto", []string{"report_finding"}); err != nil {
		log.Printf("[auto] falló la vinculación predeterminada de report_finding: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerDefaultBindings agrega "planner" a la vinculación de report_finding UNA SOLA VEZ (protegido por una
// marca en settings), para que las BD existentes, cuya fila de report_finding se sembró solo para worker, también
// permitan que el planner registre hallazgos. Las BD nuevas ya lo obtienen con PlannerTools(); esto solo completa
// lo que falta, sin pasar por encima de una desvinculación del usuario.
func (s *Server) seedPlannerDefaultBindings() {
	const flag = "planner_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"report_finding"}); err != nil {
		log.Printf("[planner] falló la vinculación predeterminada de report_finding: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerListAssetsBinding agrega "planner" a la vinculación de list_assets UNA SOLA VEZ (protegido por una
// marca en settings), para que las BD existentes, cuya fila de list_assets se sembró solo para auto/pentest,
// también permitan que el planner consulte el almacén de activos por DSL. Las BD nuevas ya lo obtienen con
// PlannerTools(); esto solo completa lo que falta, sin pasar por encima de una desvinculación del usuario.
func (s *Server) seedPlannerListAssetsBinding() {
	const flag = "planner_list_assets_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"list_assets"}); err != nil {
		log.Printf("[planner] falló la vinculación predeterminada de list_assets: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedCompanyScopeRebind cambia UNA SOLA VEZ la vinculación predeterminada de add_company_scope en las BD existentes
// (protegido por una marca en settings): la herramienta sale de worker y pasa a planner; definir el alcance de
// activos de una empresa es asunto de la planificación, del agente principal o de auto, no algo que un worker haga
// en plena exploración. Las BD nuevas ya tienen planner por PlannerTools() y no tienen worker por WorkerTools();
// esto solo actualiza las filas antiguas.
// Es de una sola vez y está protegido por una marca, para no pasar por encima de un usuario que después vuelva a
// vincular worker.
func (s *Server) seedCompanyScopeRebind() {
	const flag = "company_scope_rebind_v1" // cambio de la vinculación predeterminada worker→planner
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"add_company_scope"}); err != nil {
		log.Printf("[planner] falló la vinculación predeterminada de add_company_scope: %v", err)
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("worker", "add_company_scope"); err != nil {
		log.Printf("[worker] falló al desvincular add_company_scope: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadToolsUnbind quita UNA SOLA VEZ de la vinculación predeterminada de worker las herramientas de
// lectura de contexto en las BD existentes (protegido por una marca en settings): un worker ejecuta una
// intención y escribe el resultado; leer hechos o empresas y listar los rastros de todos los workers es asunto
// de la planificación o del agente principal, no de quien ejecuta. Las BD nuevas ya no las traen gracias a
// WorkerTools(); esto solo actualiza las filas antiguas sin pasar por encima de un usuario que vuelve a
// vincular worker a propósito. Cada RemoveAgentFromTool actúa por herramienta y comprueba la pertenencia, así
// que las vinculaciones de planner/mainagent con la misma herramienta no se tocan.
//
// NOTA: search_all_worker_traces / get_worker_trace / node_detail NO se desvinculan, a propósito: son de
// worker para consultar trabajos anteriores de otros work y profundizar en nodos (ver WorkerTools). Estaban en
// esta lista cuando worker no las tenía; seedWorkerReadbackRebind repara las BD cuya ejecución antigua las quitó.
func (s *Server) seedWorkerReadToolsUnbind() {
	const flag = "worker_readtools_unbind_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, k := range []string{
		"list_facts", "list_companies", "list_worker_traces",
	} {
		if err := s.m.pg.RemoveAgentFromTool("worker", k); err != nil {
			log.Printf("[worker] falló al desvincular %s de worker: %v", k, err)
			return // si hay error no se guarda el flag; se reintenta en el próximo arranque
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadbackRebind vuelve a vincular a worker UNA SOLA VEZ (protegido por una marca en settings) las
// herramientas para consultar trabajos anteriores de otros work y profundizar en nodos: un
// seedWorkerReadToolsUnbind anterior le quitó por error search_all_worker_traces / get_worker_trace /
// node_detail a worker después de que se agregaran a WorkerTools(), así que toda BD que corrió esa migración
// las perdió. Las BD nuevas ya las tienen por WorkerTools() y ahí esto es una operación inofensiva sin efecto.
// Es de una sola vez y está protegido por una marca, para no pasar por encima de un usuario que más adelante
// las desvincule a propósito.
func (s *Server) seedWorkerReadbackRebind() {
	const flag = "worker_readback_rebind_v2" // v2: agrega node_detail
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("worker", []string{
		"search_all_worker_traces", "get_worker_trace", "node_detail",
	}); err != nil {
		log.Printf("[worker] falló al vincular las herramientas de consulta/detalle: %v", err)
		return // si hay error no se guarda el flag; se reintenta en el próximo arranque
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoDefaultBindings agrega "auto" a las vinculaciones de las herramientas de operación de tareas y de
// plataforma UNA SOLA VEZ (protegido por una marca en settings), para que las BD existentes cuyas filas de
// herramientas se sembraron antes de que existiera Auto también le den su conjunto predeterminado, sin volver a
// agregarlo después de que un usuario lo desvincule a propósito.
func (s *Server) seedAutoDefaultBindings() {
	const flag = "auto_default_bindings_v3" // v3: reemplaza los nombres antiguos de herramientas de activos y agrega insert_assets/add_company_scope
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	keys := make([]string, 0, len(platformToolKeys)+12)
	for _, t := range s.orchestrationTools() {
		keys = append(keys, t.Name())
	}
	keys = append(keys, platformToolKeys...)
	// Herramientas de activos: al operar la plataforma, Auto suele necesitar ver o registrar activos y gestionar
	// el alcance de las empresas.
	keys = append(keys, "insert_assets", "add_company_scope", "list_assets")
	if err := s.m.pg.AddAgentToToolBinding("auto", keys); err != nil {
		log.Printf("[auto] falló la vinculación predeterminada: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}
