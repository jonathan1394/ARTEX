package agent

// cold-digest §6: plegado en graph_overview + las herramientas de restauración.
//
//	coldDigestsRecent — construye la región fría plegada para graph_overview:
//	  cold_digests (plano {id, body, member_count}), primero el miembro más reciente, con tope.
//	expand_digest(id)  — restauración de nivel 1: lista compacta de los miembros de un resumen.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// digestMemberEntry construye la vista compacta por miembro que devuelve expand_digest: la misma forma
// que recent_facts / recent_done_intents (§6.1, nivel intermedio). store es el store DUEÑO del resumen
// (la tarea actual, o una tarea de origen de solo lectura, §2).
func (t *ToolSet) digestMemberEntry(store *db.ExplorationStore, id int64) map[string]any {
	n, _ := store.GetNode(id)
	if n == nil {
		return map[string]any{"id": id, "missing": true}
	}
	m := compactNode(n)
	m["state"] = n.State
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if c, ok := p["confidence"].(string); ok && c != "" {
			m["confidence"] = c
		}
	}
	return m
}

// coldDigestsRecent devuelve los resúmenes activos de un store como cuerpos planos para graph_overview,
// ordenados por lo reciente de su miembro más nuevo (id máximo de los miembros ≈ último nodo enfriado;
// un resumen cercano a la frontera activa tiene más probabilidad de ser relevante) y limitados a `cap`.
// Los ids de los resúmenes que sobran se devuelven aparte (moreIDs) para que sigan accesibles mediante
// expand_digest aunque no se muestren en línea: cold_digests es la única salida de los nodos fríos
// plegados. Lo comparten el panorama de la tarea actual y el panorama de solo lectura de las tareas
// relacionadas (§2, reutilización entre tareas).
func coldDigestsRecent(store *db.ExplorationStore, cap int) (shown []map[string]any, moreIDs []int64) {
	ads, err := store.ActiveDigests()
	if err != nil || len(ads) == 0 {
		return nil, nil
	}
	type dg struct {
		id        int64
		entry     map[string]any
		freshness int64 // id máximo de los miembros (los ids son monótonos ≈ momento de creación)
	}
	items := make([]dg, 0, len(ads))
	for _, d := range ads {
		var p struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(d.Payload, &p)
		ms, _ := store.DigestMembers(d.ID) // orden ascendente → el último = el más reciente
		var fresh int64
		if len(ms) > 0 {
			fresh = ms[len(ms)-1]
		}
		items = append(items, dg{
			id:        d.ID,
			entry:     map[string]any{"id": d.ID, "body": p.Body, "member_count": len(ms)},
			freshness: fresh,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].freshness > items[j].freshness })
	for i, it := range items {
		if i < cap {
			shown = append(shown, it.entry)
		} else {
			moreIDs = append(moreIDs, it.id)
		}
	}
	return shown, moreIDs
}

// hiddenMembersFor devuelve un predicado que indica si un miembro está oculto (plegado en un resumen
// activo Y todavía frío) en el store dado, de modo que el panorama de una tarea de origen se pliega
// exactamente como esa tarea se pliega a sí misma (§2, entre tareas: «la tarea relacionada sigue la
// misma lógica de presentación que la tarea actual»). Un miembro cubierto que revivió (ahora caliente)
// NO está oculto (§6, comprobación de reactivación al renderizar). Devuelve un predicado que nunca
// oculta cuando el store no tiene resúmenes.
func hiddenMembersFor(store *db.ExplorationStore) func(int64) bool {
	covered, err := store.CoveredMembers()
	if err != nil || len(covered) == 0 {
		return func(int64) bool { return false }
	}
	var hot map[int64]bool
	if cg, _, err := loadColdGraph(store); err == nil {
		hot = cg.hotSet()
	}
	return func(id int64) bool { _, c := covered[id]; return c && !hot[id] }
}

// resolveDigest busca un nodo de resumen por id en la tarea actual y, si no está, en una tarea de origen
// directa (solo lectura, §2). Devuelve el nodo, su store dueño y el id de la tarea de origen (0 = tarea
// actual).
func (t *ToolSet) resolveDigest(id int64) (*db.Node, *db.ExplorationStore, int64) {
	if n, _ := t.ts.GetNode(id); n != nil && n.Kind == db.KindDigest {
		return n, t.ts, 0
	}
	srcs, _ := t.ts.DirectSourceStores()
	for _, s := range srcs {
		if n, _ := s.Store.GetNode(id); n != nil && n.Kind == db.KindDigest {
			return n, s.Store, s.Task.TaskID
		}
	}
	return nil, nil, 0
}

// expandDigest devuelve los miembros cubiertos por un resumen como lista compacta (§6.1). Es una
// herramienta distinta de node_detail porque devuelve una LISTA de miembros, no el detalle completo de
// un solo nodo.
func (t *ToolSet) expandDigest() actool.CoreTool {
	return t.writeExpTool("expand_digest",
		"Expande un cold digest: devuelve la lista compacta de los miembros que agrupa (id/summary/state/confidence), con la misma forma que recent_facts/recent_done_intents del resumen. Para el detalle o la evidencia completa de uno, usa node_detail(member_id).",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{"type": "integer", "description": "id del nodo digest (de cold_digests en el resumen)"},
			},
			"required": []any{"id"},
		},
		func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
			var in struct {
				ID int64 `json:"id"`
			}
			_ = json.Unmarshal(raw, &in)
			n, store, srcTaskID := t.resolveDigest(in.ID)
			if n == nil {
				return jsonResult(map[string]any{"error": fmt.Sprintf("#%d no es un nodo digest (no se encontró en esta tarea ni en las vinculadas directamente)", in.ID)})
			}
			var p struct {
				Body string `json:"body"`
			}
			_ = json.Unmarshal(n.Payload, &p)
			members, _ := store.DigestMembers(in.ID)
			list := make([]map[string]any, 0, len(members))
			for _, m := range members {
				entry := t.digestMemberEntry(store, m)
				if srcTaskID > 0 { // miembros de una tarea relacionada: solo lectura, con marca de herencia (§2)
					entry["inherited"] = true
					entry["source_task_id"] = srcTaskID
				}
				list = append(list, entry)
			}
			out := map[string]any{
				"id":      in.ID,
				"state":   n.State, // activo / reemplazado (active / superseded)
				"body":    p.Body,
				"members": list,
			}
			if srcTaskID > 0 {
				out["inherited"] = true
				out["source_task_id"] = srcTaskID
			}
			return jsonResult(out)
		})
}
