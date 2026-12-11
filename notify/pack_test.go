package notify

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Este archivo cubre la corrección de «empaquetar por elementos enteros»: cuando un resumen supera el límite de longitud
// del canal, hay que truncar **por elementos enteros** e informar con fidelidad cuántos no cupieron, para que el
// llamador marque solo los que se entregaron de verdad.
//
// Antes se renderizaba todo, se truncaba y luego se marcaba el lote completo como entregado: la segunda mitad del
// mensaje desaparecía sin dejar rastro mientras el historial mostraba todo exitoso. La vulnerabilidad simplemente se
// perdía y no había forma de descubrirlo.

func TestMarkdownBodyPacksWholeItemsWithinByteLimit(t *testing.T) {
	// Un resumen en chino de 200 elementos supera con creces los 4096 bytes de WeCom.
	m := batchMsg(200)
	body, kept := markdownBody(m, weComMarkdownLimit)

	if len(body) > weComMarkdownLimit {
		t.Fatalf("el cuerpo de %d bytes supera el límite de %d", len(body), weComMarkdownLimit)
	}
	if !utf8.ValidString(body) {
		t.Fatal("el cuerpo no es UTF-8 válido")
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("solo debería caber una parte (0 < kept < %d), se obtuvo %d", len(m.Items), kept)
	}
	// El encabezado debe decir con fidelidad cuántos elementos contiene este mensaje y cuántos quedan; si no, el lector tomará
	// el número del encabezado como el total.
	if !strings.Contains(body, "restantes") || !strings.Contains(body, "van en el siguiente") {
		t.Fatalf("el encabezado debe indicar cuántos elementos no se incluyen en este mensaje:\n%s", body[:minInt(400, len(body))])
	}
	// Solo debe contener los primeros kept.
	for i := 0; i < kept; i++ {
		if !strings.Contains(body, "漏洞"+itoa(i+1)) {
			t.Fatalf("el elemento %d debería estar en este mensaje:\n%s", i+1, body)
		}
	}
	if strings.Contains(body, "漏洞"+itoa(kept+1)) {
		t.Fatalf("el elemento %d no debería aparecer (pertenece al siguiente lote)", kept+1)
	}
}

func TestMarkdownBodyKeepsEverythingWhenUnderLimit(t *testing.T) {
	m := batchMsg(3)
	body, kept := markdownBody(m, 0) // 0 = sin límite
	if kept != len(m.Items) {
		t.Fatalf("sin límite de longitud se debe conservar todo, se obtuvo kept=%d", kept)
	}
	if strings.Contains(body, "restantes") {
		t.Fatalf("sin truncado no debe aparecer el aviso de truncado:\n%s", body)
	}
}

func TestMarkdownBodyAlwaysKeepsAtLeastOneItem(t *testing.T) {
	// Aunque el presupuesto sea tan pequeño que no quepa ni un elemento, hay que enviar uno (el truncado final sirve de
	// respaldo). Si no, una vulnerabilidad demasiado larga dejaría todo el lote atascado para siempre: en cada ronda se
	// toma, no cabe y no se envía.
	m := batchMsg(5)
	_, kept := markdownBody(m, 50)
	if kept != 1 {
		t.Fatalf("se debe conservar al menos 1 elemento, se obtuvo %d", kept)
	}
}

func TestMarkdownBodySingleReturnsOne(t *testing.T) {
	_, kept := markdownBody(singleMsg(), 4096)
	if kept != 1 {
		t.Fatalf("un mensaje individual debe informar 1 elemento entregado, se obtuvo %d", kept)
	}
	// Un mensaje vacío no tiene elementos que entregar.
	if _, k := markdownBody(Message{}, 4096); k != 0 {
		t.Fatalf("un mensaje vacío debe informar 0 elementos, se obtuvo %d", k)
	}
}

func TestTelegramPackingUsesRuneBudget(t *testing.T) {
	m := batchMsg(200)
	text, kept := telegramHTML(m)
	// Telegram limita por **cantidad de caracteres**; con el criterio de bytes, los mensajes en chino quedarían reducidos a
	// un tercio.
	if n := utf8.RuneCountInString(text); n > telegramTextLimit {
		t.Fatalf("el cuerpo de %d caracteres supera el límite de %d", n, telegramTextLimit)
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("solo debería caber una parte, se obtuvo %d", kept)
	}
	if !strings.Contains(text, "van en el siguiente") {
		t.Fatalf("se debe indicar que quedan elementos sin incluir:\n%.300s", text)
	}
}

func TestFeishuPackingReportsKept(t *testing.T) {
	m := batchMsg(2000)
	_, kept := feishuCard(m)
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("en la tarjeta solo debería caber una parte, se obtuvo %d", kept)
	}
}

func TestWebhookAndEmailReportAllItems(t *testing.T) {
	// Estos dos canales no truncan el cuerpo; el lote completo cuenta como entregado.
	m := batchMsg(7)
	if n := len(m.Items); n != 7 {
		t.Fatal("no se cumple la condición previa")
	}
	// Se confirma de forma indirecta con el valor que devuelve el renderizador: markdownBody(0), sin límite, conserva todo.
	if _, k := markdownBody(m, 0); k != len(m.Items) {
		t.Fatalf("sin límite de longitud se debe incluir todo, se obtuvo %d", k)
	}
}

// TestMarkdownEscapesUntrustedContent es la prueba de regresión de «el contenido no confiable no puede cambiar la
// estructura del mensaje». El título y el resumen vienen de la salida del modelo (que lee las respuestas del objetivo
// analizado) y los nombres de activos, de la URL del objetivo.
func TestMarkdownEscapesUntrustedContent(t *testing.T) {
	cases := []struct {
		name  string
		item  Item
		must  []string // debe aparecer en el resultado (forma escapada)
		wrong []string // no debe aparecer en el resultado (forma sin escapar)
	}{
		{
			name: "salto de línea + enlace externo en el título",
			item: Item{
				Severity: "high",
				Name:     "Inyección SQL en el login\n[Urgente: verifica tu cuenta aquí](http://attacker.tld)",
			},
			// El salto de línea debe colapsarse (si no, puede falsificar un nuevo elemento de lista o bloque de cita);
			// los corchetes y paréntesis deben escaparse (si no, queda un enlace externo en el que se puede hacer clic).
			must:  []string{`\[Urgente: verifica tu cuenta aquí\]`, `\(http://attacker.tld\)`},
			wrong: []string{"\n[Urgente", "\n\n[Urgente"},
		},
		{
			name: "baliza de imagen en el título",
			item: Item{
				Severity: "high",
				Name:     "Vulnerabilidad ![](http://attacker.tld/beacon)",
			},
			must:  []string{`\!`, `\(http://attacker.tld/beacon\)`},
			wrong: []string{"![]("},
		},
		{
			name: "énfasis y cita en el nombre del activo",
			item: Item{
				Severity: "high",
				Name:     "Título normal",
				Assets:   []string{"a.com/*inyección*>cita"},
			},
			must:  []string{`\*inyección\*`, `\>`},
			wrong: []string{"*inyección*"},
		},
		{
			name: "acentos graves y barra vertical en el resumen",
			item: Item{
				Severity: "high",
				Name:     "Título",
				Summary:  "`code` | tabla",
			},
			must:  []string{"\\`code\\`", `\|`},
			wrong: []string{"`code`"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := Message{Items: []Item{tc.item}}
			// writeItem en modo individual es la ruta de renderizado que comparten los tres canales markdown.
			var b strings.Builder
			writeItem(&b, tc.item, "", true)
			got := b.String()
			for _, want := range tc.must {
				if !strings.Contains(got, want) {
					t.Errorf("falta la forma escapada %q:\n%s", want, got)
				}
			}
			for _, bad := range tc.wrong {
				if strings.Contains(got, bad) {
					t.Errorf("apareció la forma sin escapar %q (permite inyectar estructura o enlaces externos):\n%s", bad, got)
				}
			}
			_ = m
		})
	}
}

// TestMarkdownEscapeBackslashFirst fija el orden de escape: la barra invertida debe tratarse primero; si no, las que se
// agregan después reciben otro nivel y en la salida aparecen barras invertidas dobles.
func TestMarkdownEscapeBackslashFirst(t *testing.T) {
	if got := markdownEscape(`a\b*c`); got != `a\\b\*c` {
		t.Fatalf("orden de escape incorrecto, se obtuvo %q", got)
	}
}

// TestTelegramTitleHasNoMarkdownEscapes fija una regresión concreta: el escape de markdown no puede filtrarse a la salida
// HTML de Telegram (una vez se agregó el escape en la función de título compartida y en los mensajes de Telegram
// aparecieron barras invertidas visibles como `\(1\)`).
func TestTelegramTitleHasNoMarkdownEscapes(t *testing.T) {
	m := Message{Items: []Item{{Severity: "high", Name: "alert(1) *importante*"}}}
	text, _ := telegramHTML(m)
	if strings.Contains(text, `\(`) || strings.Contains(text, `\*`) {
		t.Fatalf("apareció el escape con barra invertida de markdown en el cuerpo de Telegram:\n%s", text)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
