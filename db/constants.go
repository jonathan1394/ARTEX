package db

// Tipos de nodos de exploración (exploration_nodes.kind).
const (
	KindBegin   = "begin"   // OBSOLETO: raíz de tarea antigua; las tareas nuevas crean en su lugar un hecho de origen (KindFact + StateOrigin)
	KindGoal    = "goal"    // un objetivo de la tarea
	KindIntent  = "intent"  // una dirección de exploración (generada por el planner)
	KindFact    = "fact"    // el resultado/conclusión de la exploración de un worker (incl. resultados negativos), vinculado a su intención
	KindFinding = "finding" // una vulnerabilidad confirmada (report_finding), distinta de un hecho
	KindHint    = "hint"
	KindDigest  = "digest" // un plegado comprimido de intenciones/hechos fríos (cold-digest-spec §1); sin pérdida: los miembros se conservan y se pueden restaurar por id
)

// Estados de los nodos de resumen (kind='digest'). Un resumen está 'active' mientras se muestra en
// graph_overview; la compactación mayor retira un segmento ya fusionado y lo pasa a 'superseded' (sus
// aristas covers se redirigen al resumen nuevo): cold-digest-spec §5.1.
const (
	StateDigestActive     = "active"
	StateDigestSuperseded = "superseded"
)

// StateOrigin marca el hecho raíz de la tarea (KindFact) creado junto con ella: el origen del grafo de
// exploración. Todas las intenciones se remontan a él, de modo que la regla «una intención debe
// conectarse con un hecho» se cumple de manera uniforme desde la primera intención. Los hechos
// producidos por los workers usan el estado 'confirmed', así que nunca hay colisión.
const StateOrigin = "origin"

// StateIntentDeleted marca una intención que el usuario borró lógicamente (soft delete): sale de la
// frontera y de graph_overview como los demás estados terminales, pero conserva su nodo y todo su
// linaje. El motivo del borrado está en exploration_nodes.delete_reason.
const StateIntentDeleted = "deleted"

// Relaciones de las aristas de exploración (exploration_edges.rel).
const (
	RelSpawns      = "spawns"
	RelDerivedFrom = "derived_from"
	RelYields      = "yields"
	RelProves      = "proves"
	RelCovers      = "covers" // digest --covers--> miembro (cold-digest-spec §1); fuente de verdad de «qué resumen pliega el nodo X»
)
