package db

import (
	"database/sql"
	"strings"
	"time"
)

// SkillUsage es una invocación de Skill(): el registro siempre activo de llamadas a skills. Se
// escribe desde el hook OnInvoke de la metaherramienta Skill (server/assembly.go), una fila por
// carga.
// Lleva solo dimensiones (qué skill, qué agente, qué tarea/sesión), nunca el texto de args de quien
// llama; args_len se conserva para que siga siendo posible separar "contexto vacío vs. sustancial"
// sin almacenar contenido del prompt, igual que en llm_usage.
//
// Las filas sobreviven a su tarea a propósito: skill_usage no tiene claves foráneas, así que
// eliminar una tarea mantiene intactas sus estadísticas de skills (la misma razón que en
// llm_usage).
type SkillUsage struct {
	Skill         string `json:"skill"`          // nombre del directorio del skill (coincide con agent_skill_visibility.skill_name)
	AgentKey      string `json:"agent_key"`      // worker / planner / mainagent / clave de agente personalizado
	TaskID        int64  `json:"task_id"`        // 0 en ejecuciones que no son de una tarea (sesiones de chat)
	ExplorationID int64  `json:"exploration_id"` // 0 cuando se desconoce
	IntentID      int64  `json:"intent_id"`      // nodo de intención del worker; 0 para planner/mainagent/chat
	SessionID     string `json:"session_id"`     // id de la conversación de chat; vacío en ejecuciones de tareas
	ArgsLen       int    `json:"args_len"`
	Found         bool   `json:"found"` // false = el modelo nombró un skill que no existe
}

// InsertSkillUsage agrega una fila al registro. En la medida de lo posible: quienes llaman
// registran el error en el log y continúan (una fila de medición perdida nunca debe interrumpir la
// invocación de un skill).
func (d *DB) InsertSkillUsage(u *SkillUsage) error {
	_, err := d.Exec(`
INSERT INTO skill_usage(skill, agent_key, task_id, exploration_id, intent_id, session_id, args_len, found)
VALUES ($1, NULLIF($2,''), $3, $4, $5, NULLIF($6,''), $7, $8)`,
		u.Skill, u.AgentKey, nullIfZero(u.TaskID), nullIfZero(u.ExplorationID),
		nullIfZero(u.IntentID), u.SessionID, u.ArgsLen, u.Found)
	return err
}

func nullIfZero(v int64) any {
	if v > 0 {
		return v
	}
	return nil
}

// SkillStat es el uso agregado de un skill, para la página de skills.
type SkillStat struct {
	Skill    string     `json:"skill"`
	Calls    int        `json:"calls"`
	Tasks    int        `json:"tasks"`     // tareas distintas que lo cargaron (sin contar ejecuciones de chat)
	Agents   []string   `json:"agents"`    // claves de los agentes que lo cargaron, del que más lo usó al que menos
	LastUsed *time.Time `json:"last_used"` // nil cuando nunca se llamó
}

// SkillStats agrega todo el registro agrupado por skill, del más usado al menos usado. Los skills
// que nunca se invocaron no aparecen: quienes llaman combinan el resultado con la lista de skills
// en disco.
// Solo cuentan las llamadas resueltas; las fallidas por skill inexistente las informa por separado
// MissingSkillStats.
func (d *DB) SkillStats() ([]SkillStat, error) {
	// Las claves de agente se devuelven como una sola cadena unida por comas y no como text[]: el
	// driver stdlib de pgx no tiene un destino Scan de database/sql para arreglos, y las claves de
	// agente son [a-z0-9_-], así que unirlas con comas no es ambiguo.
	rows, err := d.Query(`
SELECT skill, COUNT(*) AS calls,
       COUNT(DISTINCT task_id) AS tasks,
       COALESCE(STRING_AGG(DISTINCT agent_key, ','), '') AS agents,
       MAX(ts) AS last_used
FROM skill_usage
WHERE found
GROUP BY skill
ORDER BY COUNT(*) DESC, skill`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillStat{}
	for rows.Next() {
		var s SkillStat
		var agents string
		var lastUsed sql.NullTime
		if err := rows.Scan(&s.Skill, &s.Calls, &s.Tasks, &agents, &lastUsed); err != nil {
			return nil, err
		}
		s.Agents = []string{}
		if agents != "" {
			s.Agents = strings.Split(agents, ",")
		}
		if lastUsed.Valid {
			t := lastUsed.Time
			s.LastUsed = &t
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	archived, err := d.archivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	return mergeArchivedSkillStats(out, archived, false), nil
}

// MissingSkillStats devuelve los nombres de skills que los agentes pidieron y no existen, del más
// solicitado al menos solicitado: la lista de carencias de «ojalá existiera». Los nombres provienen
// del modelo, así que se muestran tal cual (su longitud ya se limitó al insertarlos).
func (d *DB) MissingSkillStats(limit int) ([]SkillStat, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := d.Query(`
SELECT skill, COUNT(*) AS calls,
       COALESCE(STRING_AGG(DISTINCT agent_key, ','), '') AS agents,
       MAX(ts) AS last_used
FROM skill_usage
WHERE NOT found
GROUP BY skill
ORDER BY COUNT(*) DESC, skill`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillStat{}
	for rows.Next() {
		var s SkillStat
		var agents string
		var lastUsed sql.NullTime
		if err := rows.Scan(&s.Skill, &s.Calls, &agents, &lastUsed); err != nil {
			return nil, err
		}
		s.Agents = []string{}
		if agents != "" {
			s.Agents = strings.Split(agents, ",")
		}
		if lastUsed.Valid {
			t := lastUsed.Time
			s.LastUsed = &t
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	archived, err := d.archivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	out = mergeArchivedSkillStats(out, archived, true)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SkillCall es una fila de la lista de llamadas recientes de un skill (panel de detalle).
type SkillCall struct {
	TS        time.Time `json:"ts"`
	AgentKey  string    `json:"agent_key"`
	TaskID    int64     `json:"task_id"`
	SessionID string    `json:"session_id"`
	ArgsLen   int       `json:"args_len"`
}

// RecentSkillCalls devuelve las invocaciones más recientes de un skill, las más nuevas primero.
func (d *DB) RecentSkillCalls(skill string, limit int) ([]SkillCall, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT ts, COALESCE(agent_key,''), COALESCE(task_id,0), COALESCE(session_id,''), args_len
FROM skill_usage
WHERE skill = $1 AND found
ORDER BY ts DESC
LIMIT $2`, skill, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillCall{}
	for rows.Next() {
		var c SkillCall
		if err := rows.Scan(&c.TS, &c.AgentKey, &c.TaskID, &c.SessionID, &c.ArgsLen); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SkillCallsByTask cuenta las cargas de skills de una tarea, del más usado al menos usado. Alimenta
// una vista por tarea de los procedimientos a los que realmente recurrieron sus agentes.
func (d *DB) SkillCallsByTask(taskID int64) ([]SkillStat, error) {
	rows, err := d.Query(`
SELECT skill, COUNT(*) AS calls, MAX(ts) AS last_used
FROM skill_usage
WHERE task_id = $1 AND found
GROUP BY skill
ORDER BY COUNT(*) DESC, skill`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillStat{}
	for rows.Next() {
		var s SkillStat
		var lastUsed sql.NullTime
		if err := rows.Scan(&s.Skill, &s.Calls, &lastUsed); err != nil {
			return nil, err
		}
		s.Agents = []string{}
		if lastUsed.Valid {
			t := lastUsed.Time
			s.LastUsed = &t
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
