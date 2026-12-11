package notify

import "testing"

func TestParseFilterMalformedFallsBackToMatchAll(t *testing.T) {
	// JSON malformado, entrada vacía, campos de tipo incorrecto: todo debe degradarse al Filter de valor cero, es decir,
	// «no filtrar». Este invariante es donde se concreta «mejor enviar de más que omitir»: si se cambiara por dar error
	// o por interpretar a medias, un solo carácter mal configurado haría perder en silencio todos los avisos de nivel alto.
	cases := []struct {
		name string
		raw  string
	}{
		{"entrada vacía", ""},
		{"JSON no válido", `{not json`},
		{"JSON truncado", `{"min_severity":`},
		{"tipo que no coincide", `{"min_severity": 123, "task_ids": "abc"}`},
		{"el nivel superior es un arreglo", `[1,2,3]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseFilter([]byte(tc.raw))
			if f.MinSeverity != "" || len(f.TaskIDs) != 0 || len(f.AssetIDs) != 0 {
				t.Fatalf("una configuración malformada debe degradarse al Filter de valor cero, se obtuvo %+v", f)
			}
			// El Filter de valor cero debe coincidir con cualquier evento.
			ev := Snapshot{Kind: EventFindingCreated, Severity: "low", VulnClass: "XSS"}
			if !Match(f, ev) {
				t.Fatal("el Filter de valor cero debe coincidir con todos los eventos")
			}
		})
	}
}

func TestMatchSeverityThreshold(t *testing.T) {
	ev := func(sev string) Snapshot {
		return Snapshot{Kind: EventFindingCreated, Severity: sev}
	}
	cases := []struct {
		min    string
		sev    string
		expect bool
	}{
		{"", "low", true},
		{"", "critical", true},
		{"high", "critical", true},
		{"high", "high", true},
		{"high", "medium", false},
		{"high", "low", false},
		{"critical", "high", false},
		{"critical", "critical", true},
		// Un nivel desconocido tiene ordinal 0 y cualquier umbral no vacío debe dejarlo fuera (ante la duda, no se envía).
		{"low", "", false},
		{"low", "unknown", false},
		{"", "", true},
	}
	for _, tc := range cases {
		got := Match(Filter{MinSeverity: tc.min}, ev(tc.sev))
		if got != tc.expect {
			t.Errorf("min=%q sev=%q: se esperaba %v, se obtuvo %v", tc.min, tc.sev, tc.expect, got)
		}
	}
}

func TestMatchScopeRestrictions(t *testing.T) {
	ev := Snapshot{
		Kind:      EventFindingCreated,
		Severity:  "high",
		TaskID:    7,
		AssetIDs:  []int64{10, 20},
		VulnClass: "Inyección SQL",
	}
	cases := []struct {
		name   string
		filter Filter
		expect bool
	}{
		{"alcance vacío=sin límite", Filter{}, true},
		{"la tarea coincide", Filter{TaskIDs: []int64{7}}, true},
		{"la tarea no coincide", Filter{TaskIDs: []int64{8}}, false},
		{"varias tareas, una coincide", Filter{TaskIDs: []int64{8, 7}}, true},
		{"activos con intersección", Filter{AssetIDs: []int64{20, 99}}, true},
		{"activos sin intersección", Filter{AssetIDs: []int64{99}}, false},
		{"coinciden tarea y activo", Filter{TaskIDs: []int64{7}, AssetIDs: []int64{10}}, true},
		{"coincide la tarea pero no el activo", Filter{TaskIDs: []int64{7}, AssetIDs: []int64{99}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Match(tc.filter, ev); got != tc.expect {
				t.Errorf("se esperaba %v, se obtuvo %v", tc.expect, got)
			}
		})
	}
}

func TestMatchVulnClassKeywords(t *testing.T) {
	ev := func(class string) Snapshot {
		return Snapshot{Kind: EventFindingCreated, Severity: "high", VulnClass: class}
	}
	cases := []struct {
		name   string
		filter Filter
		class  string
		expect bool
	}{
		{"include vacío=acepta todo", Filter{}, "Cualquier tipo", true},
		{"include coincide", Filter{VulnClassInclude: []string{"SQL"}}, "Inyección SQL", true},
		{"include no coincide", Filter{VulnClassInclude: []string{"Ejecución de comandos"}}, "Inyección SQL", false},
		{"include con varias palabras, una coincide", Filter{VulnClassInclude: []string{"Ejecución de comandos", "SQL"}}, "Inyección SQL", true},
		{"no distingue mayúsculas", Filter{VulnClassInclude: []string{"sql"}}, "Inyección SQL", true},
		{"exclude coincide y excluye", Filter{VulnClassExclude: []string{"Divulgación de información"}}, "Divulgación de información", false},
		{"exclude no coincide y deja pasar", Filter{VulnClassExclude: []string{"Divulgación de información"}}, "Inyección SQL", true},
		// La exclusión tiene prioridad sobre la inclusión: si coinciden ambas, debe quedar fuera.
		{"excluir tiene prioridad sobre incluir", Filter{
			VulnClassInclude: []string{"SQL"},
			VulnClassExclude: []string{"inyección"},
		}, "Inyección SQL", false},
		// Las palabras clave con solo espacios deben ignorarse; si no, se degradan a «coincidir con toda cadena que tenga
		// espacios».
		{"se ignoran las palabras clave en blanco", Filter{VulnClassInclude: []string{"", "  "}}, "Inyección SQL", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Match(tc.filter, ev(tc.class)); got != tc.expect {
				t.Errorf("se esperaba %v, se obtuvo %v", tc.expect, got)
			}
		})
	}
}

func TestMatchStatusChangeRequiresOptIn(t *testing.T) {
	ev := Snapshot{Kind: EventFindingStatusChanged, Severity: "critical", FromStatus: "pending", ToStatus: "fixed"}
	// Desactivado por defecto: para casi todos, «avisar de vulnerabilidades» es descubrir una nueva, no un registro
	// minucioso de estados.
	if Match(Filter{MinSeverity: "low"}, ev) {
		t.Fatal("los eventos de cambio de estado deben omitirse si no están activados")
	}
	if !Match(Filter{OnStatusChange: true}, ev) {
		t.Fatal("con on_status_change activado, el evento de cambio de estado debe coincidir")
	}
	// Los eventos de creación no se ven afectados por on_status_change.
	created := Snapshot{Kind: EventFindingCreated, Severity: "critical"}
	if !Match(Filter{MinSeverity: "low"}, created) {
		t.Fatal("los eventos de creación no deben depender de on_status_change")
	}
}
