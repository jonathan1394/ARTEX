package agent

import (
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

const findingIDGuidance = "\n\n**Convención de identificadores de vulnerabilidades**: finding_id es el ID del registro independiente de la vulnerabilidad; finding_node_id es el ID del nodo de exploración. En list_findings / list_task_findings / node_detail / get_task_node_detail, el campo id sigue siendo el ID del nodo de exploración; el identificador independiente se lee del campo finding_id de esa misma respuesta. get_finding_traffic / bind_finding_traffic usan el finding_id independiente. El parámetro finding_id de la antigua update_finding_report sigue recibiendo finding_node_id. No uses el número de la primera línea de report_finding en las herramientas de evidencia ni adivines otros números si un identificador da error."

// El servidor proporciona el ajuste guardado. Si falta el ajuste o el host, está desactivado.
// Se consulta al ensamblar y otra vez en cada escritura, para que una sesión ya en ejecución
// no pueda seguir vinculando después de que el usuario desactive la función.
var FindingTrafficBindingEnabled func() bool

func findingTrafficBindingEnabled() bool {
	return FindingTrafficBindingEnabled != nil && FindingTrafficBindingEnabled()
}

// Se aplica después de ToolResolve: las descripciones y los prompts del usuario quedan intactos,
// mientras que todos los que realmente reportan (incluidos Planner y los agentes de chat
// personalizados) ven el mismo contrato de API. Aquí nunca se reintroducen herramientas
// desactivadas o sin vincular.
func findingWorkflowTools(agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, string) {
	if !findingTrafficBindingEnabled() {
		out := make([]actool.CoreTool, 0, len(tools))
		for _, tool := range tools {
			if tool.Name() == "bind_finding_traffic" {
				continue
			}
			if agentKey == "reporter" && (tool.Name() == "traffic_search" || tool.Name() == "traffic_get" || tool.Name() == "traffic_blob") {
				continue
			}
			switch tool.Name() {
			case "report_finding", "add_hint", "add_task_hint":
				// Trabaja sobre una copia: al volver a activar la función debe restaurarse el esquema original.
				raw, _ := json.Marshal(tool.InputSchema())
				var schema map[string]any
				if json.Unmarshal(raw, &schema) == nil {
					stripTrafficParameters(schema)
					tool = DecorateTool(tool, tool.Description(), schema)
				}
			}
			out = append(out, tool)
		}
		return out, ""
	}
	out := append([]actool.CoreTool(nil), tools...)
	has := map[string]bool{}
	for i, tool := range out {
		has[tool.Name()] = true
		note := ""
		switch tool.Name() {
		case "report_finding":
			note = "\nDe forma predeterminada, el agente de informes verifica y vincula el tráfico antes de redactar el informe. Quien registra la vulnerabilidad deja en evidence los comandos de verificación, la salida clave y los ID de tráfico reales que ya tenga con su finalidad, para que el agente de informes los contraste con el registro de ejecución; no hace falta buscar paquetes extra solo para vincular. También se admite la vinculación inmediata explícita: traffic_refs o evidence_hint_id pueden enviar referencias ya verificadas; la segunda lee las referencias estructuradas del hint indicado de esta tarea; si alguna no es válida, falla todo el registro. TCP o ausencia de paquetes no requieren estos parámetros opcionales. La respuesta incluye finding_id y finding_node_id, que son el registro independiente y el nodo de exploración."
		case "add_hint", "add_task_hint":
			note = "\nAl traspasar una vulnerabilidad confirmada, conserva en traffic_refs del hint correspondiente el ID, la finalidad, la explicación y el orden del tráfico verificado (uno solo va en el nivel superior; por lotes, en cada elemento de hints), y explica en text qué vulnerabilidad concreta demuestra. No traspases solo el texto descartando referencias de tráfico que ya existen. Los candidatos sin verificar no se pueden entregar como evidencia."
		case "get_finding_traffic", "bind_finding_traffic", "list_findings", "list_task_findings", "node_detail", "get_task_node_detail", "update_finding_report":
			note = findingIDGuidance
		}
		if note != "" {
			out[i] = DecorateTool(tool, tool.Description()+note, tool.InputSchema())
		}
	}
	guidance := ""
	if has["report_finding"] || has["add_task_hint"] || has["add_hint"] {
		guidance = "\n\n**Traspaso de evidencia de tráfico (opcional)**: de forma predeterminada, el agente de informes hace la vinculación automática después de registrar la vulnerabilidad y antes de redactar el informe. Quien registra debe dejar en evidence los comandos de verificación, la salida clave y los ID de tráfico reales con su finalidad, e incluir intent_id en la tarea para que el agente de informes pueda rastrearlo; no hace falta buscar paquetes extra solo para vincular. Cuando Auto / Planner registre en nombre de otro, no debe descartar las referencias que ya tenía el ejecutor. add_hint / add_task_hint pueden traspasarlas con traffic_refs; la vinculación inmediata explícita sigue siendo compatible con traffic_refs / evidence_hint_id de report_finding. Con TCP o sin paquetes, registra normalmente; no adivines ID ni repitas pruebas solo para conseguir el paquete."
		if has["add_task_hint"] && !has["add_hint"] {
			guidance += "\nCuando una conversación de la plataforma no tiene contexto de tarea, no llames directamente a report_finding; traspasa la información a la tarea correspondiente con add_task_hint para que el agente de la tarea la registre y comprueba el resultado con list_task_findings."
		}
		if has["prove_goal"] || has["goal_met"] {
			guidance += "\nAntes de declarar cumplido el objetivo, termina de registrar o traspasar la evidencia que ya existe. No cierres la tarea ni canceles Workers solo porque el texto de la vulnerabilidad ya está registrado si el traspaso de evidencia no terminó; si no hay paquetes, no hace falta esperar ni forzar una captura."
		}
	}
	if has["update_finding_report"] && has["bind_finding_traffic"] && has["get_finding_traffic"] {
		guidance += "\n\n**Vinculación automática de tráfico antes del informe (activada)**: te encargas de verificar y vincular el tráfico de la vulnerabilidad que activó esta ejecución y después de redactar el informe. Primero obtén finding_id y finding_node_id exactos del JSON de report_finding o de get_task_node_detail / list_task_findings. Lee el detalle de la vulnerabilidad, el registro de ejecución de la intención correspondiente y la lista de evidencia existente; da prioridad a los ID reales que entregó quien la registró. Si la verificación fue por HTTP y las herramientas de tráfico están disponibles, filtra candidatos con traffic_search y comprueba uno por uno con traffic_get que la solicitud/respuesta realmente respalda la vulnerabilidad; el dominio y la hora solo sirven para filtrar, no demuestran pertenencia. Vincula la evidencia confirmada en el orden de reproducción con bind_finding_traffic(finding_id, traffic_refs), eligiendo baseline / proof / verification / supporting y explicando su finalidad. Solo puedes operar sobre esta vulnerabilidad; no la crees de nuevo ni vuelvas a probar el objetivo. Tras vincular, llama otra vez a get_finding_traffic para obtener la version más reciente, lee los cuerpos necesarios y pasa la version realmente leída como evidence_version a update_finding_report (cuyo parámetro finding_id sigue siendo finding_node_id). No agregues de nuevo lo que ya está vinculado. Con TCP, tráfico no capturado, herramientas no disponibles o sin coincidencia exacta, omite la vinculación automática, redacta el informe con la evidencia textual o de comandos y explica el motivo; no adivines para completar tráfico. Si la vinculación falla, no digas que tuvo éxito; conserva la evidencia existente y explica en el informe por qué no se vinculó."
	}
	if guidance != "" || has["get_finding_traffic"] || has["update_finding_report"] {
		guidance += findingIDGuidance
	}
	return out, guidance
}

func stripTrafficParameters(schema map[string]any) {
	props, _ := schema["properties"].(map[string]any)
	delete(props, "traffic_refs")
	delete(props, "evidence_hint_id")
	if required, ok := schema["required"].([]any); ok {
		kept := required[:0]
		for _, key := range required {
			if key != "traffic_refs" && key != "evidence_hint_id" {
				kept = append(kept, key)
			}
		}
		schema["required"] = kept
	}
	if hints, ok := props["hints"].(map[string]any); ok {
		if items, ok := hints["items"].(map[string]any); ok {
			stripTrafficParameters(items)
		}
	}
}

// HintTrafficSchema lo comparten las herramientas de pistas locales de la tarea y entre tareas.
func HintTrafficSchema() map[string]any {
	return map[string]any{"type": "array", "description": "Opcional: referencias de tráfico ya verificadas que corresponden a la vulnerabilidad concreta de este hint, en orden; tras el traspaso, report_finding puede recibir evidence_hint_id para llevar estas referencias.", "items": obj(map[string]any{"traffic_id": str("ID de tráfico real"), "role": str("baseline / proof / verification / supporting"), "note": str("Qué conclusión respalda este tráfico")}, "traffic_id")}
}

func (t *ToolSet) findingRefsFromHint(hintID int64, explicit []db.TrafficRef) ([]db.TrafficRef, error) {
	if hintID <= 0 {
		return db.NormalizeTrafficRefs(explicit)
	}
	n, err := t.ts.GetNode(hintID) // solo el store local: las pistas heredadas no pueden aportar evidencia
	if err != nil {
		return nil, err
	}
	if n == nil || n.Kind != db.KindHint {
		return nil, fmt.Errorf("evidence_hint_id=%d debe ser un nodo de hint de esta tarea (los hints heredados no se pueden usar directamente para vincular)", hintID)
	}
	var payload struct {
		Refs []db.TrafficRef `json:"traffic_refs"`
	}
	if err := json.Unmarshal(n.Payload, &payload); err != nil {
		return nil, err
	}
	return db.NormalizeTrafficRefs(append(append([]db.TrafficRef{}, explicit...), payload.Refs...))
}
