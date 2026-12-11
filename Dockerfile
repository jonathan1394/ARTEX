# syntax=docker/dockerfile:1
#
# Imagen de ejecución (no compila dentro): solo instala herramientas comunes y copia el **binario único de Linux ya compilado**.
# El job binaries de CI lo compila de forma cruzada (Go puro, sin QEMU) y lo deja, según la arquitectura,
# en dist/<TARGETARCH>/artex del contexto de construcción. Así, en arm64 solo se emula la capa de apt
# y no la compilación de Next/Go, que es mucho más lenta.
#
# Para construir la imagen a mano en local, prepara antes el binario:
#   cd web && npm run build:static && cd ..
#   cp -r web/out server/webui/dist
#   CGO_ENABLED=0 GOARCH=amd64 go build -tags embedui -o dist/amd64/artex ./cmd/artex
#   docker build -t artex:local .
FROM python:3.12-slim-bookworm
ARG TARGETARCH
# Herramientas comunes: ripgrep / curl / vim y utilidades habituales de reconocimiento (ajústalas según necesites).
# Node 20.x se instala desde NodeSource: el nodejs de apt en bookworm es el 18 y Playwright requiere >=20.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_20.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# Preinstala Playwright MCP y CLI (globales) para no descargarlos con npx al ejecutar.
# @playwright/mcp: el browser MCP usa `npx @playwright/mcp` directamente (ya es global, sin -y/@latest).
# @playwright/cli: proporciona playwright-cli; tras instalarlo se comprueba con --help que se ejecuta.
# Después instala playwright (gestiona los navegadores) y usa --with-deps para dejar listo chromium y sus dependencias,
# de modo que MCP/CLI funcionen desde el primer arranque sin descargar navegadores.
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# Binario ya compilado para la arquitectura correspondiente (dist/amd64/artex o dist/arm64/artex)
COPY dist/${TARGETARCH}/artex /app/artex
# Script supervisor: al terminar el proceso decide por el código de salida si lo relanza; la actualización desde la web depende de él.
# También reenvía SIGTERM a artex: docker stop solo envía la señal al PID 1;
# sin ese reenvío, artex no la recibe, no puede cerrarse de forma ordenada y a los 10 segundos lo mata SIGKILL.
COPY start.sh /app/start.sh
RUN chmod +x /app/artex /app/start.sh
COPY skills/ /app/skills/
# Punto de persistencia de data/ (SQLite + jwt.key)
VOLUME ["/app/data"]
EXPOSE 8787 8788
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
