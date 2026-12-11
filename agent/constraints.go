package agent

import (
	"strings"

	"github.com/Autumn-27/artex/db"
)

// constraintBlock genera las restricciones de operación de esta tarea (task_constraints) como
// un bloque de alta prioridad que se agrega al prompt de sistema del planner/worker. allow/deny
// van agrupados; devuelve una cadena vacía cuando no hay restricciones (o ts es nil). La
// redacción las pone a propósito POR ENCIMA de las heurísticas de exploración/expansión, para
// que un límite declarado gane el tira y afloja contra «perseguir otra superficie de entrada».
func constraintBlock(ts *db.ExplorationStore) string {
	if ts == nil {
		return ""
	}
	rows, err := ts.ListConstraints()
	if err != nil || len(rows) == 0 {
		return ""
	}
	var allow, deny []string
	for _, c := range rows {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		if c.Kind == "allow" {
			allow = append(allow, "- "+text)
		} else {
			deny = append(deny, "- "+text)
		}
	}
	if len(allow) == 0 && len(deny) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Restricciones de operación (prioridad máxima, por encima de cualquier heurística de exploración o ampliación de superficie que aparezca más abajo; antes de generar cada intención y de ejecutar cada acción debes comprobar si las incumple y, si es así, no hacerla)]: ")
	if len(allow) > 0 {
		b.WriteString("\nOperaciones permitidas:\n")
		b.WriteString(strings.Join(allow, "\n"))
	}
	if len(deny) > 0 {
		b.WriteString("\nOperaciones prohibidas:\n")
		b.WriteString(strings.Join(deny, "\n"))
	}
	b.WriteString("\n(Descubrir un objetivo, puerto o host nuevo fuera de las restricciones no equivale a tener autorización: salvo que esté dentro de lo permitido arriba, regístralo como un hecho out-of-scope y omítelo; no derives intenciones ni ejecutes acciones sobre él.)")
	return b.String()
}
