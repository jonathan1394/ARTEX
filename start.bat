@echo off
rem Cambia la consola a UTF-8; si no, los acentos de este archivo se ven mal en terminales con otra codificación.
chcp 65001 >nul 2>&1
rem Script supervisor de arranque de ARTEX (Windows)
rem
rem Uso:
rem   start.bat                  ejecuta en primer plano (Ctrl-C para detener)
rem   start.bat -addr :9000      los argumentos extra se pasan tal cual a artex
rem
rem Solo hace una cosa: ejecuta artex.exe y, cuando termina, decide por el código de salida si lo relanza.
rem
rem   0      parada normal      -> sale del bucle
rem   75     pide reiniciar     -> relanza enseguida (se pulsó "actualizar" o "revertir" en la web)
rem   otro   fallo              -> espera y relanza (1->2->4… hasta 60 segundos)
rem
rem La descarga, la verificación SHA256 y el reemplazo no se hacen aquí: los realiza artex al arrancar
rem (paquete selfupdate). El script se mantiene simple; más detalles al principio de start.sh.

setlocal enabledelayedexpansion
cd /d "%~dp0"

set "BIN=artex.exe"
if not exist "%BIN%" (
	echo [artex] no se encuentra el ejecutable %BIN% 1>&2
	exit /b 1
)

set "RESTART_CODE=75"
set "MAX_DELAY=60"
set /a delay=1

:loop
"%BIN%" %*
set "code=!ERRORLEVEL!"

if "!code!"=="0" (
	echo [artex] salida normal
	exit /b 0
)

if "!code!"=="%RESTART_CODE%" (
	rem Actualización/reversión lista: al relanzarse, artex completa el reemplazo durante el arranque.
	echo [artex] reinicio solicitado, se aplica la nueva versión…
	set /a delay=1
	goto loop
)

echo [artex] salida inesperada ^(code=!code!^), se reinicia en !delay!s 1>&2
rem timeout falla si la consola está redirigida, así que se usa ping (para esperar N segundos hacen falta N+1 envíos).
set /a pings=!delay!+1
ping -n !pings! 127.0.0.1 >nul 2>&1
set /a delay=!delay!*2
if !delay! gtr %MAX_DELAY% set /a delay=%MAX_DELAY%
goto loop
