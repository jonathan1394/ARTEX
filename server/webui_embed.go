//go:build embedui

package server

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// webuiDist contiene la interfaz exportada como sitio estático (compilada con
// `cd web && npm run build:static` y copiada después a server/webui/dist). Solo se incluye
// en el binario al compilar con `-tags embedui`. El prefijo `all:` es
// obligatorio para que se incluya el directorio de recursos `_next/` de Next (empieza con guion bajo).
//
//go:embed all:webui/dist
var webuiDist embed.FS

// webuiHandler sirve la SPA integrada. Es público (sin JWT): la autenticación se exige
// en el cliente y en /api. Sirve los archivos index.html exportados de cada ruta y
// recurre a index.html para que el enrutamiento del cliente siga resolviendo las rutas desconocidas.
func (s *Server) webuiHandler() http.Handler {
	root, err := fs.Sub(webuiDist, "webui/dist")
	if err != nil {
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		// 1) archivo exacto (recursos: _next/*, favicon.ico, ...)
		// 2) directorio de ruta → <p>/index.html (exportación con trailingSlash)
		// 3) <p>.html
		// 4) respaldo de la SPA → index.html (lo resuelve el enrutador del cliente)
		for _, cand := range []string{p, p + "/index.html", p + ".html"} {
			if serveFileIfExists(w, r, root, cand) {
				return
			}
		}
		http.ServeFileFS(w, r, root, "index.html")
	})
}

// serveFileIfExists sirve name desde fsys cuando existe como archivo normal.
func serveFileIfExists(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) bool {
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	st, statErr := f.Stat()
	_ = f.Close()
	if statErr != nil || st.IsDir() {
		return false
	}
	http.ServeFileFS(w, r, fsys, name)
	return true
}
