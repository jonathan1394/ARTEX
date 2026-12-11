package agent

// cold-digest §2/§3: algoritmos de grafos puros para comprimir nodos fríos.
//
// Este archivo no depende, a propósito, de ninguna BD ni LLM, para que la decisión caliente/frío, la
// agrupación por conectividad (§3) y el rescate de nodos sueltos con el mismo padre (§3.1) se puedan
// probar de forma unitaria y aislada. Quien lo llama convierte db.Node/db.Edge en las estructuras
// ligeras cgNode/cgEdge y aporta además los datos de control por nodo (marcas cold_since, versiones
// de contenido).
//
// Convención de dirección de las aristas (coincide con db + graphOverviewData de agent/tools.go):
// toda arista From→To significa que From es el padre/aguas arriba y To el hijo/aguas abajo, para
// TODAS las relaciones (yields: intent→fact, derived_from/spawns: parent→child). Por tanto, «aguas
// abajo» sigue From→To.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/Autumn-27/artex/db"
)

// cgNode es la vista mínima de un nodo que necesitan los algoritmos del grafo frío.
type cgNode struct {
	ID    int64
	Kind  string
	State string
}

// cgEdge es una arista de exploración (From = padre/aguas arriba, To = hijo/aguas abajo).
type cgEdge struct {
	From int64
	Rel  string
	To   int64
}

// coldParams son los umbrales ajustables (cold-digest §7).
type coldParams struct {
	R int // antirrebote: un nodo debe estar inactivo de forma continua ≥R rondas del planner (§7 R=6)
	K int // tamaño mínimo de bloque para plegar; K=2 omite solo los nodos sueltos degenerados (§7 K=2)
}

func defaultColdParams() coldParams { return coldParams{R: 6, K: 2} }

// coldGraph es una vista de adyacencia en memoria sobre las aristas de exploración reales. La capa de
// vista derivada (nodos kind=digest, aristas rel=covers) se filtra al construirlo para que nunca
// pueda distorsionar la alcanzabilidad causal ni la agrupación (§2/§3).
type coldGraph struct {
	nodes    map[int64]cgNode
	children map[int64][]int64 // From → [To]   (aguas abajo)
	parents  map[int64][]int64 // To   → [From] (aguas arriba)
}

func newColdGraph(nodes []cgNode, edges []cgEdge) *coldGraph {
	g := &coldGraph{
		nodes:    make(map[int64]cgNode, len(nodes)),
		children: map[int64][]int64{},
		parents:  map[int64][]int64{},
	}
	for _, n := range nodes {
		g.nodes[n.ID] = n
	}
	for _, e := range edges {
		if e.Rel == db.RelCovers { // capa de vista derivada, no causalidad de exploración (§2/§3)
			continue
		}
		if _, ok := g.nodes[e.From]; !ok {
			continue
		}
		if _, ok := g.nodes[e.To]; !ok {
			continue
		}
		g.children[e.From] = append(g.children[e.From], e.To)
		g.parents[e.To] = append(g.parents[e.To], e.From)
	}
	return g
}

// isLiveIntent indica si un nodo es una intención aún no resuelta: la frontera que mantiene calientes
// a sus ancestros. paused cuenta como viva (todavía puede reanudarse); resuelta =
// done/blocked/exhausted/stopped.
func isLiveIntent(n cgNode) bool {
	if n.Kind != db.KindIntent {
		return false
	}
	switch n.State {
	case "open", "running", "paused":
		return true
	}
	return false
}

// foldableKind indica si un tipo de nodo puede plegarse (§2: solo fact y las intent resueltas;
// finding/goal/hint/begin/digest nunca se pliegan).
func foldableKind(k string) bool { return k == db.KindIntent || k == db.KindFact }

// hotSet calcula los nodos calientes (§2 reglas 1+2): un nodo es caliente si y solo si puede llegar a
// una intención viva yendo aguas abajo (es ancestro de una intención viva), O es una intención viva,
// O es hijo directo de una intención viva (regla 1: los hechos recién producidos por una intención
// open/running siguen calientes). Todo lo demás es candidato a frío. «Cualquier rama viva mantiene
// caliente toda la cadena» se deduce de marcar los ancestros. Es iterativo (sin recursión) para
// tolerar cadenas profundas y ciclos.
func (g *coldGraph) hotSet() map[int64]bool {
	hot := map[int64]bool{}
	var stack []int64
	for _, n := range g.nodes {
		if isLiveIntent(n) {
			stack = append(stack, n.ID)
		}
	}
	// Recorre aguas arriba desde cada intención viva y marca como calientes a todos los ancestros.
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if hot[id] {
			continue
		}
		hot[id] = true
		stack = append(stack, g.parents[id]...)
	}
	// Los hijos directos de una intención viva (sus hechos recientes) siguen calientes (regla 1).
	for _, n := range g.nodes {
		if isLiveIntent(n) {
			for _, c := range g.children[n.ID] {
				hot[c] = true
			}
		}
	}
	return hot
}

// structuralCold es el conjunto de nodos plegables que no están calientes en este momento, es decir,
// resueltos + sin linaje activo (§2 reglas 1+2), antes de aplicar el antirrebote de ≥R.
func (g *coldGraph) structuralCold(hot map[int64]bool) map[int64]bool {
	cold := map[int64]bool{}
	for id, n := range g.nodes {
		if foldableKind(n.Kind) && !hot[id] {
			cold[id] = true
		}
	}
	return cold
}

// stampOp es un cambio de control de cold_since_round (§2.3): Set=true marca la ronda en que un nodo
// se enfrió; Set=false borra la marca (el nodo revivió o volvió a estar caliente).
type stampOp struct {
	ID    int64
	Set   bool
	Round int64
}

// computeStampOps obtiene las actualizaciones de cold_since_round para esta ronda. Marca un nodo en la
// ronda en que se enfría por PRIMERA vez (vacío→round_no) y borra la marca cuando deja de estar frío.
// Nunca vuelve a marcar un nodo frío ya marcado: eso es lo que conserva «cuánto tiempo lleva frío»
// (§2.3: se mide la ronda en que se enfrió, no la última ronda en que se calentó). coldSince asocia
// id de nodo → marca (nil = sin marca / caliente).
func computeStampOps(structCold map[int64]bool, coldSince map[int64]*int64, roundNo int64) []stampOp {
	var ops []stampOp
	seen := map[int64]bool{}
	for id := range structCold {
		seen[id] = true
		if coldSince[id] == nil {
			ops = append(ops, stampOp{ID: id, Set: true, Round: roundNo})
		}
	}
	// Borra las marcas de los nodos marcados que ya no están fríos (revividos/calientes).
	for id, cs := range coldSince {
		if cs != nil && !seen[id] {
			ops = append(ops, stampOp{ID: id, Set: false})
		}
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].ID < ops[j].ID })
	return ops
}

// eligibleCold reduce structuralCold a los nodos que llevan fríos de forma continua ≥R rondas
// (§2.3 / §3②). Un nodo sin marca, o que aún no ha cumplido R rondas, se mantiene un poco más en la
// región caliente (preferencia por lo conservador).
func (g *coldGraph) eligibleCold(structCold map[int64]bool, coldSince map[int64]*int64, roundNo int64, p coldParams) map[int64]bool {
	out := map[int64]bool{}
	for id := range structCold {
		if cs := coldSince[id]; cs != nil && roundNo-*cs >= int64(p.R) {
			out[id] = true
		}
	}
	return out
}

// block es un grupo de nodos fríos que se pliegan en un digest, más los nodos padre externos que los
// anclan (§3.1 «los padres son anclas, no miembros»): las anclas se entregan al compresor como
// contexto, pero nunca se vuelven miembros ni reciben una arista covers.
type block struct {
	Members []int64 // ordenados; los nodos que cubre este digest
	Anchors []int64 // ordenados; padres externos (no miembros), solo contexto
}

// group divide `set` en bloques plegables (§3 + §3.1). Dos pasadas de union-find:
//
//	regla ①  conecta los nodos fríos unidos por una arista de exploración real (§3);
//	regla ②  conecta los nodos sueltos RESTANTES que comparten un padre directo común
//	         (§3.1: rescata el abanico «hub caliente + hojas muertas planas»), sin
//	         alterar ningún bloque de ≥2 ya formado.
//
// Solo sobreviven los componentes de tamaño ≥K (§3① omite los nodos sueltos degenerados).
func (g *coldGraph) group(set map[int64]bool, p coldParams) []block {
	uf := newUnionFind(set)
	// regla ①: aristas reales frío↔frío.
	for from := range set {
		for _, to := range g.children[from] {
			if set[to] {
				uf.union(from, to)
			}
		}
	}
	// regla ②: nodos sueltos restantes que comparten un padre común.
	comps := uf.components()
	byParent := map[int64][]int64{}
	for _, ids := range comps {
		if len(ids) != 1 {
			continue // rescata solo nodos sueltos; nunca reorganiza bloques de ≥2
		}
		s := ids[0]
		for _, par := range g.parents[s] {
			if g.nodes[par].Kind == db.KindDigest { // el ancla debe ser un nodo real, no un digest
				continue
			}
			byParent[par] = append(byParent[par], s)
		}
	}
	for _, sibs := range byParent {
		if len(sibs) < 2 {
			continue // un único hijo frío bajo un padre sigue siendo un verdadero nodo suelto (§3①)
		}
		for i := 1; i < len(sibs); i++ {
			uf.union(sibs[0], sibs[i])
		}
	}
	// Emite los componentes que sobreviven como bloques, cada uno con sus anclas de padres externos.
	comps = uf.components()
	var blocks []block
	for _, ids := range comps {
		if len(ids) < p.K {
			continue
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		memberSet := make(map[int64]bool, len(ids))
		for _, m := range ids {
			memberSet[m] = true
		}
		anchorSet := map[int64]bool{}
		for _, m := range ids {
			for _, par := range g.parents[m] {
				if memberSet[par] {
					continue
				}
				pn, ok := g.nodes[par]
				if !ok || pn.Kind == db.KindDigest {
					continue
				}
				anchorSet[par] = true
			}
		}
		anchors := make([]int64, 0, len(anchorSet))
		for a := range anchorSet {
			anchors = append(anchors, a)
		}
		sort.Slice(anchors, func(i, j int) bool { return anchors[i] < anchors[j] })
		blocks = append(blocks, block{Members: ids, Anchors: anchors})
	}
	// Orden determinista: por el id de miembro más pequeño.
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].Members[0] < blocks[j].Members[0] })
	return blocks
}

// blockSignature es la clave de detección de cambios (§5.3): un hash sobre los id ordenados de los
// miembros + la content_version de cada uno, más los id y versiones de las anclas (para que un cambio
// en el resumen o estado de un ancla también invalide el cuerpo en caché). Una recompactación cuyo
// bloque coincide con la firma de un digest activo existente reutiliza el cuerpo guardado y omite por
// completo el LLM.
func blockSignature(b block, contentVer map[int64]int) string {
	h := sha256.New()
	for _, m := range b.Members {
		fmt.Fprintf(h, "m:%d:%d;", m, contentVer[m])
	}
	for _, a := range b.Anchors {
		fmt.Fprintf(h, "a:%d:%d;", a, contentVer[a])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// --- union-find ---

type unionFind struct{ parent map[int64]int64 }

func newUnionFind(set map[int64]bool) *unionFind {
	uf := &unionFind{parent: make(map[int64]int64, len(set))}
	for id := range set {
		uf.parent[id] = id
	}
	return uf
}

func (u *unionFind) find(x int64) int64 {
	for u.parent[x] != x {
		u.parent[x] = u.parent[u.parent[x]]
		x = u.parent[x]
	}
	return x
}

func (u *unionFind) union(a, b int64) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[ra] = rb
	}
}

func (u *unionFind) components() map[int64][]int64 {
	out := map[int64][]int64{}
	for id := range u.parent {
		r := u.find(id)
		out[r] = append(out[r], id)
	}
	return out
}
