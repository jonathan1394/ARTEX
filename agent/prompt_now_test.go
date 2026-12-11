package agent

import (
	"strings"
	"testing"
	"time"
)

// TestChatNowVarRenders verifica la variable universal de ejecución {{.Now}}: un prompt de agente
// personalizado (chat) que la referencia renderiza la hora actual del servidor en cada turno, en lugar
// de fallar al ejecutar la plantilla y recurrir a DefaultAssistantPrompt.
func TestChatNowVarRenders(t *testing.T) {
	prev := PromptOverride
	defer func() { PromptOverride = prev }()

	PromptOverride = func(key string) (string, bool) {
		if key == "tec_benchmark" {
			return "Hora actual: {{.Now}}", true
		}
		return "", false
	}

	out := chatSystem("tec_benchmark", "/app/data", "/tmp/x")
	if !strings.Contains(out, "Hora actual: ") {
		t.Fatalf("custom prompt body missing, likely fell back to default: %q", out)
	}
	year := time.Now().Format("2006")
	if !strings.Contains(out, year) {
		t.Fatalf("{{.Now}} did not render the live time (want year %s): %q", year, out)
	}
}

// TestChatDataDirVarRenders verifica la variable universal de ejecución {{.DataDir}}: un prompt
// personalizado que la referencia renderiza la raíz de datos del servidor (s.m.dir), en lugar de fallar
// al ejecutar la plantilla y recurrir a DefaultAssistantPrompt.
func TestChatDataDirVarRenders(t *testing.T) {
	prev := PromptOverride
	defer func() { PromptOverride = prev }()

	PromptOverride = func(key string) (string, bool) {
		return "Directorio raíz de datos: {{.DataDir}}", true
	}

	out := chatSystem("tec_benchmark", "/app/data", "/tmp/x")
	if !strings.Contains(out, "Directorio raíz de datos: /app/data") {
		t.Fatalf("{{.DataDir}} did not render the data root: %q", out)
	}
}

// TestChatUnknownVarFallsBack verifica que una {{.X}} fuera del catálogo siga degradándose de forma
// segura al prompt predeterminado del asistente (nunca un prompt renderizado a medias).
func TestChatUnknownVarFallsBack(t *testing.T) {
	prev := PromptOverride
	defer func() { PromptOverride = prev }()

	PromptOverride = func(key string) (string, bool) {
		return "Referencia a una variable inexistente: {{.Bogus}}", true
	}

	out := chatSystem("whatever", "/app/data", "/tmp/x")
	if strings.Contains(out, "Referencia a una variable inexistente") {
		t.Fatalf("broken template should have fallen back, got custom body: %q", out)
	}
	if !strings.Contains(out, DefaultAssistantPrompt) {
		t.Fatalf("expected fallback to DefaultAssistantPrompt, got: %q", out)
	}
}
