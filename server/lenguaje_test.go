package server

import "testing"

func TestCommandText(t *testing.T) {
	for _, tc := range []struct {
		in, text string
		ok       bool
	}{
		{"intención probar /login", "probar /login", true},
		{"Intencion probar /login", "probar /login", true},
		{"INTENT probe /login", "probe /login", true},
		{"意图测试登录", "测试登录", true},
		{"intenta probar /login", "", false},
		{"¿cómo va?", "", false},
	} {
		if text, ok := commandText(tc.in, intentCommands); text != tc.text || ok != tc.ok {
			t.Errorf("commandText(%q) = %q, %v", tc.in, text, ok)
		}
	}
	if text, ok := commandText("pista: revisar el puerto 8080", hintCommands); !ok || text != "revisar el puerto 8080" {
		t.Errorf("pista = %q, %v", text, ok)
	}
}

// Las etiquetas salen de web/src/lib/chat-mentions.ts.
func TestParseChatMentionsLanguages(t *testing.T) {
	for label, kind := range map[string]string{
		"Vulnerabilidad": "finding", "Activo": "asset", "Empresa": "company", "API": "endpoint", "IP": "ip",
		"Aplicación": "app", "Dominio": "root_domain", "Subdominio": "subdomain", "Servicio": "service",
		"Vulnerability": "finding", "漏洞": "finding",
	} {
		refs, err := parseChatMentions("mira @[" + label + "#7 ejemplo]")
		if err != nil || len(refs) != 1 || refs[0].Kind != kind || refs[0].ID != 7 {
			t.Errorf("%s: %+v, %v", label, refs, err)
		}
	}
}

func TestLevelOfSpanish(t *testing.T) {
	for msg, want := range map[string]string{
		"[mcp] falló la conexión con x: y":                  "error",
		"[enrich] la cola está llena; se descarta la tarea": "error",
		"[task-llm] se reintenta en 2s":                     "warn",
		"[worker 1] task 2 tomó la intención #3":            "info",
	} {
		if got := levelOf(msg); got != want {
			t.Errorf("levelOf(%q) = %s, want %s", msg, got, want)
		}
	}
}
