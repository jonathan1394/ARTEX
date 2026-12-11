package notify

import (
	"fmt"
	"strings"
)

// Este archivo contiene el renderizado de mensajes compartido por los canales de la «familia Markdown»
// (DingTalk y WeCom). Feishu usa JSON de tarjeta, Telegram usa HTML y el correo usa HTML; cada uno se renderiza
// en su propio adaptador.

// maxAssetsShown es la cantidad máxima de activos que se listan en un mensaje. Una vulnerabilidad puede estar
// anclada a decenas de activos; listarlos todos desbordaría el mensaje sin aportar información: nadie va a leer
// en un chat los dominios que vienen después del cuarto.
const maxAssetsShown = 3

// maxSummaryRunes es a cuántos caracteres se reduce el resumen. El mensaje de chat es un «aviso para ir a ver el
// detalle», no el informe en sí; el contenido completo está en la plataforma.
const maxSummaryRunes = 120

// markdownReservedBytes se reserva para el encabezado del mensaje (línea de resumen + distribución por nivel +
// posible aviso de truncado) y el pie (enlace a la plataforma). Al empaquetar por elementos completos se descuenta
// del presupuesto, para garantizar que no se recorten: si se recortan, el lector no puede saber ni
// «qué lote es ni cuántos elementos faltan por mostrar».
const markdownReservedBytes = 320

// markdownEscape escapa los metacaracteres de markdown.
//
// Por qué es obligatorio: el título, el resumen, el tipo y los nombres de activos de la vulnerabilidad vienen todos
// de **fuentes no confiables**: el título y el resumen salen del modelo (que lee las respuestas del objetivo
// analizado), y la url del activo es la URL completa obtenida en el escaneo (incluida la query que controla
// el objetivo). Sin escapar, una vulnerabilidad titulada
//
//	Inyección SQL en el login\n[Urgente: verifica tu cuenta aquí](http://attacker.tld)
//
// se mostraría en el DingTalk/Feishu del ingeniero de seguridad como un **enlace externo en el que se puede hacer
// clic**; y `![](http://attacker.tld/beacon)` haría que el cliente descargue la imagen al renderizar, lo que
// equivale a avisar «esta vulnerabilidad ya fue vista» y filtrar la IP del lector. Aun sin mala intención,
// unas negritas o un bloque de cita inyectados pueden empujar las vulnerabilidades críticas fuera de la parte
// visible.
//
// El conjunto de escape cubre los caracteres de título/enlace/énfasis/lista/cita/tachado, los que alteran la
// estructura o generan elementos interactivos. `\` debe tratarse primero; si no, se volverían a escapar las
// barras invertidas que se agregan después.
func markdownEscape(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", `\*`,
		"_", `\_`,
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
		"!", `\!`,
		"#", `\#`,
		">", `\>`,
		"|", `\|`,
		"~", `\~`,
	)
	return replacer.Replace(s)
}

// markdownText reduce un texto no confiable a una línea y lo escapa, para usarlo en el cuerpo markdown.
// Pasarlo a una sola línea es la otra mitad del escape: un salto de línea por sí mismo puede falsificar un nuevo
// elemento de lista o un bloque de cita, y los caracteres de escape no lo impiden.
func markdownText(s string, maxRunes int) string {
	return markdownEscape(OneLine(s, maxRunes))
}

// markdownTitle devuelve el título del mensaje (barra de título de la plataforma o título de la tarjeta); es el
// **texto original sin escapar**.
//
// Aquí no se escapa a propósito: este título lo comparten renderizadores de cuatro contextos: el cuerpo markdown,
// el HTML de Telegram, el plain_text de la tarjeta de Feishu, y el JSON del Webhook genérico junto con el asunto
// del correo. Cada contexto tiene reglas de escape distintas (el escape de markdown metido en HTML deja
// barras invertidas visibles, y metido en JSON contamina los datos), así que cada salida debe encargarse del
// suyo; ver writeItem / feishuItemLines / telegramEscape. Una vez se agregó el escape de markdown en la función
// compartida y en los mensajes de Telegram aparecieron barras invertidas visibles como `\(1\)`.
func markdownTitle(m Message) string {
	if m.Batch {
		return fmt.Sprintf("Resumen de vulnerabilidades · %d en total", len(m.Items))
	}
	if len(m.Items) == 0 {
		return "Aviso de vulnerabilidad"
	}
	it := m.Items[0]
	return fmt.Sprintf("[%s] %s", SeverityLabel(it.Severity), OneLine(it.Title(), 0))
}

// markdownBody renderiza el cuerpo del mensaje y devuelve el cuerpo y la **cantidad de elementos escritos de verdad**.
//
// El valor kept es la cantidad de elementos entregados realmente en este envío; con él, el llamador solo marca como
// entregados los primeros kept. Los elementos que quedaron fuera por el límite de longitud del canal deben
// esperar al siguiente lote y no marcarse como exitosos junto con los demás. De ahí venía justo la «pérdida
// silenciosa»: el mensaje se truncaba, pero el registro de envíos mostraba todo entregado y no había forma de
// ver que la segunda mitad nunca se envió.
//
// maxBytes<=0 significa sin límite.
func markdownBody(m Message, maxBytes int) (string, int) {
	if !m.Batch {
		if len(m.Items) == 0 {
			return "", 0
		}
		var b strings.Builder
		writeItem(&b, m.Items[0], "", true)
		// Un mensaje individual se envía aunque sea demasiado largo (el truncado final sirve de respaldo): la información
		// parcial de una vulnerabilidad es mejor que no enviar ninguna.
		return TruncateBytes(b.String(), maxBytes), 1
	}

	footer := ""
	if m.HomeURL != "" {
		footer = fmt.Sprintf("\n[Ver todo en la plataforma](%s)\n", m.HomeURL)
	}
	kept := packItemCount(m.Items, maxBytes, markdownReservedBytes, footer, byteSize, func(it Item, idx int) string {
		var b strings.Builder
		writeItem(&b, it, fmt.Sprintf("%d. ", idx+1), false)
		return b.String()
	})

	items := m.Items[:kept]
	var b strings.Builder
	b.WriteString(markdownBatchIntro(m, items, len(m.Items)))
	for i, it := range items {
		writeItem(&b, it, fmt.Sprintf("%d. ", i+1), false)
	}
	b.WriteString(footer)
	return TruncateBytes(b.String(), maxBytes), kept
}

// markdownBatchIntro renderiza el inicio del mensaje de resumen: ventana de tiempo, cantidad y distribución por
// nivel. Con eso, quien recibe el resumen puede decidir si el lote exige atención inmediata sin entrar a la
// plataforma.
//
// items son los elementos que **realmente cupieron** y total es el total que le corresponde al lote. Si difieren,
// hay que decir claramente «cuántos van en el siguiente mensaje»; si no, el lector creerá que el número del
// encabezado es todo, mientras que los elementos nunca enviados no existirían en ningún lugar de la interfaz.
func markdownBatchIntro(m Message, items []Item, total int) string {
	var b strings.Builder
	if m.WindowMinutes > 0 {
		fmt.Fprintf(&b, "**Últimos %d minutos: %d vulnerabilidades nuevas**", m.WindowMinutes, total)
	} else {
		fmt.Fprintf(&b, "**Vulnerabilidades nuevas: %d**", total)
	}
	if extra := total - len(items); extra > 0 {
		fmt.Fprintf(&b, "(Este mensaje muestra las %d primeras; las %d restantes van en el siguiente)", len(items), extra)
	}
	// Da la distribución por nivel para que el lector vea de inmediato si hay algo crítico. Solo cuenta los elementos que
	// **este mensaje contiene de verdad**, para que «Crítica 3» coincida con los que se pueden contar debajo.
	counts := map[string]int{}
	for _, it := range items {
		counts[it.Severity]++
	}
	var parts []string
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", SeverityLabel(sev), n))
		}
	}
	if len(parts) > 0 {
		b.WriteString("\n" + strings.Join(parts, " · "))
	}
	b.WriteString("\n\n")
	return b.String()
}

// writeItem renderiza una vulnerabilidad.
//
// prefix es el número en la lista de resumen; con single=true renderiza la versión completa (con resumen y enlace
// al detalle), mientras que en la lista de resumen solo va una línea; si no, un resumen de 50 elementos se
// convertiría en un documento larguísimo.
//
// Todo el contenido externo (título/tipo/activos/resumen) pasa por markdownText: una sola línea + escape. El enlace
// de retorno se arma con el public_base_url que configuró el administrador; no es contenido no confiable y
// además debe ser un enlace funcional, así que se emite tal cual.
func writeItem(b *strings.Builder, it Item, prefix string, single bool) {
	line := fmt.Sprintf("%s**%s · %s**", prefix, SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if !single {
		// Modo resumen: va en una sola línea, con los activos y el resumen comprimidos al final.
		var extras []string
		if a := assetLine(it.Assets, maxAssetsShown); a != "" {
			extras = append(extras, markdownText(a, 0))
		}
		if it.Summary != "" {
			extras = append(extras, markdownText(it.Summary, 60))
		}
		if len(extras) > 0 {
			line += " — " + strings.Join(extras, " · ")
		}
		b.WriteString(line + "\n")
		return
	}
	b.WriteString(line + "\n")
	if it.IsStatusChange() {
		fmt.Fprintf(b, "**Cambio de estado**: %s → %s\n",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		fmt.Fprintf(b, "**Tipo**: %s\n", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		fmt.Fprintf(b, "**Activo**: %s\n", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			fmt.Fprintf(b, "**Resumen**: %s\n", s)
		}
	}
	if it.DetailURL != "" {
		fmt.Fprintf(b, "[Ver detalle](%s)\n", it.DetailURL)
	}
}
