package notify

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateBytesKeepsValidUTF8(t *testing.T) {
	// Es el invariante más importante de este paquete. WeCom limita por **bytes** y el chino ocupa 3 bytes por carácter:
	// cualquier implementación que corte a lo bruto por bytes partiría un carácter chino a la mitad y produciría UTF-8 no
	// válido, que la plataforma rechaza. Se usan varias entradas que mezclan chino e inglés, con longitudes coprimas,
	// para probar todos los puntos de corte posibles.
	inputs := []string{
		"中文测试内容",
		"混合 mixed 内容 content",
		"a中b文c测d试e",
		"🔴🟠🟡🔵", // emoji de 4 bytes; un corte incorrecto se nota más
		strings.Repeat("漏洞", 100),
	}
	for _, in := range inputs {
		for max := 1; max <= len(in)+2; max++ {
			got := TruncateBytes(in, max)
			if !utf8.ValidString(got) {
				t.Fatalf("entrada %q max=%d: produjo UTF-8 no válido %q", in, max, got)
			}
			if len(got) > max {
				t.Fatalf("entrada %q max=%d: el resultado de %d bytes supera el límite", in, max, len(got))
			}
			// Si no se truncó, no se debe modificar el contenido.
			if len(in) <= max && got != in {
				t.Fatalf("entrada %q max=%d: no supera el límite, pero se modificó el contenido -> %q", in, max, got)
			}
		}
	}
}

func TestTruncateBytesZeroMeansUnlimited(t *testing.T) {
	long := strings.Repeat("x", 10000)
	if got := TruncateBytes(long, 0); got != long {
		t.Fatal("max=0 debería significar sin límite")
	}
	if got := TruncateBytes(long, -5); got != long {
		t.Fatal("max<0 debería significar sin límite")
	}
}

func TestTruncateBytesEllipsisBudget(t *testing.T) {
	// Si max es menor que los propios puntos suspensivos, agregarlos no puede hacer que se supere el límite.
	got := TruncateBytes("abcdefgh", 1)
	if len(got) > 1 {
		t.Fatalf("con max=1, el resultado %q de longitud %d supera el límite", got, len(got))
	}
	// En el caso normal debe llevar puntos suspensivos.
	if got := TruncateBytes("abcdefgh", 5); !strings.HasSuffix(got, ellipsis) {
		t.Fatalf("se esperaban puntos suspensivos, se obtuvo %q", got)
	}
}

func TestTruncateRunesCountsCharactersNotBytes(t *testing.T) {
	// Hay que mantener la diferencia de criterio con TruncateBytes: Telegram limita por caracteres,
	// y con el criterio de bytes los mensajes en chino quedarían en apenas un tercio.
	s := "一二三四五六七八九十"
	got := TruncateRunes(s, 5)
	if n := utf8.RuneCountInString(got); n != 5 {
		t.Fatalf("se esperaban 5 caracteres, se obtuvieron %d (%q)", n, got)
	}
	// La misma cadena, con el criterio de bytes, debe quedar claramente más corta.
	if utf8.RuneCountInString(TruncateBytes(s, 5)) >= 5 {
		t.Fatal("el criterio de bytes no debe producir la misma cantidad de caracteres que el de caracteres")
	}
}

func TestOneLineCollapsesWhitespace(t *testing.T) {
	got := OneLine("primera línea\n\nsegunda línea\tcon tabulador   varios espacios", 0)
	if strings.ContainsAny(got, "\n\t") {
		t.Fatalf("se deben colapsar todos los espacios en blanco, se obtuvo %q", got)
	}
	if strings.Contains(got, "  ") {
		t.Fatalf("no deben quedar espacios consecutivos, se obtuvo %q", got)
	}
	// Tras truncar debe seguir siendo legible y válido.
	got = OneLine("一二三四五六七八九十", 4)
	if n := utf8.RuneCountInString(got); n != 4 {
		t.Fatalf("se esperaban 4 caracteres, se obtuvieron %d (%q)", n, got)
	}
}

func TestTruncateHTMLNeverCutsTagInHalf(t *testing.T) {
	// Truncar HTML directamente puede dejar fragmentos como `<a href="htt`, y la plataforma rechazaría el mensaje completo.
	s := `<b>标题</b>正文正文正文<a href="https://example.com/very/long/path">查看详情</a>`
	for max := 1; max <= utf8.RuneCountInString(s)+2; max++ {
		got := TruncateHTML(s, max)
		if n := utf8.RuneCountInString(got); max > 0 && n > max {
			t.Fatalf("max=%d: el resultado de %d caracteres supera el límite", max, n)
		}
		// Al final no puede quedar un `<` sin cerrar (es decir, que en el último tramo aparezca `<` sin `>`).
		if lt := strings.LastIndex(got, "<"); lt >= 0 && !strings.Contains(got[lt:], ">") {
			t.Fatalf("max=%d: se cortó la etiqueta final -> %q", max, got)
		}
	}
}

func TestAssetLineOmitsExcess(t *testing.T) {
	if got := assetLine(nil, 3); got != "" {
		t.Fatalf("sin activos se debe devolver una cadena vacía, se obtuvo %q", got)
	}
	if got := assetLine([]string{"a", "b"}, 3); got != "a, b" {
		t.Fatalf("sin superar el límite se deben listar todos, se obtuvo %q", got)
	}
	// Al superar el límite hay que indicar el total; si no, el lector no sabe cuántos activos faltan por listar.
	got := assetLine([]string{"a", "b", "c", "d", "e"}, 2)
	if !strings.Contains(got, "y otros (5 en total)") {
		t.Fatalf("se debe indicar el total de 5, se obtuvo %q", got)
	}
}

func TestSeverityAndStatusLabels(t *testing.T) {
	if AtLeast("", "low") {
		t.Fatal("el nivel vacío tiene ordinal 0 y cualquier umbral debe dejarlo fuera")
	}
	if !AtLeast("critical", "") {
		t.Fatal("con umbral vacío se debe dejar pasar")
	}
	if got := StatusLabel("fixed"); got != "Corregida" {
		t.Fatalf("correspondencia de estado desconocida, se obtuvo %q", got)
	}
	// Un estado desconocido se devuelve tal cual, sin inventar una etiqueta.
	if got := StatusLabel("weird_status"); got != "weird_status" {
		t.Fatalf("un estado desconocido debe devolverse tal cual, se obtuvo %q", got)
	}
}

// TestTruncateHTMLNeverCutsEntity cubre una omisión señalada por la auditoría: al truncar no basta con evitar las
// etiquetas a medias, también hay que evitar las entidades HTML cortadas.
//
// Si `&amp;` se corta como `&amp`, un analizador que solo acepta entidades puede rechazar el mensaje **completo**; y los
// resúmenes demasiado largos ya son habituales, así que el costo es demasiado alto.
func TestTruncateHTMLNeverCutsEntity(t *testing.T) {
	s := "aaaa&amp;bbbb&lt;cccc&quot;dddd"
	for max := 1; max <= utf8.RuneCountInString(s)+2; max++ {
		got := TruncateHTML(s, max)
		// Al final no puede aparecer un fragmento de entidad «con & pero sin su ;».
		if amp := strings.LastIndex(got, "&"); amp >= 0 && !strings.Contains(got[amp:], ";") {
			t.Fatalf("max=%d: al final quedó el fragmento de entidad %q", max, got[amp:])
		}
		if strings.Contains(got, "&amp\x00") {
			t.Fatalf("max=%d: apareció una entidad malformada", max)
		}
	}
}
