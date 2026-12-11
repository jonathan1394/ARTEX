package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
	actool "github.com/Autumn-27/norma/tool"
)

func (s *Server) seedFindingWorkflowTools() {
	const hostSearchDescriptionFlag = "finding_workflow_tools_v3_host_search_description"
	if value, _, _ := s.m.pg.GetSetting(hostSearchDescriptionFlag); value != "true" {
		// Reemplaza únicamente el texto integrado original. Una descripción editada por el usuario es la
		// que manda y debe sobrevivir a las actualizaciones.
		legacy := "Consulta el tráfico del objetivo capturado por el proxy de grabación (es obligatorio indicar host; además se puede filtrar por subcadena de la URL o palabra clave del cuerpo). body_contains busca en el texto completo de las cabeceras y cuerpos de las solicitudes/respuestas capturadas; admite cualquier subcadena y caracteres no latinos (mínimo 3 caracteres) y sirve para encontrar contraseñas, claves, errores, direcciones internas, etc. en las respuestas. Devuelve solo un índice muy ligero (id/method/url/status/resp_len), sin contenido de la respuesta. Por defecto devuelve 3 resultados y 10 como máximo por página; si hay más, usa page (desde page=0); para ver el original de una solicitud/respuesta usa traffic_get(id). Úsala primero para repasar recursos visitados y buscar endpoints, y evita repetir curl a la misma URL."
		if _, err := s.m.pg.Exec(`UPDATE tools SET description=$1,updated_at=now() WHERE key='traffic_search' AND system AND description=$2`, traffic.TrafficSearchDescription, legacy); err != nil {
			// Registra el error en el log y deja la marca sin fijar para que el próximo arranque reintente; no
			// retorna, porque entonces un error transitorio aquí también omitiría la migración de reporter de
			// abajo: las dos son independientes.
			log.Printf("[evidence] upgrade traffic_search description: %v", err)
		} else {
			_ = s.m.pg.SetSetting(hostSearchDescriptionFlag, "true")
		}
	}
	const flag = "finding_workflow_tools_v2_reporter"
	if value, _, _ := s.m.pg.GetSetting(flag); value == "true" {
		return
	}
	for _, key := range []string{"report_finding", "add_hint", "add_task_hint"} {
		row, err := s.m.pg.GetTool(key)
		if err != nil {
			log.Printf("[evidence] load %s: %v", key, err)
			return
		}
		if row == nil || !row.System {
			continue
		}
		var schema map[string]any
		if err := json.Unmarshal(row.Schema, &schema); err != nil {
			log.Printf("[evidence] invalid schema for %s: %v", key, err)
			return
		}
		if schema == nil {
			log.Printf("[evidence] missing object schema for %s", key)
			return
		}
		props := objectProperty(schema, "properties")
		if key == "report_finding" {
			if _, exists := props["evidence_hint_id"]; !exists {
				props["evidence_hint_id"] = map[string]any{"type": "integer", "description": "Opcional: ID del hint de esta tarea que corresponde a esta vulnerabilidad; lee los traffic_refs guardados en él y los vincula juntos; si no hay hint, omítelo"}
			}
		} else {
			if _, exists := props["traffic_refs"]; !exists {
				props["traffic_refs"] = agent.HintTrafficSchema()
			}
			hints := objectProperty(props, "hints")
			if _, exists := hints["type"]; !exists {
				hints["type"] = "array"
			}
			items := objectProperty(hints, "items")
			if _, ok := items["type"]; !ok {
				items["type"] = "object"
			}
			itemProps := objectProperty(items, "properties")
			for name, value := range map[string]any{"text": strParam("Contenido de la pista"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": agent.HintTrafficSchema()} {
				if _, exists := itemProps[name]; !exists {
					itemProps[name] = value
				}
			}
		}
		raw, _ := json.Marshal(schema)
		result, err := s.m.pg.Exec(`UPDATE tools SET schema=$2::jsonb,updated_at=now() WHERE key=$1 AND system AND schema=$3::jsonb`, key, string(raw), string(row.Schema))
		if err != nil {
			log.Printf("[evidence] upgrade %s: %v", key, err)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return
		} // conserva las ediciones concurrentes del usuario
	}
	// Actualiza solo la vinculación predeterminada original. Las listas personalizadas y las marcas de
	// habilitado sobreviven; la marca de una sola vez también respeta una desvinculación futura del usuario.
	readers := `["worker","reporter"]`
	for _, key := range []string{"traffic_search", "traffic_get", "traffic_blob"} {
		if _, err := s.m.pg.Exec(`UPDATE tools SET agents=$2::jsonb WHERE key=$1 AND system AND (agents='["worker"]'::jsonb OR (agents @> '["worker","planner","mainagent","auto","pentest"]'::jsonb AND jsonb_array_length(agents)=5))`, key, readers); err != nil {
			return
		}
	}
	if _, err := s.m.pg.Exec(`UPDATE tools SET agents=$1::jsonb WHERE key='get_finding_traffic' AND system AND agents @> '["auto","reporter"]'::jsonb AND jsonb_array_length(agents)=2`, `["auto","reporter","worker","planner","mainagent","pentest"]`); err != nil {
		return
	}
	// Reemplaza solo el valor predeterminado anterior del código; conserva las listas de vinculación personalizadas.
	if _, err := s.m.pg.Exec(`UPDATE tools SET agents='["reporter"]'::jsonb WHERE key='bind_finding_traffic' AND system AND agents @> '["worker","planner","mainagent","auto","pentest"]'::jsonb AND jsonb_array_length(agents)=5`); err != nil {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{"bind_finding_traffic"}); err != nil {
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

func objectProperty(parent map[string]any, key string) map[string]any {
	value, ok := parent[key].(map[string]any)
	if !ok {
		value = map[string]any{}
		parent[key] = value
	}
	return value
}

func (s *Server) agentFindingTrafficAccess(ctx context.Context, id int64, write bool) error {
	if id <= 0 {
		return errors.New("finding_id debe ser el ID del registro independiente de la vulnerabilidad, no el ID del nodo de exploración")
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		return err
	}
	if f == nil {
		return fmt.Errorf("%w: finding_id=%d. Las herramientas de evidencia usan el ID del registro independiente de la vulnerabilidad; léelo del campo finding_id de list_task_findings / get_task_node_detail y no envíes id / finding_node_id", db.ErrFindingNotFound, id)
	}
	if ri := agent.RunInfoFrom(ctx); ri.TaskID > 0 {
		task := s.m.ResolveTask(strconv.FormatInt(ri.TaskID, 10))
		if task == nil {
			return errors.New("La tarea no existe")
		}
		_, inherited, allowed := findingProvenanceInTask(task, f.TaskID)
		if !allowed {
			return errors.New("La tarea actual no puede leer esta vulnerabilidad")
		}
		if write && inherited {
			return errors.New("La evidencia de tráfico de una vulnerabilidad heredada es de solo lectura; modifícala en la tarea de origen")
		}
	}
	return nil
}

func (s *Server) toolBindFindingTraffic() actool.CoreTool {
	return wrTool("bind_finding_traffic", "Vincula tráfico HTTP real y verificado a una vulnerabilidad ya registrada. finding_id es el ID del registro independiente de la vulnerabilidad; no envíes el ID del nodo de exploración. Las referencias de un mismo lote se guardan todas o ninguna; una referencia repetida no sobrescribe la explicación existente. Vincular tráfico marca el informe existente como pendiente de actualización; no repitas pruebas ni crees la vulnerabilidad otra vez solo para conseguir el paquete.",
		objSchema(map[string]any{"finding_id": strParam("ID del registro independiente de la vulnerabilidad; léelo del campo finding_id de list_task_findings / get_task_node_detail"), "traffic_refs": agent.HintTrafficSchema()}, "finding_id", "traffic_refs"),
		func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
			if !s.m.pg.GetBool(settingAgentTrafficBinding, false) {
				return actool.Errorf("La vinculación automática de tráfico por agentes está desactivada; actívala en la configuración del sistema o vincula manualmente en la página."), nil
			}
			var args struct {
				FindingID json.RawMessage `json:"finding_id"`
				Refs      []db.TrafficRef `json:"traffic_refs"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id := parseProfileID(args.FindingID)
			if err := s.agentFindingTrafficAccess(ctx, id, true); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(args.Refs) == 0 {
				return actool.Errorf("Para vincular hace falta al menos un traffic_refs verificado; si no hay tráfico, no llames a esta herramienta"), nil
			}
			list, err := s.evidenceStore().Bind(ctx, id, args.Refs)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(trafficSummary(list))
		})
}
