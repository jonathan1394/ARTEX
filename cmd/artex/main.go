// Command artex ejecuta el backend de ARTEX: los dos almacenes de grafo en SQLite,
// el motor de exploración basado en eventos y la API HTTP JSON que consume el
// frontend shadcn/ui.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/selfupdate"
	"github.com/Autumn-27/artex/server"
)

// version es la versión de compilación, inyectada al publicar mediante
// -ldflags "-X main.version=<tag>". Por defecto es "dev" en compilaciones locales.
var version = "dev"

const banner = `
    _    ____ _____ _______  __
   / \  |  _ \_   _| ____\ \/ /
  / _ \ | |_) || | |  _|  \  /
 / ___ \|  _ < | | | |___ /  \
/_/   \_\_| \_\|_| |_____/_/\_\
`

// printBanner escribe en stdout el banner de arranque y la información de versión y
// entorno de ejecución.
func printBanner(addr string) {
	fmt.Print(banner)
	fmt.Println("  Sistema autónomo de pruebas de penetración con IA")
	fmt.Printf("  Versión %s  ·  %s/%s  ·  %s  ·  escuchando en %s\n\n",
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), addr)
}

// main solo traduce el resultado de run al código de salida del proceso. El código de
// salida forma parte del protocolo de actualización (el script de inicio que supervisa lo
// lee para decidir si nos vuelve a lanzar; ver selfupdate.ExitRestart), así que el cuerpo
// tiene que estar en una función que pueda *retornar* en lugar de hacer os.Exit
// saltándose sus propios defer.
func main() {
	os.Exit(run())
}

func run() int {
	var (
		addr    = flag.String("addr", ":8787", "HTTP listen address")
		dataDir = flag.String("data", filepath.Join(config.BaseDir(), "data"), "data directory for SQLite stores (default: data/ next to the executable)")
		proxy   = flag.String("proxy", "127.0.0.1:8788", "traffic recording proxy address (empty to disable)")
	)
	flag.Parse()

	// pasar la versión de compilación al paquete server para que GET /api/health pueda
	// informarla a la barra superior del frontend.
	server.BuildVersion = version

	printBanner(*addr)

	// capturar los logs del backend en el sumidero en memoria (sin dejar de enviarlos a
	// stderr) para que la página /logs pueda mostrar un stream de logs en vivo. Hacer esto
	// primero, para capturar también los logs de arranque.
	server.StartLogCapture()

	// Arranque de la autoactualización: instalar un binario preparado, o contar un intento de
	// arranque posterior al reemplazo y revertir si la nueva compilación sigue fallando. Debe
	// ejecutarse antes de abrir los almacenes o enlazar un puerto: esto puede terminar en
	// «salir y dejar que el script de inicio me vuelva a lanzar», y no tiene sentido pagar
	// antes el costo de ninguno de los dos.
	action, upState := selfupdate.Bootstrap()
	server.SetBootUpdateState(upState)
	if action == selfupdate.Restart {
		return selfupdate.ExitRestart
	}

	// mostrar qué archivo de configuración lee el binario (ruta absoluta, para que el
	// "config.json" relativo de `go run`, resuelto respecto al CWD, no sea ambiguo).
	cfgPath := config.Path()
	if abs, e := filepath.Abs(cfgPath); e == nil {
		cfgPath = abs
	}
	if _, e := os.Stat(cfgPath); e == nil {
		log.Printf("[config] Archivo de configuración: %s", cfgPath)
	} else {
		log.Printf("[config] Archivo de configuración: %s (no existe: solo se probará la variable de entorno ARTEX_PG_DSN)", cfgPath)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := shutdownContext(sigCtx)
	defer shutdown(agent.AbortShutdown)

	mgr, err := server.NewManager(*dataDir, *proxy)
	if err != nil {
		log.Fatalf("open stores: %v", err)
	}
	defer mgr.Close()

	// Sobrevivir este tiempo significa que la compilación recién instalada sí funciona, así
	// que se quita el marcador de actualización y se deja de contar intentos. Hasta que se
	// dispare, cada arranque incrementa la cuenta y una compilación que sigue fallando se
	// revierte.
	settle := time.AfterFunc(selfupdate.SettleDelay, selfupdate.Settle)
	defer settle.Stop()

	skillDir := config.SkillDir()
	if abs, err := filepath.Abs(skillDir); err == nil {
		skillDir = abs
	}
	log.Printf("[config] Directorio de skills: %s", skillDir)
	srv := server.New(ctx, mgr, skillDir, *dataDir, config.BaseDir())
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	go func() {
		log.Printf("ARTEX %s backend listening on %s (data=%s, workers=%d)", version, *addr, *dataDir, mgr.Workers())
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("serve: %v", err)
		}
	}()

	// Hay dos salidas: una señal (parada normal → salida 0, el script de inicio deja de
	// repetir) o una actualización preparada / reversión (→ salida 75, el script nos vuelve a
	// lanzar y el arranque de más arriba instala la nueva compilación).
	code := 0
	select {
	case <-ctx.Done():
	case <-server.RestartRequested():
		code = selfupdate.ExitRestart
		shutdown(agent.AbortShutdown)
	}

	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	return code
}

// shutdownContext no deriva de signalCtx a propósito. Si lo hiciera, el simple
// context.Canceled del padre podría ganar la carrera antes de que AbortShutdown se
// asociara al hijo, y se perdería la causa de diagnóstico en cada Agent en ejecución.
func shutdownContext(signalCtx context.Context) (context.Context, context.CancelCauseFunc) {
	ctx, shutdown := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-signalCtx.Done():
			shutdown(agent.AbortShutdown)
		case <-ctx.Done():
		}
	}()
	return ctx, shutdown
}
