// Package notify implementa la capa de adaptadores de los canales de aviso por mensajería instantánea / correo
// de las vulnerabilidades descubiertas.
//
// Capas: este paquete es un **paquete hoja** y solo depende de la biblioteca estándar. No conoce la base de datos
// ni a server. La configuración del canal llega como map[string]any (corresponde a la columna JSONB
// notification_channels.config) y el contenido por enviar llega como Message. La ventaja de separarlo así es que
// las partes donde es realmente fácil equivocarse (cálculo de firmas, truncado UTF-8, evaluación de filtros) se
// pueden probar de forma unitaria sin PostgreSQL, y al anfitrión solo le queda orquestar desde server.
//
// Convención de concurrencia: las implementaciones de Channel deben ser **sin estado**. Varias configuraciones de
// canal (e incluso varias instancias de bot del mismo canal) reutilizan a la vez una misma instancia de Channel;
// todas las credenciales llegan por el parámetro cfg y no se permite guardar cosas como la URL del webhook en
// campos de la propia implementación.
package notify

// Identificadores de tipo de canal. Sus valores son también el conjunto válido de notification_channels.kind, que
// valida una lista blanca en server (igual que findings.status; no se usa un CHECK en la base para que sea fácil
// agregar canales después).
const (
	KindDingTalk = "dingtalk" // bot personalizado de DingTalk
	KindFeishu   = "feishu"   // bot personalizado de Feishu (incluido Lark)
	KindWeCom    = "wecom"    // bot de grupo de WeCom
	KindWebhook  = "webhook"  // Webhook genérico: método, encabezados y plantilla JSON personalizados
	KindTelegram = "telegram" // Telegram Bot API
	KindEmail    = "email"    // correo SMTP
)

// Tipos de evento; corresponden a notification_events.kind.
const (
	EventFindingCreated       = "finding_created"
	EventFindingStatusChanged = "finding_status_changed"
)

// InitKind es el valor de respaldo para un kind vacío en config.
const InitKind = KindDingTalk

// severityRank asigna a cada nivel de vulnerabilidad un ordinal comparable. Los niveles desconocidos dan 0, así
// que cualquier min_severity los deja fuera: ante la duda no se envía, para evitar una avalancha de falsas alarmas.
var severityRank = map[string]int{
	"low":      1,
	"medium":   2,
	"high":     3,
	"critical": 4,
}

// SeverityRank devuelve el ordinal del nivel; 0 si el nivel es desconocido.
func SeverityRank(severity string) int { return severityRank[severity] }

// SeverityLabel devuelve el nombre del nivel en español con emoji, para el título del mensaje y el color de la
// tarjeta. Los niveles desconocidos se devuelven tal cual, sin inventar nada.
func SeverityLabel(severity string) string {
	switch severity {
	case "critical":
		return "🔴 Crítica"
	case "high":
		return "🟠 Alta"
	case "medium":
		return "🟡 Media"
	case "low":
		return "🔵 Baja"
	default:
		return severity
	}
}

// StatusLabel traduce al español el estado de tratamiento, para los mensajes de cambio de estado.
func StatusLabel(status string) string {
	switch status {
	case "pending":
		return "Pendiente"
	case "in_progress":
		return "En proceso"
	case "confirmed":
		return "Confirmado"
	case "resolved":
		return "Resuelta"
	case "fixed":
		return "Corregida"
	case "false_positive":
		return "Falso positivo"
	case "ignored":
		return "Ignorada"
	case "duplicate":
		return "Duplicada"
	case "risk_accepted":
		return "Riesgo aceptado"
	default:
		return status
	}
}

// AtLeast determina si severity alcanza el umbral min. Con min vacío no hay umbral y siempre pasa.
// Ojo: un severity desconocido tiene ordinal 0 y cualquier min no vacío lo rechaza (ver el comentario de
// severityRank).
func AtLeast(severity, min string) bool {
	if min == "" {
		return true
	}
	return SeverityRank(severity) >= SeverityRank(min)
}
