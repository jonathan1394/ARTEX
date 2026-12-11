#!/usr/bin/env bash
# =============================================================================
# Script para restablecer la contraseña de administrador de ARTEX
#
# El usuario siempre es ARTEX; la contraseña se guarda como hash bcrypt en la tabla settings,
# clave auth.password_hash. Este script se conecta a la base de datos, genera el hash bcrypt con pgcrypto
# y lo escribe en esa clave; es compatible con la verificación del backend (golang.org/x/crypto/bcrypt).
#
# Dos tipos de despliegue:
#   local (por defecto): psql del host se conecta a la base de datos. Orden de prioridad de la conexión:
#                    argumentos > --dsn/$ARTEX_PG_DSN > database.* de config.json
#   docker: ejecuta psql dentro del contenedor postgres mediante `docker compose exec`
#                    (o `docker exec`), porque compose no expone el puerto 5432 al host por defecto.
#
# Ejemplos de uso:
#   ./reset-password.sh                          # local: lee config.json/entorno y pide la contraseña nueva
#   ./reset-password.sh -p 'NewPass!'            # local: contraseña nueva indicada directamente
#   ./reset-password.sh --dsn postgres://u:p@h:5432/artex
#   ./reset-password.sh -H 127.0.0.1 -P 5433 -U autopentest -W pass -d artex
#   ./reset-password.sh -m docker                # despliegue con docker (lee POSTGRES_* de .env)
#   ./reset-password.sh -m docker -c contenedor-pg --exec docker
#
# Seguridad: la contraseña nueva se pasa por variable de entorno + psql \getenv (no aparece en argv) y :'var'
# la escapa automáticamente (evita inyección SQL); la de la base de datos va en PGPASSWORD, tampoco en argv.
# =============================================================================
set -euo pipefail

PASS_KEY="auth.password_hash"
BCRYPT_COST=10

MODE=""            # local | docker (vacío = automático)
DSN=""
HOST="" PORT="" USER="" DBPASS="" DBNAME="" SSLMODE=""
CONFIG=""
CONTAINER=""       # servicio/contenedor de postgres en modo docker (por defecto, postgres)
EXEC_KIND=""       # compose | docker (qué exec usar en modo docker; vacío = automático)
NEWPASS=""
ASSUME_YES=0

die() { echo "Error: $*" >&2; exit 1; }
info() { echo "· $*" >&2; }

usage() { sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

# ---- Lectura de argumentos -------------------------------------------------------------
while [[ $# -gt 0 ]]; do
  case "$1" in
    -m|--mode)        MODE="${2:-}"; shift 2 ;;
    --dsn)            DSN="${2:-}"; shift 2 ;;
    -H|--host)        HOST="${2:-}"; shift 2 ;;
    -P|--port)        PORT="${2:-}"; shift 2 ;;
    -U|--user)        USER="${2:-}"; shift 2 ;;
    -W|--db-password) DBPASS="${2:-}"; shift 2 ;;
    -d|--dbname)      DBNAME="${2:-}"; shift 2 ;;
    --sslmode)        SSLMODE="${2:-}"; shift 2 ;;
    --config)         CONFIG="${2:-}"; shift 2 ;;
    -c|--container)   CONTAINER="${2:-}"; shift 2 ;;
    --exec)           EXEC_KIND="${2:-}"; shift 2 ;;
    -p|--new-password) NEWPASS="${2:-}"; shift 2 ;;
    -y|--yes)         ASSUME_YES=1; shift ;;
    -h|--help)        usage ;;
    *) die "argumento desconocido: $1 (usa -h para ver la ayuda)" ;;
  esac
done

# ---- Leer database.* de config.json (solo modo local y sin conexión explícita) -----
# Usa python3 si está disponible (más robusto); si no, recurre a grep (config.json tiene campos separados y regulares).
read_config_json() {
  local path="$1"
  [[ -f "$path" ]] || return 1
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$path" <<'PY'
import json, sys
try:
    d = json.load(open(sys.argv[1])).get("database", {})
except Exception:
    sys.exit(1)
# Admite dsn directo o campos separados
if d.get("dsn"):
    print("DSN\t" + d["dsn"]); sys.exit(0)
for k in ("host","port","user","password","dbname","sslmode"):
    if d.get(k) is not None:
        print(k.upper() + "\t" + str(d[k]))
PY
  else
    # Alternativa mínima: grep clave por clave (valores de texto o números)
    local k
    for k in host port user password dbname sslmode; do
      local v
      v=$(grep -oE "\"$k\"[[:space:]]*:[[:space:]]*(\"[^\"]*\"|[0-9]+)" "$path" 2>/dev/null \
            | head -1 | sed -E "s/.*:[[:space:]]*//; s/^\"//; s/\"$//") || true
      [[ -n "$v" ]] && echo -e "${k^^}\t$v"
    done
  fi
}

apply_config_fields() {
  local line key val
  while IFS=$'\t' read -r key val; do
    [[ -z "$key" ]] && continue
    case "$key" in
      DSN)      [[ -z "$DSN" ]] && DSN="$val" ;;
      HOST)     [[ -z "$HOST" ]] && HOST="$val" ;;
      PORT)     [[ -z "$PORT" ]] && PORT="$val" ;;
      USER)     [[ -z "$USER" ]] && USER="$val" ;;
      PASSWORD) [[ -z "$DBPASS" ]] && DBPASS="$val" ;;
      DBNAME)   [[ -z "$DBNAME" ]] && DBNAME="$val" ;;
      SSLMODE)  [[ -z "$SSLMODE" ]] && SSLMODE="$val" ;;
    esac
  done
}

# ---- Detección automática del modo ---------------------------------------------------------
if [[ -z "$MODE" ]]; then
  if [[ -n "$DSN$HOST$USER$DBNAME" || -n "${ARTEX_PG_DSN:-}" || -f "${CONFIG:-config.json}" ]]; then
    MODE="local"
  elif command -v docker >/dev/null 2>&1 && [[ -f docker-compose.yml ]]; then
    MODE="docker"
  else
    MODE="local"
  fi
fi
info "Modo de despliegue: $MODE"

# ---- Pedir la contraseña nueva -----------------------------------------------------------
if [[ -z "$NEWPASS" ]]; then
  read -r -s -p "Contraseña nueva (el usuario siempre es ARTEX): " NEWPASS; echo >&2
  [[ -n "$NEWPASS" ]] || die "la contraseña no puede estar vacía"
  read -r -s -p "Repítela para confirmar: " NEWPASS2; echo >&2
  [[ "$NEWPASS" == "$NEWPASS2" ]] || die "las contraseñas no coinciden"
fi
[[ -n "$NEWPASS" ]] || die "la contraseña no puede estar vacía"

# La contraseña se pasa a psql por variable de entorno (la lee \getenv; no aparece en argv/ps)
export ARTEX_RESET_NEWPASS="$NEWPASS"

# Genera el bcrypt en la base de datos y hace upsert; :'newpw' escapa la contraseña. CREATE EXTENSION es idempotente;
# si el rol no puede crear extensiones, falla aquí (ver el mensaje de error de run más abajo).
SQL=$(cat <<SQL
\\set ON_ERROR_STOP on
\\getenv newpw ARTEX_RESET_NEWPASS
CREATE EXTENSION IF NOT EXISTS pgcrypto;
INSERT INTO settings(key, value)
VALUES ('$PASS_KEY', crypt(:'newpw', gen_salt('bf', $BCRYPT_COST)))
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();
SQL
)

# ---- Ejecución -----------------------------------------------------------------
if [[ "$MODE" == "local" ]]; then
  # Prioridad de la conexión: argumentos > --dsn/$ARTEX_PG_DSN > config.json
  if [[ -z "$DSN" && -z "$HOST$USER$DBNAME" ]]; then
    [[ -n "${ARTEX_PG_DSN:-}" ]] && DSN="$ARTEX_PG_DSN"
  fi
  if [[ -z "$DSN" && -z "$HOST$USER$DBNAME" ]]; then
    cfg="${CONFIG:-config.json}"
    if [[ -f "$cfg" ]]; then
      info "Leyendo la configuración de la base de datos de $cfg"
      apply_config_fields < <(read_config_json "$cfg")
    fi
  fi

  command -v psql >/dev/null 2>&1 || die "no se encontró psql (instala postgresql-client o usa -m docker)"

  declare -a PSQL_ARGS=()
  if [[ -n "$DSN" ]]; then
    PSQL_ARGS=("$DSN")
    target="$DSN"
  else
    [[ -n "$USER"   ]] || die "falta el usuario de la base de datos (-U) o un config.json/DSN válido"
    [[ -n "$DBNAME" ]] || die "falta el nombre de la base de datos (-d) o un config.json/DSN válido"
    HOST="${HOST:-127.0.0.1}"; PORT="${PORT:-5432}"; SSLMODE="${SSLMODE:-disable}"
    PSQL_ARGS=(-h "$HOST" -p "$PORT" -U "$USER" -d "$DBNAME")
    [[ -n "$SSLMODE" ]] && export PGSSLMODE="$SSLMODE"
    [[ -n "$DBPASS" ]] && export PGPASSWORD="$DBPASS"
    target="$USER@$HOST:$PORT/$DBNAME"
  fi

  info "Base de datos de destino: $target"
  if [[ "$ASSUME_YES" -ne 1 ]]; then
    read -r -p "¿Restablecer la contraseña de ARTEX en esta base de datos? [y/N] " ans
    [[ "$ans" == "y" || "$ans" == "Y" ]] || die "cancelado"
  fi

  if ! printf '%s\n' "$SQL" | psql "${PSQL_ARGS[@]}" -v ON_ERROR_STOP=1 -q >/dev/null; then
    die "no se pudo guardar. Si el error es de permisos o falta pgcrypto, usa un rol que pueda crear extensiones o ejecuta antes CREATE EXTENSION pgcrypto."
  fi

else
  # ---- docker ----
  command -v docker >/dev/null 2>&1 || die "no se encontró docker"
  CONTAINER="${CONTAINER:-postgres}"

  # Elige el exec: primero docker compose exec (nombre del servicio); si no, docker exec (nombre del contenedor)
  if [[ -z "$EXEC_KIND" ]]; then
    if docker compose version >/dev/null 2>&1 && [[ -f docker-compose.yml ]]; then
      EXEC_KIND="compose"
    else
      EXEC_KIND="docker"
    fi
  fi

  # Credenciales de psql en el contenedor: argumentos, luego POSTGRES_* de .env y, por último, el valor por defecto de compose (artex)
  if [[ -f .env ]]; then
    # shellcheck disable=SC1091
    set -a; . ./.env; set +a
  fi
  DUSER="${USER:-${POSTGRES_USER:-artex}}"
  DNAME="${DBNAME:-${POSTGRES_DB:-artex}}"
  [[ -n "$DBPASS" ]] && export PGPASSWORD="$DBPASS"
  [[ -z "${PGPASSWORD:-}" && -n "${POSTGRES_PASSWORD:-}" ]] && export PGPASSWORD="$POSTGRES_PASSWORD"

  info "Destino: psql -U $DUSER -d $DNAME en el contenedor $CONTAINER (exec=$EXEC_KIND)"
  if [[ "$ASSUME_YES" -ne 1 ]]; then
    read -r -p "¿Restablecer la contraseña de ARTEX en la base de datos de este contenedor? [y/N] " ans
    [[ "$ans" == "y" || "$ans" == "Y" ]] || die "cancelado"
  fi

  # -e solo con el nombre, sin valor → se hereda del entorno actual y la contraseña no aparece en argv de docker.
  declare -a EXEC_CMD
  if [[ "$EXEC_KIND" == "compose" ]]; then
    EXEC_CMD=(docker compose exec -T -e ARTEX_RESET_NEWPASS -e PGPASSWORD "$CONTAINER"
              psql -U "$DUSER" -d "$DNAME" -v ON_ERROR_STOP=1 -q)
  else
    EXEC_CMD=(docker exec -i -e ARTEX_RESET_NEWPASS -e PGPASSWORD "$CONTAINER"
              psql -U "$DUSER" -d "$DNAME" -v ON_ERROR_STOP=1 -q)
  fi

  if ! printf '%s\n' "$SQL" | "${EXEC_CMD[@]}" >/dev/null; then
    die "no se pudo guardar. Revisa el contenedor (-c), la cuenta de la base de datos (POSTGRES_* de .env) y que el rol tenga permisos para pgcrypto."
  fi
fi

unset ARTEX_RESET_NEWPASS
echo "✓ Contraseña de administrador restablecida. Inicia sesión con el usuario ARTEX y la contraseña nueva (no hace falta reiniciar)."
