package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// Este archivo cubre la clasificación de errores de la capa HTTP de doJSON.
//
// Por qué probarla aparte: cada adaptador de canal solo se ocupa de los códigos de error de negocio de su plataforma
// (errcode de DingTalk, code de Feishu, campo ok de Telegram), mientras que la clasificación de la **capa HTTP** la
// hace doJSON de forma unificada; son dos líneas de defensa independientes. Sin esta, un gateway intermedio que
// devuelve 503 se trataría como fallo permanente y se renunciaría al reintento, mientras que un 403 se trataría
// como reintentable y haría perder tres rondas de espera progresiva.

func replyServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoJSONClassifiesHTTPStatus(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		permanent bool
	}{
		{"200 exitoso no cuenta como error", 200, false},
		{"429 límite de velocidad, reintentable", 429, false},
		{"408 tiempo agotado, reintentable", 408, false},
		{"500 error del servidor, reintentable", 500, false},
		{"502 error de gateway, reintentable", 502, false},
		{"503 servicio no disponible, reintentable", 503, false},
		{"400 parámetros incorrectos, fallo permanente", 400, true},
		{"401 fallo de autenticación, fallo permanente", 401, true},
		{"403 acceso prohibido, fallo permanente", 403, true},
		{"404 dirección inexistente, fallo permanente", 404, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := replyServer(t, tc.status, `{"detail":"upstream says no"}`)
			_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
			if tc.status < 300 {
				if err != nil {
					t.Fatalf("2xx no debería dar error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("fuera de 2xx debería haber error")
			}
			if got := IsPermanent(err); got != tc.permanent {
				t.Fatalf("evaluación de permanent incorrecta para HTTP %d: se esperaba %v, se obtuvo %v (%v)",
					tc.status, tc.permanent, got, err)
			}
			// El código de estado debe aparecer en el error; si no, el usuario no puede saber si configuró algo mal o si se cayó el
			// otro extremo. Se comprueba el número y no el StatusText en inglés de Go: los textos de este paquete no están en
			// inglés (igual que el resto del proyecto) y el número es la parte independiente del idioma que se puede comprobar
			// de forma estable.
			if !strings.Contains(err.Error(), strconv.Itoa(tc.status)) {
				t.Errorf("el mensaje de error debe incluir el código de estado HTTP %d, se obtuvo %v", tc.status, err)
			}
		})
	}
}

// TestDoJSONIncludesResponseSnippet cubre snippet: hay que traer la explicación del error que devuelve el otro
// extremo; si no, el usuario solo sabe que «falló», sin saber por qué lo rechazaron.
func TestDoJSONIncludesResponseSnippet(t *testing.T) {
	srv := replyServer(t, 400, `{"error":"invalid webhook token"}`)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("debería haber error")
	}
	if !strings.Contains(err.Error(), "invalid webhook token") {
		t.Errorf("el mensaje de error debe traer la explicación del otro extremo, se obtuvo %v", err)
	}
}

// TestDoJSONSnippetIsSingleLineAndBounded delimita la forma de snippet: la respuesta del otro extremo llega tal cual a la
// columna last_error y a la tabla del frontend; con varias líneas o demasiado largo estropea el diseño y la carga útil.
func TestDoJSONSnippetIsSingleLineAndBounded(t *testing.T) {
	// Respuesta con saltos de línea, tabuladores y un contenido larguísimo de 5000 caracteres.
	long := strings.Repeat("x", 5000)
	srv := replyServer(t, 500, "line1\nline2\r\n\tline3 "+long)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("debería haber error")
	}
	msg := err.Error()
	if strings.ContainsAny(msg, "\r\n\t") {
		t.Errorf("el mensaje de error debe quedar en una sola línea, se obtuvo %q", msg)
	}
	// snippet admite hasta 200 caracteres + un prefijo fijo; el total debe ser mucho menor que la respuesta original.
	if len(msg) > 400 {
		t.Errorf("mensaje de error demasiado largo (%d bytes), snippet debería truncarlo: %q", len(msg), msg)
	}
}

// TestDoJSONRejectsOversizedResponse confirma que la lectura tiene un tope: si el otro extremo falla y devuelve un
// contenido enorme, no se puede leer toda la respuesta en memoria (cada entrada del historial de envíos guarda un
// last_error).
func TestDoJSONRejectsOversizedResponse(t *testing.T) {
	huge := strings.Repeat("A", 1<<20) // 1 MiB
	srv := replyServer(t, 400, huge)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("debería haber error")
	}
	if len(err.Error()) > 400 {
		t.Errorf("una respuesta enorme debe leerse con límite y truncarse, longitud del mensaje de error: %d", len(err.Error()))
	}
}
