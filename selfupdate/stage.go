package selfupdate

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"time"
)

// sumsAsset es la lista de sumas de verificación que genera release.yml; cubre todos los zip
// del Release.
const sumsAsset = "SHA256SUMS"

// maxBinarySize limita el tamaño del binario descomprimido, para evitar que un zip malformado
// llene el disco.
const maxBinarySize = 512 << 20 // 512 MiB

// Phase es la etapa dentro del proceso de actualización; se usa directamente como el campo
// phase de los eventos SSE.
type Phase string

const (
	PhaseIdle     Phase = "idle"
	PhaseDownload Phase = "downloading"
	PhaseVerify   Phase = "verifying"
	PhaseExtract  Phase = "extracting"
	PhaseStaged   Phase = "staged"
	PhaseFailed   Phase = "failed"
)

// Progress lo aporta quien llama y sirve para enviar el avance al frontend. pct solo tiene
// sentido en la etapa de descarga (0-100); en las demás se pasa -1.
type Progress func(ph Phase, pct int, msg string)

// Stage descarga el paquete del Release indicado para la plataforma actual y, tras
// verificarlo, deja preparado el binario nuevo como artex.new.
//
// Usa el zip completo y no el binario suelto por dos razones: el SHA256SUMS de los Release
// actuales ya cubre solo los zip, así que usar el zip no requiere cambiar la CI y además es
// compatible con las versiones históricas ya publicadas; y el zip también trae skills/, lo que
// deja la puerta abierta a sincronizar en el futuro los skills integrados. El único costo es
// descargar unos cientos de KB más de skills.
//
// Cuando la función retorna, el archivo ya quedó preparado; después, quien llama cierra de
// forma ordenada y sale con ExitRestart.
func Stage(ctx context.Context, c *http.Client, rel *Release, currentVersion string, prog Progress) error {
	if prog == nil {
		prog = func(Phase, int, string) {}
	}
	p, err := ResolvePaths()
	if err != nil {
		return err
	}
	if err := checkWritable(p.Dir); err != nil {
		return err
	}

	name := AssetName(rel.TagName, runtime.GOOS, runtime.GOARCH)
	asset, ok := rel.FindAsset(name)
	if !ok {
		return fmt.Errorf("Esta versión no ofrece un paquete para %s/%s (falta %s)", runtime.GOOS, runtime.GOARCH, name)
	}

	prog(PhaseDownload, 0, "Obteniendo la lista de sumas de verificación…")
	sums, err := fetchSums(ctx, c, rel)
	if err != nil {
		return err
	}
	want, ok := sums[name]
	if !ok {
		return fmt.Errorf("%s no incluye %s; se rechaza instalar un binario sin verificar", sumsAsset, name)
	}

	// Todos los archivos temporales se crean en el directorio de destino, para garantizar que el
	// rename final sea una operación atómica dentro del mismo sistema de archivos (un rename
	// entre dispositivos falla, y /tmp suele ser un punto de montaje independiente).
	zipPath := p.New + ".zip.part"
	binPath := p.New + ".part"
	defer func() {
		_ = os.Remove(zipPath)
		_ = os.Remove(binPath)
	}()

	prog(PhaseDownload, 0, fmt.Sprintf("Descargando %s (%s)…", name, humanSize(asset.Size)))
	got, err := download(ctx, c, asset, zipPath, prog)
	if err != nil {
		return err
	}

	prog(PhaseVerify, -1, "Verificando SHA256…")
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("SHA256 no coincide: se esperaba %s y se obtuvo %s (descarga dañada o alterada)", short(want), short(got))
	}

	prog(PhaseExtract, -1, "Descomprimiendo y haciendo la prueba básica…")
	if err := extractBinary(zipPath, binPath); err != nil {
		return err
	}
	if err := smokeTest(binPath); err != nil {
		return fmt.Errorf("la nueva versión no puede ejecutarse en este sistema: %w", err)
	}

	// El sha256 del propio archivo preparado se guarda aparte: se vuelve a verificar en el próximo
	// arranque, antes del reemplazo, por si el archivo se modificó o se dañó entre la preparación
	// y el reinicio.
	binSum, err := fileSHA256(binPath)
	if err != nil {
		return fmt.Errorf("calcular la suma de verificación del nuevo binario: %w", err)
	}
	if err := os.WriteFile(p.Sum, []byte(binSum), 0o644); err != nil {
		return fmt.Errorf("escribir la suma de verificación: %w", err)
	}
	if err := os.Rename(binPath, p.New); err != nil {
		_ = os.Remove(p.Sum)
		return fmt.Errorf("preparar la nueva versión: %w", err)
	}

	if err := writeMarker(p.Marker, marker{
		From:     currentVersion,
		To:       strings.TrimPrefix(rel.TagName, "v"),
		StagedAt: time.Now().Unix(),
	}); err != nil {
		// El marcador solo afecta la capacidad de reversión automática; el archivo preparado ya está
		// en su lugar, así que esto no interrumpe la actualización.
		prog(PhaseStaged, -1, "Aviso: falló al escribir la marca de actualización; esta actualización no tendrá reversión automática")
	}

	prog(PhaseStaged, 100, "La nueva versión está lista; reiniciando…")
	return nil
}

// fetchSums descarga y analiza SHA256SUMS y devuelve nombre de archivo → resumen hexadecimal.
func fetchSums(ctx context.Context, c *http.Client, rel *Release) (map[string]string, error) {
	asset, ok := rel.FindAsset(sumsAsset)
	if !ok {
		return nil, fmt.Errorf("Este Release no tiene %s; no se puede verificar la integridad y se rechaza la actualización", sumsAsset)
	}
	body, err := get(ctx, c, asset.URL)
	if err != nil {
		return nil, fmt.Errorf("descargar %s: %w", sumsAsset, err)
	}
	defer body.Close()

	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("leer %s: %w", sumsAsset, err)
	}
	out := parseSums(string(raw))
	if len(out) == 0 {
		return nil, fmt.Errorf("%s está vacío o tiene un formato desconocido", sumsAsset)
	}
	return out, nil
}

// parseSums analiza una lista con el formato de sha256sum y devuelve nombre de archivo →
// resumen hexadecimal.
//
// Solo se incluye la línea si el primer campo son 64 dígitos hexadecimales. No basta con
// comprobar que haya «exactamente dos campos»: cualquier línea explicativa de dos palabras se
// tomaría como una entrada válida y metería basura en la tabla de resúmenes, y el archivo
// real podría terminar comparándose con un resumen equivocado.
func parseSums(raw string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(raw) {
		// El formato es "<sha256>  <filename>" (sha256sum usa dos espacios; el modo binario de
		// shasum antepone * al nombre del archivo).
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 || !isHexSHA256(fields[0]) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" {
			continue
		}
		out[name] = strings.ToLower(fields[0])
	}
	return out
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// download escribe el archivo en dst mientras calcula el SHA256 e informa el avance según
// Content-Length.
func download(ctx context.Context, c *http.Client, a Asset, dst string, prog Progress) (string, error) {
	body, err := get(ctx, c, a.URL)
	if err != nil {
		return "", fmt.Errorf("descargar %s: %w", a.Name, err)
	}
	defer body.Close()

	f, err := os.Create(dst)
	if err != nil {
		return "", fmt.Errorf("crear el archivo temporal: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	pw := &progressWriter{total: a.Size, prog: prog, name: a.Name, last: time.Now()}
	if _, err := io.Copy(io.MultiWriter(f, h, pw), body); err != nil {
		return "", fmt.Errorf("se interrumpió la descarga: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("falló al guardar en disco: %w", err)
	}
	if a.Size > 0 && pw.written != a.Size {
		return "", fmt.Errorf("Descarga incompleta: se esperaban %d bytes y se obtuvieron %d", a.Size, pw.written)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// get inicia un GET sujeto a la lista blanca y devuelve el cuerpo de la respuesta.
func get(ctx context.Context, c *http.Client, rawURL string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if err := checkURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "artex-selfupdate")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// extractBinary extrae el ejecutable artex del paquete publicado.
//
// La estructura interna es artex-<versión>-<os>-<arch>/artex, pero aquí se busca por **nombre
// base** y no armando la ruta completa: la versión ya aparece una vez en el nombre del
// paquete y un solo carácter mal armado haría fallar toda la actualización; buscar por nombre
// base resiste mejor los cambios.
func extractBinary(zipPath, dst string) error {
	want := "artex"
	if runtime.GOOS == "windows" {
		want = "artex.exe"
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("abrir el paquete: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || !strings.EqualFold(path.Base(entry.Name), want) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("leer %s: %w", entry.Name, err)
		}
		defer rc.Close()

		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return fmt.Errorf("escribir el nuevo binario: %w", err)
		}
		defer f.Close()

		n, err := io.Copy(f, io.LimitReader(rc, maxBinarySize+1))
		if err != nil {
			return fmt.Errorf("descomprimir %s: %w", entry.Name, err)
		}
		if n > maxBinarySize {
			return fmt.Errorf("El ejecutable del paquete supera %s; se rechaza descomprimirlo", humanSize(maxBinarySize))
		}
		if n == 0 {
			return fmt.Errorf("%s dentro del paquete es un archivo vacío", want)
		}
		return f.Sync()
	}
	return fmt.Errorf("No se encontró %s en el paquete", want)
}

// checkWritable confirma por adelantado que se puede escribir en el directorio. Sin este paso,
// al ejecutarse sin root o con el binario en un directorio del sistema, el fallo aparecería
// recién en el momento del reemplazo, después de haber descargado decenas de MB.
func checkWritable(dir string) error {
	probe, err := os.CreateTemp(dir, ".artex-update-probe-*")
	if err != nil {
		return fmt.Errorf("no se puede escribir en el directorio del programa %s; no es posible actualizar automáticamente (revisa los permisos o actualiza manualmente): %w", dir, err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// progressWriter cuenta los bytes escritos e informa con frecuencia limitada, para no enviar
// un evento SSE por cada bloque de 32KiB.
type progressWriter struct {
	total   int64
	written int64
	name    string
	prog    Progress
	last    time.Time
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.written += int64(len(b))
	if time.Since(w.last) < 300*time.Millisecond {
		return len(b), nil
	}
	w.last = time.Now()
	pct := -1
	if w.total > 0 {
		pct = int(w.written * 100 / w.total)
	}
	w.prog(PhaseDownload, pct, fmt.Sprintf("Descargando %s / %s", humanSize(w.written), humanSize(w.total)))
	return len(b), nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func short(sum string) string {
	if len(sum) > 12 {
		return sum[:12] + "…"
	}
	return sum
}
