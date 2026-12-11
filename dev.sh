#!/usr/bin/env bash
# Modo desarrollo: ejecuta juntos el backend (:8787), el proxy de tráfico (:8788) y el frontend next dev (:5173).
# El /api del frontend se redirige al backend; Ctrl-C cierra todo.
#
# Para el binario único (frontend incluido), consulta «Método 4: Compilar desde fuente» en README_ES.md; no usa este script.
set -euo pipefail
cd "$(dirname "$0")"

# Al salir, termina todos los subprocesos de este grupo (backend + frontend).
cleanup() { kill 0 2>/dev/null || true; }
trap cleanup EXIT INT TERM

# Backend (go run normal, sin frontend incluido); el número de work agents simultáneos se define en «Ajustes del sistema».
go run ./cmd/artex -addr :8787 -proxy 127.0.0.1:8788 &

# Recarga en caliente del frontend (servidor de desarrollo Vite/Next; /api se redirige a :8787).
( cd web && npm run dev ) &

echo "[dev] backend :8787 / proxy :8788 / frontend http://localhost:5173  (Ctrl-C para salir)"
wait
