package notify

import (
	"strings"
	"unicode/utf8"
)

const ellipsis = "…"

// TruncateBytes trunca s a un máximo de max bytes y garantiza que el resultado sea UTF-8 válido, sin partir
// caracteres.
//
// Por qué hay que cortar en límites de carácter: el markdown del bot de grupo de WeCom tiene un límite estricto
// de 4096 **bytes** (no caracteres), y un carácter chino ocupa 3 bytes. Cortar directamente por bytes partiría un
// carácter chino en dos y daría UTF-8 no válido: la plataforma rechaza el mensaje completo o muestra cuadros
// ilegibles. Lo que se hace aquí es retroceder desde la posición del presupuesto hasta el byte inicial de rune
// más cercano (utf8.RuneStart reconoce los bytes de continuación 0b10xxxxxx).
//
// max<=0 significa sin límite. Tras truncar se agregan puntos suspensivos, salvo que max sea tan pequeño que no
// quepan.
func TruncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	budget := max - len(ellipsis)
	suffix := ellipsis
	if budget < 0 {
		// max es más corto que los puntos suspensivos: se renuncia a ellos y solo se trunca, para que el resultado no
		// termine superando max.
		budget = max
		suffix = ""
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// OneLine comprime un texto de varias líneas en una sola: colapsa todos los espacios en blanco y luego trunca por
// cantidad de caracteres. Se usa en la línea de título de los mensajes: los resúmenes suelen traer saltos de
// línea que, metidos tal cual en una tabla o un título, descomponen el diseño. max<=0 significa sin límite de
// longitud.
func OneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return TruncateRunes(s, max)
}

// TruncateRunes trunca s a un máximo de max caracteres (no bytes) y, si se excede, agrega puntos suspensivos.
// max<=0 significa sin límite.
//
// La diferencia con TruncateBytes es el criterio de la plataforma: WeCom limita por bytes y Telegram por
// caracteres. Usar el criterio equivocado no da error, solo deja el mensaje mucho más corto de lo esperado (en
// chino 1 carácter = 3 bytes, y cortar a 4096 por bytes deja apenas unos 1365 caracteres), así que hay que
// mantener ambas funciones y elegir según el canal.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + ellipsis
}

// TruncateHTML trunca un fragmento HTML por cantidad de caracteres y garantiza que no queden etiquetas a medias.
//
// Truncar HTML directamente por caracteres puede dejar etiquetas incompletas como `<a href="htt`, y el analizador
// de la plataforma o bien da error y rechaza todo el mensaje, o bien se traga el resto del cuerpo como valor del
// atributo. Lo que se hace aquí es: primero truncar por caracteres y luego revisar si al final hay un `<` sin
// cerrar; si lo hay, se retrocede hasta antes de él.
//
// No se equilibran etiquetas (completar </b> y similares): el analizador HTML de Telegram cierra solo las
// etiquetas abiertas, y equilibrarlas por cuenta propia obligaría a tratar comillas en atributos, comentarios y
// etiquetas autocerradas, una complejidad desproporcionada respecto del beneficio.
func TruncateHTML(s string, max int) string {
	if max <= 0 || len([]rune(s)) <= max {
		return s
	}
	cut := TruncateRunes(s, max)
	// Si al final queda un fragmento que empieza con `<` (no hay `>` después del último `<`), se retrocede hasta antes
	// del `<`.
	if lt := strings.LastIndex(cut, "<"); lt >= 0 && !strings.Contains(cut[lt:], ">") {
		cut = cut[:lt]
	}
	// Si al final queda una entidad HTML cortada (p. ej., `&amp;` cortada como `&amp`), también hay que retroceder.
	// En un analizador que solo acepta entidades, un fragmento así puede hacer que se rechace el **mensaje completo**:
	// los mensajes de resumen que superan el límite de longitud ya son habituales y no vale la pena perder toda la
	// notificación por eso.
	if amp := strings.LastIndex(cut, "&"); amp >= 0 && !strings.Contains(cut[amp:], ";") {
		cut = cut[:amp]
	}
	return cut
}

// packItemCount calcula cuántos elementos **completos** caben en el presupuesto, para empaquetar los mensajes de
// resumen por elementos enteros.
//
// Por qué por elementos enteros y no renderizar todo y luego truncar: truncar hace que los elementos de la segunda
// mitad desaparezcan sin dejar rastro, mientras sus registros de envío igual se marcan como entregados; no se nota
// en el mensaje ni en el historial de envíos, y la vulnerabilidad simplemente se pierde. Al empaquetar por
// elementos enteros, los que no caben se quedan en la base para el siguiente lote, y el kept que recibe el
// llamador es la cantidad realmente entregada en este mensaje.
//
// Parámetros: maxSize<=0 significa sin límite; reserve es lo que se aparta para el encabezado y el pie del mensaje;
// size se encarga de medir (cada plataforma tiene su criterio: WeCom/DingTalk por bytes, Telegram por caracteres;
// usar el equivocado no da error, solo comprime los mensajes en chino muy por debajo del límite);
// render convierte el elemento idx en su texto real: la longitud varía según el contenido y no se puede estimar.
//
// Devuelve al menos 1 (mientras queden elementos). Aunque un elemento sea larguísimo hay que enviarlo, con el
// truncado final del llamador como respaldo; si no, una vulnerabilidad demasiado larga dejaría todo el lote
// atascado para siempre.
func packItemCount(items []Item, maxSize, reserve int, footer string, size func(string) int, render func(Item, int) string) int {
	if maxSize <= 0 {
		return len(items)
	}
	budget := maxSize - reserve - size(footer)
	if budget < 0 {
		budget = 0
	}
	used := 0
	for i, it := range items {
		used += size(render(it, i))
		if used > budget && i > 0 {
			return i
		}
	}
	return len(items)
}

// byteSize / runeSize son los dos criterios de medida de packItemCount; tienen nombre para evitar que en las
// llamadas aparezca un closure func(s string) int a secas, con el que costaría ver de un vistazo qué criterio se usa.
func byteSize(s string) int { return len(s) }
func runeSize(s string) int { return utf8.RuneCountInString(s) }

// assetLine renderiza la lista de activos en una línea de texto; si hay más de limit, omite el resto e indica el
// total. Una vulnerabilidad puede estar anclada a decenas de activos y listarlos todos desbordaría el mensaje.
func assetLine(assets []string, limit int) string {
	if len(assets) == 0 {
		return ""
	}
	if limit <= 0 || len(assets) <= limit {
		return strings.Join(assets, ", ")
	}
	return strings.Join(assets[:limit], ", ") + " y otros (" + itoa(len(assets)) + " en total)"
}

// itoa es un alias corto de strconv.Itoa, solo para armar textos visibles y no importar strconv por todas partes.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
