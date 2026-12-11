#!/bin/sh
# Script supervisor de arranque de ARTEX (Linux / macOS / ENTRYPOINT de Docker)
#
# Uso:
#   ./start.sh                       ejecuta en primer plano (Ctrl-C para detener)
#   nohup ./start.sh >artex.log 2>&1 &   queda en segundo plano
#   ./start.sh -addr :9000           los argumentos extra se pasan tal cual a artex
#
# Solo hace una cosa: ejecuta artex y, cuando termina, decide por el código de salida si lo relanza.
#
#   0      parada normal       → sale del bucle
#   75     pide reiniciar      → relanza enseguida (se pulsó "actualizar" o "revertir" en la web)
#   otro   fallo               → espera y relanza (1→2→4… hasta 60 segundos)
#
# La descarga, la verificación SHA256 y el reemplazo no se hacen aquí a propósito: habría que escribirlos dos veces (sh y bat)
# y son justo lo que menos puede fallar. Si se instalara un binario que no arranca, este script
# lo relanzaría una y otra vez y habría que arreglarlo a mano en la máquina. Por eso todo eso queda en Go (paquete selfupdate):
# lo hace artex al arrancar y el script se mantiene simple.
set -u

cd "$(dirname "$0")" || exit 1

BIN=./artex
[ -x "$BIN" ] || { echo "[artex] no se encuentra el ejecutable $BIN" >&2; exit 1; }

RESTART_CODE=75
MAX_DELAY=60

child=0
stopping=0

# Reenvía las señales de parada a artex.
#
# En Docker es imprescindible: docker stop solo envía SIGTERM al PID 1 (este script),
# no a los subprocesos. Sin reenvío, artex no recibe la señal, no se cierra de forma ordenada y a los 10 segundos
# lo mata SIGKILL, con las tareas en curso cortadas a medias.
forward() {
	stopping=1
	if [ "$child" -ne 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
	fi
}
trap forward INT TERM

delay=1
while :; do
	"$BIN" "$@" &
	child=$!

	# Una señal interrumpe wait y hace que devuelva >128. El subproceso aún se está cerrando de forma ordenada,
	# así que hay que llamar a wait otra vez para obtener su código de salida real.
	wait "$child"
	code=$?
	if [ "$code" -gt 128 ]; then
		wait "$child"
		code=$?
	fi
	child=0

	if [ "$stopping" -eq 1 ]; then
		echo "[artex] detenido"
		exit 0
	fi

	case "$code" in
		0)
			echo "[artex] salida normal"
			exit 0
			;;
		"$RESTART_CODE")
			# Actualización/reversión lista: al relanzarse, artex completa el reemplazo durante el arranque (ver selfupdate.Bootstrap).
			echo "[artex] reinicio solicitado (se aplica la nueva versión)…"
			delay=1
			;;
		*)
			echo "[artex] salida inesperada (code=$code), se reinicia en ${delay}s" >&2
			sleep "$delay"
			delay=$((delay * 2))
			[ "$delay" -gt "$MAX_DELAY" ] && delay=$MAX_DELAY
			;;
	esac
done
