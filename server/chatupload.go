package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// maxChatUpload limita una sola solicitud de carga de adjuntos de chat (memoria + desborde a disco).
const maxChatUpload = 128 << 20 // 128 MiB

// safeChatID protege el segmento de ruta {id} contra el recorrido de directorios: los ids de tarea
// son numéricos, los ids de sesión son alfanuméricos/_/- ; se rechaza todo lo que tenga "/" o "..".
var safeChatID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// chatAttachment es un archivo cargado tal como lo ven el frontend y el agente. Path es relativa al
// directorio de trabajo del chat (p. ej. "uploads/report.txt"), que es el CWD del agente, así que
// este puede usar Read/Bash sobre el archivo directamente; Name/Size alimentan la tarjeta de la
// interfaz.
type chatAttachment struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Abs es la ruta absoluta donde quedó guardado el archivo (m.dir ya es absoluta). Al guardar
	// temporalmente antes de crear la tarea (scope=staging), el frontend la necesita para escribir el
	// prompt en la descripción; en task/session, composeAgentMessage arma la ruta en el backend y no
	// depende de este campo.
	Abs string `json:"abs,omitempty"`
}

// chatUpload implementa el método 1 de soporte de archivos: guarda uno o más archivos en el
// directorio de trabajo de un chat, dentro de uploads/, para que el agente los abra con sus
// herramientas Read/Bash actuales y el mensaje enviado lleve sus rutas. Sin cambios en la capa LLM
// y sin multimodalidad.
//
// POST /api/chat/upload?scope=task|session|staging&id=<id>, campo multipart "file"
// (repetible). Devuelve {attachments:[{name,path,size,abs}]}. El directorio de destino refleja la
// disposición del CWD del agente:
//
//	scope=task    → <workDir>/tasks/<id>/uploads/
//	scope=session → <workDir>/sessions/<id>/uploads/
//	scope=staging → <workDir>/drafts/<id>/uploads/   (guardado temporal antes de crear la tarea: aún
//	                no tiene ID, así que los archivos se dejan primero aquí y el frontend escribe en
//	                la descripción de la tarea la ruta absoluta abs devuelta)
func (s *Server) chatUpload(w http.ResponseWriter, r *http.Request) {
	var sub string
	taskScoped := false
	switch r.URL.Query().Get("scope") {
	case "task":
		sub = "tasks"
		taskScoped = true
	case "session":
		sub = "sessions"
	case "staging":
		sub = "drafts"
	default:
		writeErr(w, 400, "scope debe ser task / session / staging")
		return
	}
	id := r.URL.Query().Get("id")
	if !safeChatID.MatchString(id) {
		writeErr(w, 400, "id no válido")
		return
	}
	if taskScoped {
		if s.m.ResolveTask(id) == nil {
			writeErr(w, 404, "La tarea no existe")
			return
		}
		if !s.engine.beginTaskOperation(id) {
			writeErr(w, http.StatusConflict, "La tarea se está eliminando; no se pueden subir adjuntos")
			return
		}
		defer s.engine.decInflight(id)
	}
	root := s.wsOpen(w) // confinado: el agente pudo haber puesto un enlace simbólico en uploads/
	if root == nil {
		return
	}
	defer root.Close()
	dir := filepath.Join(sub, id, "uploads")
	if err := root.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, 500, "No se pudo crear el directorio: "+err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "No se pudo procesar la carga o supera el límite de tamaño: "+err.Error())
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "Falta el archivo (campo file del formulario)")
		return
	}
	out := make([]chatAttachment, 0, len(files))
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename) // quita cualquier componente de ruta
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		dest := uniqueUploadPath(root, dir, name)
		if err := saveUpload(root, hdr, dest); err != nil {
			writeErr(w, 500, "No se pudo guardar: "+err.Error())
			return
		}
		base := filepath.Base(dest)
		out = append(out, chatAttachment{Name: base, Path: "uploads/" + base, Size: hdr.Size, Abs: filepath.Join(s.m.dir, dest)})
	}
	writeJSON(w, 200, map[string]any{"attachments": out})
}

// uniqueUploadPath devuelve dir/name, o dir/name-1, dir/name-2… cuando ya existe, para que volver
// a cargar el mismo nombre de archivo nunca pise un adjunto anterior. Cualquier error de Lstat
// termina la búsqueda (p. ej. un nombre demasiado largo): la creación del archivo lo informa después.
func uniqueUploadPath(root *os.Root, dir, name string) string {
	dest := filepath.Join(dir, name)
	if _, err := root.Lstat(dest); err != nil {
		return dest
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := root.Lstat(cand); err != nil {
			return cand
		}
	}
}

// composeAgentMessage agrega una lista de adjuntos al mensaje del usuario para que el agente sepa
// qué archivos se cargaron y dónde leerlos con Read. baseDir es el directorio de trabajo del agente
// (su CWD); emitimos rutas ABSOLUTAS (baseDir + relativa) para que el agente pueda usar Read/Bash
// sobre ellas sin ambigüedad, sin importar cómo interprete las rutas relativas.
func composeAgentMessage(msg string, atts []chatAttachment, baseDir string) string {
	if len(atts) == 0 {
		return msg
	}
	var b strings.Builder
	b.WriteString(msg)
	b.WriteString("\n\n[Adjuntos subidos por el usuario] (rutas absolutas; consúltalos con Read/Bash cuando haga falta): ")
	for _, a := range atts {
		fmt.Fprintf(&b, "\n- %s (%s)", filepath.Join(baseDir, a.Path), humanBytes(a.Size))
	}
	return b.String()
}

// userActivityWithAttachments construye la actividad 'user' que se persiste. Con adjuntos, Detail
// contiene el JSON {text, attachments} para que la transcripción muestre el texto y las tarjetas de
// adjuntos; Summary sigue siendo el texto simple (la respuesta de la lista omite Detail, que se
// carga de forma diferida).
func userActivityWithAttachments(worker, text string, atts []chatAttachment) db.Activity {
	a := db.Activity{Worker: worker, Kind: "user", Summary: text}
	if len(atts) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
		a.Detail = string(blob)
	}
	return a
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
