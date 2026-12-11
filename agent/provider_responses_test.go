package agent

import (
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// TestConfigFromOpenAIResponses fija la conexión del formato openai-responses: ConfigFrom resuelve el
// formato Responses, recorta un endpoint completo /responses hasta la base de la API, y Provider()
// conserva el nombre corto en ida y vuelta. NewProvider debe construir un proveedor que funcione para
// él.
func TestConfigFromOpenAIResponses(t *testing.T) {
	c := ConfigFrom("openai-responses", "gpt-5", "https://gw.example/v1/responses", "sk-x", "")
	if c.Format != llm.FormatOpenAIResponses {
		t.Fatalf("format=%v, want FormatOpenAIResponses", c.Format)
	}
	if c.BaseURL != "https://gw.example/v1" {
		t.Fatalf("base_url=%q, want the /responses suffix stripped", c.BaseURL)
	}
	if c.Provider() != "openai-responses" {
		t.Fatalf("Provider()=%q", c.Provider())
	}
	if !c.Stream { // se conserva el streaming por defecto
		t.Fatal("Stream should default true")
	}
	if _, err := c.NewProvider(); err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
}
