package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// smokeEnv hace que el subproceso lanzado por la prueba de humo omita Bootstrap directamente.
//
// En rigor, no pasaría nada sin esto: el os.Executable() del subproceso es artex.new, y todas
// las rutas que se derivan de ahí llevan el prefijo .new, así que no tocan los archivos de
// actualización reales. Pero depender de esa coincidencia es demasiado frágil; el
// cortocircuito explícito se entiende de un vistazo y además le ahorra al subproceso una
// consulta inútil al disco.
const smokeEnv = "ARTEX_SELFUPDATE_SMOKE"

// Action es la instrucción que Bootstrap le da a main.
type Action int

const (
	// Continue: iniciar el server con normalidad.
	Continue Action = iota
	// Restart: salir de inmediato con ExitRestart para que el script supervisor vuelva a lanzar
	// el proceso.
	Restart
)

// State describe el estado de la actualización en este arranque, para que /api/update/check
// informe fielmente al frontend «si la última actualización tuvo éxito o se revirtió».
type State struct {
	Pending     bool   // reemplazo hecho, estabilidad aún sin confirmar
	RolledBack  bool   // este arranque acaba de ejecutar una reversión automática
	FailedStage bool   // el archivo preparado no pasó la verificación o la prueba de humo y se descartó
	Detail      string // explicación de una frase para el usuario
}

// Bootstrap se ejecuta al principio de main; se debe llamar antes de escuchar en cualquier
// puerto o abrir la base de datos.
//
// Tres situaciones:
//
//	① existe el archivo preparado artex.new → verificar + prueba de humo; si pasa, reemplazar y pedir reinicio;
//	  si no, descartarlo y seguir con la versión anterior
//	② solo queda el archivo marcador        → se acaba de hacer el reemplazo;
//	  sumar un intento y revertir tras suficientes fallos consecutivos
//	③ no hay nada                           → arranque normal
func Bootstrap() (Action, State) {
	if os.Getenv(smokeEnv) != "" {
		return Continue, State{}
	}
	p, err := ResolvePaths()
	if err != nil {
		log.Printf("[update] se omite el arranque de la actualización: %v", err)
		return Continue, State{}
	}

	if _, err := os.Stat(p.New); err == nil {
		return applyStaged(p)
	}

	m, ok := readMarker(p.Marker)
	if !ok {
		return Continue, State{}
	}
	return confirmOrRollback(p, m)
}

// applyStaged atiende el caso «existe un archivo preparado»: si pasa la verificación, hace el
// reemplazo; si falla, lo descarta.
//
// Este es el único lugar de todo el proceso de actualización que sobrescribe el ejecutable, y
// también la última barrera: la prueba de humo detiene problemas como descargas dañadas,
// arquitectura equivocada o dependencias dinámicas faltantes. Si se deja pasar un binario que
// no puede ejecutarse, el script supervisor lo lanzará una y otra vez sin descanso, mientras
// que el código Go no tendrá oportunidad de ejecutarse y la reversión automática será
// imposible.
func applyStaged(p Paths) (Action, State) {
	m, _ := readMarker(p.Marker)

	if err := verifyStaged(p); err != nil {
		log.Printf("[update] la nueva versión preparada no pasó la comprobación y se descartó; continúa la versión actual: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "La nueva versión no pasó la comprobación y se descartó: " + err.Error()}
	}

	if err := swap(p); err != nil {
		log.Printf("[update] falló el cambio de versión; continúa la versión actual: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "Falló el cambio de versión: " + err.Error()}
	}

	// Reemplazo correcto. Se conserva el marcador y se deja que el próximo arranque (que ya
	// ejecuta la versión nueva) confirme si es estable.
	m.Attempts = 0
	if m.StagedAt == 0 {
		m.StagedAt = time.Now().Unix()
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] falló al escribir la marca de actualización (se pierde la reversión automática): %v", err)
	}
	log.Printf("[update] se instaló %s; se cierra para reiniciar (exit %d)", orUnknown(m.To), ExitRestart)
	return Restart, State{Pending: true}
}

// confirmOrRollback atiende «el arranque posterior al reemplazo»: acumula los intentos y, si
// se supera el límite, restaura la versión anterior.
//
// La cuenta solo aumenta cuando el código Go ya está en ejecución, así que cubre los fallos de
// tipo «se puede ejecutar, pero se cae al inicializar» (configuración incompatible, puerto
// ocupado, migración de la base de datos fallida). El caso «ni siquiera se puede hacer exec»
// lo detiene la prueba de humo previa al reemplazo; solo los dos juntos dan cobertura
// completa.
func confirmOrRollback(p Paths, m marker) (Action, State) {
	m.Attempts++
	if m.Attempts > maxAttempts {
		if err := rollback(p); err != nil {
			// Si hasta la reversión falló, no hay que volver a reiniciar, o se entraría en un bucle
			// infinito de reinicios. Se borra el marcador y se deja que el proceso arranque en el estado
			// actual: si no puede, el usuario al menos verá la causa en los logs.
			log.Printf("[update] la nueva versión falló al iniciar %d veces seguidas y también falló la reversión: %v", maxAttempts, err)
			_ = os.Remove(p.Marker)
			return Continue, State{Detail: "La nueva versión no pudo iniciar y también falló la reversión: " + err.Error()}
		}
		log.Printf("[update] la nueva versión falló al iniciar %d veces seguidas; se volvió a %s y se cierra para reiniciar (exit %d)",
			maxAttempts, orUnknown(m.From), ExitRestart)
		_ = os.Remove(p.Marker)
		return Restart, State{RolledBack: true, Detail: fmt.Sprintf("La nueva versión no pudo iniciar; se volvió a %s", orUnknown(m.From))}
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] falló al actualizar la marca de actualización: %v", err)
	}
	log.Printf("[update] iniciando la nueva versión (intento %d/%d); la actualización se confirma cuando funcione de forma estable",
		m.Attempts, maxAttempts)
	return Continue, State{Pending: true}
}

// Settle confirma que la versión nueva ya funciona de forma estable y borra el marcador de
// actualización.
//
// main lo llama con retraso después de que el HTTP empieza a escuchar: solo cuenta si
// sobrevive ese tiempo; de lo contrario, el marcador se queda donde está y los próximos
// arranques siguen acumulando intentos hasta que se dispara la reversión.
func Settle() {
	p, err := ResolvePaths()
	if err != nil {
		return
	}
	settle(p)
}

func settle(p Paths) {
	if _, ok := readMarker(p.Marker); !ok {
		return // no es un arranque posterior a una actualización; nada que hacer
	}
	if err := os.Remove(p.Marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[update] falló al borrar la marca de actualización: %v", err)
		return
	}
	log.Printf("[update] la nueva versión funciona de forma estable; actualización completada (la versión anterior se conserva como %s)", p.Old)
}

// SettleDelay es el tiempo de ejecución necesario para considerar que «la versión nueva
// sobrevivió».
const SettleDelay = 30 * time.Second

// verifyStaged verifica el archivo preparado: primero compara el SHA256 y luego lo lanza de
// verdad una vez.
func verifyStaged(p Paths) error {
	want, err := os.ReadFile(p.Sum)
	if err != nil {
		return fmt.Errorf("leer la suma de verificación: %w", err)
	}
	got, err := fileSHA256(p.New)
	if err != nil {
		return fmt.Errorf("calcular la suma de verificación: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(string(want)), got) {
		return errors.New("SHA256 no coincide (descarga dañada o alterada)")
	}
	return smokeTest(p.New)
}

// smokeTest lanza el binario nuevo con -h para confirmar que de verdad se puede ejecutar en
// este sistema. Detiene una gran clase de problemas: descargas truncadas, arquitectura
// equivocada (exec format error), dependencias faltantes, etc.
func smokeTest(bin string) error {
	if err := os.Chmod(bin, 0o755); err != nil {
		return fmt.Errorf("dar permiso de ejecución: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "-h")
	cmd.Env = append(os.Environ(), smokeEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return errors.New("La prueba básica agotó su tiempo (el nuevo binario no responde)")
	}
	if err != nil {
		snippet := strings.TrimSpace(string(out))
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		return fmt.Errorf("Falló la prueba básica: %v: %s", err, snippet)
	}
	return nil
}

// swap reemplaza el binario actual por la versión nueva preparada.
//
// Tanto Unix como Windows permiten hacer rename de un ejecutable en uso (lo que Windows
// prohíbe es borrarlo y sobrescribirlo; rename no está incluido), así que aquí no hace falta
// separar por plataforma ni detenernos antes.
func swap(p Paths) error {
	// En Windows, rename no sobrescribe un destino existente; hay que eliminar antes el .old que
	// dejó la actualización anterior.
	if err := os.Remove(p.Old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("limpiar la copia anterior %s: %w", p.Old, err)
	}
	if err := os.Rename(p.Current, p.Old); err != nil {
		return fmt.Errorf("respaldar la versión actual: %w", err)
	}
	if err := os.Rename(p.New, p.Current); err != nil {
		// El reemplazo falló pero la versión actual ya se movió: hay que devolverla a su lugar tal
		// cual, o el próximo arranque no tendrá ejecutable.
		if rerr := os.Rename(p.Old, p.Current); rerr != nil {
			return fmt.Errorf("falló la instalación de la nueva versión (%v) y también la restauración de la actual: %w", err, rerr)
		}
		return fmt.Errorf("instalar la nueva versión: %w", err)
	}
	_ = os.Remove(p.Sum)
	return nil
}

// rollback restaura la versión anterior respaldada por swap.
func rollback(p Paths) error {
	if _, err := os.Stat(p.Old); err != nil {
		return fmt.Errorf("no hay una copia para revertir %s: %w", p.Old, err)
	}
	// Mover a .failed la versión nueva que no arranca, para poder investigarla, en lugar de
	// borrarla directamente.
	failed := p.Current + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(p.Current, failed); err != nil {
		return fmt.Errorf("apartar la versión fallida: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		return fmt.Errorf("restaurar la versión anterior: %w", err)
	}
	return nil
}

// Rollback es la implementación de /api/update/rollback: vuelve a la versión anterior a
// petición del usuario. Solo hace el reemplazo; el reinicio también se deja al script
// supervisor (quien llama sale después con ExitRestart).
func Rollback() error {
	p, err := ResolvePaths()
	if err != nil {
		return err
	}
	if _, err := os.Stat(p.Old); err != nil {
		return errors.New("No hay una versión anterior para revertir (" + p.Old + " no existe)")
	}
	cleanStaged(p)
	if err := smokeTest(p.Old); err != nil {
		return fmt.Errorf("la versión anterior no se puede ejecutar; se rechaza la reversión: %w", err)
	}
	// Intercambiar el actual y el respaldo: después de revertir se puede volver de nuevo.
	tmp := p.Current + ".swap"
	_ = os.Remove(tmp)
	if err := os.Rename(p.Current, tmp); err != nil {
		return fmt.Errorf("apartar la versión actual: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		_ = os.Rename(tmp, p.Current)
		return fmt.Errorf("instalar la versión anterior: %w", err)
	}
	if err := os.Rename(tmp, p.Old); err != nil {
		log.Printf("[update] falló al ordenar las copias después de revertir (no afecta al funcionamiento): %v", err)
	}
	_ = os.Remove(p.Marker)
	return nil
}

// HasBackup indica si existe una versión anterior a la que se pueda revertir, para que el
// frontend decida si muestra el botón de revertir.
func HasBackup() bool {
	p, err := ResolvePaths()
	if err != nil {
		return false
	}
	_, err = os.Stat(p.Old)
	return err == nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "versión desconocida"
	}
	return s
}
