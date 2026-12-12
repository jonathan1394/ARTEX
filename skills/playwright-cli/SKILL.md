---
name: playwright-cli
description: Automatiza interacciones con el navegador, prueba páginas web y trabaja con pruebas de Playwright.
allowed-tools: Bash(playwright-cli:*) Bash(npx:*) Bash(npm:*)
---

<!-- Traducción al español del skill oficial de Playwright (Microsoft). Al actualizarlo, traduce los cambios. -->

# Automatización del navegador con playwright-cli

## Inicio rápido

```bash
# abre un navegador nuevo
playwright-cli open
# navega a una página
playwright-cli goto https://playwright.dev
# interactúa con la página usando las refs del snapshot
playwright-cli click e15
playwright-cli type "page.click"
playwright-cli press Enter
# toma una captura de pantalla (se usa poco: lo habitual es el snapshot)
playwright-cli screenshot
# cierra el navegador
playwright-cli close
```

## Comandos

### Básicos

```bash
playwright-cli open
# abre y navega de inmediato
playwright-cli open https://example.com/
playwright-cli goto https://playwright.dev
playwright-cli type "texto de búsqueda"
playwright-cli click e3
playwright-cli dblclick e7
# --submit pulsa Enter después de completar el elemento
playwright-cli fill e5 "user@example.com"  --submit
playwright-cli drag e2 e8
# suelta archivos o datos sobre un elemento (desde fuera de la página)
playwright-cli drop e4 --path=./image.png
playwright-cli drop e4 --data="text/plain=hello world"
playwright-cli hover e4
playwright-cli select e9 "option-value"
playwright-cli upload ./document.pdf
playwright-cli check e12
playwright-cli uncheck e12
playwright-cli snapshot
# busca un texto o una regexp en el snapshot; devuelve los nodos que coinciden con su contexto
playwright-cli find "Sign in"
playwright-cli find --regex "Sign (in|up)"
# encierra la regexp entre barras para agregar flags, p. ej., /i para ignorar mayúsculas
playwright-cli find --regex "/sign (in|up)/i"
playwright-cli eval "document.title"
playwright-cli eval "el => el.textContent" e5
# obtiene el id, la clase o cualquier atributo que no se ve en el snapshot
playwright-cli eval "el => el.id" e5
playwright-cli eval "el => el.getAttribute('data-testid')" e5
playwright-cli dialog-accept
playwright-cli dialog-accept "texto de confirmación"
playwright-cli dialog-dismiss
playwright-cli resize 1920 1080
playwright-cli close
```

### Navegación

```bash
playwright-cli go-back
playwright-cli go-forward
playwright-cli reload
```

### Teclado

```bash
playwright-cli press Enter
playwright-cli press ArrowDown
playwright-cli keydown Shift
playwright-cli keyup Shift
```

### Mouse

```bash
playwright-cli mousemove 150 300
playwright-cli mousedown
playwright-cli mousedown right
playwright-cli mouseup
playwright-cli mouseup right
playwright-cli mousewheel 0 100
```

### Guardar como

```bash
playwright-cli screenshot
playwright-cli screenshot e5
playwright-cli screenshot --filename=page.png
playwright-cli screenshot --hires
playwright-cli pdf --filename=page.pdf
```

### Pestañas

```bash
playwright-cli tab-list
playwright-cli tab-new
playwright-cli tab-new https://example.com/page
playwright-cli tab-close
playwright-cli tab-close 2
playwright-cli tab-select 0
```

### Almacenamiento

```bash
playwright-cli state-save
playwright-cli state-save auth.json
playwright-cli state-load auth.json

# Cookies
playwright-cli cookie-list
playwright-cli cookie-list --domain=example.com
playwright-cli cookie-get session_id
playwright-cli cookie-set session_id abc123
playwright-cli cookie-set session_id abc123 --domain=example.com --httpOnly --secure
playwright-cli cookie-delete session_id
playwright-cli cookie-clear

# LocalStorage
playwright-cli localstorage-list
playwright-cli localstorage-get theme
playwright-cli localstorage-set theme dark
playwright-cli localstorage-delete theme
playwright-cli localstorage-clear

# SessionStorage
playwright-cli sessionstorage-list
playwright-cli sessionstorage-get step
playwright-cli sessionstorage-set step 3
playwright-cli sessionstorage-delete step
playwright-cli sessionstorage-clear
```

### Red

```bash
playwright-cli route "**/*.jpg" --status=404
playwright-cli route "https://api.example.com/**" --body='{"mock": true}'
playwright-cli route-list
playwright-cli unroute "**/*.jpg"
playwright-cli unroute
```

### DevTools

```bash
playwright-cli console
playwright-cli console warning
playwright-cli requests
playwright-cli request 5
playwright-cli run-code "async page => await page.context().grantPermissions(['geolocation'])"
playwright-cli run-code --filename=script.js
playwright-cli tracing-start
playwright-cli tracing-stop
playwright-cli video-start video.webm
playwright-cli video-chapter "Título del capítulo" --description="Detalles" --duration=2000
playwright-cli video-stop

# anota cada acción siguiente (click, type…) con un globo que la nombra y resalta el elemento
playwright-cli video-show-actions --duration=600 --position=top-right
playwright-cli video-hide-actions

# abre el panel para revisión de interfaz o comentarios de diseño: el usuario anota la página y tú recibes la captura anotada, el snapshot y las notas
playwright-cli show --annotate

# genera un locator de Playwright para un elemento a partir de su ref o selector
playwright-cli generate-locator e5 --raw

# muestra un resaltado persistente sobre un elemento, con un estilo propio si quieres
playwright-cli highlight e5
playwright-cli highlight e5 --style="outline: 3px dashed red"
# oculta el resaltado de un elemento, o todos los de la página si no indicas uno
playwright-cli highlight e5 --hide
playwright-cli highlight --hide
```

## Salida sin formato

La opción global `--raw` quita de la salida el estado de la página, el código generado y el snapshot, y devuelve solo el valor del resultado. Úsala para pasar la salida de un comando a otras herramientas. Los comandos que no producen salida no devuelven nada.

```bash
playwright-cli --raw eval "JSON.stringify(performance.timing)" | jq '.loadEventEnd - .navigationStart'
playwright-cli --raw eval "JSON.stringify([...document.querySelectorAll('a')].map(a => a.href))" > links.json
playwright-cli --raw snapshot > before.yml
playwright-cli click e5
playwright-cli --raw snapshot > after.yml
diff before.yml after.yml
TOKEN=$(playwright-cli --raw cookie-get session_id)
playwright-cli --raw localstorage-get theme
```

Para obtener cada respuesta envuelta en JSON, usa `--json`:

```bash
playwright-cli list --json
```

## Parámetros de open

```bash
# usa un navegador concreto al crear la sesión
playwright-cli open --browser=chrome
playwright-cli open --browser=firefox
playwright-cli open --browser=webkit
playwright-cli open --browser=msedge

# emula un dispositivo móvil genérico (Pixel 10 en Chromium, iPhone 17 en WebKit).
# Prefiérelo cuando sirva la versión móvil: las páginas móviles suelen ser
# más livianas, así que los snapshots son más chicos y más baratos.
playwright-cli open --mobile
playwright-cli open --device="iPhone 15"

# usa un perfil persistente (por defecto el perfil vive en memoria)
playwright-cli open --persistent
# usa un perfil persistente en un directorio propio
playwright-cli open --profile=/path/to/profile

# se conecta al navegador mediante la extensión de Playwright
playwright-cli attach --extension=chrome

# se conecta a un Chrome o Edge en ejecución por nombre de canal
playwright-cli attach --cdp=chrome
playwright-cli attach --cdp=msedge

# se conecta a un navegador en ejecución mediante un endpoint CDP
playwright-cli attach --cdp=http://localhost:9222

# arranca con un archivo de configuración
playwright-cli open --config=my-config.json

# cierra el navegador
playwright-cli close
# se desconecta de un navegador conectado (el navegador externo sigue abierto)
playwright-cli -s=msedge detach
# borra los datos de usuario de la sesión predeterminada
playwright-cli delete-data
```

## URL con `&` en Windows

En Windows, `cmd.exe` y PowerShell toman `&` como separador de comandos, así que las URL con varios parámetros de query se cortan antes de que corra `playwright-cli`. Escapa `&` con `^&` en `cmd.exe`, o usa `--%` en PowerShell:

```batch
playwright-cli goto "https://example.com/?a=1^&b=2"
```

```powershell
playwright-cli --% goto "https://example.com/?a=1&b=2"
```

## Snapshots

Después de cada comando, playwright-cli entrega un snapshot del estado actual del navegador.

```bash
> playwright-cli goto https://example.com
### Page
- Page URL: https://example.com/
- Page Title: Example Domain
### Snapshot
[Snapshot](.playwright-cli/page-2026-02-14T19-22-42-679Z.yml)
```

También puedes pedir un snapshot cuando quieras con el comando `playwright-cli snapshot`. Las opciones de abajo se pueden combinar.

```bash
# predeterminado: guarda en un archivo con nombre según la hora
playwright-cli snapshot

# guarda en un archivo; úsalo cuando el snapshot es parte del resultado del flujo
playwright-cli snapshot --filename=after-click.yaml

# snapshot de un elemento en vez de toda la página
playwright-cli snapshot "#main"

# limita la profundidad para ahorrar, y después toma un snapshot parcial
playwright-cli snapshot --depth=4
playwright-cli snapshot e34

# incluye la caja de cada elemento como [box=x,y,ancho,alto]
playwright-cli snapshot --boxes

# busca en un snapshot grande en vez de capturarlo entero: devuelve los nodos que coinciden
# con 3 líneas de contexto alrededor de cada coincidencia (como grep -C)
playwright-cli find "Add to cart"
playwright-cli find --regex "\\$[0-9]+\\.[0-9]{2}"
```

## Cómo apuntar a los elementos

Por defecto, usa las refs del snapshot para interactuar con los elementos de la página.

```bash
# obtiene el snapshot con refs
playwright-cli snapshot

# interactúa usando una ref
playwright-cli click e15
```

También puedes usar selectores CSS o locators de Playwright.

```bash
# selector CSS
playwright-cli click "#main > button.submit"

# locator por rol
playwright-cli click "getByRole('button', { name: 'Submit' })"

# test id
playwright-cli click "getByTestId('submit-button')"
```

## Sesiones del navegador

```bash
# crea una sesión de navegador llamada "mysession" con perfil persistente
playwright-cli -s=mysession open example.com --persistent
# lo mismo, con el directorio del perfil indicado a mano (úsalo solo si te lo piden)
playwright-cli -s=mysession open example.com --profile=/path/to/profile
playwright-cli -s=mysession click e6
playwright-cli -s=mysession close  # detiene un navegador con nombre
playwright-cli -s=mysession delete-data  # borra los datos de usuario de la sesión persistente

playwright-cli list
# cierra todos los navegadores
playwright-cli close-all
# mata a la fuerza todos los procesos del navegador
playwright-cli kill-all
```

## Instalación

Si el comando global `playwright-cli` no está disponible, prueba con una versión local mediante `npx playwright cli`:

```bash
npx --no-install playwright --version
```

Si hay una versión local, usa `npx playwright cli` en todos los comandos. Si no, instala `playwright-cli` como comando global:

```bash
npm install -g @playwright/cli@latest
```

## Ejemplo: envío de un formulario

```bash
playwright-cli open https://example.com/form
playwright-cli snapshot

playwright-cli fill e1 "user@example.com"
playwright-cli fill e2 "password123"
playwright-cli click e3
playwright-cli snapshot
playwright-cli close
```

## Ejemplo: flujo con varias pestañas

```bash
playwright-cli open https://example.com
playwright-cli tab-new https://example.com/other
playwright-cli tab-list
playwright-cli tab-select 0
playwright-cli snapshot
playwright-cli close
```

## Ejemplo: depuración con DevTools

```bash
playwright-cli open https://example.com
playwright-cli click e4
playwright-cli fill e7 "test"
playwright-cli console
playwright-cli requests
playwright-cli close
```

```bash
playwright-cli open https://example.com
playwright-cli tracing-start
playwright-cli click e4
playwright-cli fill e7 "test"
playwright-cli tracing-stop
playwright-cli close
```

## Ejemplo: sesión interactiva

Pide al usuario una revisión de la interfaz o comentarios de diseño. El usuario dibuja recuadros sobre la página en vivo y escribe comentarios; tú recibes la captura anotada, el snapshot de la zona marcada y las notas del usuario. Úsalo cuando el usuario pida una «revisión de interfaz», «comentarios de diseño» o que le preguntes «qué opina, qué quiere o a qué se refiere»:

```bash
playwright-cli open https://example.com
playwright-cli show --annotate
```

## Tareas específicas

* **Correr y depurar pruebas de Playwright** [references/playwright-tests.md](references/playwright-tests.md)
* **Simular solicitudes** [references/request-mocking.md](references/request-mocking.md)
* **Ejecutar código de Playwright** [references/running-code.md](references/running-code.md)
* **Administrar sesiones del navegador** [references/session-management.md](references/session-management.md)
* **Estado de almacenamiento (cookies, localStorage)** [references/storage-state.md](references/storage-state.md)
* **Generación de pruebas (planificar / generar / reparar)** [references/test-generation.md](references/test-generation.md)
* **Trazas (tracing)** [references/tracing.md](references/tracing.md)
* **Grabación de video** [references/video-recording.md](references/video-recording.md)
* **Inspeccionar atributos de elementos** [references/element-attributes.md](references/element-attributes.md)
