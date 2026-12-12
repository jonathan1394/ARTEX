# Administrar sesiones del navegador

Corre varias sesiones de navegador aisladas al mismo tiempo, con estado persistente.

## Sesiones de navegador con nombre

Usa la opción `-s` para aislar los contextos del navegador:

```bash
# navegador 1: flujo de autenticación
playwright-cli -s=auth open https://app.example.com/login

# navegador 2: navegación pública (cookies y almacenamiento separados)
playwright-cli -s=public open https://example.com

# los comandos quedan aislados por sesión de navegador
playwright-cli -s=auth fill e1 "user@example.com"
playwright-cli -s=public snapshot
```

## Qué aísla cada sesión

Cada sesión de navegador tiene, por separado:
- Cookies
- LocalStorage / SessionStorage
- IndexedDB
- Caché
- Historial de navegación
- Pestañas abiertas

## Comandos de sesiones

```bash
# lista todas las sesiones de navegador
playwright-cli list

# detiene una sesión (cierra el navegador)
playwright-cli close                # detiene el navegador predeterminado
playwright-cli -s=mysession close   # detiene un navegador con nombre

# detiene todas las sesiones
playwright-cli close-all

# mata a la fuerza todos los procesos daemon (para procesos colgados o zombis)
playwright-cli kill-all

# borra los datos de usuario de la sesión (directorio del perfil)
playwright-cli delete-data                # borra los datos del navegador predeterminado
playwright-cli -s=mysession delete-data   # borra los datos de un navegador con nombre
```

## Variable de entorno

Define un nombre de sesión predeterminado con una variable de entorno:

```bash
export PLAYWRIGHT_CLI_SESSION="mysession"
playwright-cli open example.com  # usa "mysession" automáticamente
```

## Patrones habituales

### Extracción en paralelo

```bash
#!/bin/bash
# extrae datos de varios sitios en paralelo

# arranca todos los navegadores
playwright-cli -s=site1 open https://site1.com &
playwright-cli -s=site2 open https://site2.com &
playwright-cli -s=site3 open https://site3.com &
wait

# toma un snapshot de cada uno
playwright-cli -s=site1 snapshot
playwright-cli -s=site2 snapshot
playwright-cli -s=site3 snapshot

# limpieza
playwright-cli close-all
```

### Sesiones para pruebas A/B

```bash
# prueba distintas experiencias de usuario
playwright-cli -s=variant-a open "https://app.com?variant=a"
playwright-cli -s=variant-b open "https://app.com?variant=b"

# compara
playwright-cli -s=variant-a screenshot
playwright-cli -s=variant-b screenshot
```

### Perfil persistente

Por defecto, el perfil del navegador vive solo en memoria. Usa la opción `--persistent` en `open` para guardarlo en disco:

```bash
# usa un perfil persistente (ubicación generada automáticamente)
playwright-cli open https://example.com --persistent

# usa un perfil persistente en un directorio propio
playwright-cli open https://example.com --profile=/path/to/profile
```

## Conectarse a un navegador en ejecución

Usa `attach` para conectarte a un navegador que ya está abierto, en vez de lanzar uno nuevo.

### Conexión por nombre de canal

Conéctate a una instancia de Chrome o Edge en ejecución por su nombre de canal. El navegador tiene que tener habilitada la depuración remota: abre `chrome://inspect/#remote-debugging` en ese navegador y marca "Allow remote debugging for this browser instance".

```bash
# se conecta a Chrome
playwright-cli attach --cdp=chrome

# se conecta a Chrome Canary
playwright-cli attach --cdp=chrome-canary

# se conecta a Microsoft Edge
playwright-cli attach --cdp=msedge

# se conecta a Edge Dev
playwright-cli attach --cdp=msedge-dev
```

Canales admitidos: `chrome`, `chrome-beta`, `chrome-dev`, `chrome-canary`, `msedge`, `msedge-beta`, `msedge-dev`, `msedge-canary`.

Si no indicas `--session`, la sesión toma el nombre del canal (p. ej., `--cdp=msedge` crea una sesión llamada `msedge`), así las conexiones en paralelo a Chrome y Edge no chocan en `default`. Usa `--session=<nombre>` para cambiarlo.

### Conexión mediante un endpoint CDP

Conéctate a un navegador que expone un endpoint del Chrome DevTools Protocol:

```bash
playwright-cli attach --cdp=http://localhost:9222
```

### Conexión mediante la extensión del navegador

Conéctate a un navegador que tiene instalada la extensión de Playwright:

```bash
playwright-cli attach --extension
```

### Desconectarse

Cierra una sesión conectada sin afectar al navegador externo:

```bash
# se desconecta de la sesión conectada predeterminada
playwright-cli detach

# se desconecta de una sesión conectada concreta
playwright-cli -s=msedge detach
```

`detach` solo funciona con sesiones creadas con `attach`. Para las creadas con `open`, usa `close`.

## Sesión de navegador predeterminada

Si omites `-s`, los comandos usan la sesión predeterminada:

```bash
# todos usan la misma sesión predeterminada
playwright-cli open https://example.com
playwright-cli snapshot
playwright-cli close  # detiene el navegador predeterminado
```

## Configuración de la sesión

Configura una sesión con opciones concretas al abrirla:

```bash
# abre con un archivo de configuración
playwright-cli open https://example.com --config=.playwright/my-cli.json

# abre con un navegador concreto
playwright-cli open https://example.com --browser=firefox

# abre con ventana visible (headed)
playwright-cli open https://example.com --headed

# abre con perfil persistente
playwright-cli open https://example.com --persistent
```

## Buenas prácticas

### 1. Pon nombres con significado a las sesiones

```bash
# BIEN: propósito claro
playwright-cli -s=github-auth open https://github.com
playwright-cli -s=docs-scrape open https://docs.example.com

# EVITA: nombres genéricos
playwright-cli -s=s1 open https://github.com
```

### 2. Limpia siempre al terminar

```bash
# detén los navegadores al terminar
playwright-cli -s=auth close
playwright-cli -s=scrape close

# o detenlos todos juntos
playwright-cli close-all

# si los navegadores dejan de responder o quedan procesos zombis
playwright-cli kill-all
```

### 3. Borra los datos de navegador viejos

```bash
# borra datos viejos del navegador para liberar espacio en disco
playwright-cli -s=oldsession delete-data
```
