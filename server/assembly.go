package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
)

// wireAgentAugment conecta la tabla agent_visibility de PG con el runtime de agentes:
// las skills visibles de un agente se cargan del sistema de archivos y se empaquetan en una
// sola metaherramienta Skill; sus servidores MCP stdio visibles se lanzan y se expanden a
// mcp__server__tool. skillDir es el directorio raíz de todos los subdirectorios de skills.
// hostTools, si está definido, devuelve las herramientas host en tiempo de ejecución (hoy, las
// de tráfico cuando la captura está activa) que se agregan a la lista base de TODOS los agentes;
// luego la tabla tools de la BD las filtra según la vinculación de cada agente. Vacío/nil → sin
// herramientas host en esta ejecución (captura desactivada).
func wireAgentAugment(pg *db.DB, skillDir string, hostTools func() ([]actool.CoreTool, map[string][]string)) {
	agent.ToolAugment = func(ctx context.Context, agentKey string) ([]actool.CoreTool, agent.DeferredInfo, func()) {
		a, err := pg.GetAgentByKey(agentKey)
		if err != nil || a == nil {
			return nil, agent.DeferredInfo{}, nil
		}
		var extra []actool.CoreTool

		// --- skills: carga las skills visibles en reg (se usa para la metaherramienta Skill
		// y para saber qué servidores MCP están condicionados a una skill). ---
		var reg *skill.Registry
		if names, _ := pg.AgentSkillNames(a.ID); len(names) > 0 {
			nameSet := make(map[string]bool, len(names))
			for _, n := range names {
				nameSet[n] = true
			}
			if allReg, err := skill.LoadDir(skillDir); err == nil && allReg != nil {
				reg = skill.NewRegistry()
				for _, s := range allReg.List() {
					// se compara por nombre de directorio (Base de Dir), no por el Name visible de la skill
					if s.Dir != "" && nameSet[filepath.Base(s.Dir)] {
						reg.Add(s)
					}
				}
				if len(reg.List()) == 0 {
					reg = nil
				}
			}
		}
		// Un servidor nombrado en `mcps:` de cualquier skill visible queda condicionado a la skill:
		// sus herramientas son diferidas + bloqueadas (no están en el bloque global) hasta que se carga
		// esa skill.
		gated := map[string]bool{}
		if reg != nil {
			for _, s := range reg.List() {
				for _, srv := range s.MCPs {
					gated[srv] = true
				}
			}
		}

		// --- mcp: conecta los servidores habilitados que son directamente visibles para este agente
		// O están condicionados a una skill (nombrados en el campo mcps de una skill visible).
		// Directamente visible y NO condicionado → global (desbloqueado desde el inicio de la sesión).
		// Condicionado a una skill → diferido hasta que se invoque esa skill (sin importar la
		// visibilidad directa).
		var closers []io.Closer
		serverTools := map[string][]string{} // nombre del servidor → nombres de sus herramientas
		var allNames, globalNames []string
		globalSet := map[string]bool{}
		{
			mcpIDs, _ := pg.AgentVisible(a.ID, "mcp")
			want := idSet(mcpIDs)
			all, _ := pg.ListMCP()
			for _, m := range all {
				if !m.Enabled {
					continue
				}
				directVisible := want[m.ID]
				skillGated := gated[m.Name]
				if !directVisible && !skillGated {
					continue // ni directamente visible ni referenciado por una skill visible
				}
				cl, err := connectMCP(ctx, m)
				if err != nil {
					log.Printf("[mcp] falló la conexión con %s: %v", m.Name, err)
					continue
				}
				closers = append(closers, cl)
				ts, err := cl.Tools(ctx)
				if err != nil {
					log.Printf("[mcp] falló tools/list de %s: %v", m.Name, err)
					continue
				}
				for _, t := range ts {
					extra = append(extra, t)
					allNames = append(allNames, t.Name())
					serverTools[m.Name] = append(serverTools[m.Name], t.Name())
					if directVisible && !skillGated {
						// directamente visible y no condicionado → disponible desde el inicio de la sesión
						globalNames = append(globalNames, t.Name())
						globalSet[t.Name()] = true
					}
					// las herramientas condicionadas a una skill quedan fuera de globalNames; se desbloquean con unlockSkill()
				}
			}
		}

		// Compuerta de llamadas compartida: las herramientas MCP globales están desbloqueadas desde el
		// inicio; las condicionadas a una skill se desbloquean cuando se carga su skill (o al
		// reproducirla desde el historial: C2).
		unlock := actool.NewUnlockSet(globalNames...)
		unlockSkill := func(skillName string) {
			if reg == nil {
				return
			}
			if s, ok := reg.Get(skillName); ok {
				for _, srv := range s.MCPs {
					unlock.Add(serverTools[srv]...)
				}
			}
		}

		// Metaherramienta Skill: al cargar, desbloquea los MCP de la skill y revela sus nombres
		// (los que no estén ya en el bloque global).
		if reg != nil {
			reg.OnInvoke = func(s skill.Skill) string {
				unlockSkill(s.Name)
				var reveal []string
				for _, srv := range s.MCPs {
					for _, n := range serverTools[srv] {
						if !globalSet[n] {
							reveal = append(reveal, n)
						}
					}
				}
				return actool.RenderDeferredToolsBlock(reveal)
			}
			// Atribución para el registro de uso: ToolAugment solo recibe (ctx, agentKey), así que los ids
			// de tarea y de sesión de la ejecución viajan en el ctx (agent.RunInfo). Se leen una sola vez
			// aquí: este closure se reconstruye en cada ejecución, por lo que el valor capturado siempre
			// pertenece a esta ejecución.
			extra = append(extra, meterSkillTool(reg.Tool(), pg, reg, a.Key, agent.RunInfoFrom(ctx)))
		}

		// herramientas host (tráfico / orquestación / personalizadas): se agregan a la base de todos los
		// agentes; después ToolResolve las conserva solo para los agentes a los que está vinculada la
		// herramienta. Las herramientas personalizadas marcadas como diferidas aportan sus nombres al
		// cableado diferido para que su esquema no se envíe (SearchExtraTools/ExecuteExtraTool), igual
		// que MCP.
		if hostTools != nil {
			ht, deferredBinds := hostTools()
			extra = append(extra, ht...)
			for name, boundAgents := range deferredBinds {
				if !contains(boundAgents, a.Key) {
					continue // solo se difieren los nombres a los que este agente está realmente vinculado
				}
				allNames = append(allNames, name)       // esquema omitido del prompt
				globalNames = append(globalNames, name) // anunciado en el bloque diferido
				globalSet[name] = true
				if unlock != nil {
					unlock.Add(name) // diferida global → se puede llamar desde el inicio
				}
			}
		}

		cleanup := func() {
			for _, c := range closers {
				_ = c.Close()
			}
		}
		def := agent.DeferredInfo{
			Deferred:    allNames,
			GlobalNames: globalNames,
			Unlock:      unlock,
			UnlockSkill: unlockSkill,
		}
		return extra, def, cleanup
	}
}

func idSet(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// seedPrompts escribe en agent_prompts, al arrancar, el cuerpo del prompt por defecto del código
// de cada agente integrado. Solo en la primera inserción (SeedPromptIfEmpty no hace nada si ya
// existe alguna versión), de modo que la BD pasa a ser la fuente editable autoritativa y las
// ediciones del usuario sobreviven a los reinicios. Se ejecuta después de que seedBuiltins creó
// las filas de agentes.
func seedPrompts(pg *db.DB) {
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		a, err := pg.GetAgentByKey(key)
		if err != nil || a == nil {
			log.Printf("[prompts] seed %s omitido: el agente no existe (%v)", key, err)
			continue
		}
		if err := pg.SeedPromptIfEmpty(a.ID, tmpl); err != nil {
			log.Printf("[prompts] falló seed %s: %v", key, err)
		}
	}
}

// wireTools siembra el catálogo de herramientas integradas (idempotente, solo en la primera
// inserción, para que las ediciones hechas en la página sobrevivan al reinicio) y conecta la tabla
// tools de la BD con el runtime de agentes: al armar las herramientas, cada herramienta integrada
// se filtra por su vinculación con el agente y su indicador enabled y, si se conserva, se envuelve
// para que el modelo vea la descripción y el esquema sobrescritos en la BD y se inyecten los
// parámetros de entrada por defecto. Las herramientas MCP/skill/host no tienen fila y pasan sin
// cambios.
func wireTools(pg *db.DB, domainReg map[string]actool.CoreTool) {
	agent.FindingTrafficBindingEnabled = func() bool { return pg.GetBool(settingAgentTrafficBinding, false) }
	// Siembra las herramientas de dominio integradas (solo primera inserción; DO NOTHING conserva las
	// ediciones). No hay depuración al arrancar: las filas que no sembramos se dejan como están, para
	// que futuras herramientas personalizadas del usuario (system=false, agregadas desde la interfaz)
	// sobrevivan a los reinicios.
	for _, s := range agent.BuiltinToolSeeds() {
		schema, _ := json.Marshal(s.Schema)
		agents, _ := json.Marshal(s.Agents)
		if err := pg.SeedTool(s.Key, s.Desc, schema, agents); err != nil {
			log.Printf("[tools] falló seed %s: %v", s.Key, err)
		}
	}
	// Siembra las herramientas host de tráfico para poder vincularlas por agente como las integradas.
	// Vinculación por defecto = worker (conserva el comportamiento anterior). Su disponibilidad en
	// tiempo de ejecución sigue dependiendo del interruptor global de captura (hostTools() las devuelve
	// solo con la captura activa), así que una vinculación con la captura apagada simplemente nunca
	// muestra la herramienta.
	trafficAgents, _ := json.Marshal([]string{"worker"})
	for _, t := range traffic.SeedToolMetas() {
		schema, _ := json.Marshal(t.InputSchema())
		if err := pg.SeedTool(t.Name(), t.Description(), schema, trafficAgents); err != nil {
			log.Printf("[tools] falló seed %s: %v", t.Name(), err)
		}
	}
	// bashInteractiveShellNote se agrega a la descripción de Bash SOLO para los agentes que tienen
	// interactive_shell activado, para que Bash remita a shell_open en los programas interactivos
	// sin mencionar nunca una herramienta que no está inyectada (§14.1/§14.2).
	const bashInteractiveShellNote = "\n\nPara programas que necesitan [entrada interactiva] (msfconsole / inicio de sesión interactivo por ssh / REPL como mysql, psql o python / solicitudes de contraseña o yes/no / reverse shell con nc) no uses Bash (no tiene stdin y se queda bloqueado): abre una sesión interactiva con shell_open (y ciérrala con shell_close al terminar). Para comandos únicos y no interactivos sigue usando Bash."
	agent.ToolResolve = func(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool {
		rows, err := pg.ListTools()
		if err != nil {
			log.Printf("[tools] falló la lectura de la tabla de herramientas; se permiten según los valores del código: %v", err)
			return tools
		}
		byKey := make(map[string]*db.Tool, len(rows))
		for _, t := range rows {
			byKey[t.Key] = t
		}
		runInfo := agent.RunInfoFrom(ctx)
		resolve := func(t actool.CoreTool, row *db.Tool) actool.CoreTool {
			var schema map[string]any
			if len(row.Schema) > 0 {
				_ = json.Unmarshal(row.Schema, &schema)
			}
			return meterTool(agent.DecorateTool(t, row.Description, schema), pg, row.Key, agentKey, runInfo)
		}
		out := tools[:0:0]
		for _, t := range tools {
			row, known := byKey[t.Name()]
			if !known { // herramienta MCP/skill/host: sin fila → no se toca
				out = append(out, t)
				continue
			}
			if !row.Enabled || !contains(row.Agents, agentKey) {
				continue // deshabilitada globalmente o no vinculada a este agente → se descarta
			}
			out = append(out, resolve(t, row))
		}
		// inyectar: herramientas de dominio vinculadas a este agente en la BD pero ausentes de la lista
		// de entrada. Cubre los agentes (Auto, personalizados) cuya base solo tiene DefaultTools y que,
		// por tanto, nunca incluye herramientas de dominio respaldadas por ToolSet. Las instancias por
		// tarea de la base siempre ganan: inList se construye con la lista de entrada original, así que el
		// upsert_asset propio de un worker nunca queda tapado por la copia del registro a nivel de servidor.
		if len(domainReg) > 0 {
			inList := make(map[string]bool, len(tools))
			for _, t := range tools {
				inList[t.Name()] = true
			}
			for _, row := range rows {
				if row.Kind == "shell" || !row.Enabled || !contains(row.Agents, agentKey) || inList[row.Key] {
					continue
				}
				inst, ok := domainReg[row.Key]
				if !ok {
					continue // no es una herramienta de dominio; las personalizadas/host se inyectan mediante hostTools()
				}
				out = append(out, resolve(inst, row))
			}
		}
		// avisos de shell: las herramientas de usuario con kind="shell" no se pueden llamar; son
		// declaraciones del entorno que le dicen al modelo qué herramientas de línea de comandos están
		// instaladas. Se reúnen las vinculadas a este agente y se agregan a la descripción de Bash.
		var shellHints []string
		for _, row := range rows {
			if row.Kind == "shell" && row.Enabled && contains(row.Agents, agentKey) {
				shellHints = append(shellHints, "- "+row.Key+": "+row.Description)
			}
		}
		if len(shellHints) > 0 {
			note := "\n\nLas siguientes herramientas están instaladas en este entorno bash y se pueden llamar directamente con Bash:\n" + strings.Join(shellHints, "\n")
			for i, t := range out {
				if t.Name() == "Bash" {
					out[i] = agent.DecorateTool(t, t.Description()+note, t.InputSchema())
					break
				}
			}
		}
		// shell interactiva: depende únicamente del indicador interactive_shell del agente (como
		// web_search), NO de la vinculación en la tabla tools. Cuando está activa, se inyectan las 5
		// herramientas shell_* y se ACOPLA el añadido a la descripción de Bash para que remita a
		// shell_open, y nunca queda colgando cuando está apagada.
		if !actool.InteractiveShellDisabled() {
			if a, err := pg.GetAgentByKey(agentKey); err == nil && a != nil && a.InteractiveShell {
				out = append(out, actool.ShellSessionTools()...)
				for i, t := range out {
					if t.Name() == "Bash" {
						out[i] = agent.DecorateTool(t, t.Description()+bashInteractiveShellNote, t.InputSchema())
						break
					}
				}
			}
		}
		return out
	}
}

func contains(ss []string, v string) bool {
	for _, s := range ss {
		if s == v {
			return true
		}
	}
	return false
}

// buildDomainReg construye un registro nombre→CoreTool a partir de un ToolSet a nivel de servidor
// (AssetStore real, ExplorationStore nil, taskID=0). Lo usa ToolResolve para inyectar herramientas
// de dominio en agentes (Auto, personalizados) que no tienen un ToolSet propio por tarea.
// as nil → devuelve nil (sin inyección, degradación controlada).
//
// El ExplorationStore nil es intencional (estas instancias no tienen tarea por construcción), así
// que todas las herramientas de aquí deben tolerarlo. Las de activos/empresas lo hacen (solo
// necesitan el AssetStore); las del grafo de exploración se niegan con un mensaje claro mediante
// ToolSet.needExploration. Por eso, vincular una de ellas en la tabla tools a un agente sin tarea
// da una herramienta inútil, no un fallo del programa.
func buildDomainReg(as *db.AssetStore) map[string]actool.CoreTool {
	if as == nil {
		return nil
	}
	serverTS := agent.NewToolSet(nil, "")
	serverTS.SetAssetStore(as, as.Companies())
	reg := make(map[string]actool.CoreTool)
	for _, t := range serverTS.AllDomainTools() {
		reg[t.Name()] = t
	}
	return reg
}

func jsonStrSlice(raw json.RawMessage) []string {
	var out []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func jsonStrMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
