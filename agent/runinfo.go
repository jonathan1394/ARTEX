package agent

import (
	"context"

	"github.com/Autumn-27/artex/db"
)

// RunInfo identifica A QUÉ ejecución pertenece una llamada a herramienta. El ensamblado de herramientas
// solo recibe (ctx, agentKey); los ids de tarea/exploración viven en los argumentos de quien llama, no en
// ctx, así que nada de lo que se conecta al ensamblar (hoy, el registro de Skill en server/assembly.go)
// tiene forma de atribuir una llamada a una tarea. Cada ejecución adjunta su propio RunInfo antes de
// llamar a AugmentTools; el closure de conexión lo lee una vez y lo captura, así que la atribución por
// ejecución se mantiene correcta sin pasar parámetros por la capa de herramientas. Es el mismo patrón que
// TaskClock (ver taskclock.go).
//
// Valor cero = atribución desconocida; todo consumidor debe tratarla como opcional.
type RunInfo struct {
	TaskID        int64  // id de la tarea en el registro; 0 en ejecuciones sin tarea (sesiones de chat)
	ExplorationID int64  // id de la exploración; 0 cuando se desconoce
	IntentID      int64  // nodo de intención del worker; 0 para planner/mainagent/chat
	SessionID     string // id de la conversación de chat; vacío en ejecuciones de tareas
}

// explorationID lee el id de exploración de un store y tolera un store nil (en las pruebas, las
// ejecuciones de planner y worker pueden correr sin uno).
func explorationID(ts *db.ExplorationStore) int64 {
	if ts == nil {
		return 0
	}
	return ts.ID()
}

type runInfoKey struct{}

// WithRunInfo adjunta a ctx la atribución de la ejecución.
func WithRunInfo(ctx context.Context, ri RunInfo) context.Context {
	return context.WithValue(ctx, runInfoKey{}, ri)
}

// RunInfoFrom lee el RunInfo (valor cero si no hay ninguno adjunto).
func RunInfoFrom(ctx context.Context) RunInfo {
	if v, ok := ctx.Value(runInfoKey{}).(RunInfo); ok {
		return v
	}
	return RunInfo{}
}
