// Package selfupdate implementa la actualización de ARTEX con un clic desde la página:
// obtiene el binario nuevo de GitHub Release, lo verifica, lo deja preparado y hace el
// reemplazo atómico en el próximo arranque.
//
// Reparto general (ver start.sh / start.bat):
//
//	script de inicio = bucle supervisor simple; solo decide,
//	                   según el código de salida, si vuelve a lanzar el proceso
//	este paquete     = toda la lógica propensa a errores (descarga / verificación SHA256 / prueba de humo /
//	                   reemplazo / reversión por fallo)
//
// El reemplazo está en Go y no en los scripts porque la verificación sha256 y la prueba de
// humo habría que escribirlas dos veces, en sh y en bat (sha256sum / shasum / certutil), y
// esta es justo la parte que menos puede fallar: si se instala un binario que no puede
// ejecutarse, el proceso supervisor lo lanzará fielmente una y otra vez, y el usuario tendrá
// que entrar a la máquina a repararlo a mano.
//
// Una actualización completa pasa por tres arranques del proceso:
//
//	① el server anterior recibe /api/update/apply → descarga y verifica → deja preparado artex.new → exit 75
//	② el script relanza la versión anterior → Bootstrap encuentra artex.new → verificación + prueba de humo
//	  → reemplazo → exit 75
//	③ el script relanza, ya con la versión nueva → Bootstrap registra un intento
//	  → si arranca bien, borra el marcador
//
// Si falla cualquier paso se vuelve a la versión anterior: en ②, si no pasa la verificación,
// se borra el archivo preparado y se sigue con la versión anterior; en ③, si 3 veces seguidas
// no sobrevive hasta borrar el marcador (se cae al arrancar), se restaura artex.old
// automáticamente.
package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ExitRestart es el código de salida que significa «proceso supervisor, vuelve a lanzarme»
// (EX_TEMPFAIL). Al verlo, el script de inicio vuelve a ejecutar de inmediato, sin contarlo
// en la espera progresiva por caídas. 0 significa que el usuario lo detuvo con normalidad (el
// script sale del bucle); todo lo demás se considera una caída.
const ExitRestart = 75

// maxAttempts es la cantidad de intentos de arranque permitidos tras el reemplazo. Cada
// arranque de la versión nueva suma 1 a la cuenta, y si sobrevive settleDelay se borra el
// marcador; si se cae maxAttempts veces seguidas, la versión nueva simplemente no arranca y se
// revierte automáticamente.
const maxAttempts = 3

// Paths son todos los archivos que intervienen en una actualización, siempre bajo el
// **directorio donde está el ejecutable**. A propósito no se usa el CWD: al ejecutarse como
// servicio, el directorio de trabajo puede ser / o cualquier otra ruta, y usar el CWD haría
// que el archivo preparado quedara en otro lugar y la lógica de reemplazo dejara de
// funcionar.
type Paths struct {
	Dir     string // directorio donde está el ejecutable
	Current string // binario en ejecución                  artex      / artex.exe
	New     string // versión nueva preparada               artex.new  / artex.new.exe
	Sum     string // sha256 (hex) de la versión nueva      artex.new.sha256 / artex.new.exe.sha256
	Old     string // respaldo de la anterior al reemplazo  artex.old  / artex.old.exe
	Marker  string // marcador de estado de actualización   artex.upgrade.json
}

// ResolvePaths deriva todas las rutas de actualización a partir del ejecutable actual.
//
// En Windows, .new/.old también deben llevar el sufijo .exe; si no, fallarían tanto la prueba
// de humo como la ejecución tras el reemplazo. Por eso primero se quita el sufijo y luego se
// arma el nombre: así la nomenclatura es simétrica en ambas plataformas.
func ResolvePaths() (Paths, error) {
	exe, err := os.Executable()
	if err != nil {
		return Paths{}, fmt.Errorf("ubicar el ejecutable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	name := filepath.Base(exe)
	ext := filepath.Ext(name) // en Windows es ".exe"; en Unix suele estar vacío
	stem := strings.TrimSuffix(name, ext)

	join := func(suffix string) string { return filepath.Join(dir, stem+suffix+ext) }
	return Paths{
		Dir:     dir,
		Current: exe,
		New:     join(".new"),
		Sum:     join(".new") + ".sha256",
		Old:     join(".old"),
		Marker:  filepath.Join(dir, stem+".upgrade.json"),
	}, nil
}

// marker registra el avance de un reemplazo, para disparar la reversión automática cuando la
// versión nueva no arranca.
type marker struct {
	From     string `json:"from"`     // versión previa a la actualización
	To       string `json:"to"`       // versión de destino
	Attempts int    `json:"attempts"` // intentos de arranque hechos tras el reemplazo
	StagedAt int64  `json:"staged_at"`
}

func readMarker(path string) (marker, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return marker{}, false
	}
	var m marker
	if json.Unmarshal(b, &m) != nil {
		return marker{}, false
	}
	return m, true
}

func writeMarker(path string, m marker) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// cleanStaged elimina el archivo preparado. Pasan por aquí el reemplazo correcto, la
// verificación fallida y la cancelación del usuario, para evitar que un artex.new residual se
// vuelva a intentar en el próximo arranque.
func cleanStaged(p Paths) {
	_ = os.Remove(p.New)
	_ = os.Remove(p.Sum)
}

// CompareVersions compara dos números de versión y devuelve -1/0/1 (a<b / a==b / a>b).
// ok=false indica que al menos uno de los lados no es un número de versión comparable (por
// ejemplo, el "dev" de una compilación local de desarrollo o el
// "0.3.7-2-gabc1234-dirty" que genera git describe). En ese caso, quien llama debe desactivar
// la actualización con un clic; de lo contrario, «actualizaría» una compilación en desarrollo
// a la versión estable y sobrescribiría cambios sin commit.
func CompareVersions(a, b string) (int, bool) {
	av, aok := parseVersion(a)
	bv, bok := parseVersion(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range 3 {
		if av[i] != bv[i] {
			if av[i] < bv[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// parseVersion analiza números de versión con la forma "v0.3.7" / "0.3.7" como [3]int.
//
// Solo acepta la forma limpia de tres partes: en compilaciones sin tag, build.sh usa git
// describe y genera versiones con sufijo como "0.3.7-2-gabc1234", que deben considerarse no
// comparables y no tratarse como 0.3.7; si no, una compilación de desarrollo se tomaría por
// error como «ya es la más reciente» o la versión estable la sobrescribiría.
func parseVersion(s string) ([3]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return [3]int{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// InDocker indica si el proceso se ejecuta en un contenedor. En Docker, el reemplazo escribe
// en la capa de escritura del contenedor, y al recrearlo con `docker compose up -d` se vuelve
// a la versión incluida en la imagen. Es el comportamiento esperado (en ese momento el usuario
// ya está descargando una imagen nueva), pero el frontend necesita saberlo para explicarlo
// con claridad.
func InDocker() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(b)
	return strings.Contains(s, "docker") || strings.Contains(s, "containerd")
}
