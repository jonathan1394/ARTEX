package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// Herramientas de operación de la plataforma (para el agente Auto integrado): crear/modificar skills,
// herramientas personalizadas y MCP. Todas son herramientas host: se siembran en la tabla tools, se
// asignan a auto de forma predeterminada y se inyectan mediante hostTools. Reutilizan la lógica
// existente de db y del sistema de archivos.

func (s *Server) platformTools() []actool.CoreTool {
	return []actool.CoreTool{
		s.toolCreateSkill(),
		s.toolUpdateSkillFile(),
		s.toolCreateCustomTool(),
		s.toolUpdateCustomTool(),
		s.toolCreateMCP(),
		s.toolUpdateMCP(),
		s.toolDeleteAssetsByHost(),
	}
}

// platformToolKeys son las claves de las herramientas que el agente Auto tiene asignadas de forma
// predeterminada.
var platformToolKeys = []string{
	"create_skill", "update_skill_file",
	"create_custom_tool", "update_custom_tool",
	"create_mcp", "update_mcp",
	"delete_assets_by_host",
}

// ---- activos ----

// toolDeleteAssetsByHost borra físicamente todos los activos vinculados a un host (coincidencia
// exacta).
// Es de nivel de plataforma (no una herramienta por tarea): opera sobre el almacén de activos global,
// compartido entre tareas.
func (s *Server) toolDeleteAssetsByHost() actool.CoreTool {
	return wrTool("delete_assets_by_host",
		"Elimina activos por host exacto: borra el dominio/subdominio de ese host y sus servicios (service) e interfaces (endpoint).\n"+
			"La coincidencia de host es exacta (minúsculas, sin espacios), no aproximada ni con comodines.\n"+
			"Un dominio raíz (p. ej., example.com) borra también sus subdominios con sus servicios/interfaces; un subdominio (p. ej., a.example.com) o una IP borra solo ese host y sus servicios/interfaces.\n"+
			"⚠️ Es un borrado definitivo sobre la biblioteca global de activos (compartida entre tareas) y no se puede deshacer.",
		objSchema(map[string]any{
			"host": strParam("host por eliminar: dominio/subdominio/IP. Coincidencia exacta, p. ej., example.com, a.example.com o 1.2.3.4"),
		}, "host"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			as := s.assetStore()
			if as == nil {
				return actool.Errorf("La biblioteca de activos no está inicializada"), nil
			}
			var a struct {
				Host string `json:"host"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Host) == "" {
				return actool.Errorf("host no puede estar vacío"), nil
			}
			counts, err := as.DeleteByHost(a.Host)
			if err != nil {
				return actool.Errorf("No se pudo eliminar: " + err.Error()), nil
			}
			var total int64
			for _, n := range counts {
				total += n
			}
			return jsonResult(map[string]any{
				"host":            a.Host,
				"deleted":         total,
				"deleted_by_type": counts,
			})
		})
}

// ---- skills ----

func (s *Server) toolCreateSkill() actool.CoreTool {
	return wrTool("create_skill",
		"Crea un skill nuevo (escribe SKILL.md según la especificación de agentskills.io). name: minúsculas/números/guiones.",
		objSchema(map[string]any{
			"name":         strParam("Nombre del skill (empieza con minúscula; letras/números/guiones)"),
			"description":  strParam("Descripción del skill (obligatoria; explica qué hace y cuándo usarlo)"),
			"instructions": strParam("Texto de instrucciones en Markdown (opcional)"),
		}, "name", "description"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Name, Description, Instructions string }
			_ = json.Unmarshal(in, &a)
			if !validSkillName(a.Name) {
				return actool.Errorf("El nombre del skill no es válido (empieza con minúscula; solo letras/números/guiones, ≤64)"), nil
			}
			if strings.TrimSpace(a.Description) == "" {
				return actool.Errorf("description es obligatorio"), nil
			}
			path := filepath.Join(s.skillDir, a.Name)
			if _, err := os.Stat(path); err == nil {
				return actool.Errorf("Ya existe el skill: " + a.Name), nil
			}
			if err := os.MkdirAll(path, 0o755); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var b strings.Builder
			b.WriteString("---\n")
			fmt.Fprintf(&b, "name: %s\n", a.Name)
			fmt.Fprintf(&b, "description: %s\n", a.Description)
			b.WriteString("---\n")
			if strings.TrimSpace(a.Instructions) != "" {
				b.WriteString(a.Instructions)
			} else {
				fmt.Fprintf(&b, "## %s\n\n1. \n2. \n3. \n", a.Name)
			}
			if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(b.String()), 0o644); err != nil {
				_ = os.RemoveAll(path)
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("skill created: " + a.Name), nil
		})
}

func (s *Server) toolUpdateSkillFile() actool.CoreTool {
	return wrTool("update_skill_file",
		"Escribe o sobrescribe un archivo dentro de un skill (SKILL.md por defecto). Sirve para modificar el contenido del skill o agregar scripts/referencias.",
		objSchema(map[string]any{
			"name":    strParam("Nombre del skill"),
			"file":    strParam("Ruta relativa (opcional, SKILL.md por defecto; p. ej., scripts/run.py)"),
			"content": strParam("Contenido completo del archivo"),
		}, "name", "content"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Name, File, Content string }
			_ = json.Unmarshal(in, &a)
			if !validSkillName(a.Name) {
				return actool.Errorf("El nombre del skill no es válido"), nil
			}
			skillPath := filepath.Join(s.skillDir, a.Name)
			if _, err := os.Stat(skillPath); os.IsNotExist(err) {
				return actool.Errorf("El skill no existe: " + a.Name), nil
			}
			rel := strings.TrimSpace(a.File)
			if rel == "" {
				rel = "SKILL.md"
			}
			clean, msg := skillRelPath(rel)
			if msg != "" {
				return actool.Errorf("Ruta no válida: " + msg), nil
			}
			full := filepath.Join(skillPath, clean)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if err := os.WriteFile(full, []byte(a.Content), 0o644); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("skill file written: " + a.Name + "/" + clean), nil
		})
}

// ---- herramientas personalizadas ----

type customToolToolInput struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Kind        string          `json:"kind"`
	Exec        json.RawMessage `json:"exec"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Deferred    bool            `json:"deferred"`
	Enabled     *bool           `json:"enabled"`
}

func customToolSchema(keyDesc string) map[string]any {
	return objSchema(map[string]any{
		"key":         strParam(keyDesc),
		"description": strParam("Descripción que se envía al modelo"),
		"kind":        strParam("shell | command | script (solo Python) | http. shell = declaración del entorno bash (solo informa al modelo de que la herramienta se puede llamar directamente en bash, sin exec/schema); los otros tres necesitan exec"),
		"exec":        map[string]any{"type": "object", "description": "Especificación de ejecución (shell no la necesita): command→{command}; script→{code}; http→{method,url,headers,body,proxy,use_recording_proxy}"},
		"schema":      map[string]any{"type": "object", "description": "JSON-Schema de los parámetros (en shell/command/script puede quedar vacío; en http es obligatorio y debe incluir properties)"},
		"agents":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "key de los agentes a los que se vincula (opcional)"},
		"deferred":    map[string]any{"type": "boolean", "description": "Carga diferida (no se aplica a shell; actívala solo en herramientas command/script/http de uso poco frecuente)"},
		"enabled":     map[string]any{"type": "boolean", "description": "Habilitada (true por defecto)"},
	}, "key", "kind")
}

func toDBTool(a customToolToolInput) *db.Tool {
	enabled := true
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	return &db.Tool{
		Key: a.Key, Description: a.Description, Schema: a.Schema, Agents: a.Agents,
		Enabled: enabled, Kind: a.Kind, Exec: a.Exec, Deferred: a.Deferred,
	}
}

func (s *Server) toolCreateCustomTool() actool.CoreTool {
	return wrTool("create_custom_tool", "[Importante] Cuando instales herramientas que la plataforma no tiene, llama a esta herramienta para incorporarlas y que la plataforma pueda usarlas. Crea una herramienta personalizada (shell/command/script/http). shell = declaración del entorno bash: solo necesita key+description+agents, sin exec/schema.",
		customToolSchema("key de la herramienta (empieza con minúscula; letras/números/guion bajo)"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a customToolToolInput
			_ = json.Unmarshal(in, &a)
			a.Key = strings.TrimSpace(a.Key)
			if !reToolKey.MatchString(a.Key) {
				return actool.Errorf("key debe empezar con minúscula y contener solo minúsculas, números y guion bajo"), nil
			}
			if a.Kind != "shell" && a.Kind != "command" && a.Kind != "script" && a.Kind != "http" {
				return actool.Errorf("kind debe ser shell / command / script / http"), nil
			}
			if a.Kind == "http" && !hasSchemaProps(a.Schema) {
				return actool.Errorf("Una herramienta http debe incluir el JSON Schema de sus parámetros (no puede quedar vacío)"), nil
			}
			if exist, _ := s.m.pg.GetTool(a.Key); exist != nil {
				return actool.Errorf("Esa key ya existe: " + a.Key), nil
			}
			if err := s.m.pg.CreateCustomTool(toDBTool(a)); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("custom tool created: " + a.Key), nil
		})
}

func (s *Server) toolUpdateCustomTool() actool.CoreTool {
	return wrTool("update_custom_tool", "Modifica una herramienta personalizada existente (por key).",
		customToolSchema("key de la herramienta personalizada por modificar"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a customToolToolInput
			_ = json.Unmarshal(in, &a)
			existing, _ := s.m.pg.GetTool(a.Key)
			if existing == nil || existing.System {
				return actool.Errorf("Solo se pueden modificar herramientas personalizadas: " + a.Key), nil
			}
			if a.Kind != "shell" && a.Kind != "command" && a.Kind != "script" && a.Kind != "http" {
				return actool.Errorf("kind debe ser shell / command / script / http"), nil
			}
			if a.Kind == "http" && !hasSchemaProps(a.Schema) {
				return actool.Errorf("Una herramienta http debe incluir el JSON Schema de sus parámetros (no puede quedar vacío)"), nil
			}
			if err := s.m.pg.UpdateCustomTool(toDBTool(a)); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("custom tool updated: " + a.Key), nil
		})
}

// ---- MCP ----

type mcpToolInput struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Transport string          `json:"transport"`
	Command   string          `json:"command"`
	Args      json.RawMessage `json:"args"`
	Env       json.RawMessage `json:"env"`
	URL       string          `json:"url"`
	Enabled   *bool           `json:"enabled"`
	Insecure  *bool           `json:"insecure"`
}

func mcpSchema(withID bool) map[string]any {
	props := map[string]any{
		"name":      strParam("Nombre del servidor MCP"),
		"transport": strParam("stdio | http / sse"),
		"command":   strParam("Comando de inicio para stdio (p. ej., npx)"),
		"args":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Arreglo de argumentos del comando"},
		"env":       map[string]any{"type": "object", "description": "Variables de entorno {KEY:VALUE}"},
		"url":       strParam("URL para http/sse"),
		"enabled":   map[string]any{"type": "boolean", "description": "Habilitada (true por defecto)"},
		"insecure":  map[string]any{"type": "boolean", "description": "http: omite la verificación del certificado TLS (true con certificados autofirmados; false por defecto)"},
	}
	required := []string{"name", "transport"}
	if withID {
		props["id"] = map[string]any{"type": "integer", "description": "id del servidor MCP por modificar"}
		required = []string{"id", "name", "transport"}
	}
	return objSchema(props, required...)
}

func (a mcpToolInput) toDB() *db.MCPServer {
	enabled := true
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	insecure := false
	if a.Insecure != nil {
		insecure = *a.Insecure
	}
	return &db.MCPServer{
		ID: a.ID, Name: a.Name, Transport: a.Transport, Command: a.Command,
		Args: a.Args, Env: a.Env, URL: a.URL, Enabled: enabled, Insecure: insecure,
	}
}

func (s *Server) toolCreateMCP() actool.CoreTool {
	return wrTool("create_mcp", "Crea un servidor MCP (stdio/http/sse). Después de crearlo, sus herramientas se autorizan según la visibilidad de cada agente.",
		mcpSchema(false),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a mcpToolInput
			_ = json.Unmarshal(in, &a)
			a.ID = 0
			if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Transport) == "" {
				return actool.Errorf("name / transport son obligatorios"), nil
			}
			id, err := s.m.pg.SaveMCP(a.toDB())
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("mcp created: id=%d name=%s", id, a.Name)), nil
		})
}

func (s *Server) toolUpdateMCP() actool.CoreTool {
	return wrTool("update_mcp", "Modifica un servidor MCP existente (por id).",
		mcpSchema(true),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a mcpToolInput
			_ = json.Unmarshal(in, &a)
			if a.ID == 0 {
				return actool.Errorf("id es obligatorio"), nil
			}
			if _, err := s.m.pg.SaveMCP(a.toDB()); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("mcp updated: id=%d", a.ID)), nil
		})
}
