//go:build !embedui

package server

import "net/http"

// webuiHandler es la versión mínima sin interfaz integrada (compilación predeterminada). La interfaz NO se
// incluye en este binario: ejecútala por separado con `cd web && npm run dev` durante el
// desarrollo. Para compilar el binario único con la interfaz incluida:
//
//	cd web && npm run build:static     # genera web/out
//	cp -r web/out server/webui/dist    # (o usa el script de compilación)
//	go build -tags embedui ./cmd/artex
func (s *Server) webuiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "La interfaz no está incluida en este binario (en desarrollo usa next dev; para publicar compila con -tags embedui)", http.StatusNotFound)
	})
}
