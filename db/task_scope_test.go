package db

import "testing"

// TestStripHostPort cubre la eliminación del puerto en ip:port / [ipv6]:port que usa la ruta de
// alcance ip/cidr, para que un objetivo como "10.0.188.136:3000" ya no devuelva 404.
func TestStripHostPort(t *testing.T) {
	cases := []struct{ in, want string }{
		{"10.0.188.136:3000", "10.0.188.136"},          // el caso de IP reportado
		{"10.0.188.136", "10.0.188.136"},               // IPv4 sola, sin cambios
		{"[2001:db8::1]:8080", "2001:db8::1"},          // IPv6 entre corchetes + puerto
		{"2001:db8::1", "2001:db8::1"},                 // IPv6 sola, sin cambios (contiene dos puntos)
		{" 1.2.3.4:80 ", "1.2.3.4"},                    // recorta los espacios de los extremos
		{"example.com:443", "example.com"},             // dominio + puerto → solo el host
		{"api.example.com:8080", "api.example.com"},    // subdominio + puerto
		{"example.com", "example.com"},                 // dominio solo, sin cambios
	}
	for _, c := range cases {
		if got := stripHostPort(c.in); got != c.want {
			t.Errorf("stripHostPort(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
