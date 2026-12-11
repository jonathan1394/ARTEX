package agent

// cold-digest §4/§5/§7: el Compactor conecta los algoritmos puros (coldgraph.go)
// con el store (db/digest.go) y el LLM. Funciona en dos modos:
//
//	maintain — barato, síncrono, una vez por ronda del planner: incrementa round_no,
//	           recalcula caliente/frío y pone o quita cold_since_round (§2.3). Es la
//	           contabilidad que el planner hace de todos modos; nunca llama al LLM.
//	minor/major — en segundo plano, fuera de la ruta crítica del planner (§7): agrupa
//	           los nodos fríos y comprime con el LLM cada bloque de ≥2 en un resumen.
//	           minor solo pliega el conjunto frío aún no cubierto (agregado por
//	           niveles); major vuelve a derivar toda la agrupación desde el origen y
//	           fusiona fragmentos (§5.1/§5.2), reutilizando los cuerpos cuya firma
//	           no cambió (§5.3).
//
// Concurrencia: una sola compactación por tarea a la vez (mutex), ≥cooldown entre
// ejecuciones, y una nueva comprobación de vigencia al confirmar que descarta a todo
// miembro que haya revivido mientras se generaba el cuerpo, para que un resumen
// nunca cubra un nodo caliente.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

// Compactor realiza en segundo plano la compactación de nodos fríos de muchas exploraciones.
type Compactor struct {
	prov     llm.Provider
	model    string
	params   coldParams
	n, m     int           // umbrales de minor / major (§7 N=20, M=8)
	cooldown time.Duration // intervalo mínimo entre compactaciones por tarea (§7 60s)
	maxDur   time.Duration // tope estricto de una compactación en segundo plano

	mu      sync.Mutex
	running map[int64]bool
	lastRun map[int64]time.Time
}

// NewCompactor construye un compactador. prov/model se usan para la llamada al LLM
// que genera el cuerpo de §4 (el mismo modelo con el que corre el agente, según §4).
// Un Compactor nil es un no-op seguro.
func NewCompactor(prov llm.Provider, model string) *Compactor {
	return &Compactor{
		prov:     prov,
		model:    model,
		params:   defaultColdParams(),
		n:        20,
		m:        8,
		cooldown: 60 * time.Second,
		maxDur:   5 * time.Minute,
		running:  map[int64]bool{},
		lastRun:  map[int64]time.Time{},
	}
}

// OnPlannerRound es la única entrada que el planner llama en cada activación. Incrementa
// la ronda, mantiene de forma síncrona las marcas de frío y luego (si se alcanza un umbral
// y no hay una compactación en curso ni en enfriamiento) lanza una compactación en segundo
// plano que sobrevive a esta ronda del planner.
func (c *Compactor) OnPlannerRound(ctx context.Context, ts *db.ExplorationStore) {
	if c == nil || c.prov == nil || ts == nil {
		return
	}
	round, uncompressed, activeDigests, err := c.maintain(ts)
	if err != nil {
		log.Printf("[compaction] maintain exp=%d: %v", ts.ID(), err)
		return
	}
	needMinor := uncompressed >= c.n
	needMajor := activeDigests >= c.m
	if !needMinor && !needMajor {
		return
	}
	if !c.tryStart(ts.ID()) {
		return // ya en ejecución o dentro del cooldown — el estado derivado es de consistencia eventual; se comprime en la próxima ronda
	}
	go func() {
		defer c.finish(ts.ID())
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.maxDur)
		defer cancel()
		// La compresión es una llamada directa al proveedor (compress llama a prov.Complete) y no
		// pasa por el bucle de sesión de agentcore, así que ctx no lleva session id; los gateways
		// que hacen caché de prompts o enrutamiento persistente según el encabezado session-id
		// (opencode zen responde 400 directo si falta x-opencode-session) no recibirían ese
		// encabezado. Aquí se agrega un id estable por exploración: todas las solicitudes de
		// compresión de una misma exploración lo comparten, con lo que se envía el encabezado y
		// además llmrec puede atribuir los tokens de esta llamada a esa exploración (antes no se
		// registraban).
		bg = transcript.WithSessionID(bg, fmt.Sprintf("exp%d-compactor", ts.ID()))
		if needMajor {
			c.major(bg, ts)
		} else {
			c.minor(bg, ts)
		}
	}()
	_ = round
}

// maintain incrementa round_no, recalcula caliente/frío en todo el grafo y aplica las
// operaciones que ponen o quitan cold_since_round (§2.3). Devuelve la ronda nueva y los
// conteos que activan el disparador: cuántos nodos fríos elegibles aún no están cubiertos
// (minor) y cuántos resúmenes activos existen (major).
func (c *Compactor) maintain(ts *db.ExplorationStore) (round int64, uncompressed, activeDigests int, err error) {
	round, err = ts.BumpRound()
	if err != nil {
		return
	}
	g, _, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	hot := g.hotSet()
	structCold := g.structuralCold(hot)
	ops := computeStampOps(structCold, stamps, round)
	if err = ts.ApplyStampOps(toDBStampOps(ops)); err != nil {
		return
	}
	applyStampsInPlace(stamps, ops)
	elig := g.eligibleCold(structCold, stamps, round, c.params)
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed++
		}
	}
	ad, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	activeDigests = len(ad)
	return
}

// minor pliega el conjunto de fríos elegibles aún no cubiertos en nuevos segmentos de
// resumen (agregado por niveles, §5). Los resúmenes existentes no se tocan.
func (c *Compactor) minor(ctx context.Context, ts *db.ExplorationStore) {
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	g, nodeByID, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	uncompressed := map[int64]bool{}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed[id] = true
		}
	}
	blocks := g.group(uncompressed, c.params)
	if len(blocks) == 0 {
		return // este lote no tiene ningún bloque de ≥2 conectados o con padre común — nada que plegar (§7)
	}
	for _, b := range blocks {
		c.foldBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, nil))
	}
	// Un minor puede haber llevado el número de segmentos por encima de M → fusiona en la misma ejecución.
	if ad, e := ts.ActiveDigests(); e == nil && len(ad) >= c.m {
		c.major(ctx, ts)
	}
}

// major vuelve a derivar toda la agrupación desde el origen sobre TODOS los nodos fríos
// elegibles (§5.1, recompresión desde el origen) y luego la concilia por firma con los
// resúmenes activos: los bloques sin cambios conservan su resumen (sin LLM), los resúmenes
// obsoletos se reemplazan y los bloques nuevos o modificados se comprimen de nuevo. Aquí se
// fusionan los fragmentos por niveles de una misma dirección y se unifican los bloques que
// «se conectaron después» (§5.2).
func (c *Compactor) major(ctx context.Context, ts *db.ExplorationStore) {
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	g, nodeByID, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	active, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	blocks := g.group(elig, c.params)

	bySig := map[string]*db.Node{}
	for _, d := range active {
		sig, _ := digestSigGen(d)
		bySig[sig] = d
	}
	desired := map[string]bool{}
	var toCreate []block
	for _, b := range blocks {
		sig := blockSignature(b, cvers)
		desired[sig] = true
		if _, ok := bySig[sig]; ok {
			continue // sin cambios → reutiliza el resumen existente y omite el LLM (§5.3)
		}
		toCreate = append(toCreate, b)
	}
	// Reemplaza PRIMERO los resúmenes obsoletos (elimina de forma atómica sus aristas covers)
	// para que un miembro nunca quede cubierto a la vez por un resumen viejo y uno nuevo
	// (§5.1, un miembro, un resumen).
	var stale []int64
	for _, d := range active {
		sig, _ := digestSigGen(d)
		if !desired[sig] {
			stale = append(stale, d.ID)
		}
	}
	if err := ts.SupersedeDigests(stale); err != nil {
		log.Printf("[compaction] supersede exp=%d: %v", ts.ID(), err)
	}
	for _, b := range toCreate {
		c.foldBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, active))
	}
}

// foldBlock comprime un bloque y escribe su resumen, con una nueva comprobación de vigencia
// al confirmar (§ concurrencia): entre la agrupación y la escritura el grafo puede haber
// cambiado, así que todo miembro que se haya vuelto caliente (revivido) sale del conjunto
// covers. Si el bloque se reduce por debajo de K, se omite.
func (c *Compactor) foldBlock(ctx context.Context, ts *db.ExplorationStore, g *coldGraph, b block, nodeByID map[int64]*db.Node, cvers map[int64]int, generation int) {
	body, err := c.compress(ctx, g, b, nodeByID)
	if err != nil {
		log.Printf("[compaction] compress exp=%d block=%v: %v", ts.ID(), b.Members, err)
		return
	}
	// Vuelve a leer el estado actual y descarta a todo miembro que revivió mientras comprimíamos.
	fresh, _, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	freshHot := fresh.hotSet()
	members := make([]int64, 0, len(b.Members))
	for _, mID := range b.Members {
		if !freshHot[mID] {
			members = append(members, mID)
		}
	}
	if len(members) < c.params.K {
		return // el bloque revivió mientras trabajábamos: deja esos nodos calientes, no los pliegues
	}
	final := block{Members: members, Anchors: b.Anchors}
	payload := digestPayload(body, final, nodeByID, generation, blockSignature(final, cvers))
	if _, err := ts.AddDigest(payload, members); err != nil {
		log.Printf("[compaction] add digest exp=%d: %v", ts.ID(), err)
	}
}

// generationFor calcula la generación de recompresión de un resumen (§1): 1 para un
// plegado nuevo; para una fusión major, max(generation) entre los resúmenes activos que
// se superponen con los miembros de este bloque, +1.
func (c *Compactor) generationFor(b block, active []*db.Node) int {
	if len(active) == 0 {
		return 1
	}
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	best := 0
	for _, d := range active {
		_, gen := digestSigGen(d)
		for _, m := range digestMemberIDs(d) {
			if memberSet[m] {
				if gen > best {
					best = gen
				}
				break
			}
		}
	}
	return best + 1
}

// tryStart adquiere el lock de compactación por tarea, respetando el cooldown.
func (c *Compactor) tryStart(expID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[expID] {
		return false
	}
	if t, ok := c.lastRun[expID]; ok && time.Since(t) < c.cooldown {
		return false
	}
	c.running[expID] = true
	return true
}

func (c *Compactor) finish(expID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running[expID] = false
	c.lastRun[expID] = time.Now()
}

// --- auxiliares: db ↔ coldgraph ---

// loadColdGraph lee los nodos y aristas de la exploración y construye la vista del grafo
// frío más un índice id→nodo (para summaries/payload durante la compresión).
func loadColdGraph(ts *db.ExplorationStore) (*coldGraph, map[int64]*db.Node, error) {
	// La compactación debe ver el grafo COMPLETO, no los topes de filas por defecto: pasa un
	// límite muy alto para que la cláusula LIMIT sea en la práctica ilimitada con tamaños
	// reales de tarea.
	const allRows = 1 << 30
	nodes, err := ts.Nodes(allRows)
	if err != nil {
		return nil, nil, err
	}
	edges, err := ts.Edges(allRows)
	if err != nil {
		return nil, nil, err
	}
	cgNodes := make([]cgNode, 0, len(nodes))
	byID := make(map[int64]*db.Node, len(nodes))
	for _, n := range nodes {
		cgNodes = append(cgNodes, cgNode{ID: n.ID, Kind: n.Kind, State: n.State})
		byID[n.ID] = n
	}
	cgEdges := make([]cgEdge, 0, len(edges))
	for _, e := range edges {
		cgEdges = append(cgEdges, cgEdge{From: e.From, Rel: e.Rel, To: e.To})
	}
	return newColdGraph(cgNodes, cgEdges), byID, nil
}

func toDBStampOps(ops []stampOp) []db.StampOp {
	out := make([]db.StampOp, len(ops))
	for i, o := range ops {
		out[i] = db.StampOp{ID: o.ID, Set: o.Set, Round: o.Round}
	}
	return out
}

// applyStampsInPlace incorpora las operaciones recién aplicadas al mapa de marcas en memoria
// para poder calcular la elegibilidad de inmediato, sin volver a leer.
func applyStampsInPlace(stamps map[int64]*int64, ops []stampOp) {
	for _, o := range ops {
		if o.Set {
			r := o.Round
			stamps[o.ID] = &r
		} else {
			stamps[o.ID] = nil
		}
	}
}

// --- auxiliares: payload del resumen ---

// digestPayload construye el payload del nodo de resumen (cold-digest §1): el cuerpo, los
// ids de los miembros separados por tipo (caché de restauración; la fuente de verdad son las
// aristas covers), los ids de las anclas, la generación y la firma para detectar cambios.
func digestPayload(body string, b block, nodeByID map[int64]*db.Node, generation int, signature string) map[string]any {
	var facts, intents []int64
	for _, m := range b.Members {
		if n := nodeByID[m]; n != nil && n.Kind == db.KindIntent {
			intents = append(intents, m)
		} else {
			facts = append(facts, m)
		}
	}
	return map[string]any{
		"body":       body,
		"member_ids": map[string]any{"facts": facts, "intents": intents},
		"anchor_ids": b.Anchors,
		"generation": generation,
		"signature":  signature,
	}
}

func digestSigGen(n *db.Node) (string, int) {
	var p struct {
		Signature  string `json:"signature"`
		Generation int    `json:"generation"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return p.Signature, p.Generation
}

func digestMemberIDs(n *db.Node) []int64 {
	var p struct {
		MemberIDs struct {
			Facts   []int64 `json:"facts"`
			Intents []int64 `json:"intents"`
		} `json:"member_ids"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return append(append([]int64{}, p.MemberIDs.Facts...), p.MemberIDs.Intents...)
}

// --- auxiliares: entrada de compresión + LLM (§4) ---

func nodeSummary(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok {
			return s
		}
		if t, ok := p["text"].(string); ok {
			return t
		}
	}
	return ""
}

func nodeConfidence(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if c, ok := p["confidence"].(string); ok {
			return c
		}
	}
	return ""
}

// buildCompressionInput genera el texto del subgrafo conectado para el prompt de §4: los
// nodos miembro (summary + id + tipo + estado + confidence), las aristas internas de linaje
// entre miembros y, en un grupo con padre común de §3.1, los padres ancla como contexto
// ("padre común #p"), que NO son miembros.
func buildCompressionInput(g *coldGraph, b block, nodeByID map[int64]*db.Node) string {
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	var sb strings.Builder
	sb.WriteString("[Nodos miembros (los que hay que condensar)]:\n")
	for _, m := range b.Members {
		n := nodeByID[m]
		kind := "fact"
		if n != nil && n.Kind == db.KindIntent {
			kind = "intent"
		}
		state := ""
		if n != nil {
			state = n.State
		}
		line := fmt.Sprintf("- #%d [%s/%s] %s", m, kind, state, nodeSummary(n))
		if conf := nodeConfidence(n); conf != "" {
			line += fmt.Sprintf(" (confidence=%s)", conf)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	// aristas internas entre miembros
	var edgeLines []string
	for _, m := range b.Members {
		for _, to := range g.children[m] {
			if memberSet[to] {
				edgeLines = append(edgeLines, fmt.Sprintf("- #%d produce/deriva→ #%d", m, to))
			}
		}
	}
	if len(edgeLines) > 0 {
		sb.WriteString("\n[Relaciones de linaje entre los miembros (padre→hijo)]:\n")
		sort.Strings(edgeLines)
		sb.WriteString(strings.Join(edgeLines, "\n"))
		sb.WriteByte('\n')
	}
	if len(b.Anchors) > 0 {
		sb.WriteString("\n[Padre común / ancla de contexto (no es un miembro; solo sirve para entender de qué intención salieron estos resultados)]:\n")
		for _, a := range b.Anchors {
			n := nodeByID[a]
			state := ""
			if n != nil {
				state = n.State
			}
			fmt.Fprintf(&sb, "- #%d [%s] %s\n", a, state, nodeSummary(n))
		}
	}
	return sb.String()
}

// compress ejecuta la llamada al LLM que genera el cuerpo de §4 para un bloque. Usa el mismo
// modelo con el que corre el agente; thinking desactivado (es un paso de puro resumen).
func (c *Compactor) compress(ctx context.Context, g *coldGraph, b block, nodeByID map[int64]*db.Node) (string, error) {
	req := llm.CompletionRequest{
		System:    []string{compressionSystemPrompt},
		Messages:  []llm.Message{llm.UserText(buildCompressionInput(g, b, nodeByID))},
		MaxTokens: 1500,
		Thinking:  "disabled",
	}
	msg, _, _, err := c.prov.Complete(ctx, req)
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(msg.Text())
	if body == "" {
		return "", fmt.Errorf("empty body from model")
	}
	return body, nil
}

// compressionSystemPrompt es el prompt del cuerpo de §4.
const compressionSystemPrompt = `Estás condensando un grupo de nodos de exploración [relacionados entre sí] en una conclusión integrada (body), para que el planificador capte rápidamente "qué se averiguó ya en esta zona".

La entrada es un subgrafo conexo:
- Nodos: cada uno es el summary (una frase) de una intención o un hecho, con id, tipo (intent/fact), state y confidence (si existe).
- Relaciones: aristas de linaje entre nodos (A deriva de B / A produjo B), que indican cómo se encadenan.
- Si no hay aristas directas entre los nodos pero todos provienen de la misma intención de origen (se indicará aparte como "padre común #p"), intégralos según "qué averiguó esta intención (#p)"; el padre común es solo un ancla de contexto, no un miembro que haya que condensar.

Con eso, escribe un body:
1. Integra, no enumeres: sigue las relaciones y enlaza causas y efectos (qué hecho originó qué intención, qué intención produjo qué conclusión) para contar "qué se concluyó al explorar esta zona"; no copies cada summary.
2. Conserva las diferencias: expón por separado las conclusiones distintas, sin mezclarlas en una frase vaga.
3. Conserva la solidez de la evidencia: en las conclusiones con confidence indica observed / inferred; en las negativas o dudosas con inferred aclara que son solo una inferencia que puede revisarse, no las escribas como definitivas.
4. Incluye los id: tras cada conclusión indica los id de los nodos de origen (p. ej., "… (#12, #28)") para que el planificador pueda volver a ellos.
5. Afirma solo lo que está en la entrada: no inventes ni agregues juicios que no aparezcan.
6. La extensión depende del contenido: corta si hay pocas conclusiones, suficiente si hay muchas y distintas, pero siempre bastante más breve que la suma de todos los summary de entrada.

Responde en español y devuelve únicamente el texto del body.`
