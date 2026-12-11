package agent

import (
	"strings"
	"testing"
)

func TestRenderSystemOverrideAndFallback(t *testing.T) {
	t.Cleanup(func() { PromptOverride = nil })

	// sin sustitución → valor integrado
	PromptOverride = nil
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "g"}); got != "DEFAULT" {
		t.Fatalf("no override should give default, got %q", got)
	}

	// sustitución → se renderiza con las variables
	PromptOverride = func(k string) (string, bool) {
		if k == "planner" {
			return "objetivo:{{.Goal}} alcance:{{.Scope}}", true
		}
		return "", false
	}
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "comprometer X", Scope: "*.x.com"}); got != "objetivo:comprometer X alcance:*.x.com" {
		t.Fatalf("override render: %q", got)
	}

	// sustitución que referencia una variable fuera del catálogo → error de ejecución → respaldo al valor
	// predeterminado
	PromptOverride = func(k string) (string, bool) { return "{{.NotInCatalog}}", true }
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "x"}); got != "DEFAULT" {
		t.Fatalf("bad var should fall back to default, got %q", got)
	}

	// recorrido completo de plannerSystem: se respeta el cuerpo [A] de la BD y luego SIEMPRE se agrega el
	// final [C], propiedad del código (norma para los productos intermedios); editar el cuerpo no puede
	// eliminarlo.
	PromptOverride = func(k string) (string, bool) { return "PLANNER {{.Goal}}", true }
	got := plannerSystem("comprometer X", "/data", "/data")
	if !strings.HasPrefix(got, "PLANNER comprometer X") {
		t.Fatalf("plannerSystem body not honored: %q", got)
	}
	if !strings.Contains(got, "Norma para los productos intermedios") || !strings.Contains(got, "/data") {
		t.Fatalf("plannerSystem missing code-owned artifact tail: %q", got)
	}

	// texto doble del worker mediante {{if .ProxyAddr}} en una plantilla de usuario, más el final del
	// código:
	// [B] trafficTool presente solo cuando se está REGISTRANDO (caCert definido: el MITM está activo, así
	// que las herramientas traffic_* existen); [C] norma de artefactos siempre presente. El bloque
	// trafficTool depende de la CA (arg. 2), NO de ProxyAddr: un proxy de salida global con la captura
	// apagada enruta el tráfico pero no registra nada.
	PromptOverride = func(k string) (string, bool) {
		return "{{if .ProxyAddr}}con proxy {{.ProxyAddr}}{{else}}manual{{end}}", true
	}
	recording := workerSystem("127.0.0.1:8080", "/ca.pem", "/data", "/data")
	if !strings.HasPrefix(recording, "con proxy 127.0.0.1:8080") {
		t.Fatalf("worker proxy branch body: %q", recording)
	}
	if !strings.Contains(recording, "traffic_search") {
		t.Fatalf("worker while recording should inject trafficTool: %q", recording)
	}
	if strings.Contains(recording, "traffic_refs") {
		t.Fatalf("worker bypassed shared optional evidence policy: %q", recording)
	}
	if !strings.Contains(recording, "Norma para los productos intermedios") {
		t.Fatalf("worker missing artifact tail: %q", recording)
	}
	// Proxy de salida definido pero captura APAGADA (sin CA): la rama ProxyAddr de la plantilla se renderiza
	// igual, pero el bloque trafficTool NO debe aparecer, porque esas herramientas no están registradas.
	egressOnly := workerSystem("127.0.0.1:8080", "", "/data", "/data")
	if !strings.HasPrefix(egressOnly, "con proxy 127.0.0.1:8080") {
		t.Fatalf("worker egress-only branch body: %q", egressOnly)
	}
	if strings.Contains(egressOnly, "traffic_search") {
		t.Fatalf("worker without recording must NOT inject trafficTool: %q", egressOnly)
	}
	noProxy := workerSystem("", "", "/data", "/data")
	if !strings.HasPrefix(noProxy, "manual") {
		t.Fatalf("worker no-proxy branch body: %q", noProxy)
	}
	if strings.Contains(noProxy, "traffic_search") {
		t.Fatalf("worker without proxy must NOT inject trafficTool: %q", noProxy)
	}
}
