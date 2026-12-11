package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"

	actool "github.com/Autumn-27/norma/tool"
)

// DeferredInfo lleva el cableado de herramientas diferidas que un agente necesita para construir sus
// Options: los nombres de las herramientas MCP cuyos esquemas se retienen, el subconjunto que se
// lista en el bloque global del system prompt (las no condicionadas a un skill) y el conjunto
// compartido de desbloqueos de la sesión. UnlockSkill desbloquea los MCP de un skill por su nombre;
// los hosts la llaman para reconstruir el conjunto de desbloqueos a partir del historial en una
// sesión reanudada (documento de diseño C2).
type DeferredInfo struct {
	FindingGuidance string            // se deriva de las herramientas finales permitidas, incluidos los reemplazos de la BD
	Deferred        []string          // todos los nombres de herramientas MCP (esquema retenido)
	GlobalNames     []string          // nombres MCP que se listan en el bloque del system prompt
	Unlock          *actool.UnlockSet // control de llamadas compartido; nil cuando no hay herramientas MCP
	UnlockSkill     func(skillName string)
}

// ToolAugment, si está definido, devuelve las herramientas EXTRA que un agente debe ver además de su
// conjunto base integrado: los skills visibles para el agente (empaquetados en una única
// metaherramienta Skill) y los servidores MCP visibles (expandidos a mcp__server__tool). También
// devuelve el DeferredInfo que describe cómo se difieren y controlan esas herramientas MCP. El
// servidor lo conecta con la tabla agent_visibility de PG. cleanup libera los clientes MCP creados.
//
// Cuando es nil, los agentes se ejecutan solo con sus herramientas integradas: el comportamiento no
// cambia hasta que un usuario asigna un skill o MCP al agente en la interfaz.
var ToolAugment func(ctx context.Context, agentKey string) (extra []actool.CoreTool, def DeferredInfo, cleanup func())

// AugmentTools devuelve base más las herramientas de skill/MCP visibles para el agente, el
// DeferredInfo y una función de limpieza que quien la llama debe ejecutar con defer (cierra los
// clientes MCP). Las herramientas base integradas se conservan tal cual y nunca se filtran (las
// herramientas integradas permanecen en la capa de código, sin filtrado por visibilidad).
func AugmentTools(ctx context.Context, agentKey string, base []actool.CoreTool) ([]actool.CoreTool, DeferredInfo, func()) {
	var (
		def     DeferredInfo
		cleanup = func() {}
		out     = base
	)
	if ToolAugment != nil {
		var extra []actool.CoreTool
		var cl func()
		extra, def, cl = ToolAugment(ctx, agentKey)
		if cl != nil {
			cleanup = cl
		}
		if len(extra) > 0 {
			out = append(append([]actool.CoreTool{}, base...), extra...)
		}
	}
	// La tabla tools de la BD tiene la última palabra sobre las herramientas integradas: descarta las que
	// no están vinculadas a este agente (o están desactivadas) y aplica las descripciones/esquemas
	// reemplazados + la inyección de valores predeterminados. Las herramientas MCP/skill/host no tienen
	// fila y pasan sin cambios, así que el cableado de diferidas/desbloqueos se mantiene consistente.
	if ToolResolve != nil {
		out = ToolResolve(ctx, agentKey, out)
	}
	out, def.FindingGuidance = findingWorkflowTools(agentKey, out)
	for i, t := range out {
		out[i] = guardPanic(t)
	}
	return out, def, cleanup
}

// guardPanic convierte el panic de un manejador de herramienta en un error de herramienta normal. El
// harness ejecuta cada herramienta en su propia goroutine, así que quien inició la ejecución no puede
// recuperar un panic dentro de un manejador: tumba todo el proceso y, al reiniciar, el agente repite
// la misma llamada y vuelve a fallar. Se aplica al final, por lo que cubre todas las herramientas a
// las que puede llegar el agente: de dominio, SDK, MCP y skill.
func guardPanic(t actool.CoreTool) actool.CoreTool { return &guardedTool{CoreTool: t} }

type guardedTool struct{ actool.CoreTool }

func (g *guardedTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (res actool.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[tools] %s panic: %v\n%s", g.Name(), r, debug.Stack())
			res, err = actool.Errorf(fmt.Sprintf("Error interno de la herramienta %s: %v (esta llamada falló; puedes cambiar los parámetros o usar otra herramienta)", g.Name(), r)), nil
		}
	}()
	return g.CoreTool.Call(ctx, in, tc)
}
