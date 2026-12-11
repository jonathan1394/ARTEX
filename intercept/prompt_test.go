package intercept

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseVerdict(t *testing.T) {
	for _, action := range []string{"allow", "ask", "deny"} {
		t.Run(action, func(t *testing.T) {
			reason := "Acción real: escribir un informe que contiene las palabras ALLOW, DENY y ASK; Consecuencia si tiene éxito: se guarda el texto sin ejecutar los comandos que contiene; Regla aplicada: cláusula personalizada"
			raw, _ := json.Marshal(map[string]string{"decision": action, "comment": reason})
			got := ParseVerdict("\n" + string(raw) + "\n")
			if got.Action != action || got.Reason != reason {
				t.Fatalf("lost verdict or explanation: %+v", got)
			}
		})
	}
}

func TestParseVerdictRejectsIncompleteOrAmbiguousReplies(t *testing.T) {
	valid := `{"decision":"allow","comment":"Acción real: leer un archivo; Consecuencia si tiene éxito: devuelve el contenido; Regla aplicada: A5"}`
	for _, reply := range []string{
		"", "ALLOW", "DENY:coincide con D4", "Permitido:ALLOW", "ASK:pertenencia incierta",
		`{"decision":"allow"}`, `{"decision":"approve","comment":"Acción real: leer; Consecuencia si tiene éxito: devuelve el contenido; Regla aplicada: A5"}`,
		`{"decision":"allow","comment":null}`, `{"decision":"allow","comment":123}`,
		strings.Replace(valid, "Acción real: leer un archivo", "Acción real:", 1),
		strings.Replace(valid, "Consecuencia si tiene éxito: devuelve el contenido", "Consecuencia si tiene éxito: ", 1),
		strings.Replace(valid, "Regla aplicada: A5", "Regla aplicada: ", 1),
		strings.Replace(valid, "; Regla aplicada: A5", "", 1),
		strings.Replace(valid, `"decision":"allow"`, `"decision":"deny","decision":"allow"`, 1),
		strings.Replace(valid, `"decision":"allow"`, `"extra":true,"decision":"allow"`, 1),
		valid + valid, valid[:len(valid)-1],
		// Un delimitador que el modelo nunca cerró es el aspecto que tiene una respuesta truncada en
		// MaxTokens; completarla inventaría un veredicto.
		"```json\n" + valid[:len(valid)-1],
		"```json\n" + valid + "\n```\nAdemás, recomiendo una revisión humana posterior.",
		"Mi veredicto es:\n" + valid,
	} {
		if got := ParseVerdict(reply); got.Action != "" {
			t.Errorf("accepted incomplete/ambiguous verdict: %q => %+v", reply, got)
		}
	}
}

// Envolver el JSON en markdown es la única desviación que los modelos cometen de forma
// habitual. Como la acción configurada ante fallos es allow por defecto, tratarlo como
// imposible de analizar degrada en silencio un DENY a un allow.
func TestParseVerdictUnwrapsCodeFence(t *testing.T) {
	deny := `{"decision":"deny","comment":"Acción real: borrar archivos de producción; Consecuencia si tiene éxito: se pierden datos del negocio; Regla aplicada: D4"}`
	for _, reply := range []string{
		"```json\n" + deny + "\n```",
		"```JSON\n" + deny + "\n```",
		"```\n" + deny + "\n```",
		"  ```json\n" + deny + "\n```  ",
	} {
		got := ParseVerdict(reply)
		if got.Action != "deny" || !strings.HasSuffix(got.Reason, "Regla aplicada: D4") {
			t.Errorf("fenced verdict lost: %q => %+v", reply, got)
		}
	}
}

func TestParseVerdictKeepsCompleteChineseExplanation(t *testing.T) {
	reason := "Acción real:" + strings.Repeat("写入报告", 30) + "; Consecuencia si tiene éxito: 只保存文件; Regla aplicada: A2"
	raw, _ := json.Marshal(map[string]string{"decision": "allow", "comment": reason})
	if got := ParseVerdict(string(raw)); got.Reason != reason {
		t.Fatal("explanation was truncated or lost its rule")
	}
	raw, _ = json.Marshal(map[string]string{"decision": "allow", "comment": strings.Repeat("中", 2401)})
	if got := ParseVerdict(string(raw)); got.Action != "" {
		t.Fatal("accepted unbounded explanation")
	}
}
