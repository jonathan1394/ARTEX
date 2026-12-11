package server

import (
	"net/http"
	"strings"
	"time"
)

const (
	// maxAuthBody limita las rutas a las que cualquiera en la red puede llegar sin una
	// sesión; solo llevan un nombre de usuario y contraseñas.
	maxAuthBody = 16 << 10
	// maxAPIBody es el tope para todas las demás solicitudes de la API. Los manejadores que tienen
	// un límite propio más estricto lo siguen aplicando además de este.
	maxAPIBody = 32 << 20
	// authBodyTimeout impide que un cliente sin autenticar mantenga una conexión
	// abierta enviando su cuerpo a cuentagotas.
	authBodyTimeout = 15 * time.Second
)

// uploadRoutes reciben archivos y establecen su propio límite, más grande.
var uploadRoutes = map[string]bool{
	"/api/workspace/upload": true,
	"/api/chat/upload":      true,
	"/api/skills/upload":    true,
}

// limitBodies limita los cuerpos de las solicitudes antes de que cualquier manejador los
// decodifique, para que una sola solicitud no pueda agotar la memoria del servidor.
func limitBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			switch {
			case strings.HasPrefix(r.URL.Path, "/api/auth/"):
				// Mejor esfuerzo: net/http limpia el plazo antes de la siguiente solicitud.
				_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(authBodyTimeout))
				r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
			case !uploadRoutes[r.URL.Path]:
				r.Body = http.MaxBytesReader(w, r.Body, maxAPIBody)
			}
		}
		next.ServeHTTP(w, r)
	})
}
