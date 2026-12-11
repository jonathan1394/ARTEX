# ARTEX

Sistema autónomo de pruebas de penetración (pentesting) basado en IA (backend Go + frontend Next.js).

🌐 Demo en vivo: https://artex-demo.vercel.app/

---

## Vista general de capturas

> Interacción completa en la [demo en línea](https://artex-demo.vercel.app/).

| Panel de control (resumen / uso de tokens / flujo de actividad) | Lista de tareas |
| :---: | :---: |
| ![Dashboard](screenshots/dashboard.png) | ![Tareas](screenshots/tasks.png) |

| Ejecución de tarea (sesión / llamadas a herramienta) | Grafo de exploración |
| :---: | :---: |
| ![Ejecución](screenshots/sessions.png) | ![Grafo](screenshots/graph.png) |

| Hallazgos | Activos |
| :---: | :---: |
| ![Hallazgos](screenshots/findings.png) | ![Activos](screenshots/assets.png) |

| Mapa de cobertura de activos (diseño dirigido por fuerza, resaltados probados, colapso/expansión de nodos) |
| :---: |
| ![Cobertura de activos](screenshots/assets_test.png) |

| Grabación de tráfico | Conversación con intervención humana |
| :---: | :---: |
| ![Tráfico](screenshots/traffic.png) | ![Chat](screenshots/chat.png) |

| Gestión de agentes | Configuración de LLM |
| :---: | :---: |
| ![Agente](screenshots/agents.png) | ![LLM](screenshots/llm.png) |

| Registros de aprobación | Registros del backend |
| :---: | :---: |
| ![Interceptar](screenshots/intercept.png) | ![Registros](screenshots/logs.png) |

---

## Detalles del registro de aprobaciones

Registros de "Aprobaciones" globales y "Aprobaciones de intercepción" a nivel de tarea, así como tarjetas de aprobación en conversaciones, pueden expandirse para ver detalles. La estructura sigue el componente usado en el componente de detalles de aprobación de AegisHook (https://github.com/RuoJi6/AegisHook/blob/main/web/src/components/CallDetail.vue), usando el componente y tema de ARTEX.

---

## Sincronización de activos (ScopeSentry)

Admite la sincronización directa de datos de activos desde ScopeSentry (https://github.com/Autumn-27/ScopeSentry), evitando la recopilación duplicada:
- En la página **Sincronización de activos**, ingresa la dirección de ScopeSentry y la API Key para conectar la fuente de datos.
- Elige los objetivos de sincronización y tipos de activos (dominios / subdominios / IPs / puertos / sitios / endpoints…) por **Proyecto** o **Tarea**.
- Importa con un clic y fusiona según el alcance de activos de la empresa, haciendo que los activos estén directamente disponibles en el grafo de activos de ARTEX para los agentes.

---

## Instalación

> Requiere **base de datos PostgreSQL**; configura **LLM** (define `ANTHROPIC_API_KEY` o `OPENAI_API_KEY`, también configurable desde la UI).

### Método 1: Script de un clic (recomendado)

```bash
git clone https://github.com/jonathan1394/ARTEX.git
cd ARTEX
./install.sh
```

El script hará:
- Detectar / instalar automáticamente Docker → te deja elegir **① Todo en Docker** o **② Compilación local**:
  - **① Todo en Docker**: Proporciona una contraseña de Postgres (Enter para generar aleatoria) → escribe automáticamente `.env` → `docker compose up -d`.
  - **② Compilación local**: Elige una base de datos (existente o iniciada con Docker) → genera `config.json` → compila el binario Go → inicia.
Después de la instalación, abre **http://localhost:8787** (primera visita ve a `/setup` para definir la contraseña de administrador).

### Método 2: Docker Compose (manual)

```bash
git clone https://github.com/jonathan1394/ARTEX.git
cd ARTEX
cp .env.example .env          # completa POSTGRES_PASSWORD, opcionalmente ANTHROPIC_API_KEY
docker compose up -d          # descarga la imagen ghcr.io/jonathan1394/artex + postgres
# → http://localhost:8787
```
La imagen incluye herramientas comunes (ripgrep, curl, vim, npm, nmap…). `./skills` y `./data` se montan para persistencia.

### Configuración remota de MCP

Puedes seleccionar `http` (Streamable HTTP) o `sse` (SSE legacy) en la configuración del sistema. Los servicios SSE suelen usar `GET /sse` para establecer un flujo de eventos, luego reciben peticiones JSON-RPC vía `/message?sessionId=...`. Configura la URL como `/sse` y establece el encabezado `Authorization=Bearer <token>`.

### Método 3: Descargar binarios precompilados (Releases)

Descarga el zip correspondiente de la página de [Releases](https://github.com/jonathan1394/ARTEX/releases), descomprime para obtener `artex` + `start.sh` (Windows: `start.bat`) + `skills/` + `config.example.json`:
```bash
cp config.example.json config.json   # completa la conexión a la base de datos
./start.sh                           # → http://localhost:8787
```
> Usa `start.sh` / `start.bat` para iniciar; no ejecutes `./artex` directamente. Es un script daemon: cuando el programa sale, el código de salida decide si se reinicia. El botón de "actualización con un clic" de la página se basa en este script.
> Ejemplo de daemon en segundo plano: `nohup ./start.sh >artex.log 2>&1 &`.

### Método 4: Compilar desde fuente (binario único)

```bash
# Exportación estática del frontend
cd web && npm ci && npm run build:static && cd ..
# Copiar al directorio embebido
cp -r web/out server/webui/dist
# Compilar (usa -tags embedui para embebir el frontend)
CGO_ENABLED=0 go build -tags embedui -o artex ./cmd/artex
./start.sh
```

### Método 5: Paquete de release multiplataforma

`build.sh` compila e incrusta el frontend, luego retira información de depuración y comprime el paquete zip. El modo release genera paquetes zip para Linux amd64/arm64, macOS amd64/arm64 y Windows amd64:
```bash
./build.sh --release
# Salida: dist/artex-0.3.3-*.zip
```
Los binarios autextraibles UPX pueden ser incompatibles con algunos kernels Linux, entornos de virtualización o políticas de seguridad, por lo que están desactivados por defecto. Puedes activarlos con `ARTEX_TARGETS` y `--upx` una vez confirmada la compatibilidad.

---

*Traducción al español latino del README original (chino simplificado / inglés).*