package notify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Filter es el contrato de la columna JSONB notification_channels.filter: las condiciones de filtrado de una
// instancia de canal. Todos los campos son opcionales y omitirlos equivale a «no filtrar», que es justo la
// semántica de respaldo ante una configuración malformada; ver ParseFilter.
type Filter struct {
	// MinSeverity es el umbral mínimo de nivel (low/medium/high/critical); vacío = sin umbral.
	MinSeverity string `json:"min_severity"`
	// TaskIDs / AssetIDs: un arreglo vacío significa sin límite; si tiene valores, el evento debe tener
	// intersección con él.
	TaskIDs  []int64 `json:"task_ids"`
	AssetIDs []int64 `json:"asset_ids"`
	// VulnClassInclude vacío acepta todo; si tiene valores, vulnclass debe coincidir con alguna palabra clave.
	// VulnClassExclude excluye en cuanto coincide alguna palabra clave (excluir tiene prioridad sobre incluir).
	// La coincidencia es por subcadena sin distinguir mayúsculas; es más segura que una expresión regular: un
	// regex mal escrito por el usuario no dejará el canal inactivo en silencio.
	VulnClassInclude []string `json:"vulnclass_include"`
	VulnClassExclude []string `json:"vulnclass_exclude"`
	// OnStatusChange decide si el canal recibe eventos de cambio de estado de vulnerabilidades (solo tiene sentido
	// en modo realtime).
	OnStatusChange bool `json:"on_status_change"`
}

// ParseFilter interpreta la configuración de filtrado del canal.
//
// **Nunca devuelve error.** Es una decisión de diseño deliberada: si las condiciones están malformadas, siempre
// se degrada al Filter de valor cero (= no filtrar = todo coincide), porque en un sistema de avisos de
// vulnerabilidades **es mucho mejor enviar uno de más que omitir en silencio uno de nivel alto**. Convertir un
// fallo de interpretación en «no enviar» equivaldría a darle al usuario un canal que parece bien configurado y
// en realidad no envía nada: el peor modo de fallo posible.
func ParseFilter(raw []byte) Filter {
	var f Filter
	if len(raw) == 0 {
		return f
	}
	// Si falla la interpretación, f conserva el valor cero, es decir, no filtra.
	_ = json.Unmarshal(raw, &f)
	return f
}

// ValidMinSeverity informa si s es un umbral de nivel válido (cadena vacía = sin umbral).
func ValidMinSeverity(s string) bool {
	if s == "" {
		return true
	}
	_, ok := severityRank[s]
	return ok
}

// Validate valida los campos de la configuración de filtrado con **valores restringidos**; se llama al guardar
// el canal.
//
// Por qué hay que bloquearlo al escribir: ante un umbral desconocido, Match evalúa `rank >= 0`, que siempre es
// verdadero; es decir, con un solo error de tecleo en min_severity ("hgih") el filtro **deja de funcionar en
// silencio** y pasa a «enviar todo». Va en la misma dirección que el criterio de este paquete, «mejor enviar
// de más que omitir» (no se pierde nada), pero la consecuencia es que el usuario cree que tiene avisos por
// nivel y en realidad está volcando todas las vulnerabilidades en el grupo, sin ninguna señal de que lo
// configuró mal. Esta clase de «degradación silenciosa» es justo lo que hay que frenar en la entrada.
//
// Ojo: Validate solo se usa en la ruta de **escritura**. La ruta de lectura sigue con la semántica tolerante de
// ParseFilter, para que un valor incorrecto ya presente en datos históricos no impida leer el canal entero.
func (f Filter) Validate() error {
	if !ValidMinSeverity(f.MinSeverity) {
		return fmt.Errorf("El nivel mínimo %q no es válido; opciones: low / medium / high / critical, o vacío para no limitar", f.MinSeverity)
	}
	return nil
}

// Match decide si un evento debe entregarse a un canal con estas condiciones de filtrado.
//
// **Nunca devuelve error**, por la misma razón que ParseFilter: cualquier anomalía interna se trata como «coincide».
// Orden de evaluación: tipo de evento → umbral de nivel → alcance de tareas/activos → palabras clave del tipo
// de vulnerabilidad.
func Match(f Filter, s Snapshot) bool {
	// Los eventos de cambio de estado solo llegan a los canales que lo activan de forma explícita. Está desactivado
	// por defecto porque la gran mayoría entiende por «aviso» que «se descubrió una vulnerabilidad nueva», y no un
	// seguimiento minucioso de cada transición de estado.
	if s.Kind == EventFindingStatusChanged && !f.OnStatusChange {
		return false
	}
	if !AtLeast(s.Severity, f.MinSeverity) {
		return false
	}
	if len(f.TaskIDs) > 0 && !slices.Contains(f.TaskIDs, s.TaskID) {
		return false
	}
	if len(f.AssetIDs) > 0 && !intersectsInt(f.AssetIDs, s.AssetIDs) {
		return false
	}
	// La exclusión va primero: basta coincidir con una palabra clave excluida para quedar fuera, aunque también
	// coincida con la lista de inclusión.
	if len(f.VulnClassExclude) > 0 && containsAnyFold(s.VulnClass, f.VulnClassExclude) {
		return false
	}
	if len(f.VulnClassInclude) > 0 && !containsAnyFold(s.VulnClass, f.VulnClassInclude) {
		return false
	}
	return true
}

func intersectsInt(a, b []int64) bool {
	// Con conjuntos pequeños basta un recorrido lineal; ambos lados son del orden de «unas decenas marcadas a mano»
	// y construir un map costaría más de lo que ahorra.
	for _, v := range b {
		if slices.Contains(a, v) {
			return true
		}
	}
	return false
}

// containsAnyFold informa si s contiene alguna de las palabras de keywords (sin distinguir mayúsculas).
func containsAnyFold(s string, keywords []string) bool {
	lower := strings.ToLower(s)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
