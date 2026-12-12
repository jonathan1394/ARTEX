---
name: scopesentry
description: Administra la plataforma de escaneo de seguridad ScopeSentry (proyectos, tareas, plantillas, activos y nodos) a través de su MCP. Úsala cuando el usuario mencione ScopeSentry, el MCP, una API Key, tareas de escaneo o consultas de activos.
mcps: ScopeSentry
---

# Guía de uso del MCP de ScopeSentry

Para usuarios con una **instancia de ScopeSentry ya desplegada**. Permite conectarse a la plataforma desde Cursor (o cualquier otro cliente MCP) sin necesidad del código fuente.

## 1. Preparación

### 1.1 Verificar que el servicio sea accesible

- Interfaz web predeterminada: `http://<host>`
- Endpoint del MCP: `http://<host>/mcp` (si hay un proxy inverso delante, usa la dirección `/mcp` real)

### 1.2 Crear una API Key

1. Inicia sesión en la interfaz web de ScopeSentry desde un navegador.
2. Abre la página de administración de **API Key** y crea una clave (o usa el endpoint que te indique el administrador).
3. Guarda la cadena `ssk_...` que devuelve (**se muestra una sola vez**).

### 1.3 Configurar el MCP en Cursor

Cursor → Settings → MCP → Add Server:

```json
{
  "mcpServers": {
    "scopesentry": {
      "url": "http://<tu-host>:8082/mcp",
      "headers": {
        "X-API-Key": "ssk_<tu-clave>"
      }
    }
  }
}
```

También puedes usar: `Authorization: Bearer ssk_<tu-clave>`

Después de configurarlo, reinicia o recarga el MCP en Cursor y comprueba que en la lista de herramientas aparezcan `list_projects`, `list_assets`, etc.

---

## 2. Resumen de herramientas

| Herramienta              | Para qué sirve |
| ------------------------ | -------------------------------------------------------------- |
| `list_projects`          | Árbol de proyectos agrupados por etiqueta (incluye los ID) |
| `list_projects_data`     | Lista paginada de proyectos, con búsqueda por nombre |
| `get_project`            | Detalle de un proyecto |
| `create_project`         | Crea un proyecto |
| `list_tasks`             | Lista de tareas de escaneo |
| `get_task`               | Detalle de una tarea |
| `list_scan_templates`    | Lista de plantillas de escaneo |
| `get_scan_template`      | Detalle de una plantilla |
| `list_plugin_modules`    | Nombres de los módulos del flujo de escaneo |
| `list_plugins`           | Plugins disponibles (incluye el hash y los parámetros predeterminados) |
| `create_scan_template`   | Crea una plantilla de escaneo |
| `create_scan_task`       | Crea una tarea de escaneo |
| `list_assets`            | Consulta activos de distintos tipos (lista paginada) |
| `count_assets`           | Cuenta activos (`/api/assets/common/total`) |
| `get_asset_detail`       | Detalle de un activo o una vulnerabilidad |
| `add_asset_tag`          | Agrega una etiqueta a un activo |
| `list_nodes`             | Lista de nodos de escaneo |

Los parámetros siguen el schema de cada herramienta del MCP. La sintaxis de `search` y `filter` es la misma en `list_assets` y `count_assets`: lee la descripción de `list_assets` antes de consultar activos.

Si solo necesitas el total, usa `count_assets` (coincide con el endpoint del total de la paginación web) en vez de recorrer las páginas de `list_assets`.

---

## 3. Flujos habituales

### 3.1 Consultar activos de un proyecto

Si el usuario o el contexto ya indican un proyecto, incluye `filter.project` para acotar la búsqueda y evitar respuestas lentas por datos de otros proyectos. Si no se conoce un proyecto concreto, se puede omitir el filtro.

1. Usa `list_projects` o `list_projects_data` para obtener el **ObjectID** del proyecto (`id` / `children[].value`).
2. Llama a `list_assets` con `filter.project` (**tiene que ser el ID, no el nombre del proyecto**).

```json
{
  "asset_type": "asset",
  "pageIndex": 1,
  "pageSize": 20,
  "search": "domain=^example.com",
  "filter": {
    "project": ["<ObjectIDDelProyecto>"]
  }
}
```

### 3.2 Crear una tarea de escaneo

1. Usa `list_nodes` para obtener los nombres de los nodos en línea.
2. Usa `list_scan_templates` o `create_scan_template` para obtener el **ObjectID** de la plantilla.
3. Llama a `create_scan_task`: `name` y `node` son obligatorios; `template` tiene que ser el ID de la plantilla (no el nombre).

**Origen de los objetivos, `targetSource` (igual que en la interfaz web):**

| targetSource | Descripción | Parámetros obligatorios |
| ------------ | ----------- | ------------------- |
| `general`    | Objetivos escritos directamente | `target` |
| `project`    | Lee los objetivos de un proyecto | `project` (array de ObjectID de proyectos) |
| `asset`      | Busca en la biblioteca de activos web | `search`; opcionales `project`, `filter`, `targetNumber` |
| `RootDomain` | Busca en la biblioteca de dominios raíz | `search`; opcionales `project`, `filter`, `targetNumber` |
| `subdomain`  | Busca en la biblioteca de subdominios | `search`; opcionales `project`, `filter`, `targetNumber` |
| `UrlScan`    | Busca en los resultados del escaneo de URL | `search`; opcionales `project`, `filter`, `targetNumber` |
| `*Source` (p. ej., `subdomainSource`) | Crea desde la página de activos, con lo «seleccionado» o lo «buscado» | Con `targetTp=search` usa `search`; con `targetTp=select` usa `targetIds` |

**Ejemplo: escaneo directo de dominios raíz:**

```json
{
  "name": "ejemplo-recoleccion-subdominios",
  "node": ["node-1"],
  "template": "<ObjectIDDeLaPlantilla>",
  "targetSource": "general",
  "target": "example.com\nfoo.com",
  "project": ["<ObjectIDDelProyecto>"]
}
```

**Ejemplo: escaneo posterior sobre la biblioteca de subdominios (filtrado por el nombre de la tarea anterior):**

```json
{
  "name": "ejemplo-puertos-y-vulnerabilidades",
  "node": ["node-1"],
  "template": "<ObjectIDDeLaPlantillaDeModulosPosteriores>",
  "targetSource": "subdomain",
  "search": "task==\"ejemplo-recoleccion-subdominios\"",
  "project": ["<ObjectIDDelProyecto>"]
}
```

### 3.3 Recolección completa de un dominio raíz (se recomienda en dos etapas)

Si la entrada es un **dominio raíz** y necesitas recolectar todo, divide el escaneo en dos etapas en vez de correr el flujo completo de una vez.

**Por qué:** las tareas distribuidas se reparten por **objetivo individual**. Si un nodo recibe un dominio raíz, los subdominios que descubra los procesa ese mismo nodo. Eso desequilibra la carga, hace todo más lento y aumenta los errores.

**Buena práctica:**

1. **Etapa 1: solo recolección de subdominios**
   - `targetSource`: `general`
   - `target`: todos los dominios raíz (uno por línea)
   - Plantilla: activa solo `SubdomainScan` y `SubdomainSecurity` (descubrimiento de subdominios + toma de control)
   - Usa `get_task` para esperar a que termine

2. **Etapa 2: módulos posteriores**
   - `targetSource`: `subdomain`
   - `search`: `task=="<nombre de la tarea de la etapa 1>"` (coincidencia exacta)
   - `project` opcional para acotar
   - Plantilla: escaneo de puertos, mapeo de activos, escaneo de vulnerabilidades, etc. (puede omitir `SubdomainScan`)
   - Los subdominios se reparten entre los nodos como objetivos independientes, lo que mejora el paralelismo

Lo mismo se puede hacer desde la interfaz web: filtra la página de activos «subdominio» por nombre de tarea y pulsa «Crear tarea a partir de los subdominios».

```mermaid
flowchart LR
    A[Lista de dominios raíz] --> B[Etapa 1: general + SubdomainScan]
    B --> C[Subdominios guardados]
    C --> D[Etapa 2: subdomain + task==nombre de la tarea de la etapa 1]
    D --> E[Módulos de puertos / activos / vulnerabilidades]
```

### 3.4 Crear una plantilla de escaneo

1. Llama a `list_plugin_modules` → obtén los nombres de los módulos.
2. Llama a `list_plugins` (opcionalmente filtrado por `module`) → obtén el `hash` y el `parameter` predeterminado de cada plugin.
3. Llama a `create_scan_template` e indica en el campo `modules` «módulo → array de hashes de plugins».

---

## 4. Consulta de activos (`list_assets` / `count_assets`)

`count_assets` usa los mismos campos `asset_type`, `search` y `filter` que `list_assets` y devuelve `{ "total": N }`, igual que el endpoint web `/api/assets/common/total`.

```json
{
  "asset_type": "subdomain",
  "search": "task==\"NombreDeUnaTarea\"",
  "filter": { "project": ["<ObjectIDDelProyecto>"] }
}
```

**Consejos de rendimiento (valen para `list_assets` y `count_assets`):**
- Si hay un proyecto indicado, usa siempre `filter.project` para reducir el espacio de búsqueda.
- En `search`, usa `==` (exacto) o `^` (prefijo) sobre campos indexados (ver la sección 4.3) en vez del operador aproximado `=`, que no usa índices y puede ser lento en tablas grandes.
- Si no hay contexto de proyecto, no fuerces un filtro de proyecto.

Los tipos que admiten `filter.project` están en la tabla de la sección 4.4.

### 4.1 Tipos de activo (`asset_type`)

- `asset`, `RootDomain`, `subdomain`, `app`, `mp`, `UrlScan`, `SensitiveResult`, `DirScanResult`, `crawler`, `vulnerability`, `PageMonitoring`, `IPAsset`, `SubdomainTakerResult`

Alias (ejemplos): `web` → `asset`, `vuln` → `vulnerability`, `ip` → `IPAsset`, `url` → `UrlScan`.

### 4.2 Resumen de parámetros

| Parámetro | Significado |
| --------- | --------------------------------------------------- |
| `pageIndex` / `pageSize` | Paginación; valores predeterminados 1 / 20 |
| `search` | Expresión de búsqueda (ver la sección siguiente) |
| `filter` | Filtro JSON de coincidencia exacta (ver la sección siguiente) |
| `sort` | Solo lo admiten **UrlScan** y **DirScanResult** (orden por `length`) |
| `sid` | Solo para **SensitiveResult**: nombre de la regla de sensibilidad |

`search` y `filter` **se pueden usar juntos**.

### 4.3 Expresión `search`

Lenguaje propio (**no es SQL**):

| Operador | Significado | Usa índice | Ejemplo |
| -------- | ------- | ----------- | ------- |
| `=`  | Coincidencia aproximada (regex) | No | `domain=example` |
| `==` | Coincidencia exacta | **Sí** | `port==443` |
| `!=` | Distinto de | - | `port!="80"` |
| `&&` | Y | - | `domain==example.com && port==443` |
| `\|\|` | O | - | `title=admin \|\| body=login` |

**Campos indexables:** `domain`, `ip`, `port`, `title`, etc. Solo **`==`** o el **prefijo `^`** (p. ej., `domain=^example.com`) aprovechan los índices. El operador aproximado `=` se convierte en una regex y **no** usa índices, así que puede ser lento con muchos datos.

**Campos de búsqueda comunes a todos los tipos:** `tag`, `task` (nombre de la tarea), `rootDomain`.

**No** pongas `project` en `search` (se ignora o da error si se combina con `&&`). Usa `filter.project`.

**Campos de búsqueda habituales por tipo de activo:**

| asset_type | Campos |
| ---------- | ------------------------------------------------------------ |
| asset | domain, ip, port, service, app, title, statuscode, icon, banner, type, body, header |
| RootDomain | domain, icp, company |
| subdomain | domain, ip, type, value |
| app | name, icp, company, category, description, url, apk |
| mp | name, icp, company, category, description, url |
| UrlScan | url, input, source, resultId, type |
| SensitiveResult | url, sname, body, info, md5 |
| DirScanResult | url, statuscode, redirect, length |
| vulnerability | url, vulname, matched, request, response, level |
| crawler | url, method, body, resultId |
| PageMonitoring | url, hash, diff, response |
| IPAsset | ip, domain, port, service, webServer, app |
| SubdomainTakerResult | domain, value, type, response |

**Ejemplos de búsqueda:**

- `domain==www.example.com && port==443` (exacta, con índice)
- `domain=^example.com` (prefijo, con índice)
- `ip==192.168.1.1`
- `task=="NombreDeUnaTarea"`
- `level==high` (vulnerability)
- `statuscode==200` (DirScanResult)

Usa `=` solo para buscar texto contenido, p. ej., `title=admin` (sin índice; combínalo con el filtro de proyecto para acotar).

### 4.4 Filtro exacto `filter`

Objeto JSON: varios valores de una misma clave se combinan con **O**; claves distintas, con **Y**.

**Si hay un proyecto indicado, prefiere `filter.project`:** obtén el ObjectID con `list_projects` / `list_projects_data`. Si no hay información del proyecto, omite el filtro.

| Clave de filter | Significado | Formato del valor |
| ---------- | ------- | ------------ |
| `project` | Proyecto al que pertenece | **ObjectID** (de la lista de proyectos) |
| `task` | Tarea de origen | **Nombre de la tarea** (campo `name` de `list_tasks`) |
| `port` | Puerto | p. ej., `"443"` |
| `service` | Servicio / protocolo | p. ej., `"https"` |
| `app` | Huella de la aplicación | p. ej., `"Nginx"` |
| `icon` | Hash del ícono | - |
| `statuscode` | Código de estado HTTP | Sobre todo para `asset` |
| `status` | Estado | Código HTTP en UrlScan/DirScan; estado de gestión en vulnerabilidades y sensibilidad |
| `level` | Severidad de la vulnerabilidad | `critical` / `high` / `medium` / `low` / `info` |
| `type` | Tipo de registro | p. ej., A o CNAME en subdominios |
| `color` | Color de la regla de sensibilidad | SensitiveResult |
| `sname` | Nombre de la regla de sensibilidad | SensitiveResult |
| `tags` | Etiquetas | - |

**Claves de filter disponibles por tipo de activo:**

| asset_type | Claves de filter |
| ---------- | ------------------------------------------------------------ |
| asset | project, port, service, app, icon, statuscode, type, task, tags |
| RootDomain | project, tags |
| subdomain | project, type, task, tags |
| app / mp | project, tags |
| UrlScan | status, tags |
| DirScanResult | status, tags |
| SensitiveResult | status, color, sname, tags |
| crawler | project, task, tags |
| vulnerability | project, level, status, task, tags |
| PageMonitoring / SubdomainTakerResult | tags |
| IPAsset | project, port, service, app |

**Ejemplo de filtro:**

```json
{ "project": ["<ObjectIDDelProyecto>"], "port": ["443"] }
```

**Ejemplo de consulta combinada:**

```json
{
  "asset_type": "asset",
  "search": "domain=^baidu && port==443",
  "filter": { "project": ["<ObjectIDDelProyecto>"] },
  "pageIndex": 1,
  "pageSize": 10
}
```

**Notas:**

- Siempre que puedas, usa `filter.project`; **no** uses el nombre visible del proyecto.
- Usa `==` para valores conocidos y `^` para prefijos; evita búsquedas aproximadas `=` pesadas en tablas grandes.
- Para el estado HTTP de UrlScan, usa `filter.status`; en DirScanResult también puedes filtrar con `search` usando `statuscode==200`.
- En SensitiveResult, filtra por nombre de regla con `search` (`sname=NombreDeLaRegla`) o con `filter.sname`.

### 4.5 Orden (`sort`)

Solo **UrlScan** y **DirScanResult** admiten orden:

```json
{ "length": "ascending" }
```

Los demás tipos ignoran `sort` y se ordenan por fecha de creación.

---

## 5. Nombres de los módulos de las plantillas

`TargetHandler`, `SubdomainScan`, `SubdomainSecurity`, `PortScanPreparation`, `PortScan`, `PortFingerprint`, `AssetMapping`, `AssetHandle`, `URLScan`, `WebCrawler`, `URLSecurity`, `DirScan`, `VulnerabilityScan`, `PassiveScan`

---

## 6. Solución de problemas

| Síntoma | Solución |
| -------- | ---------------------------------------------------- |
| No aparecen herramientas en el MCP | Revisa la URL, la API Key y que ScopeSentry esté funcionando |
| 401 / 403 | Vuelve a crear o reemplaza la API Key |
| No se encuentra el activo | Comprueba que `filter.project` use el ObjectID; no pongas `project` en `search` |
| Falla la creación de la plantilla o la tarea | `template` tiene que ser el ObjectID de una plantilla; `node`, el nombre de un nodo en línea |
| La consulta es lenta o se queda colgada | Agrega `filter.project` si puedes; usa `==` o `^` sobre campos indexados en vez de `=`; reduce `pageSize` |
