package agent

import (
	"context"

	"github.com/Autumn-27/artex/db"
)

// FindingRecorder lo inyecta el host; los agentes nunca sintetizan ni copian por su cuenta los
// cuerpos de la evidencia. Su implementación es responsable de la escritura atómica.
type FindingRecorder interface {
	Record(context.Context, db.RecordFindingInput, []db.TrafficRef) (*db.RecordedFinding, error)
}

// La guía de uso de herramientas se agrega sin reemplazar el prompt editable del usuario.
// No exige captura ni afirma que existan herramientas de tráfico que no están disponibles.
const findingTrafficGuidance = "\n\n**Evidencia de tráfico de la vulnerabilidad (opcional)**: al registrar una vulnerabilidad con report_finding, si tienes solicitudes/respuestas HTTP que ya revisaste y que confirman la conclusión, puedes vincular sus ID reales en el orden de reproducción con traffic_refs; el dominio y la hora solo sirven para filtrar candidatos, no demuestran relación. Para vulnerabilidades que no son HTTP (TCP, etc.), tráfico no capturado o sin coincidencia exacta, omítelo o envía [], conserva en evidence la salida de comandos, los registros u otra evidencia verificable y, de ser posible, explica por qué no se vinculó. No adivines ID ni repitas pruebas solo para conseguir el paquete."

func (t *ToolSet) SetFindingRecorder(r FindingRecorder)   { t.findingRecorder = r }
func (w *Worker) SetFindingRecorder(r FindingRecorder)    { w.findingRecorder = r }
func (p *Planner) SetFindingRecorder(r FindingRecorder)   { p.findingRecorder = r }
func (m *MainAgent) SetFindingRecorder(r FindingRecorder) { m.findingRecorder = r }
