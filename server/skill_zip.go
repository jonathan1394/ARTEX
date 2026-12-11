package server

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// archive/zip de Go solo trae los descompresores Store(0) y Deflate(8); ante cualquier otro método devuelve
// "zip: unsupported compression algorithm". Los programas de compresión suelen escribir otros métodos cuando
// no se usa el nivel predeterminado (bzip2 en 7-Zip, zstd en WinZip), así que aquí se agregan los dos que se
// pueden descomprimir con Go puro; los que de verdad no se pueden abrir (Deflate64 / LZMA / XZ / PPMd /
// archivos cifrados) se informan con un mensaje en el idioma del usuario antes de descomprimir, en lugar de
// entregarle tal cual el error de la biblioteca.
const (
	zipMethodStore     = 0
	zipMethodDeflate   = 8
	zipMethodDeflate64 = 9
	zipMethodBzip2     = 12
	zipMethodLZMA      = 14
	zipMethodZstdPKW   = 20 // número que PKWARE asignó a zstd en un principio
	zipMethodZstd      = 93
	zipMethodXZ        = 95
	zipMethodJPEG      = 96
	zipMethodWavPack   = 97
	zipMethodPPMd      = 98
	zipMethodAES       = 99
)

var zipMethodNames = map[uint16]string{
	zipMethodStore:     "Store",
	zipMethodDeflate:   "Deflate",
	zipMethodDeflate64: "Deflate64",
	zipMethodBzip2:     "bzip2",
	zipMethodLZMA:      "LZMA",
	zipMethodZstdPKW:   "Zstandard",
	zipMethodZstd:      "Zstandard",
	zipMethodXZ:        "XZ",
	zipMethodJPEG:      "JPEG",
	zipMethodWavPack:   "WavPack",
	zipMethodPPMd:      "PPMd",
	zipMethodAES:       "Cifrado AES",
}

func zipMethodName(m uint16) string {
	if n, ok := zipMethodNames[m]; ok {
		return n
	}
	return "Desconocido"
}

// newSkillZipReader interpreta un archivo subido y registra los descompresores adicionales
// que podemos admitir, además de Store/Deflate de la biblioteca estándar.
func newSkillZipReader(buf []byte) (*zip.Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil {
		return nil, fmt.Errorf("no se pudo interpretar el archivo comprimido (debe ser zip): %w", err)
	}
	zr.RegisterDecompressor(zipMethodBzip2, func(r io.Reader) io.ReadCloser {
		return io.NopCloser(bzip2.NewReader(r))
	})
	zdec := zstd.ZipDecompressor(zstd.WithDecoderConcurrency(1))
	zr.RegisterDecompressor(zipMethodZstd, zdec)
	zr.RegisterDecompressor(zipMethodZstdPKW, zdec)
	return zr, nil
}

// skillZipEntry asocia una entrada del zip con su nombre decodificado (UTF-8): f.Name puede
// contener bytes GBK sin convertir; consulta zipEntryName.
type skillZipEntry struct {
	f    *zip.File
	name string
}

// skillZipEntries enumera los archivos reales del zip (sin entradas de directorio ni residuos
// del programa de compresión), con sus nombres decodificados a UTF-8.
func skillZipEntries(zr *zip.Reader) []skillZipEntry {
	out := make([]skillZipEntry, 0, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := zipEntryName(f)
		if strings.HasPrefix(name, "__MACOSX/") || strings.Contains(name, "/__MACOSX/") ||
			path.Base(name) == ".DS_Store" {
			continue // residuos del empaquetado de macOS
		}
		out = append(out, skillZipEntry{f: f, name: name})
	}
	return out
}

// zipEntryName devuelve la ruta de la entrada en UTF-8. En Windows, 7-Zip / WinRAR / el Explorador de
// archivos escriben los nombres chinos en GBK dentro del zip cuando no activan el indicador UTF-8. Go
// conserva esos bytes tal cual, de modo que el nombre no es UTF-8 válido ni pasa la validación de rutas;
// aquí se decodifica como GBK a modo de respaldo.
func zipEntryName(f *zip.File) string {
	if utf8.ValidString(f.Name) {
		return f.Name
	}
	if dec, err := simplifiedchinese.GBK.NewDecoder().String(f.Name); err == nil && utf8.ValidString(dec) {
		return dec
	}
	return f.Name
}

// checkSkillZipMethods rechaza los archivos que no podemos extraer e indica la entrada y el método
// culpables, en lugar de dejar que f.Open() falle con un error opaco en inglés.
func checkSkillZipMethods(entries []skillZipEntry) error {
	for _, e := range entries {
		if e.f.Flags&0x1 != 0 || e.f.Method == zipMethodAES {
			return fmt.Errorf("El archivo comprimido está cifrado (%s); sube un zip sin cifrar", e.name)
		}
		switch e.f.Method {
		case zipMethodStore, zipMethodDeflate, zipMethodBzip2, zipMethodZstd, zipMethodZstdPKW:
		default:
			return fmt.Errorf("El archivo comprimido usa un método de compresión no compatible %s (method %d): %s. "+
				"Vuelve a empaquetarlo con «Almacenar» o «Deflate» (en 7-Zip/WinRAR elige Deflate como método de compresión, "+
				"o usa la opción del sistema “Comprimir/Enviar a carpeta comprimida” o zip -r en la línea de comandos)",
				zipMethodName(e.f.Method), e.f.Method, e.name)
		}
	}
	return nil
}
