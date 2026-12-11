// Package db es la fuente de datos PostgreSQL de ARTEX (reemplaza el antiguo archivo único SQLite de
// graph).
// Abre la conexión, aplica el schema y hace el seed de los agentes integrados y del catálogo de
// variables.
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // driver pgx para database/sql ("pgx")
)

//go:embed schema.sql
var schemaSQL string

const schemaMigrationLockKey int64 = 7337741001

var schemaDeadlockRetryDelays = [...]time.Duration{
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type schemaExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func isPostgresDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func applySchemaWithRetry(ctx context.Context, execer schemaExecer, sleep func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		if _, err := execer.ExecContext(ctx, schemaSQL); err != nil {
			if !isPostgresDeadlock(err) || attempt >= len(schemaDeadlockRetryDelays) {
				return err
			}
			sleep(schemaDeadlockRetryDelays[attempt])
			continue
		}
		return nil
	}
}

// withSchemaMigrationLock fija el lock a nivel de sesión a una única conexión reservada. Ejecutar
// pg_advisory_lock mediante *sql.DB es incorrecto, porque una llamada posterior al esquema o al
// desbloqueo puede usar otra sesión de PostgreSQL del pool.
func withSchemaMigrationLock(ctx context.Context, sqlDB *sql.DB, action func(*sql.Conn) error) (err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	defer func() {
		if _, unlockErr := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey); unlockErr != nil && err == nil {
			err = fmt.Errorf("advisory unlock: %w", unlockErr)
		}
	}()
	return action(conn)
}

// coordinateWithSchemaMigration hace que las transacciones de archivado largas y de varias tablas sean
// mutuamente excluyentes con el DDL de arranque, y permite que las consultas ordinarias en tiempo de
// ejecución continúen con normalidad.
func coordinateWithSchemaMigration(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("coordinate with schema migration: %w", err)
	}
	return nil
}

// DSN resuelve la cadena de conexión de PostgreSQL e informa de dónde provino.
// Precedencia: variable de entorno ARTEX_PG_DSN > archivo de configuración (config.json). No hay un
// valor predeterminado integrado: devuelve un error si no está configurada ninguna de las dos fuentes.
func DSN() (dsn, source string, err error) {
	return config.PostgresDSN()
}

// DB envuelve el *sql.DB compartido. PG gestiona su propio pool de conexiones + concurrencia (MVCC),
// así que, a diferencia del antiguo almacén SQLite, no hay un mutex de escritura para todo el proceso.
type DB struct{ *sql.DB }

// ensureDatabase se conecta a la base de datos de sistema postgres y crea la base de datos de destino
// si no existe. dsn debe ser una URL postgres://.
func ensureDatabase(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil // DSN imposible de analizar: deja que el Open normal falle con un error claro
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || dbName == "postgres" {
		return nil
	}
	// se conecta en su lugar a la base de datos de mantenimiento postgres
	adminDSN := *u
	adminDSN.Path = "/postgres"
	admin, err := sql.Open("pgx", adminDSN.String())
	if err != nil {
		return nil // best-effort; deja que Open muestre el error real
	}
	defer admin.Close()
	if err := admin.Ping(); err != nil {
		return nil
	}
	var exists bool
	_ = admin.QueryRow(`SELECT true FROM pg_database WHERE datname=$1`, dbName).Scan(&exists)
	if !exists {
		if _, err := admin.Exec(`CREATE DATABASE "` + dbName + `"`); err != nil {
			return fmt.Errorf("create database %q: %w", dbName, err)
		}
	}
	return nil
}

// Open se conecta, aplica el esquema (idempotente) e inserta las filas integradas iniciales.
func Open(dsn string) (*DB, error) {
	if err := ensureDatabase(dsn); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping postgres (%s): %w", config.Redact(dsn), err)
	}
	d := &DB{sqlDB}
	// pgx ejecuta un Exec de varias sentencias mediante el protocolo simple cuando no hay argumentos.
	// Mantiene reservada la conexión dedicada al lock hasta que terminen tanto el DDL como el seed, para
	// que las instancias concurrentes de la aplicación no puedan inicializarse fuera de orden.
	err = withSchemaMigrationLock(context.Background(), sqlDB, func(conn *sql.Conn) error {
		if err := applySchemaWithRetry(context.Background(), conn, time.Sleep); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		if err := d.seedBuiltins(); err != nil {
			return fmt.Errorf("seed builtins: %w", err)
		}
		return nil
	})
	if err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// builtinAgent describe uno de los agentes fijos y su catálogo de variables del prompt.
type builtinAgent struct {
	key, name, role, desc string
	vars                  []promptVar
	interactiveShell      bool // interruptor predeterminado del shell interactivo al crear la fila; ON CONFLICT no sobrescribe los cambios manuales posteriores del usuario
	runSeconds            *int // límite de tiempo real por run (segundos) al crear la fila; nil = usar el valor predeterminado del seed (1200), 0 = sin límite de tiempo
}

type promptVar struct{ name, desc, example, source string }

// intp devuelve un puntero a v, para asignar valores explícitos a los campos opcionales de builtinAgent
// (como runSeconds).
func intp(v int) *int { return &v }

// builtinAgents refleja docs §5(a). Las herramientas integradas no se guardan en la base de datos; aquí
// solo se hace el seed de los agentes + el catálogo de variables.
// Nota: el valor predeterminado del shell interactivo de planner/worker/mainagent/auto lo pone en true
// de forma unificada el bloque interactive_shell_default_v1 de más abajo (respetando los cambios
// posteriores del interruptor); interactiveShell aquí solo se usa para los agentes nuevos que necesitan
// tenerlo «activado desde la creación de la fila».
var builtinAgents = []builtinAgent{
	{"goals", "Descomposición de objetivos", "goals", "Divide el objetivo de la tarea de penetración en varios subobjetivos independientes y comprobables.", []promptVar{
		{"EngagementDescription", "Descripción de la tarea (objeto de prueba/contexto)", "Probar el sitio example.com", "exploration"},
		// Now es una variable runtime global (ver server.globalPromptVars) y ya no se vuelve a definir en el
		// catálogo de cada agente; de lo contrario, al agregar las globales, withGlobalVars produciría un
		// nombre duplicado con el elemento global.
	}, false, nil},
	{"planner", "Planificación", "planner", "Lee la situación, evalúa los objetivos y agrega intenciones de exploración solo cuando hay un rumbo nuevo sin cubrir (un ciclo de planificación por tarea).", []promptVar{
		{"Goal", "Objetivo general de la tarea", "Obtener permisos de administrador en example.com", "exploration"},
		{"AssetSummary", "Resumen del conteo/distribución de tipos de activos (opcional)", "domain:3 ip:5 site:2", "distilled"},
	}, false, nil},
	{"mainagent", "Principal", "main", "Interfaz con la persona: observa el avance y convierte lo que quiere en un hint o en una intención de alta prioridad.", []promptVar{
		{"Goal", "Objetivo actual de la tarea", "Obtener permisos de administrador en example.com", "exploration"},
		{"AssetSummary", "Resumen de la situación inicial (opcional)", "domain:3 ip:5", "distilled"},
		{"FindingsSummary", "Resumen de vulnerabilidades confirmadas (opcional)", "high:1 medium:2", "distilled"},
	}, false, nil},
	{"worker", "Ejecución", "worker", "Toma una intención, la ejecuta, guarda los hechos/vulnerabilidades en el grafo de conocimiento y se detiene.", []promptVar{
		{"ProxyAddr", "Dirección del proxy de grabación (activa el texto doble con if)", "127.0.0.1:8080", "runtime"},
		{"WorkerName", "Identificador del worker (opcional)", "worker-1", "runtime"},
	}, false, nil},
	// Auto: agente integrado de «operación de la plataforma». No participa en el ciclo de orquestación del
	// pentesting; se maneja desde la página de conversación y opera la plataforma con herramientas.
	{"auto", "Auto", "assistant", "Asistente de operaciones de la plataforma: gestiona tareas (crear/ver/pausar/dar pistas) y activos con herramientas, y puede crear/modificar skills, herramientas personalizadas y MCP.", nil, false, nil},
	// Pentesting: agente integrado de «pentesting independiente». Se maneja desde la página de conversación
	// y recorre él solo toda la cadena de pentesting, desde el reconocimiento hasta el cierre: planifica,
	// ejecuta y verifica por sí mismo. El shell interactivo viene activado de forma predeterminada.
	{"pentest", "Prueba de penetración", "assistant", "Agente de penetración independiente: recorre solo toda la cadena reconocimiento→buscar la superficie de ataque→explotación en profundidad→verificación→cierre; planifica, ejecuta y verifica como adversario por su cuenta.", nil, true, intp(0)},
}

// seedBuiltins inserta los agentes integrados fijos y su catálogo de variables (idempotente).
func (d *DB) seedBuiltins() error {
	for _, a := range builtinAgents {
		var agentID int64
		err := d.QueryRow(`
INSERT INTO agents(key, name, description, role, builtin, enabled, interactive_shell, run_seconds)
VALUES ($1, $2, NULLIF($3,''), $4, true, true, $5, COALESCE($6, 1200))
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id`, a.key, a.name, a.desc, a.role, a.interactiveShell, a.runSeconds).Scan(&agentID)
		if err != nil {
			return fmt.Errorf("agent %s: %w", a.key, err)
		}
		for _, v := range a.vars {
			if _, err := d.Exec(`
INSERT INTO agent_prompt_vars(agent_id, var_name, description, example, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id, var_name) DO UPDATE
  SET description = EXCLUDED.description, example = EXCLUDED.example, source = EXCLUDED.source`,
				agentID, v.name, v.desc, v.example, v.source); err != nil {
				return fmt.Errorf("agent %s var %s: %w", a.key, v.name, err)
			}
		}
	}
	// Elimina las entradas del catálogo de las variables que cambiaron de nombre, para que la lista blanca
	// deje de anunciar un nombre que las plantillas no pueden resolver (EngagementTitle→Description).
	// Después de que 'Now' pasara del catálogo de cada agente a ser una variable runtime global, en las
	// bases de datos antiguas goals conserva una entrada 'Now' que choca con el nombre del elemento global
	// (key duplicada en la lista de variables del frontend); se limpia también aquí.
	if _, err := d.Exec(`DELETE FROM agent_prompt_vars WHERE var_name IN ('EngagementTitle', 'CoverageGaps', 'Now')`); err != nil {
		return fmt.Errorf("cleanup renamed vars: %w", err)
	}
	// Activa de forma predeterminada interactive_shell para los agentes en tiempo de ejecución
	// (planner/worker/mainagent/auto) UNA SOLA VEZ: respeta que el usuario lo desactive después (controlado
	// por un indicador en settings). goals (descomponedor de un solo uso) queda desactivado. Se ejecuta
	// cuando la columna ya existe (el esquema se aplica antes del seed).
	if v, _, _ := d.GetSetting("interactive_shell_default_v1"); v != "true" {
		if _, err := d.Exec(`UPDATE agents SET interactive_shell=true WHERE key IN ('planner','worker','mainagent','auto')`); err != nil {
			return fmt.Errorf("seed interactive_shell defaults: %w", err)
		}
		_ = d.SetSetting("interactive_shell_default_v1", "true")
	}
	// Hace una sola vez el seed del MCP de navegador integrado (Playwright): DESACTIVADO de forma
	// predeterminada (el usuario lo activa cuando lo necesite) y sin proxy predeterminado. El interruptor
	// de captura de tráfico inyecta o quita el proxy de grabación + la CA en tiempo de ejecución
	// (server.Manager.syncBrowserMCPProxy).
	// Se inserta solo si no existe, para no sobrescribir nunca al reiniciar las ediciones del usuario
	// (args/env/enabled/visibilidad).
	if _, err := d.Exec(`
INSERT INTO mcp_servers(name, transport, command, args, env, enabled)
VALUES ('browser', 'stdio', 'npx', $1, '{}', false)
ON CONFLICT (name) DO NOTHING`,
		`["@playwright/mcp","--headless"]`); err != nil {
		return fmt.Errorf("seed browser mcp: %w", err)
	}
	// NOTA: el MCP de marcador de posición de la fuente de datos ScopeSentry (URL vacía + X-API-Key vacía,
	// desactivado) se inserta directamente en schema.sql §F, para que una inicialización directa con `psql
	// < schema.sql` también lo incluya. schema.sql se ejecuta con Exec en cada arranque, así que se
	// mantiene idempotente.
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		return fmt.Errorf("seed skill visibility: %w", err)
	}
	if err := d.seedDefaultInterceptRules(); err != nil {
		return fmt.Errorf("seed intercept rules: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV2(); err != nil {
		return fmt.Errorf("seed intercept rules v2: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV3(); err != nil {
		return fmt.Errorf("seed intercept rules v3: %w", err)
	}
	if err := d.seedDefaultAssetInterceptRules(); err != nil {
		return fmt.Errorf("seed asset intercept rules: %w", err)
	}
	return nil
}

// seedDefaultAssetInterceptRules inserta una sola vez, en el primer arranque, la lista integrada de
// bloqueo de activos (coincidencias aproximadas de dominio para sitios gubernamentales y educativos).
// Está controlada por un indicador en settings, para que lo que el usuario desactive o elimine después
// nunca reaparezca al reiniciar: la misma política que el seed de las reglas de intercepción.
func (d *DB) seedDefaultAssetInterceptRules() error {
	if v, _, _ := d.GetSetting("asset_intercept_default_rules_v1"); v == "done" {
		return nil
	}
	rules := []struct {
		kind    string
		pattern string
		note    string
	}{
		{"fuzzy_domain", ".gov", "[Integrada] Sitios gubernamentales (.gov)"},
		{"fuzzy_domain", ".gov.cn", "[Integrada] Sitios gubernamentales (.gov.cn)"},
		{"fuzzy_domain", ".edu", "[Integrada] Sitios educativos (.edu)"},
		{"fuzzy_domain", ".edu.cn", "[Integrada] Sitios educativos (.edu.cn)"},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO asset_intercept_rules(enabled, kind, pattern, note, builtin)
VALUES (true, $1, $2, $3, true)
ON CONFLICT DO NOTHING`, r.kind, r.pattern, r.note); err != nil {
			return fmt.Errorf("asset rule %q: %w", r.pattern, err)
		}
	}
	return d.SetSetting("asset_intercept_default_rules_v1", "done")
}

// builtinSkillVisibility asocia el nombre del directorio de una skill incluida → las claves de los
// agentes integrados que deben verla de forma predeterminada. Los ARCHIVOS de las skills están en el
// sistema de archivos (SkillDir, los carga norma en tiempo de ejecución); la base de datos solo guarda
// este vínculo de visibilidad. Las skills que se omiten aquí (p. ej., playwright-cli, scopesentry)
// vienen invisibles de forma predeterminada: el usuario las activa por agente cuando hace falta.
// scopesentry además declara `mcps: ScopeSentry`, que solo surte efecto cuando se hace visible y ese
// MCP está activado y configurado.
var builtinSkillVisibility = map[string][]string{
	"api-recon": {"auto", "pentest", "worker"},
}

// seedBuiltinSkillVisibility vincula las skills integradas incluidas con sus agentes predeterminados.
// Inserta solo si no existe (ON CONFLICT DO NOTHING), para que lo que el usuario desactive después
// nunca reaparezca al reiniciar; coincide con la política de seed del MCP de navegador y de las reglas
// de intercepción.
func (d *DB) seedBuiltinSkillVisibility() error {
	for skillName, agentKeys := range builtinSkillVisibility {
		for _, key := range agentKeys {
			if _, err := d.Exec(`
INSERT INTO agent_skill_visibility(agent_id, skill_name, enabled)
SELECT id, $2, true FROM agents WHERE key=$1
ON CONFLICT (agent_id, skill_name) DO NOTHING`, key, skillName); err != nil {
				return fmt.Errorf("skill %s → agent %s: %w", skillName, key, err)
			}
		}
	}
	return nil
}

// seedDefaultInterceptRules inserta una sola vez, en el primer arranque, las reglas de intercepción de
// seguridad integradas. El seed está controlado por un indicador en settings, para que las ediciones
// del usuario (desactivar, eliminar, reordenar) nunca se sobrescriban en los reinicios posteriores.
func (d *DB) seedDefaultInterceptRules() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v1"); v == "done" {
		return nil
	}
	type rule struct {
		name     string
		target   string // tool_name | tool_input
		typ      string // string | regex
		pattern  string
		action   string
		message  string
		priority int
	}
	rules := []rule{
		// ── Comandos destructivos del sistema (priority 100) ───────────────────────────
		{
			name:     "[Integrada] Borrado recursivo forzado rm -rf",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`,
			action:   "deny",
			message:  "Prohibido el borrado recursivo forzado (rm -rf / rm --recursive); puede dañar de forma permanente el sistema o el entorno objetivo",
			priority: 100,
		},
		{
			name:     "[Integrada] Borrar directorios críticos del sistema",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\brm\b[^"'\n]{0,60}["'\s](/|/etc|/bin|/usr|/boot|/var|/lib|/sys|/proc|/dev|/sbin|/root)`,
			action:   "deny",
			message:  "Prohibido borrar rutas críticas del sistema",
			priority: 100,
		},
		{
			name:     "[Integrada] Formatear discos mkfs",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\bmkfs\b`,
			action:   "deny",
			message:  "Prohibido formatear discos (mkfs)",
			priority: 100,
		},
		{
			name:     "[Integrada] Sobrescribir dispositivos de disco dd",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\bdd\b[^|\n]{0,100}\bof=\s*/dev/[a-zA-Z]`,
			action:   "deny",
			message:  "Prohibido sobrescribir dispositivos de disco con dd",
			priority: 100,
		},
		{
			name:     "[Integrada] Bomba fork",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `:\(\)\s*\{[^}]*:\|:`,
			action:   "deny",
			message:  "Prohibido ejecutar una bomba fork",
			priority: 100,
		},
		{
			name:     "[Integrada] Apagar / reiniciar",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\b(?:shutdown|reboot|halt|poweroff|init\s+[06])\b`,
			action:   "deny",
			message:  "Prohibido ejecutar comandos de apagado o reinicio",
			priority: 100,
		},
		{
			name:     "[Integrada] Matar todos los procesos",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\bkill\s+-9\s+-1\b|\bkillall\s+-9\b`,
			action:   "deny",
			message:  "Prohibido kill -9 -1 o killall -9 (mata todos los procesos)",
			priority: 100,
		},
		{
			name:     "[Integrada] Borrado de discos shred / wipe",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`,
			action:   "deny",
			message:  "Prohibido borrar dispositivos de disco con shred/wipe",
			priority: 100,
		},
		{
			name:     "[Integrada] Vaciar reglas del firewall",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\biptables\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`,
			action:   "deny",
			message:  "Prohibido vaciar las reglas del firewall (iptables -F / nft flush)",
			priority: 100,
		},
		// ── Operaciones destructivas en bases de datos (priority 90) ───────────────────
		{
			name:     "[Integrada] SQL DROP DATABASE / TABLE / SCHEMA",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`,
			action:   "deny",
			message:  "Prohibido ejecutar DROP; puede destruir objetos de la base de datos de forma irreversible",
			priority: 90,
		},
		{
			name:     "[Integrada] SQL TRUNCATE",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\bTRUNCATE\s+(?:TABLE\s+)?\w`,
			action:   "deny",
			message:  "Prohibido ejecutar TRUNCATE; puede vaciar todos los datos de una tabla",
			priority: 90,
		},
		{
			name:     "[Integrada] MongoDB drop / dropDatabase",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\.(?:dropDatabase|dropCollection|drop)\s*\(`,
			action:   "deny",
			message:  "Prohibido ejecutar drop en MongoDB",
			priority: 90,
		},
		{
			name:     "[Integrada] Redis FLUSHALL / FLUSHDB",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\b(?:FLUSHALL|FLUSHDB)\b`,
			action:   "deny",
			message:  "Prohibido ejecutar Redis FLUSHALL / FLUSHDB; puede vaciar todos los datos en caché",
			priority: 90,
		},
		// ── Solicitudes HTTP destructivas (priority 80) ────────────────────────────────
		// Tres formas habituales en que el Agent envía solicitudes DELETE:
		//   1. curl -X DELETE / --request DELETE (ejecutado directamente con la herramienta Bash o escrito en
		//      un script)
		//   2. El método .delete() de los clientes HTTP de Python
		//   3. method: 'DELETE' / method="DELETE" en scripts JS o genéricos
		{
			name:     "[Integrada] Solicitudes DELETE con curl / wget",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\bcurl\b[^|\n&;"]{0,300}(?:-X\s*DELETE|--request\s+DELETE|-XDELETE)|\bwget\b[^|\n&;"]{0,300}--method[=\s]+DELETE`,
			action:   "deny",
			message:  "Prohibido enviar solicitudes HTTP DELETE con curl/wget; puede borrar datos del sistema objetivo",
			priority: 80,
		},
		{
			name:     "[Integrada] DELETE con clientes HTTP de Python (requests/httpx/aiohttp)",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\b(?:requests|httpx|aiohttp|urllib\.request)\.delete\s*\(|session\.delete\s*\(|client\.delete\s*\(`,
			action:   "deny",
			message:  "Prohibido enviar solicitudes DELETE con clientes HTTP de Python",
			priority: 80,
		},
		{
			name:     "[Integrada] Método HTTP DELETE declarado en scripts (JS/general)",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)axios\.delete\s*\(|method\s*[:=]\s*['"]DELETE['"]`,
			action:   "deny",
			message:  "Prohibido declarar y enviar solicitudes HTTP DELETE en scripts",
			priority: 80,
		},
		{
			name:     "[Integrada] Rutas de interfaces de vaciado / limpieza masiva",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)/(?:clear|wipe|flush|purge|truncate|drop|destroy|factory[-_]reset|reset[-_]all)(?:[/?#"'\s]|$)`,
			action:   "deny",
			message:  "Prohibido llamar a interfaces de vaciado o destrucción masiva (/clear /wipe /flush /purge, etc.)",
			priority: 80,
		},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v1", "done")
}

// seedDefaultInterceptRulesV2 migra a reglas de intercepción normales los dos patrones de seguridad que
// antes estaban fijos en guard.go (shell destructivo + pipe de exfiltración de datos). Está controlada
// por su propio indicador, para que también llegue a las bases de datos que ya ejecutaron v1. A
// diferencia del antiguo mínimo de guard.go, son reglas [Integrada] comunes: el usuario puede
// desactivarlas o eliminarlas. La regla de exfiltración viene DESACTIVADA de forma predeterminada (su
// patrón de pipe con curl/wget/nc da falsos positivos con pipes legítimos de reverse shell y
// transferencia de datos en CTF/pentest); actívala manualmente cuando de verdad se quiera controlar la
// exfiltración.
func (d *DB) seedDefaultInterceptRulesV2() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v2"); v == "done" {
		return nil
	}
	rules := []struct {
		name     string
		pattern  string
		action   string
		message  string
		enabled  bool
		priority int
	}{
		{
			name:     "[Integrada] Comandos destructivos del sistema",
			pattern:  `(?i)\b(rm\s+-rf\s+/|mkfs|dd\s+if=|:\(\)\s*\{|shutdown|reboot|>\s*/dev/sd)`,
			action:   "deny",
			message:  "Se rechazó un comando destructivo (rm -rf / / mkfs / dd / fork bomb / apagar o reiniciar / sobrescribir dispositivos de disco)",
			enabled:  true,
			priority: 100,
		},
		{
			name:     "[Integrada] Canal de exfiltración de datos",
			pattern:  `(?i)(curl|wget|nc|ncat)\b[^|]*\b(\|\s*(curl|wget|nc))`,
			action:   "deny",
			message:  "Se rechazó un posible canal de exfiltración de datos (la salida de un comando se envía fuera con curl/wget/nc)",
			enabled:  false,
			priority: 80,
		},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, $2, $3, 'tool_input', 'regex', $4, $5, $6, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.enabled, r.priority, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v2", "done")
}

// seedDefaultInterceptRulesV3 agrega la regla de rutas de endpoints de eliminación. Las reglas HTTP de
// v1 solo detectan el *método* DELETE (curl -X DELETE, requests.delete(, method:'DELETE'), y la regla
// de rutas de v1 cubre únicamente /clear /wipe /flush /purge /truncate /drop /destroy /factory-reset
// /reset-all, así que un simple `curl 'http://t/api/user/delete?id=1'` (un endpoint de eliminación al
// que se llega con GET/POST, que es como la mayoría de las aplicaciones web exponen la eliminación) se
// escapaba de todas las reglas integradas. Tiene su propio indicador para que también llegue a las
// bases de datos que ya ejecutaron v1/v2, donde editar el seed de v1 no tendría ningún efecto.
//
// El patrón exige a propósito un separador después del verbo, para que /delivery, /details, /delta y
// /delegate no coincidan, mientras que /deleteAll, /delete_user y /delete-user sí. Aquí se vuelve a
// cubrir destroy porque la regla de v1 no admite un sufijo (/destroyAll se escapaba).
//
// Se exporta como constante del paquete solo para poder probar la regex del seed en pruebas unitarias
// sin una base de datos.
const deleteEndpointPathPattern = `(?i)/(?:(?:delete|remove|unlink|erase|destroy)[-\w]*|del)(?:[/?#"'\s]|$)`

func (d *DB) seedDefaultInterceptRulesV3() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v3"); v == "done" {
		return nil
	}
	const name = "[Integrada] Rutas de interfaces de borrado"
	if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
SELECT $1, true, 80, 'tool_input', 'regex', $2, 'deny', $3, false, 60, 'deny'
WHERE NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name = $1)`,
		name,
		deleteEndpointPathPattern,
		"Prohibido llamar a interfaces de borrado (/delete /remove /unlink /erase, etc.) con cualquier método HTTP: en la mayoría de las aplicaciones basta GET/POST para activarlas y también borran de verdad datos del objetivo",
	); err != nil {
		return fmt.Errorf("rule %q: %w", name, err)
	}
	return d.SetSetting("intercept_default_rules_v3", "done")
}
