package db

import (
	"database/sql"
	"encoding/json"
)

// Tool es una fila del catálogo de herramientas integradas. key + el manejador viven en el código; esta
// fila solo lleva la parte editable desde la página: descripción, esquema de parámetros
// (estructura de solo lectura, descripción/valor predeterminado editables por parámetro), vinculación con
// agentes y el interruptor de encendido/apagado. Ver schema.sql §H y agent/toolcatalog.go.
type Tool struct {
	Key         string          `json:"key"`
	System      bool            `json:"system"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"`     // builtin | command | script | http
	Exec        json.RawMessage `json:"exec"`     // especificación de ejecución de la herramienta personalizada (kind!=builtin)
	Deferred    bool            `json:"deferred"` // schema diferido (pasa por SearchExtraTools/ExecuteExtraTool)
	Calls       int             `json:"calls"`    // agregado del registro en tiempo de ejecución; no se guarda en tools
}

const toolCols = `key, system, description, schema, agents, enabled, kind, exec, deferred`

// SeedTool inserta UNA SOLA VEZ los valores predeterminados definidos en código de una herramienta
// integrada. ON CONFLICT DO NOTHING: una fila existente (quizá editada en la interfaz) nunca se sobrescribe
// al arrancar; eso es lo que evita que las ediciones de la página se pierdan en cada reinicio. Usar
// UpsertToolForce para un "restablecer al valor del código" explícito.
func (d *DB) SeedTool(key, desc string, schema, agents json.RawMessage) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := d.Exec(`
INSERT INTO tools(key, system, description, schema, agents, enabled)
VALUES ($1, true, $2, $3, $4, true)
ON CONFLICT (key) DO NOTHING`, key, desc, schema, agents)
	return err
}

// AddAgentToToolBinding agrega una clave de agente a los arreglos `agents` de las herramientas indicadas si
// aún no está presente (idempotente). Se usa para dar al agente Auto integrado su
// conjunto de herramientas predeterminado en bases de datos existentes.
func (d *DB) AddAgentToToolBinding(agentKey string, keys []string) error {
	for _, k := range keys {
		if _, err := d.Exec(`UPDATE tools SET agents = agents || to_jsonb($1::text) WHERE key=$2 AND NOT (agents ? $1)`, agentKey, k); err != nil {
			return err
		}
	}
	return nil
}

// RemoveAgentFromToolBindings quita una clave de agente del arreglo JSONB `agents` de todas las
// herramientas; se llama cuando se elimina un agente personalizado para que ninguna herramienta conserve
// una vinculación huérfana. Usa `-` de jsonb (quitar elemento del arreglo) protegido por `?` (pertenencia).
func (d *DB) RemoveAgentFromToolBindings(agentKey string) error {
	_, err := d.Exec(`UPDATE tools SET agents = agents - $1 WHERE agents ? $1`, agentKey)
	return err
}

// RemoveAgentFromTool quita una clave de agente del arreglo `agents` de UNA SOLA herramienta;
// lo usan migraciones de una sola vez que cambian la vinculación predeterminada en bases de datos existentes
// (SeedTool solo actúa en la primera inserción, así que un valor cambiado nunca llega a una fila ya creada).
func (d *DB) RemoveAgentFromTool(agentKey, toolKey string) error {
	_, err := d.Exec(`UPDATE tools SET agents = agents - $1 WHERE key=$2 AND agents ? $1`, agentKey, toolKey)
	return err
}

// UpsertToolForce sobrescribe la fila de una herramienta con los valores predeterminados del código (lo usa
// la acción "restablecer" por herramienta). Restablece description/schema/agents y vuelve a habilitar
// la herramienta, pero conserva system=true.
func (d *DB) UpsertToolForce(key, desc string, schema, agents json.RawMessage) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := d.Exec(`
INSERT INTO tools(key, system, description, schema, agents, enabled)
VALUES ($1, true, $2, $3, $4, true)
ON CONFLICT (key) DO UPDATE
  SET description = EXCLUDED.description,
      schema      = EXCLUDED.schema,
      agents      = EXCLUDED.agents,
      enabled     = true`, key, desc, schema, agents)
	return err
}

// RefreshToolDefaults actualiza la descripción y el schema que ve el modelo de una herramienta del sistema a
// los valores predeterminados del código, CONSERVANDO la vinculación de agentes y el indicador enabled del
// usuario. Lo usan migraciones de una sola vez para propagar un cambio de schema del código (SeedTool solo
// actúa en la primera inserción, así que un parámetro nuevo agregado en el código nunca llegaría de otro modo
// a una fila ya creada). No hace nada con herramientas personalizadas ni claves desconocidas.
func (d *DB) RefreshToolDefaults(key, desc string, schema json.RawMessage) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	_, err := d.Exec(`UPDATE tools SET description=$2, schema=$3, updated_at=now() WHERE key=$1 AND system`, key, desc, schema)
	return err
}

func scanTool(rows interface{ Scan(...any) error }) (*Tool, error) {
	var t Tool
	var agents []byte
	if err := rows.Scan(&t.Key, &t.System, &t.Description, &t.Schema, &agents, &t.Enabled, &t.Kind, &t.Exec, &t.Deferred); err != nil {
		return nil, err
	}
	if len(agents) > 0 {
		_ = json.Unmarshal(agents, &t.Agents)
	}
	if t.Agents == nil {
		t.Agents = []string{}
	}
	return &t, nil
}

// ListTools devuelve todo el catálogo de herramientas, ordenado por key.
func (d *DB) ListTools() ([]*Tool, error) {
	rows, err := d.Query(`SELECT ` + toolCols + ` FROM tools ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTool obtiene la fila de una herramienta (nil si no existe).
func (d *DB) GetTool(key string) (*Tool, error) {
	row := d.QueryRow(`SELECT `+toolCols+` FROM tools WHERE key=$1`, key)
	t, err := scanTool(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return t, err
}

// CreateCustomTool inserta una herramienta definida por el usuario (system=false) con una especificación
// de ejecución. Falla si la key ya existe.
func (d *DB) CreateCustomTool(t *Tool) error {
	schema := t.Schema
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	exec := t.Exec
	if len(exec) == 0 {
		exec = json.RawMessage("{}")
	}
	agents, _ := json.Marshal(t.Agents)
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := d.Exec(`
INSERT INTO tools(key, system, description, schema, agents, enabled, kind, exec, deferred)
VALUES ($1, false, $2, $3, $4, $5, $6, $7, $8)`,
		t.Key, t.Description, schema, agents, t.Enabled, t.Kind, exec, t.Deferred)
	return err
}

// UpdateCustomTool actualiza los campos editables de una herramienta personalizada (kind/exec/deferred +
// desc/schema/agents/enabled). Solo toca filas con system=false.
func (d *DB) UpdateCustomTool(t *Tool) error {
	schema := t.Schema
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	exec := t.Exec
	if len(exec) == 0 {
		exec = json.RawMessage("{}")
	}
	agents, _ := json.Marshal(t.Agents)
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := d.Exec(`
UPDATE tools SET description=$2, schema=$3, agents=$4, enabled=$5, kind=$6, exec=$7, deferred=$8
WHERE key=$1 AND system=false`,
		t.Key, t.Description, schema, agents, t.Enabled, t.Kind, exec, t.Deferred)
	return err
}

// DeleteCustomTool elimina una herramienta personalizada (solo system=false; las integradas están
// protegidas).
func (d *DB) DeleteCustomTool(key string) error {
	_, err := d.Exec(`DELETE FROM tools WHERE key=$1 AND system=false`, key)
	return err
}

// ListCustomTools devuelve solo las herramientas definidas por el usuario (system=false).
func (d *DB) ListCustomTools() ([]*Tool, error) {
	rows, err := d.Query(`SELECT ` + toolCols + ` FROM tools WHERE system=false ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTool guarda los campos editables desde la página. key nunca cambia (está soldada al
// manejador en Go). Herramientas del sistema: quien llama debe conservar la estructura del schema; solo
// se espera que varíen la descripción/valor predeterminado por parámetro y la vinculación de agentes.
func (d *DB) UpdateTool(key, desc string, schema, agents json.RawMessage, enabled bool) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := d.Exec(`
UPDATE tools SET description=$2, schema=$3, agents=$4, enabled=$5 WHERE key=$1`,
		key, desc, schema, agents, enabled)
	return err
}
