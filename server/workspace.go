package server

import (
	"bytes"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Gestor de archivos del espacio de trabajo: explorar / ver / editar / descargar / subir / eliminar en el
// directorio de trabajo compartido (s.m.dir), donde todos los agentes escriben sus artefactos. Todas las rutas
// quedan confinadas a la raíz del directorio de trabajo (ni ".." ni los enlaces simbólicos pueden salir de
// ella). Todos los endpoints están detrás de requireAuth (consulta Handler()).

const (
	maxWorkspaceRead   = 2 << 20   // 2 MiB: los archivos más grandes no se incluyen en la respuesta para verlos/editarlos (hay que descargarlos)
	maxWorkspaceUpload = 512 << 20 // 512 MiB por solicitud de subida
)

// wsPath normaliza una ruta enviada por el usuario a una relativa al directorio de trabajo ("." es
// la propia raíz); ".." nunca puede subir por encima de ella. Esto es solo léxico: todos los
// accesos pasan por os.Root, que también rechaza los enlaces simbólicos que salen del directorio de
// trabajo; los agentes pueden crearlos, y jwt.key está fuera de él.
func wsPath(rel string) string {
	clean := filepath.Clean("/" + strings.TrimPrefix(strings.TrimSpace(rel), "/"))
	if clean == "/" {
		return "."
	}
	return filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(clean), "/"))
}

// wsRel devuelve un wsPath como lo muestra la API (barras normales, "" para la raíz).
func wsRel(p string) string {
	if p == "." {
		return ""
	}
	return filepath.ToSlash(p)
}

// wsOpen abre el directorio de trabajo como raíz confinada, o escribe la respuesta de error.
func (s *Server) wsOpen(w http.ResponseWriter) *os.Root {
	root, err := os.OpenRoot(s.m.dir)
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil
	}
	return root
}

type wsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // milisegundos unix
}

// GET /api/workspace/list?path=<rel>
func (s *Server) wsList(w http.ResponseWriter, r *http.Request) {
	p := wsPath(r.URL.Query().Get("path"))
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	fi, err := root.Stat(p)
	if err != nil {
		writeErr(w, 404, "La ruta no existe")
		return
	}
	if !fi.IsDir() {
		writeErr(w, 400, "No es un directorio")
		return
	}
	ents, err := fs.ReadDir(root.FS(), filepath.ToSlash(p))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]wsEntry, 0, len(ents))
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, wsEntry{
			Name:  e.Name(),
			Path:  wsRel(filepath.Join(p, e.Name())),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	// Los directorios van primero; cada grupo se ordena por nombre.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	writeJSON(w, 200, map[string]any{"path": wsRel(p), "entries": out})
}

// GET /api/workspace/read?path=<rel> — texto en la respuesta para ver/editar. Los archivos binarios o
// demasiado grandes devuelven {binary:true}/{too_large:true} sin contenido (usa download en su lugar).
func (s *Server) wsRead(w http.ResponseWriter, r *http.Request) {
	p := wsPath(r.URL.Query().Get("path"))
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	fi, err := root.Stat(p)
	if err != nil {
		writeErr(w, 404, "El archivo no existe")
		return
	}
	if fi.IsDir() {
		writeErr(w, 400, "Es un directorio; no se puede leer como archivo")
		return
	}
	if !fi.Mode().IsRegular() { // un FIFO o un dispositivo bloquearía la solicitud
		writeErr(w, 400, "No es un archivo regular")
		return
	}
	if fi.Size() > maxWorkspaceRead {
		writeJSON(w, 200, map[string]any{"path": wsRel(p), "size": fi.Size(), "too_large": true, "binary": true})
		return
	}
	data, err := root.ReadFile(p)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, 200, map[string]any{"path": wsRel(p), "size": fi.Size(), "binary": true})
		return
	}
	writeJSON(w, 200, map[string]any{"path": wsRel(p), "size": fi.Size(), "binary": false, "content": string(data)})
}

// POST /api/workspace/write  {path, content} — crea/sobrescribe un archivo de texto.
func (s *Server) wsWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	p := wsPath(req.Path)
	if p == "." {
		writeErr(w, 400, "Ruta no válida")
		return
	}
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	if fi, err := root.Stat(p); err == nil && !fi.Mode().IsRegular() {
		writeErr(w, 400, "El destino no es un archivo regular")
		return
	}
	if err := root.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := root.WriteFile(p, []byte(req.Content), 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": wsRel(p)})
}

// POST /api/workspace/mkdir  {path}
func (s *Server) wsMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	p := wsPath(req.Path)
	if p == "." {
		writeErr(w, 400, "Ruta no válida")
		return
	}
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	if err := root.MkdirAll(p, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": wsRel(p)})
}

// DELETE /api/workspace/delete?path=<rel> — elimina un archivo o un árbol de directorios
// (confinado al directorio de trabajo; la propia raíz no se puede eliminar).
func (s *Server) wsDelete(w http.ResponseWriter, r *http.Request) {
	p := wsPath(r.URL.Query().Get("path"))
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	if p == "." {
		writeErr(w, 400, "No se puede eliminar el directorio raíz del espacio de trabajo")
		return
	}
	// Lstat: un enlace se elimina como tal, apunte a donde apunte.
	if _, err := root.Lstat(p); err != nil {
		writeErr(w, 404, "La ruta no existe")
		return
	}
	if err := root.RemoveAll(p); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// GET /api/workspace/download?path=<rel> — transmite un archivo como adjunto.
func (s *Server) wsDownload(w http.ResponseWriter, r *http.Request) {
	p := wsPath(r.URL.Query().Get("path"))
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	fi, err := root.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		writeErr(w, 404, "El archivo no existe")
		return
	}
	f, err := root.Open(p)
	if err != nil {
		writeErr(w, 404, "El archivo no existe")
		return
	}
	defer f.Close()
	name := filepath.Base(p)
	// filename* (RFC 5987) conserva intactos los nombres no ASCII; filename simple es el respaldo.
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(name)+"\"; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// POST /api/workspace/upload?path=<dir> — campo "file" de formulario multipart (uno o más).
func (s *Server) wsUpload(w http.ResponseWriter, r *http.Request) {
	dir := wsPath(r.URL.Query().Get("path"))
	root := s.wsOpen(w)
	if root == nil {
		return
	}
	defer root.Close()
	if fi, err := root.Stat(dir); err != nil || !fi.IsDir() {
		writeErr(w, 400, "El directorio de destino no existe")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkspaceUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "No se pudo procesar la carga o supera el límite de tamaño: "+err.Error())
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "Falta el archivo (campo file del formulario)")
		return
	}
	saved := 0
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename) // quita cualquier componente de ruta
		if name == "" || name == "." || name == ".." {
			continue
		}
		if err := saveUpload(root, hdr, filepath.Join(dir, name)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		saved++
	}
	writeJSON(w, 200, map[string]any{"uploaded": saved})
}

// saveUpload guarda un archivo subido en dest, relativo a root.
func saveUpload(root *os.Root, hdr *multipart.FileHeader, dest string) error {
	src, err := hdr.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := root.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

// sanitizeFilename quita los caracteres no seguros para el nombre de archivo en Content-Disposition.
func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\"", "")
	name = strings.ReplaceAll(name, "\\", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\r", "")
	return name
}
