package server

import (
	"context"
	"encoding/json"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func names(tools []actool.CoreTool) map[string]actool.CoreTool {
	m := map[string]actool.CoreTool{}
	for _, t := range tools {
		m[t.Name()] = t
	}
	return m
}

// TestWireTools verifica de extremo a extremo contra el PG de desarrollo: wireTools genera el
// catálogo, ToolResolve conserva record_fact para worker pero lo quita para planner (no está
// vinculado), y una descripción editada + un valor predeterminado inyectado llegan hasta el final.
func TestWireTools(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		t.Skipf("no database config (%v) — skipping", err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer pg.Close()

	wireTools(pg, nil) // domainReg nil: la prueba solo cubre el filtrado/decorado, no la inyección
	t.Cleanup(func() { agent.ToolResolve = nil })
	// Evita el decorado de Bash por la shell interactiva: si el agente worker tiene
	// interactive_shell=true en la base de datos, ToolResolve agregaría una nota a la
	// descripción de Bash. Se desactiva en esta prueba para que la comprobación de que pasa
	// sin decorar se cumpla sea cual sea el estado de la base de datos.
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")

	// La carga inicial llenó el catálogo.
	rf, err := pg.GetTool("record_fact")
	if err != nil || rf == nil {
		t.Fatalf("record_fact not seeded: %v", err)
	}

	// Arma una base como lo hace el worker: sus herramientas de dominio + las predeterminadas, resueltas para
	// "worker" y luego para "planner".
	ts := agent.NewToolSet(nil, "")
	base := append(ts.WorkerTools(), actool.DefaultTools()...)
	ctx := context.Background()

	worker := names(agent.ToolResolve(ctx, "worker", base))
	if _, ok := worker["record_fact"]; !ok {
		t.Error("worker lost record_fact")
	}
	// Las herramientas genéricas del SDK no se cargan en el catálogo → ToolResolve las deja pasar sin cambios
	// (mismo objeto, descripción original, sin decorar). Ninguna limpieza de arranque toca las filas
	// ajenas al catálogo, así que las futuras herramientas personalizadas del usuario también sobreviven.
	if bash, ok := worker["Bash"]; !ok {
		t.Error("worker lost Bash (should pass through)")
	} else if bash.Description() != actool.NewBash().Description() {
		t.Error("Bash should pass through undecorated, but description changed")
	}
	// planner no está vinculado a record_fact → al resolver una base que lo contiene, se quita.
	planner := names(agent.ToolResolve(ctx, "planner", base))
	if _, ok := planner["record_fact"]; ok {
		t.Error("planner should not get record_fact (not bound)")
	}

	// Edita la descripción + agrega un valor predeterminado a un parámetro escalar y confirma que la
	// herramienta resuelta del worker refleja ambos. Al limpiar se restaura el valor del código.
	t.Cleanup(func() { _ = pg.UpsertToolForce(rf.Key, rf.Description, rf.Schema, mustJSON(rf.Agents)) })
	var schema map[string]any
	_ = json.Unmarshal(rf.Schema, &schema)
	if props, ok := schema["properties"].(map[string]any); ok {
		if conf, ok := props["confidence"].(map[string]any); ok {
			conf["default"] = "inferred"
		}
	}
	edited := mustJSON(schema)
	if err := pg.UpdateTool(rf.Key, "EDITED DESC", edited, mustJSON([]string{"worker"}), true); err != nil {
		t.Fatal(err)
	}

	worker2 := names(agent.ToolResolve(ctx, "worker", base))
	got := worker2["record_fact"]
	if got == nil {
		t.Fatal("record_fact missing after edit")
	}
	if got.Description() != "EDITED DESC" {
		t.Errorf("description = %q, want EDITED DESC", got.Description())
	}
	// Inyección de valores predeterminados: al omitir confidence → la entrada del manejador debe llevar el valor predeterminado.
	// No podemos ejecutar el manejador real (almacén nil), pero InputSchema debe mostrar ese valor.
	sc := got.InputSchema()
	props := sc["properties"].(map[string]any)
	conf := props["confidence"].(map[string]any)
	if conf["default"] != "inferred" {
		t.Errorf("confidence.default = %v, want inferred", conf["default"])
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
