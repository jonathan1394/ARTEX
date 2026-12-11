package server

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// Detección y continuación de los turnos vacíos (solo razonamiento, sin texto ni herramientas); consulta steerHooks.Stop.

func assistantThinking(text string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: text, Signature: "sig"},
	}}
}

func TestIsThinkingOnlyTurn(t *testing.T) {
	toolUse := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: "primero escaneo los puertos"},
		{Type: llm.BlockToolUse, ID: "t1", Name: "run_nuclei"},
	}}
	cases := []struct {
		name string
		msgs []llm.Message
		want bool
	}{
		{"solo razonamiento", []llm.Message{llm.UserText("empieza"), assistantThinking("a ver")}, true},
		{"razonamiento+herramienta", []llm.Message{llm.UserText("empieza"), toolUse}, false},
		{"razonamiento+texto", []llm.Message{assistantThinking("a ver"), {
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "x"}, llm.TextBlock("conclusión")},
		}}, false},
		{"texto solo con espacios en blanco", []llm.Message{{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "x"}, llm.TextBlock("  \n ")},
		}}, true},
		{"turno de assistant totalmente vacío", []llm.Message{{Role: llm.RoleAssistant}}, true},
		// El resultado de la herramienta tiene el rol user: la comprobación debe retroceder hasta el assistant anterior, en vez de equivocarse con el mensaje más cercano.
		{"el último es un resultado de herramienta", []llm.Message{toolUse, {
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: "t1"}},
		}}, false},
		{"sin mensajes de assistant", []llm.Message{llm.UserText("empieza")}, false},
		{"historial vacío", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isThinkingOnlyTurn(c.msgs); got != c.want {
				t.Fatalf("isThinkingOnlyTurn = %v, want %v", got, c.want)
			}
		})
	}
}

// fakeHooks es un HookRunner interno programable, para verificar que steerHooks respeta las decisiones de inner.
type fakeHooks struct {
	prevent  bool
	blocking []string
	msg      string
}

func (f fakeHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}
func (f fakeHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}
func (f fakeHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	return f.prevent, f.blocking, f.msg
}

func TestSteerHooksStopNudgesEmptyTurn(t *testing.T) {
	empty := []llm.Message{assistantThinking("primero debería enumerar los subdominios")}

	t.Run("el turno vacío inyecta la orden de continuar", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges, label: "worker-1 · #1"}
		prevent, blocking, _ := h.Stop(context.Background(), empty)
		if prevent {
			t.Fatal("un turno vacío no debería provocar una detención forzada")
		}
		if len(blocking) != 1 || blocking[0] != emptyTurnNudge {
			t.Fatalf("blocking = %v, want [emptyTurnNudge]", blocking)
		}
	})

	t.Run("no interviene si hay texto o herramientas", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		normal := []llm.Message{{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{llm.TextBlock("Escaneo terminado, no se encontraron puertos abiertos")},
		}}
		if _, blocking, _ := h.Stop(context.Background(), normal); blocking != nil {
			t.Fatalf("un cierre normal se tomó por turno vacío: %v", blocking)
		}
		if n := h.nudges.Load(); n != 0 {
			t.Fatalf("si no interviene no debería contar, got %d", n)
		}
	})

	t.Run("al llegar al límite permite el cierre", func(t *testing.T) {
		const limit = 5 // el usuario puso en 5 el «Reintento por respuesta vacía»
		h := steerHooks{nudges: &atomic.Int64{}, limit: limit}
		for i := 1; i <= limit; i++ {
			if _, blocking, _ := h.Stop(context.Background(), empty); len(blocking) != 1 {
				t.Fatalf("la vez %d debería seguir dentro de la cuota, blocking = %v", i, blocking)
			}
		}
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("sigue inyectando tras superar el límite: %v", blocking)
		}
	})

	// «Reintento por respuesta vacía» en -1 = desactiva esta capa; emptyTurnNudgeLimit lo interpreta como 0.
	t.Run("no interviene si la configuración lo desactiva", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: 0}
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("está desactivado y sigue inyectando: %v", blocking)
		}
	})

	t.Run("no se suma si inner decide la detención forzada", func(t *testing.T) {
		h := steerHooks{inner: fakeHooks{prevent: true, msg: "guard rechaza el cierre"}, nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		prevent, blocking, msg := h.Stop(context.Background(), empty)
		if !prevent || msg != "guard rechaza el cierre" || blocking != nil {
			t.Fatalf("se alteró la detención forzada de inner: prevent=%v blocking=%v msg=%q", prevent, blocking, msg)
		}
		if n := h.nudges.Load(); n != 0 {
			t.Fatalf("al ceder el paso a inner no debería consumir cuota, got %d", n)
		}
	})

	t.Run("no se suma si inner ya pide continuar", func(t *testing.T) {
		h := steerHooks{inner: fakeHooks{blocking: []string{"motivo de guard para continuar"}}, nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		_, blocking, _ := h.Stop(context.Background(), empty)
		if len(blocking) != 1 || blocking[0] != "motivo de guard para continuar" {
			t.Fatalf("se alteró el mensaje de continuación de inner: %v", blocking)
		}
	})

	t.Run("sin contador, el comportamiento no cambia", func(t *testing.T) {
		h := steerHooks{limit: defaultEmptyTurnNudges} // p. ej., si otro punto de llamada futuro olvida pasar nudges
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("sin contador no debería inyectar: %v", blocking)
		}
	})
}
