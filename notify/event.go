package notify

// Snapshot es el contrato de la columna JSONB notification_events.snapshot. Escribe la transacción de la capa
// db que guarda la vulnerabilidad; leen el motor de envíos y el filtrado de la capa server. Se define en este
// paquete porque es la carga útil del «dominio de notificaciones»: db solo la serializa, sin entender qué
// significan los campos.
//
// Por qué se guardan campos de la vulnerabilidad de forma redundante en vez de consultarlos al renderizar:
// después, a la vulnerabilidad se le puede cambiar el nombre, el nivel o el estado, y el aviso debe reflejar la
// conclusión **en el momento del hecho**; consultar de nuevo llevaría al engaño peligroso de «luego la
// bajaron a low». Además, así el fan-out y el renderizado no necesitan hacer JOIN de findings/tasks/assets.
type Snapshot struct {
	// Tipo de evento: finding_created / finding_status_changed
	Kind      string  `json:"kind"`
	FindingID int64   `json:"finding_id"`
	TaskID    int64   `json:"task_id"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	AssetIDs  []int64 `json:"asset_ids"`
	// Solo tiene valor cuando kind=finding_status_changed.
	FromStatus string `json:"from_status,omitempty"`
	ToStatus   string `json:"to_status,omitempty"`
}

// Item es una vulnerabilidad por notificar, que el canal renderiza.
type Item struct {
	FindingID int64
	Name      string
	VulnClass string
	Severity  string
	Summary   string
	// Assets son los nombres para mostrar de los activos ya resueltos (p. ej., dominio/IP). Los rellena la capa
	// server: este paquete no toca la base de datos y no puede obtenerlos.
	Assets []string
	// DetailURL es el enlace al detalle de la vulnerabilidad; vacío significa que no se configuró public_base_url y
	// se omite al renderizar.
	DetailURL string
	// Solo para eventos de cambio de estado; si ambos tienen valor se renderiza «Pendiente → Corregida».
	FromStatus string
	ToStatus   string
}

// IsStatusChange informa si el elemento es un evento de cambio de estado.
func (i Item) IsStatusChange() bool { return i.FromStatus != "" || i.ToStatus != "" }

// Title devuelve el título para mostrar del elemento: primero el name puesto a mano; si falta, el tipo de
// vulnerabilidad vulnclass; si ambos están vacíos, un texto de relleno. Nunca se emite un título vacío.
func (i Item) Title() string {
	if i.Name != "" {
		return i.Name
	}
	if i.VulnClass != "" {
		return i.VulnClass
	}
	return "(Vulnerabilidad sin nombre)"
}

// Message es el contenido completo de un envío por un canal.
type Message struct {
	// En un aviso individual la longitud es 1; en un aviso de resumen (digest) es un lote completo.
	// Un slice vacío no es válido; el llamador debe garantizar al menos un elemento.
	Items []Item
	// Con Batch=true se renderiza como mensaje de resumen (otro título, con ventana de tiempo y cantidad).
	Batch bool
	// WindowMinutes es el periodo del resumen (en minutos); solo se usa con Batch=true, en el texto «Últimos N minutos».
	// Se pasa a propósito desde la configuración en lugar de calcular time.Since al renderizar: así el
	// renderizado es determinista y fácil de probar.
	WindowMinutes int
	// HomeURL es la dirección del panel de la plataforma (public_base_url global); si está vacía no se incluye el
	// acceso al panel.
	HomeURL string
}
