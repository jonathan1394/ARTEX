package agent

import (
	"encoding/json"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// deferredSystem construye los segmentos del prompt de sistema de un agente y el límite de
// caché a partir de su DeferredInfo. Cuando hay herramientas MCP disponibles globalmente, sus
// nombres más una instrucción de «prefiere las herramientas principales» se generan en un bloque
// <available-deferred-tools> colocado como ÚLTIMO segmento del prompt de sistema, con
// DynamicBoundary definido para que todo el prompt de sistema (fijo durante la sesión), incluido
// el bloque, quede en caché (documento de diseño §2.1 / C1). Los nombres MCP condicionados a una
// skill NO están en este bloque; aparecen cuando se carga su skill. Devuelve un único segmento
// simple + límite 0 cuando no hay bloque global que agregar.
func deferredSystem(sysText string, def DeferredInfo) (system []string, boundary int) {
	sysText += def.FindingGuidance
	block := actool.RenderDeferredToolsBlock(def.GlobalNames)
	if block == "" {
		return []string{sysText}, 0
	}
	system = []string{sysText, block}
	boundary = len(system) // b >= len → todo el prompt de sistema en caché (protección del SDK)
	return system, boundary
}

// seedUnlockFromHistory reproduce las invocaciones previas de Skill() en la conversación para
// que sus MCP condicionados a una skill vuelvan a desbloquearse en una sesión reanudada
// (documento de diseño C2). El agente principal crea una sesión nueva en cada turno; si no, su
// conjunto de desbloqueo en memoria se reiniciaría y el modelo vería el nombre de una
// herramienta revelada por una skill sin poder llamarla. No-op cuando unlockSkill es nil (sin
// herramientas diferidas).
func seedUnlockFromHistory(msgs []llm.Message, unlockSkill func(string)) {
	if unlockSkill == nil {
		return
	}
	for _, m := range msgs {
		for _, b := range m.ToolUses() {
			if b.Name != "Skill" {
				continue
			}
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Name != "" {
				unlockSkill(in.Name)
			}
		}
	}
}
