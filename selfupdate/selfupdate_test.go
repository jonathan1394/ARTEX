package selfupdate

import (
	"archive/zip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testPaths crea un directorio de actualización aislado. No se puede usar ResolvePaths()
// directamente: apuntaría al propio binario de prueba y, al ejecutarse, cambiaría el nombre
// del ejecutable de go test.
func testPaths(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	return Paths{
		Dir:     dir,
		Current: filepath.Join(dir, "artex"),
		New:     filepath.Join(dir, "artex.new"),
		Sum:     filepath.Join(dir, "artex.new.sha256"),
		Old:     filepath.Join(dir, "artex.old"),
		Marker:  filepath.Join(dir, "artex.upgrade.json"),
	}
}

// fakeBin escribe un script de shell ejecutable que se hace pasar por artex. smokeTest solo lo
// lanza con -h y mira el código de salida; un script alcanza de sobra y es mucho más rápido
// que compilar un binario real.
func fakeBin(t *testing.T, path, marker string, exitCode int) {
	t.Helper()
	script := "#!/bin/sh\necho " + marker + "\nexit " + itoa(exitCode) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("escribir el binario falso %s: %v", path, err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	return string(rune('0' + n))
}

// stage deja bin como «preparado y a la espera del reemplazo»: escribe artex.new y su suma de
// verificación.
func stage(t *testing.T, p Paths, marker string, exitCode int) {
	t.Helper()
	fakeBin(t, p.New, marker, exitCode)
	sum, err := fileSHA256(p.New)
	if err != nil {
		t.Fatalf("calcular la suma de verificación: %v", err)
	}
	if err := os.WriteFile(p.Sum, []byte(sum), 0o644); err != nil {
		t.Fatalf("escribir la suma de verificación: %v", err)
	}
}

func readAll(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("leer %s: %v", path, err)
	}
	return string(b)
}

func requireUnix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el binario falso es un script sh; no se puede ejecutar en Windows")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b       string
		want       int
		comparable bool
	}{
		{"0.3.7", "0.3.8", -1, true},
		{"0.3.8", "0.3.7", 1, true},
		{"0.3.7", "0.3.7", 0, true},
		{"v0.3.7", "0.3.8", -1, true}, // build.sh quita la v y el tag la lleva; hay que aceptar ambas formas
		{"0.3.7", "v0.3.7", 0, true},
		{"0.9.0", "0.10.0", -1, true}, // se compara por número, no por orden lexicográfico
		{"1.0.0", "0.99.99", 1, true},
		// Una compilación de desarrollo debe considerarse no comparable; si no, la versión estable
		// sobrescribiría cambios sin commit.
		{"dev", "0.3.8", 0, false},
		{"0.3.7-2-gabc1234", "0.3.8", 0, false},
		{"0.3.7-dirty", "0.3.8", 0, false},
		{"0.3", "0.3.8", 0, false},
		{"", "0.3.8", 0, false},
	}
	for _, c := range cases {
		got, ok := CompareVersions(c.a, c.b)
		if ok != c.comparable {
			t.Errorf("CompareVersions(%q,%q) comparable=%v, se esperaba %v", c.a, c.b, ok, c.comparable)
			continue
		}
		if ok && got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d, se esperaba %d", c.a, c.b, got, c.want)
		}
	}
}

func TestResolvePathsNaming(t *testing.T) {
	p, err := ResolvePaths()
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	// Invariante clave: todos los archivos de actualización están en el mismo directorio que el
	// ejecutable. Si quedaran en el CWD, el reemplazo dejaría de funcionar por completo al
	// ejecutarse como servicio (donde el directorio de trabajo puede ser /).
	for name, path := range map[string]string{"New": p.New, "Sum": p.Sum, "Old": p.Old, "Marker": p.Marker} {
		if filepath.Dir(path) != p.Dir {
			t.Errorf("%s no está en el directorio del ejecutable: %s (se esperaba %s)", name, path, p.Dir)
		}
	}
	// En Windows, .new/.old deben conservar .exe; si no, fallarían tanto la prueba de humo como la
	// ejecución tras el reemplazo.
	if runtime.GOOS == "windows" {
		if !strings.HasSuffix(p.New, ".exe") || !strings.HasSuffix(p.Old, ".exe") {
			t.Errorf("en Windows, .new/.old deben terminar en .exe: new=%s old=%s", p.New, p.Old)
		}
	}
}

func TestVerifyStagedRejectsTamperedBinary(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	stage(t, p, "new", 0)

	// Modificar el archivo después de escribir la suma de verificación, para simular una descarga
	// dañada o un archivo cambiado por otro.
	fakeBin(t, p.New, "tampered", 0)
	if err := verifyStaged(p); err == nil {
		t.Fatal("se esperaba el rechazo porque el SHA256 no coincide, pero pasó")
	}
}

func TestVerifyStagedRejectsUnrunnableBinary(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	stage(t, p, "broken", 1) // se puede ejecutar, pero el código de salida no es 0

	if err := verifyStaged(p); err == nil {
		t.Fatal("se esperaba el rechazo porque falló la prueba de humo, pero pasó")
	}
}

func TestApplyStagedHappyPath(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "old", 0)
	stage(t, p, "new", 0)
	if err := writeMarker(p.Marker, marker{From: "0.3.7", To: "0.3.8"}); err != nil {
		t.Fatalf("escribir el marcador: %v", err)
	}

	action, st := applyStaged(p)
	if action != Restart {
		t.Fatalf("se esperaba Restart, se obtuvo %v", action)
	}
	if !st.Pending {
		t.Error("tras el reemplazo el estado debe ser Pending")
	}
	if !strings.Contains(readAll(t, p.Current), "new") {
		t.Error("artex ya debería estar reemplazado por la versión nueva")
	}
	if !strings.Contains(readAll(t, p.Old), "old") {
		t.Error("la versión anterior debe respaldarse en artex.old")
	}
	if _, err := os.Stat(p.New); !os.IsNotExist(err) {
		t.Error("tras el reemplazo artex.new ya no debería existir")
	}
	if _, err := os.Stat(p.Sum); !os.IsNotExist(err) {
		t.Error("tras el reemplazo el archivo de suma de verificación debería estar eliminado")
	}
	// El marcador debe permanecer: el próximo arranque (que ejecuta la versión nueva) lo usa para
	// contar y, si hace falta, revertir.
	if _, ok := readMarker(p.Marker); !ok {
		t.Error("tras el reemplazo debe conservarse el marcador de actualización")
	}
}

func TestApplyStagedKeepsCurrentWhenVerifyFails(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "old", 0)
	stage(t, p, "new", 0)
	fakeBin(t, p.New, "tampered", 0) // dañar la suma de verificación

	action, st := applyStaged(p)
	if action != Continue {
		t.Fatalf("al fallar la verificación se esperaba Continue, se obtuvo %v", action)
	}
	if !st.FailedStage {
		t.Error("el estado debe marcarse como FailedStage")
	}
	if !strings.Contains(readAll(t, p.Current), "old") {
		t.Fatal("al fallar la verificación nunca se debe tocar la versión actual")
	}
	if _, err := os.Stat(p.New); !os.IsNotExist(err) {
		t.Error("el archivo preparado que no pasa la verificación debe eliminarse; si no, el próximo arranque lo intentaría otra vez")
	}
}

func TestSwapOverwritesPreviousBackup(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "v2", 0)
	fakeBin(t, p.Old, "v1", 0) // respaldo que dejó la actualización anterior
	stage(t, p, "v3", 0)

	if err := swap(p); err != nil {
		t.Fatalf("swap: %v", err)
	}
	if !strings.Contains(readAll(t, p.Current), "v3") {
		t.Error("debe quedar instalada la v3")
	}
	if !strings.Contains(readAll(t, p.Old), "v2") {
		t.Error("el respaldo debe actualizarse a la v2 recién reemplazada")
	}
}

func TestConfirmCountsAttemptsThenRollsBack(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "broken-new", 0)
	fakeBin(t, p.Old, "good-old", 0)
	m := marker{From: "0.3.7", To: "0.3.8"}

	// Los primeros maxAttempts arranques solo acumulan la cuenta, para darle a la versión nueva la
	// oportunidad de estabilizarse por sí sola.
	for i := 1; i <= maxAttempts; i++ {
		action, st := confirmOrRollback(p, m)
		if action != Continue {
			t.Fatalf("en el intento %d se esperaba Continue, se obtuvo %v", i, action)
		}
		if !st.Pending {
			t.Errorf("en el intento %d el estado debe ser Pending", i)
		}
		got, ok := readMarker(p.Marker)
		if !ok || got.Attempts != i {
			t.Fatalf("tras el intento %d, attempts=%d (ok=%v), se esperaba %d", i, got.Attempts, ok, i)
		}
		m = got
	}

	// Una caída más supera el límite y la versión anterior se restaura automáticamente.
	action, st := confirmOrRollback(p, m)
	if action != Restart {
		t.Fatalf("al superar el límite de intentos se esperaba Restart, se obtuvo %v", action)
	}
	if !st.RolledBack {
		t.Error("el estado debe marcarse como RolledBack")
	}
	if !strings.Contains(readAll(t, p.Current), "good-old") {
		t.Fatal("ya debería haberse revertido a la versión anterior")
	}
	if _, err := os.Stat(p.Marker); !os.IsNotExist(err) {
		t.Error("tras revertir debe borrarse el marcador; si no, se revertiría sin fin")
	}
	// La versión que no arranca se conserva para investigarla; no se borra directamente.
	if _, err := os.Stat(p.Current + ".failed"); err != nil {
		t.Error("la versión fallida debe conservarse como .failed para investigarla")
	}
}

func TestManualRollbackIsReversible(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "v2", 0)
	fakeBin(t, p.Old, "v1", 0)

	// Rollback() usa ResolvePaths(); aquí se prueba directamente la semántica de intercambio
	// subyacente.
	tmp := p.Current + ".swap"
	if err := os.Rename(p.Current, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, p.Old); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readAll(t, p.Current), "v1") {
		t.Error("tras revertir, la versión actual debe ser v1")
	}
	if !strings.Contains(readAll(t, p.Old), "v2") {
		t.Error("tras revertir, el respaldo debe pasar a ser v2 para poder volver de nuevo")
	}
}

func TestParseSums(t *testing.T) {
	const (
		linuxSum = "1111111111111111111111111111111111111111111111111111111111111111"
		winSum   = "ABCDEF0000000000000000000000000000000000000000000000000000000000"
	)
	// La salida de sha256sum se separa con dos espacios; shasum -a 256 en modo binario antepone *
	// al nombre del archivo.
	raw := linuxSum + "  artex-0.3.8-linux-amd64.zip\n" +
		winSum + " *artex-0.3.8-windows-amd64.zip\n" +
		"\n" +
		"garbage line\n" + // exactamente dos campos, pero el primero no es un resumen
		"deadbeef  artex-0.3.8-darwin-arm64.zip\n" // longitud de resumen incorrecta

	out := parseSums(raw)
	if out["artex-0.3.8-linux-amd64.zip"] != linuxSum {
		t.Errorf("entrada de linux mal analizada: %v", out)
	}
	// Los resúmenes se unifican en minúsculas, para que la comparación no falle por diferencias de
	// mayúsculas.
	if got := out["artex-0.3.8-windows-amd64.zip"]; got != strings.ToLower(winSum) {
		t.Errorf("entrada de windows incorrecta (debe quitarse el prefijo * y pasar el resumen a minúsculas): %q", got)
	}
	if len(out) != 2 {
		t.Errorf("deben ignorarse las líneas vacías, las que no son resúmenes y las de longitud incorrecta; se obtuvo %v", out)
	}
}

func TestExtractBinaryFindsNestedEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("en Windows el nombre base dentro del paquete es artex.exe; este caso se construye con la nomenclatura de Unix")
	}
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "release.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	// Estructura del paquete publicado real: artex-<versión>-<os>-<arch>/artex, más algunos
	// archivos de distracción.
	for name, body := range map[string]string{
		"artex-0.3.8-linux-amd64/README.md":           "readme",
		"artex-0.3.8-linux-amd64/skills/a.md":         "skill",
		"artex-0.3.8-linux-amd64/artex":               "#!/bin/sh\nexit 0\n",
		"artex-0.3.8-linux-amd64/config.example.json": "{}",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	dst := filepath.Join(dir, "out")
	if err := extractBinary(zipPath, dst); err != nil {
		t.Fatalf("extractBinary: %v", err)
	}
	if got := readAll(t, dst); !strings.Contains(got, "exit 0") {
		t.Errorf("lo que se descomprimió no es el ejecutable artex: %q", got)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Error("el binario descomprimido debe tener permiso de ejecución")
	}
}

func TestExtractBinaryMissingEntry(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "release.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("artex-0.3.8-linux-amd64/README.md")
	_, _ = w.Write([]byte("readme"))
	_ = zw.Close()
	f.Close()

	if err := extractBinary(zipPath, filepath.Join(dir, "out")); err == nil {
		t.Fatal("debe dar error cuando el paquete no contiene el ejecutable")
	}
}

func TestCheckURLRejectsNonGitHub(t *testing.T) {
	bad := []string{
		"http://github.com/x",           // no es HTTPS
		"https://evil.com/artex.zip",    // el dominio no está en la lista blanca
		"https://github.com.evil.com/x", // sufijo falsificado
		"https://raw.githubusercontent.com.evil.com/x",
	}
	for _, raw := range bad {
		u := mustParse(t, raw)
		if err := checkURL(u); err == nil {
			t.Errorf("checkURL(%q) debería rechazarla", raw)
		}
	}
	good := []string{
		"https://api.github.com/repos/x/releases/latest",
		"https://objects.githubusercontent.com/blah",
		"https://GitHub.com/x", // el dominio no distingue mayúsculas de minúsculas
	}
	for _, raw := range good {
		u := mustParse(t, raw)
		if err := checkURL(u); err != nil {
			t.Errorf("checkURL(%q) debería permitirla, pero dio error: %v", raw, err)
		}
	}
}

func TestAssetNameMatchesBuildScript(t *testing.T) {
	// package_binary de build.sh usa artex-<versión>-<os>-<arch>.zip, y la versión va sin el
	// prefijo v. Un solo carácter equivocado aquí y la actualización con un clic no encontraría el
	// archivo en ninguna plataforma.
	if got := AssetName("v0.3.8", "linux", "amd64"); got != "artex-0.3.8-linux-amd64.zip" {
		t.Errorf("AssetName = %q", got)
	}
	if got := AssetName("0.3.8", "windows", "amd64"); got != "artex-0.3.8-windows-amd64.zip" {
		t.Errorf("AssetName = %q", got)
	}
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("analizar %q: %v", raw, err)
	}
	return u
}

func TestSettleClearsMarkerAndStopsRollback(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "new", 0)
	fakeBin(t, p.Old, "old", 0)
	if err := writeMarker(p.Marker, marker{From: "0.3.7", To: "0.3.8", Attempts: 2}); err != nil {
		t.Fatal(err)
	}

	settle(p)

	if _, err := os.Stat(p.Marker); !os.IsNotExist(err) {
		t.Fatal("tras confirmar la estabilidad debe borrarse el marcador de actualización")
	}
	// Sin el marcador, los reinicios normales posteriores ya no suman intentos ni disparan una
	// reversión por error.
	if _, ok := readMarker(p.Marker); ok {
		t.Error("la lectura del marcador debería fallar")
	}
	// El respaldo debe conservarse para que el usuario todavía pueda revertir a mano.
	if _, err := os.Stat(p.Old); err != nil {
		t.Error("tras confirmar la estabilidad debe conservarse el respaldo de la versión anterior")
	}
}

func TestSettleIsNoopWithoutMarker(t *testing.T) {
	requireUnix(t)
	p := testPaths(t)
	fakeBin(t, p.Current, "cur", 0)
	settle(p) // ruta de arranque normal: no debe haber panic ni tocarse ningún archivo
	if _, err := os.Stat(p.Current); err != nil {
		t.Error("sin marcador, settle no debe afectar ningún archivo")
	}
}
