package server

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// maxLedgerSkillName limita el nombre de skill que se guarda en un FALLO DE BÚSQUEDA: esa cadena viene
// directamente del modelo y de otro modo no tendría límite.
const maxLedgerSkillName = 128

// meteredSkill envuelve la metaherramienta Skill para agregar una fila a skill_usage por cada llamada.
// La medición está aquí y no en Registry.OnInvoke porque OnInvoke solo recibe el Skill ya resuelto:
// nunca se activa con un nombre de skill desconocido (norma devuelve un error de herramienta antes del
// hook) y no puede ver los argumentos de quien llama. Ambas cosas importan: un fallo de búsqueda indica
// qué procedimiento les hubiera gustado a los agentes que existiera.
type meteredSkill struct {
	actool.CoreTool
	pg       *db.DB
	reg      *skill.Registry
	agentKey string
	ri       agent.RunInfo
}

// meterSkillTool devuelve t sin cambios cuando no hay una base de datos donde medir.
func meterSkillTool(t actool.CoreTool, pg *db.DB, reg *skill.Registry, agentKey string, ri agent.RunInfo) actool.CoreTool {
	if pg == nil {
		return t
	}
	return &meteredSkill{CoreTool: t, pg: pg, reg: reg, agentKey: agentKey, ri: ri}
}

func (m *meteredSkill) Call(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	m.record(input)
	return m.CoreTool.Call(ctx, input, tc)
}

// record agrega la fila al registro. Es de mejor esfuerzo por diseño: un fallo de medición nunca debe
// convertirse en una invocación de skill fallida, así que todas las rutas de error solo escriben en el
// log.
func (m *meteredSkill) record(input json.RawMessage) {
	var in struct {
		Name string `json:"name"`
		Args string `json:"args"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return // llamada mal formada; norma también la rechazará
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return
	}
	// Se resuelve al nombre del directorio para que las claves del registro coincidan con
	// agent_skill_visibility y con la página de skills (el Name visible de un skill puede diferir de su
	// directorio).
	found := false
	if m.reg != nil {
		if s, ok := m.reg.Get(name); ok {
			found = true
			if s.Dir != "" {
				name = filepath.Base(s.Dir)
			}
		}
	}
	if len(name) > maxLedgerSkillName {
		name = name[:maxLedgerSkillName]
	}
	err := m.pg.InsertSkillUsage(&db.SkillUsage{
		Skill:         name,
		AgentKey:      m.agentKey,
		TaskID:        m.ri.TaskID,
		ExplorationID: m.ri.ExplorationID,
		IntentID:      m.ri.IntentID,
		SessionID:     m.ri.SessionID,
		ArgsLen:       len(in.Args),
		Found:         found,
	})
	if err != nil {
		log.Printf("[skillusage] insert: %v", err)
	}
}
