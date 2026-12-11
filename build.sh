#!/usr/bin/env bash
# Generador de versiones de ARTEX para varias plataformas.
#
# Por defecto compila un solo destino e incluye el frontend ya exportado.
# `./build.sh --release` compila y empaqueta todos los destinos de escritorio/servidor admitidos.
#
# Variables de entorno:
#   ARTEX_TARGET_OS=linux             Sistema de destino en modo de un solo destino.
#   ARTEX_TARGET_ARCH=amd64           Arquitectura de destino en modo de un solo destino.
#   ARTEX_TARGETS=linux/amd64,...     Destinos separados por comas para el modo múltiple.
#   ARTEX_BUILD_VERSION=v0.3.3        Versión incluida en el binario y en el nombre del archivo.
#   ARTEX_OUTPUT=/path/to/artex       Ruta explícita del binario en modo de un solo destino.
#   ARTEX_OUTPUT_DIR=dist             Directorio de las rutas predeterminadas de los binarios.
#   ARTEX_PACKAGE=1                   Crea un archivo zip por cada destino.
#   ARTEX_PACKAGE_DIR=dist            Directorio de los archivos de la versión.
#   ARTEX_COMPRESS=off                Modo de UPX: off, auto o required.
#   ARTEX_UPX_ARGS="--best --lzma"    Argumentos que se pasan a UPX.
#   ARTEX_SKIP_FRONTEND=1             Reutiliza server/webui/dist (para compilar con artefactos de CI).
#   ARTEX_SKIP_NPM_CI=1               Omite npm ci al recompilar el frontend.
#   ARTEX_GOSUMDB=sum.golang.org      Base de datos de sumas de verificación de Go.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok() { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Uso:
  ./build.sh                         compila para el sistema y la arquitectura actuales
  ./build.sh --target linux/amd64   compila un destino concreto
  ./build.sh --release               compila y empaqueta todos los destinos admitidos

Opciones:
  --release              compila para Linux y macOS (amd64/arm64) y Windows (amd64), y genera los zip
  --target OS/ARCH       define un único destino, por ejemplo windows/amd64
  --upx                  fuerza la compresión con UPX (puede dar problemas en algunos entornos Linux)
  --no-compress          no usa UPX; solo el recorte del enlazador de Go y la compresión zip
  --help                 muestra esta ayuda

La lista de destinos se puede cambiar con ARTEX_TARGETS, por ejemplo:
  ARTEX_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
EOF
}

RELEASE_TARGETS_DEFAULT="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64"
ARTEX_RELEASE="${ARTEX_RELEASE:-0}"
ARTEX_COMPRESS="${ARTEX_COMPRESS:-off}"
ARTEX_PACKAGE="${ARTEX_PACKAGE:-0}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --release)
      ARTEX_RELEASE=1
      ARTEX_PACKAGE=1
      shift
      ;;
    --target)
      [ "$#" -ge 2 ] || die "--target requiere un valor OS/ARCH"
      target_arg="$2"
      case "$target_arg" in
        */*)
          ARTEX_TARGET_OS="${target_arg%%/*}"
          ARTEX_TARGET_ARCH="${target_arg##*/}"
          ARTEX_TARGETS="$target_arg"
          ;;
        *) die "el destino debe ser OS/ARCH, por ejemplo linux/amd64" ;;
      esac
      shift 2
      ;;
    --no-compress)
      ARTEX_COMPRESS=0
      shift
      ;;
    --upx)
      ARTEX_COMPRESS=required
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *) die "argumento desconocido: $1 (usa --help para ver la ayuda)" ;;
  esac
done

command -v go >/dev/null 2>&1 || die "no se encontró Go (se requiere Go 1.26 o superior)"

ARTEX_GOSUMDB="${ARTEX_GOSUMDB:-sum.golang.org}"
if [ -z "${ARTEX_BUILD_VERSION:-}" ]; then
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    ARTEX_BUILD_VERSION="$(git describe --tags --always --dirty)"
  else
    ARTEX_BUILD_VERSION="dev"
  fi
fi
# Los tags de versión suelen llegar como v0.3.3; se normaliza para que la versión del binario sea uniforme.
ARTEX_BUILD_VERSION="${ARTEX_BUILD_VERSION#v}"
ARTEX_OUTPUT_DIR="${ARTEX_OUTPUT_DIR:-dist}"
ARTEX_PACKAGE_DIR="${ARTEX_PACKAGE_DIR:-$ARTEX_OUTPUT_DIR}"
ARTEX_UPX_ARGS="${ARTEX_UPX_ARGS:---best --lzma}"

if [ "${ARTEX_RELEASE}" = "1" ]; then
  ARTEX_TARGETS="${ARTEX_TARGETS:-$RELEASE_TARGETS_DEFAULT}"
else
  ARTEX_TARGET_OS="${ARTEX_TARGET_OS:-$(GOSUMDB="$ARTEX_GOSUMDB" go env GOOS)}"
  ARTEX_TARGET_ARCH="${ARTEX_TARGET_ARCH:-$(GOSUMDB="$ARTEX_GOSUMDB" go env GOARCH)}"
  ARTEX_TARGETS="${ARTEX_TARGETS:-${ARTEX_TARGET_OS}/${ARTEX_TARGET_ARCH}}"
fi

if [ "${ARTEX_SKIP_FRONTEND:-0}" = "1" ]; then
  [ -d server/webui/dist ] || die "ARTEX_SKIP_FRONTEND=1 pero no existe server/webui/dist"
else
  command -v npm >/dev/null 2>&1 || die "no se encontró npm (compilar el frontend requiere Node.js/npm)"
  command -v rsync >/dev/null 2>&1 || die "no se encontró rsync"
  info "Compilando los archivos estáticos del frontend"
  if [ "${ARTEX_SKIP_NPM_CI:-0}" != "1" ]; then
    (cd web && npm ci)
  fi
  (cd web && npm run build:static)
  info "Sincronizando el frontend con server/webui/dist"
  mkdir -p server/webui/dist
  rsync -a --delete web/out/ server/webui/dist/
fi

compress_binary() {
  binary="$1"
  goos="$2"
  case "$ARTEX_COMPRESS" in
    0|off|false|none)
      info "Se omite UPX: $binary"
      return 0
      ;;
    auto|required|true|1) ;;
    *) die "ARTEX_COMPRESS debe ser off, auto o required" ;;
  esac

  if ! command -v upx >/dev/null 2>&1; then
    if [ "$ARTEX_COMPRESS" = "required" ]; then
      die "ARTEX_COMPRESS=required pero no se encontró upx"
    fi
    warn "no se encontró upx; se conserva el resultado del enlazador: $binary"
    return 0
  fi

  before=$(wc -c < "$binary" | tr -d ' ')
  upx_args="$ARTEX_UPX_ARGS"
  [ "$goos" = "darwin" ] && upx_args="$upx_args --force-macos"
  # shellcheck disable=SC2086
  if ! upx $upx_args -- "$binary"; then
    if [ "$ARTEX_COMPRESS" = "required" ]; then
      die "falló la compresión con UPX: $binary"
    fi
    warn "UPX no admite este formato; se conserva el binario sin comprimir: $binary"
    return 0
  fi
  after=$(wc -c < "$binary" | tr -d ' ')
  ok "Compresión con UPX completada: $binary (${before} -> ${after} bytes)"
}

package_binary() {
  binary="$1"
  goos="$2"
  goarch="$3"
  package_name="artex-${ARTEX_BUILD_VERSION}-${goos}-${goarch}"
  package_root="${ARTEX_PACKAGE_DIR}/${package_name}"
  archive="${ARTEX_PACKAGE_DIR}/${package_name}.zip"

  command -v zip >/dev/null 2>&1 || die "se necesita zip para empaquetar"
  rm -rf "$package_root" "$archive"
  mkdir -p "$package_root"
  cp "$binary" "$package_root/"
  # El script supervisor es la entrada oficial: la actualización desde la web depende de que relance el proceso al terminar;
  # si se ejecuta artex directamente, no vuelve a arrancar tras actualizar. Solo se incluye el del sistema de destino.
  if [ "$goos" = "windows" ]; then
    cp start.bat "$package_root/"
  else
    cp start.sh "$package_root/"
    chmod +x "$package_root/start.sh"
  fi
  cp -R skills "$package_root/"
  cp config.example.json "$package_root/"
  if [ -f README.md ]; then cp README.md "$package_root/"; fi
  (cd "$ARTEX_PACKAGE_DIR" && zip -q -r -9 "$(basename "$archive")" "$(basename "$package_root")")
  rm -rf "$package_root"
  ok "Paquete de la Release: $archive"
}

build_target() {
  target="$1"
  case "$target" in
    */*) ;;
    *) die "destino no válido: $target (debe ser OS/ARCH)" ;;
  esac
  goos="${target%%/*}"
  goarch="${target##*/}"
  case "$goos" in
    linux|darwin|windows) ;;
    *) die "sistema no admitido: $goos (se admiten linux, darwin y windows)" ;;
  esac

  binary_name="artex"
  [ "$goos" = "windows" ] && binary_name="artex.exe"
  if [ -n "${ARTEX_OUTPUT:-}" ] && [ "$ARTEX_RELEASE" != "1" ]; then
    output="$ARTEX_OUTPUT"
  else
    output="${ARTEX_OUTPUT_DIR}/artex-${goos}-${goarch}/${binary_name}"
  fi
  mkdir -p "$(dirname "$output")"

  info "Compilando ${goos}/${goarch}, versión ${ARTEX_BUILD_VERSION}"
  GOSUMDB="$ARTEX_GOSUMDB" \
  CGO_ENABLED=0 \
  GOOS="$goos" \
  GOARCH="$goarch" \
  go build \
    -tags embedui \
    -trimpath \
    -ldflags "-s -w -buildid= -X main.version=${ARTEX_BUILD_VERSION}" \
    -o "$output" \
    ./cmd/artex

  compress_binary "$output" "$goos"
  if command -v file >/dev/null 2>&1; then file "$output"; fi
  if [ "$ARTEX_PACKAGE" = "1" ]; then package_binary "$output" "$goos" "$goarch"; fi
  ok "Compilación completada: $output"
}

write_checksums() {
  [ "$ARTEX_PACKAGE" = "1" ] || return 0
  checksum_file="$ARTEX_PACKAGE_DIR/SHA256SUMS"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$ARTEX_PACKAGE_DIR" && for archive in *.zip; do sha256sum "$archive"; done > "$(basename "$checksum_file")")
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$ARTEX_PACKAGE_DIR" && for archive in *.zip; do shasum -a 256 "$archive"; done > "$(basename "$checksum_file")")
  else
    warn "no se encontró sha256sum ni shasum; se omite SHA256SUMS"
    return 0
  fi
  ok "Archivo de verificación: $checksum_file"
}

mkdir -p "$ARTEX_OUTPUT_DIR"
if [ "$ARTEX_PACKAGE" = "1" ]; then mkdir -p "$ARTEX_PACKAGE_DIR"; fi

old_ifs="$IFS"
IFS=','
read -r -a targets <<< "$ARTEX_TARGETS"
IFS="$old_ifs"
[ "${#targets[@]}" -gt 0 ] || die "ARTEX_TARGETS no puede estar vacío"
for target in "${targets[@]}"; do
  target="${target//[[:space:]]/}"
  [ -n "$target" ] || continue
  build_target "$target"
done

if [ "$ARTEX_PACKAGE" = "1" ]; then
  write_checksums
  info "Paquetes de la Release generados en: $ARTEX_PACKAGE_DIR"
fi
