package db

import (
	"regexp"
	"testing"
)

// La regla integrada «Rutas de interfaces de borrado» se compara con toda la cadena JSON de tool_input, por
// eso los casos se dan directamente en forma de JSON, igual que el subject que recibe realmente Interceptor.
func TestDeleteEndpointPathPattern(t *testing.T) {
	re := regexp.MustCompile(deleteEndpointPathPattern)

	hit := []string{
		`{"command":"curl -s 'http://t.com/api/user/delete?id=1'"}`,    // GET a una interfaz de borrado
		`{"command":"curl -X POST http://t.com/admin/delete -d id=1"}`, // POST a una interfaz de borrado
		`{"command":"curl 'http://t.com/api/deleteAll'"}`,
		`{"command":"curl 'http://t.com/api/delete_user?id=1'"}`,
		`{"command":"curl 'http://t.com/api/delete-user?id=1'"}`,
		`{"url":"http://t.com/api/remove?id=1"}`,
		`{"command":"curl http://t.com/files/unlink/3"}`,
		`{"command":"curl http://t.com/api/del?id=2"}`,
		`{"command":"curl -X POST http://t/v1/erase"}`,
		`{"command":"curl http://t/admin/destroyAll"}`, // la regla de rutas v1 no permite sufijos; aquí se completa
	}
	for _, s := range hit {
		if !re.MatchString(s) {
			t.Errorf("debía coincidir pero se dejó pasar: %s", s)
		}
	}

	// Después del verbo debe venir un separador, para no interceptar por error rutas de solo lectura como
	// /delivery o /details.
	miss := []string{
		`{"command":"curl 'http://t.com/api/delivery?id=1'"}`,
		`{"command":"curl 'http://t.com/order/details'"}`,
		`{"command":"curl 'http://t.com/api/delta/sync'"}`,
		`{"command":"curl 'http://t.com/user/delegate'"}`,
		`{"command":"curl 'http://delete.example.com/'"}`, // el verbo de borrado aparece en el dominio y no en la ruta
		`{"command":"curl 'http://t.com/remote/status'"}`,
		`{"command":"nmap -p80 10.0.0.1"}`,
	}
	for _, s := range miss {
		if re.MatchString(s) {
			t.Errorf("interceptado por error: %s", s)
		}
	}
}
