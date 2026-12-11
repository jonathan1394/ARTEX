package report

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
)

// Renderizado para la opción de exportar de la página de hallazgos: convierte un lote de
// filas de la tabla findings en un Markdown consolidado, un Markdown individual o un CSV.
// El JSON lo serializa directamente la capa server con los DTO, no aquí.

// sortFindingsForExport ordena por severidad descendente y luego por fecha, de la más
// reciente a la más antigua, igual que la agrupación del informe consolidado.
func sortFindingsForExport(fs []*db.DBFinding) {
	sort.SliceStable(fs, func(i, j int) bool {
		ri, rj := sevRank[fs[i].Severity], sevRank[fs[j].Severity]
		if ri != rj {
			return ri < rj // cuanto menor es sevRank, más grave
		}
		return fs[i].CreatedAt.After(fs[j].CreatedAt)
	})
}

// findingTitle obtiene un título legible de la vulnerabilidad: nombre → categoría →
// «Sin categoría».
func findingTitle(f *db.DBFinding) string {
	return nz(f.Name, nz(f.VulnClass, "Sin categoría"))
}

// FindingsMarkdown reúne un lote de findings en un informe consolidado (resumen +
// agrupación por severidad; cada entrada incluye categoría, estado, tarea a la que
// pertenece, evidencia e informe detallado).
func FindingsMarkdown(fs []*db.DBFinding, generatedAt time.Time) string {
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	var b strings.Builder
	b.WriteString("# Informe resumido de vulnerabilidades\n\n")
	fmt.Fprintf(&b, "- **Generado**: %s\n", generatedAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- **Total de hallazgos**: %d\n\n", len(items))

	// Resumen: cantidad por cada nivel de severidad.
	counts := map[string]int{}
	for _, f := range items {
		counts[f.Severity]++
	}
	b.WriteString("## Resumen\n\n")
	b.WriteString("| Severidad | Cantidad |\n| --- | --- |\n")
	for _, s := range []struct{ key, label string }{
		{"critical", "Crítica"}, {"high", "Alta"}, {"medium", "Media"}, {"low", "Baja"},
	} {
		fmt.Fprintf(&b, "| %s | %d |\n", s.label, counts[s.key])
	}
	b.WriteString("\n")

	if len(items) == 0 {
		b.WriteString("_No hay vulnerabilidades que coincidan._\n")
		return b.String()
	}

	b.WriteString("## Detalle de vulnerabilidades\n\n")
	for i, f := range items {
		fmt.Fprintf(&b, "### %d. [%s] %s\n\n", i+1, strings.ToUpper(nz(f.Severity, "info")), findingTitle(f))
		if f.VulnClass != "" {
			fmt.Fprintf(&b, "- **Categoría**: %s\n", f.VulnClass)
		}
		fmt.Fprintf(&b, "- **Estado**: %s\n", nz(f.Status, "pending"))
		if desc := strings.TrimSpace(f.TaskDescription); desc != "" {
			fmt.Fprintf(&b, "- **Tarea**: %s\n", desc)
		}
		fmt.Fprintf(&b, "- **Encontrada**: %s\n\n", f.CreatedAt.Format("2006-01-02 15:04:05"))
		if s := strings.TrimSpace(f.Summary); s != "" {
			fmt.Fprintf(&b, "%s\n\n", s)
		}
		if e := strings.TrimSpace(f.Evidence); e != "" {
			fmt.Fprintf(&b, "**Evidencia:**\n\n```\n%s\n```\n\n", e)
		}
		if rep := strings.TrimSpace(f.Report); rep != "" {
			b.WriteString("**Informe detallado:**\n\n")
			b.WriteString(rep)
			b.WriteString("\n\n")
		}
		b.WriteString(findingTrafficMarkdown(f, false))
		b.WriteString("---\n\n")
	}
	return b.String()
}

// SingleFindingMarkdown renderiza una vulnerabilidad como un Markdown independiente (para
// el empaquetado «un archivo por vulnerabilidad»).
func SingleFindingMarkdown(f *db.DBFinding, generatedAt time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# [%s] %s\n\n", strings.ToUpper(nz(f.Severity, "info")), findingTitle(f))
	if f.VulnClass != "" {
		fmt.Fprintf(&b, "- **Categoría**: %s\n", f.VulnClass)
	}
	fmt.Fprintf(&b, "- **Severidad**: %s\n", nz(f.Severity, "info"))
	fmt.Fprintf(&b, "- **Estado**: %s\n", nz(f.Status, "pending"))
	if desc := strings.TrimSpace(f.TaskDescription); desc != "" {
		fmt.Fprintf(&b, "- **Tarea**: %s\n", desc)
	}
	fmt.Fprintf(&b, "- **Encontrada**: %s\n", f.CreatedAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- **Generado**: %s\n\n", generatedAt.Format("2006-01-02 15:04:05"))
	if s := strings.TrimSpace(f.Summary); s != "" {
		fmt.Fprintf(&b, "## Resumen\n\n%s\n\n", s)
	}
	if e := strings.TrimSpace(f.Evidence); e != "" {
		fmt.Fprintf(&b, "## Evidencia\n\n```\n%s\n```\n\n", e)
	}
	if rep := strings.TrimSpace(f.Report); rep != "" {
		b.WriteString("## Informe detallado\n\n")
		b.WriteString(rep)
		b.WriteString("\n")
	}
	b.WriteString(findingTrafficMarkdown(f, true))
	return b.String()
}

var unsafeFilenameChars = regexp.MustCompile(`[^\p{Han}\p{L}\p{N}._-]+`)

// FindingFilename genera un nombre de archivo .md seguro para «un archivo por
// vulnerabilidad», con la forma `critical_Inyección_SQL_#123.md`. Quita los separadores de ruta y
// los caracteres de control para evitar rutas no válidas dentro del zip.
func FindingFilename(f *db.DBFinding) string {
	sev := nz(f.Severity, "info")
	title := findingTitle(f)
	name := fmt.Sprintf("%s_%s_#%d", sev, title, f.ID)
	name = unsafeFilenameChars.ReplaceAllString(name, "_")
	name = strings.Trim(name, "._")
	if name == "" {
		name = fmt.Sprintf("finding_%d", f.ID)
	}
	// Defensivo: quitar una capa más de ruta para impedir zip slip.
	name = path.Base(name)
	if len(name) > 120 {
		name = name[:120]
	}
	return name + ".md"
}

// FindingsCSV renderiza un lote de findings como CSV (con BOM UTF-8, para que Excel
// reconozca bien los caracteres chinos). No incluye el texto completo de report/evidence,
// que es extenso; solo lleva campos de resumen. Si se necesita el texto completo, exportar
// en Markdown/JSON.
func FindingsCSV(fs []*db.DBFinding) []byte {
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF") // BOM UTF-8
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"ID", "Nombre", "Categoría", "Severidad", "Estado", "Tarea", "Encontrada", "Resumen", "Cantidad de evidencias de tráfico", "ID de evidencias de tráfico"})
	for _, f := range items {
		_ = w.Write([]string{
			fmt.Sprintf("%d", f.ID),
			findingTitle(f),
			f.VulnClass,
			nz(f.Severity, "info"),
			nz(f.Status, "pending"),
			f.TaskDescription,
			f.CreatedAt.Format("2006-01-02 15:04:05"),
			strings.TrimSpace(f.Summary),
			fmt.Sprint(len(f.TrafficBindings)), findingTrafficIDs(f),
		})
	}
	w.Flush()
	return buf.Bytes()
}

func findingTrafficIDs(f *db.DBFinding) string {
	ids := make([]string, 0, len(f.TrafficBindings))
	for _, b := range f.TrafficBindings {
		ids = append(ids, fmt.Sprint(b.ID))
	}
	return strings.Join(ids, ",")
}

func findingTrafficMarkdown(f *db.DBFinding, attachments bool) string {
	stale := f.Report != "" && f.EvidenceVersion != f.ReportEvidenceVersion
	if len(f.TrafficBindings) == 0 && !stale {
		return ""
	}
	var out strings.Builder
	out.WriteString("\n## Evidencia de tráfico vinculada\n\n")
	fmt.Fprintf(&out, "Versión de la evidencia: %d; vínculos: %d.\n\n", f.EvidenceVersion, len(f.TrafficBindings))
	if stale {
		out.WriteString("La evidencia cambió; el informe detallado está pendiente de actualización.\n\n")
	}
	for i, b := range f.TrafficBindings {
		fmt.Fprintf(&out, "%d. **Evidencia #%d · %s** — `%s %s`, código de estado %d\n", i+1, b.ID, b.Role, b.Snapshot.Method, strings.ReplaceAll(b.Snapshot.URL, "`", "%60"), b.Snapshot.Status)
		if b.Note != "" {
			fmt.Fprintf(&out, "   %s\n", strings.ReplaceAll(b.Note, "\n", "\n   "))
		}
		if attachments {
			fmt.Fprintf(&out, "   [Solicitud](evidence/%d/%d/request.http) · [Respuesta](evidence/%d/%d/response.http)\n", f.ID, b.ID, f.ID, b.ID)
		}
	}
	out.WriteString("\n")
	return out.String()
}
