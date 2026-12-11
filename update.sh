#!/usr/bin/env bash
# Script de actualización de ARTEX: ① con Docker (descarga la imagen nueva y recrea)  ② compilación local (recompila el binario)
# Complementa a install.sh: install hace la primera instalación y update pasa a una versión nueva.
# La migración de la BD no se ejecuta a mano: artex aplica schema.sql de forma idempotente en cada arranque (con ADD COLUMN/CREATE
# INDEX IF NOT EXISTS), es decir, «reiniciar es migrar». Los datos (volumen pgdata, ./data, ./skills) no se ven afectados.
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){  local p="$1" d="${2:-}" a; read -rp "$p${d:+ [$d]}: " a; echo "${a:-$d}"; }

# ── Opcional: traer el código más reciente (actualiza compose, scripts y fuentes)───────
sync_repo(){
  [ -d .git ] && command -v git >/dev/null 2>&1 || { warn "no es una copia de trabajo de git; se omite git pull"; return; }
  [ "$(ask '¿Traer el código más reciente (git pull --ff-only)? (y/n)' y)" = y ] || return
  if ! git pull --ff-only; then
    warn "git pull no pudo avanzar (hay cambios locales o la rama divergió): resuélvelo a mano y reintenta; por ahora se usa el código actual"
  fi
}

# ── ① Actualización con Docker ───────────────────────────────
update_docker(){
  command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 \
    || die "no se encontró docker / docker compose; instala primero con ./install.sh"
  [ -f .env ] || die "no se encontró .env; ejecuta primero ./install.sh para la instalación inicial"

  # Opcional: actualizar a un tag concreto (si se deja vacío se usa ARTEX_TAG de .env; por defecto, latest)
  local tag; tag="$(ask 'Tag de la imagen (Enter para usar .env / latest)' '')"
  if [ -n "$tag" ]; then
    if grep -q '^ARTEX_TAG=' .env; then
      sed -i.bak "s|^ARTEX_TAG=.*|ARTEX_TAG=${tag}|" .env && rm -f .env.bak
    else
      printf '\nARTEX_TAG=%s\n' "$tag" >> .env
    fi
    ok "ARTEX_TAG establecido en ${tag}"
  fi

  # Solo se toca artex: postgres está fijo en 16-alpine y no necesita actualizarse (descargarlo sería gastar ancho de banda
  # y un cambio de versión mayor puede traer incompatibilidades). artex declara depends_on postgres, así que al hacer up
  # con el nombre del servicio, pg se inicia si estaba parado y, si ya funciona, se deja como está sin recrearlo.
  info "Descargando la imagen nueva (solo artex)…"
  docker compose pull artex
  info "Recreando e iniciando (artex migra el esquema al arrancar)…"
  docker compose up -d artex
  ok "Actualización completada → http://localhost:8787"
  info "Ver logs: docker compose logs -f artex"
  info "Limpiar imágenes antiguas (opcional): docker image prune -f"
}

# ── ② Actualización con compilación local ──────────────────────────────
update_local(){
  command -v go >/dev/null 2>&1 || die "no se encontró Go (>=1.26): https://go.dev/dl/"
  [ -f config.json ] || warn "no se encontró config.json; si es la primera instalación, usa ./install.sh"
  ok "Go: $(go version)"

  if command -v npm >/dev/null 2>&1; then
    info "Recompilando los archivos estáticos del frontend…"
    ( cd web && npm ci && npm run build:static )
    rm -rf server/webui/dist && cp -r web/out server/webui/dist
    info "Recompilando el binario único con el frontend incluido…"
    CGO_ENABLED=0 go build -tags embedui -trimpath -o artex ./cmd/artex
  else
    warn "no se encontró npm: se compila el backend **sin frontend incluido** (ejecuta aparte npm run dev)"
    CGO_ENABLED=0 go build -o artex ./cmd/artex
  fi
  ok "Compilación completada → ./artex"
  warn "reinicia el proceso artex para aplicar los cambios (al arrancar migra el esquema)"
}

echo "=============================="
echo "  Actualizar ARTEX"
echo "  1) Con Docker (descarga la imagen nueva y recrea)"
echo "  2) Local (recompila con go)"
echo "=============================="
case "$(ask 'Elige' 1)" in
  1) sync_repo; update_docker ;;
  2) sync_repo; update_local ;;
  *) die "opción no válida" ;;
esac
