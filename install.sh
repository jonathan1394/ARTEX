#!/usr/bin/env bash
# Script de instalación de ARTEX: ① todo con Docker  ② compilación y ejecución local
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){  local p="$1" d="${2:-}" a; read -rp "$p${d:+ [$d]}: " a; echo "${a:-$d}"; }
rand(){ head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24; }

# ── Detección / instalación automática de docker ───────────────────
ensure_docker(){
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    ok "docker y docker compose detectados"; return
  fi
  warn "no se encontró docker / docker compose"
  case "$(uname -s)" in
    Linux)
      if [ "$(ask '¿Instalar Docker automáticamente? (y/n)' y)" = y ]; then
        curl -fsSL https://get.docker.com | sh
        sudo usermod -aG docker "$USER" || true
        ok "Docker instalado (vuelve a iniciar sesión para usarlo sin sudo)"
      else
        die "instala docker manualmente y reintenta"
      fi ;;
    Darwin) die "en macOS instala Docker Desktop: https://www.docker.com/products/docker-desktop/" ;;
    *)      die "instala docker manualmente y reintenta" ;;
  esac
}

# ── ① Todo con Docker ───────────────────────────────
install_docker(){
  ensure_docker
  if [ ! -f .env ]; then
    cp .env.example .env 2>/dev/null || true
    local pw key
    pw="$(ask 'Contraseña de Postgres (Enter para generar una aleatoria)' "$(rand)")"
    key="$(ask 'ANTHROPIC_API_KEY (puedes dejarla vacía y configurarla luego en la UI)' '')"
    sed -i.bak "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=${pw}|" .env
    sed -i.bak "s|^ANTHROPIC_API_KEY=.*|ANTHROPIC_API_KEY=${key}|" .env
    rm -f .env.bak
    ok ".env generado (POSTGRES_PASSWORD definida)"
  else
    info "Se usa el .env existente"
  fi
  info "Descargando las imágenes e iniciando…"
  docker compose pull || true
  docker compose up -d
  ok "Inicio completado → http://localhost:8787"
  info "Ver logs: docker compose logs -f artex"
}

# ── ② Compilación y ejecución local ──────────────────────────────
install_local(){
  echo "Base de datos:"
  echo "  1) Conectar a un PostgreSQL existente"
  echo "  2) Iniciar un PostgreSQL con Docker (requiere docker)"
  case "$(ask 'Elige' 1)" in
    2)
      ensure_docker
      local pw; pw="$(ask 'Contraseña de Postgres (Enter para una aleatoria)' "$(rand)")"
      docker run -d --name artex-pg -p 5432:5432 \
        -e POSTGRES_USER=artex -e POSTGRES_PASSWORD="$pw" -e POSTGRES_DB=artex \
        -v artex-pg:/var/lib/postgresql/data postgres:16-alpine
      DB_HOST=127.0.0.1 DB_PORT=5432 DB_USER=artex DB_PASS="$pw" DB_NAME=artex DB_SSL=disable ;;
    *)
      DB_HOST="$(ask 'Dirección de la base de datos' 127.0.0.1)"
      DB_PORT="$(ask 'Puerto' 5432)"
      DB_USER="$(ask 'Usuario' artex)"
      DB_PASS="$(ask 'Contraseña' '')"
      DB_NAME="$(ask 'Nombre de la base de datos' artex)"
      DB_SSL="$(ask 'sslmode (disable/require)' disable)" ;;
  esac

  # Genera config.json
  cat > config.json <<JSON
{
  "database": {
    "host": "${DB_HOST}",
    "port": ${DB_PORT},
    "user": "${DB_USER}",
    "password": "${DB_PASS}",
    "dbname": "${DB_NAME}",
    "sslmode": "${DB_SSL}"
  }
}
JSON
  ok "config.json generado"

  # Comprobación de Go
  command -v go >/dev/null 2>&1 || die "no se encontró Go; instala Go (>=1.26): https://go.dev/dl/"
  ok "Go: $(go version)"

  # Incluir el frontend requiere node para generar los archivos estáticos
  if command -v npm >/dev/null 2>&1; then
    info "Compilando los archivos estáticos del frontend…"
    ( cd web && npm ci && npm run build:static )
    rm -rf server/webui/dist && cp -r web/out server/webui/dist
    info "Compilando el binario único con el frontend incluido…"
    CGO_ENABLED=0 go build -tags embedui -trimpath -o artex ./cmd/artex
  else
    warn "no se encontró npm: se compilará el backend **sin frontend incluido** (ejecuta aparte npm run dev)"
    CGO_ENABLED=0 go build -o artex ./cmd/artex
  fi
  ok "Compilación completada → ./artex"

  info "Iniciando… (Ctrl-C para salir)"
  ./artex
}

echo "=============================="
echo "  Instalar ARTEX"
echo "  1) Todo con Docker"
echo "  2) Ejecución local (compila con go)"
echo "=============================="
case "$(ask 'Elige' 1)" in
  1) install_docker ;;
  2) install_local ;;
  *) die "opción no válida" ;;
esac
