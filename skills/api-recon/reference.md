# api-recon — Manual de referencia

Recetas de grep, plantilla de `config.json` y solución de problemas. Todos los grep se ejecutan sobre el directorio `js/`. Si el bundle está en una sola línea, puedes pasar antes `js-beautify` o `sed 's/}/}\n/g'`; por lo general basta con un raw grep con ventana de contexto.

## Descripción de los scripts

Todos los archivos de `scripts/` son **plantillas de referencia** y deben ajustarse al sitio objetivo antes de ejecutarlos. Puntos de cambio típicos:

| Script | Elementos que suelen requerir ajuste |
|---|---|
| `harvest_static.py` | regex de endpoints, análisis del manifest de webpack/Vite, publicPath de microfrontends, reintentos/concurrencia |
| `runtime_harvest.js` | nombres de campo y valor de éxito de neutralize, reglas de coincidencia y estructura del body de los stubs, origen de routes, grabación de WS, `waitUntil`/`routeTimeout`/`proxy` |
| `preload.js` | `loginPathRe`, L1 stubs, `neutralize.fields`, `apiPattern`, si se habilita L3, `recordDetail`, `observe.*`, `neutralizeVueRouter` |
| `spider_mpa.py` | enlaces destructivos en `--exclude`, cookie, depth/max, filtro del mismo dominio |
| `extract_route_map.py` | regex de `routeMap` / `routeLink`, patrón de nombres de KEY |
| `build_perm_tree.py` | análisis de `userRouteAuth`, heurística de jerarquía de `ROOTS`/`PREFIX_PARENT`, nombres de los campos externos del stub |
| `config.json` | punto único para todos los parámetros anteriores específicos del sitio |

Se recomienda guardar los archivos ajustados en el directorio de trabajo de la tarea (p. ej., `recon/`) e indicar en el informe los cambios concretos respecto de los scripts de referencia.

---

## A. Las tres puertas de la ingeniería inversa

### A1. Puerta de renderizado — «¿cómo se determina que hay sesión iniciada?»

```bash
grep -rhoaE '.{0,40}(isLogin|isAuthenticated|loggedIn|hasLogin|requireAuth)\b.{0,80}' js | head
grep -rhoaE 'function (getUser|getToken|getAuth)[0-9]?\([^)]*\)\{.{0,200}' js | head
grep -rhoaE '(localStorage|sessionStorage)\.getItem\("[^"]+"\)' js | sort -u
grep -rhoaE '(Cookies?|cookie)\.(get|load)\("[^"]+"\)' js | sort -u
grep -rhoaE '\batob\(|JSON\.parse\(|jwt|decode' js | head
```

Busca la cadena `isLogin = f(getUser())` → `getUser = decode(storage.read(KEY))` y determina la **clave de almacenamiento**, el **contenedor** (Cookie vs localStorage) y la **codificación**:

| Codificación | Cómo falsificarla en config |
|---|---|
| Cadena en texto plano / `"1"` / token | `"value": "anything-truthy"` |
| `JSON.parse(x)` | `"value": "json:{\"id\":1,\"username\":\"admin\"}"` |
| `JSON.parse(atob(x))` | `"value": "b64json:{\"id\":1,\"username\":\"admin\"}"` |
| JWT | JWT sin firma/`alg:none`, o firmado con una clave incluida en el bundle |
| Cifrado (SM2/AES/RSA) | Busca claves incrustadas en el código; si la puerta de renderizado solo necesita un blob decodificable, se puede forjar; si no, recurre al análisis estático |

→ Escríbelo en `cookies` / `localStorage`.

### A2. Puerta del interceptor — «¿qué provoca el salto a /login?»

```bash
grep -rhoaE '.{0,60}(interceptors\.response|axios|request\.use).{0,120}' js | head
grep -rhoaE '.{0,40}(response_code|errcode|errno|\bcode\b|\bret\b|\bstatus\b)\s*[=!]==?\s*[\-0-9]{1,4}.{0,60}' js | head -20
grep -rhoaE '.{0,40}(未登录|请重新登录|登录已过期|unauthorized|登录失效|授权|token.{0,10}invalid).{0,40}' js | head
grep -rhoaE '.{0,30}(location\.href|router\.(push|replace)|navigate)\([^)]*login[^)]*\)' js | head
```

Determina: el **nombre del campo**, el **valor de éxito** (normalmente `0` o `200`) y el **valor de fallo que provoca la redirección**. Verifícalo con una junk session:

```bash
curl -sk -X POST -H 'Cookie: <fakekey>=junk' https://target/api/<protected> -d '{}' -H 'Content-Type: application/json'
```

→ Escríbelo en `neutralize.fields` + `neutralize.success`.

### A3. Puerta de contenido — «¿de dónde vienen los menús y permisos?»

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl|resource|nav)[^"]*"' js | sort -u
grep -rhoaE '.{0,30}(menus|permissions|menuList|routeList|authList|role_permissions)\b.{0,120}' js | head
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|hasPermission|checkAuth' js | head
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head
```

**Dos capas de datos** (habitual en backends empresariales):

| API | payload típico | Consumidor |
|---|---|---|
| `.../role_permissions` | `{ permissions: string[], role_type }` | guardias de ruta, ACL a nivel de botón |
| `.../permissions/all` | `tree[{ code, position, children }]` | renderizado del menú lateral |
| `userRouteAuth` dentro del bundle | `{ CODE: { url, name? } }` | code → path del frontend |
| `routeMap` dentro del bundle | `{ KEY: { name, link } }` | resolución de alias (webpack `o.DASHBOARD`) |

Lee el código del consumidor para confirmar cómo filtra `getResultTree(tree, permissions)` y qué campo comprueban `v-if` / `hasAuth(code)`.

**Forge manual** (sitios pequeños): construye un payload permissive → `stubs`.

**Reconstrucción del árbol de permisos completo** (sitios grandes, con la barra lateral o los submódulos aún en blanco): ver la **sección I**.

---

## B. Plantilla de config.json

```json
{
  "baseUrl": "https://target/",
  "runtimeMode": "both",
  "chromium": "/usr/bin/chromium",

  "cookies": [
    { "name": "auth", "value": "b64json:{\"id\":1,\"username\":\"admin\",\"role\":\"admin\",\"func\":{},\"permissions\":[\"*\"]}" }
  ],
  "localStorage": { "token": "faketoken", "isLogin": "1" },

  "neutralize": {
    "fields": ["response_code", "code", "errno", "ret", "status"],
    "success": 0,
    "flags": { "success": true, "message": "ok" }
  },
  "forward": true,
  "loginUrlPattern": "/login",
  "apiPattern": "/api/|/rest/|/graphql",

  "mockTier": "L1+L2",
  "recordDetail": true,
  "observe": {
    "storageReads": false,
    "cookieReads": false,
    "xhrHeaders": true
  },
  "neutralizeVueRouter": true,
  "stubs": [
    {
      "match": "permissions/all|/menu|role_permissions",
      "body": {
        "response_code": 0, "code": 0,
        "data": {
          "permissions": ["*"],
          "menus": [
            { "name": "dashboard", "path": "/dashboard", "show": true, "children": [] },
            { "name": "alert", "path": "/alert", "show": true, "children": [] }
          ]
        }
      }
    }
  ],

  "explore": {
    "clickTabs": true,
    "clickTables": true,
    "pushStateFallback": true,
    "maxMenuItems": 50
  },

  "routes": ["/dashboard", "/alert", "/asset", "/device", "/report", "/config", "/system"],
  "waitMs": 1500, "perRouteMs": 900, "headless": true,
  "waitUntil": "domcontentloaded",
  "routeTimeout": 12000,
  "proxy": "",

  "captureResponses": true, "recordWs": true, "respMax": 600
}
```

Descripción de los campos:
- `runtimeMode`: `depth` (Puppeteer), `coverage` (browser MCP), `both`
- Prefijo de `cookies[].value`: `b64json:` → base64(JSON); `json:` → JSON sin procesar; sin prefijo → literal
- `forward: true` reenvía la solicitud real y reescribe el campo del código; `false` usa stubs totalmente sin conexión
- `mockTier`: niveles de preload habilitados en modo coverage, como `L1+L2` o `L1+L2+L3`
- `routes` viene de `routes.txt`; tras forjar el menú, el harness agrega automáticamente los `<a href>`
- `captureResponses` / `recordWs` solo tienen efecto en modo depth
- `waitUntil`: en SPA grandes usa `domcontentloaded` para evitar que `networkidle2` se quede colgado
- `routeTimeout`: tiempo límite de `page.goto` por ruta (milisegundos)
- `proxy`: `--proxy-server` de Puppeteer; también se puede definir `HTTP_PROXY` / `HTTPS_PROXY`

### B1. Plantilla de stub doble (role_permissions + permissions/all)

```json
"stubs": [
  {
    "match": "role_permissions",
    "body": {
      "response_code": 0,
      "data": {
        "permissions": ["MONITOR", "MONITOR_ALERT", "THREAT", "ASSETS_RISK"],
        "role_type": "SUPER_ADMIN"
      }
    }
  },
  {
    "match": "permissions/all",
    "body": {
      "response_code": 0,
      "data": [
        {
          "code": "MONITOR",
          "position": 1,
          "children": [
            { "code": "MONITOR_ALERT", "position": 1, "children": [] }
          ]
        }
      ]
    }
  }
]
```

Los nombres de los campos externos (`response_code` / `code` / `data`) deben coincidir con la puerta del interceptor de A2; `permissions` debe cubrir todos los leaf code del tree.

---

## C. Modo coverage: configuración de preload

Edita el objeto `CONFIG` al inicio de `scripts/preload.js`, o reemplázalo antes de inyectarlo por CDP:

```javascript
const CONFIG = {
  loginPathRe: /\/(login|signin)(\/|$|\?)/i,
  mockTier: 'L1+L2',
  forward: true,
  recordDetail: true,
  extractUrlsFromResponse: true,
  neutralizeVueRouter: true,
  observe: { storageReads: false, cookieReads: false, xhrHeaders: true },
  neutralize: { fields: ['response_code', 'code'], success: 0 },
  stubs: [ /* igual que stubs en config.json */ ],
  apiPattern: /\/(api|apis|v\d+|dev|internal|graphql)\//i,
};
```

Verificación: `window.__API_RECON_PRELOAD__ === true` y el pathname se mantiene estable.

Exportar los resultados grabados:

```javascript
JSON.stringify({
  apis: [...window.__API_RECON_LOG__],
  detail: window.__API_RECON_DETAIL__,
  routes: [...(window.__API_RECON_ROUTES__ || [])],
  observe: window.__API_RECON_OBSERVE__,
}, null, 2)
```

---

## D. Capacidades de Hook de preload / runtime

Capacidades de Hook del navegador integradas en preload (coverage) y runtime_harvest (depth), y su cobertura:

| Capacidad de Hook | Valor para descubrir API | Cobertura |
|---|---|---|
| Hook de fetch / XHR.open | Graba URL/método de las solicitudes | ✅ `recordDetail` + `__API_RECON_LOG__` |
| Hook de XHR.setRequestHeader | Descubre encabezados como Authorization | ✅ `observe.xhrHeaders` |
| Hook de lectura de localStorage/cookie | Confirma los nombres de las claves de sesión | ⚠️ Opcional: `observe.storageReads/cookieReads` |
| Obtención de rutas en Vue | Completa frontendRoutes | ✅ `__API_RECON_ROUTES__` (rutas ya cargadas) |
| Neutralización de guardias de ruta de Vue / bloqueo de la redirección al login | Abre los módulos para que disparen API | ✅ `neutralizeVueRouter` + neutralización de saltos nativos |
| Obtención de rutas en React | Completa rutas | ⚠️ Estático + clics; sin Hook específico |
| Bloqueo de saltos de página (path de login) | Permanecer en la página para analizarla | ⚠️ Solo bloquea el path de login, para no impedir la navegación de negocio |
| Hook de bibliotecas de cifrado (CryptoJS/SM, etc.) | Parámetros cifrados → body de API en texto plano | ❌ Hay que hacer el Hook manual de los argumentos de la función de cifrado; la conclusión se escribe en config |
| Evasión (bypass) del antidepurado | Sin ella, runtime no graba las API | ❌ Requiere tratamiento manual; el análisis estático sigue disponible |

---

## E. Regex de extracción de endpoints (cuando el análisis estático da muy pocos)

Amplía `extract_endpoints` en `harvest_static.py`, o hazlo manualmente:

```bash
grep -rhoaE '"/[a-z][A-Za-z0-9_/\-]{3,}"' js | sort -u
grep -rhoaE '/api/[a-zA-Z0-9_./-]+' js | sort -u
```

---

## F. Solución de problemas

| Síntoma | Causa → solución |
|---|---|
| Muy pocas API estáticas | El dialecto de los endpoints no coincide → amplía la regex (sección D) |
| Número de chunks ≪ manifest | Chunks CSS-only o sin desplegar; los 404 ya se reintentaron |
| runtime sigue mostrando la página de login | Error en la puerta de renderizado → revisa A1: nombre de la clave, contenedor, codificación, domain |
| Entra al shell pero los módulos están en blanco | Puerta de contenido → forja el menú (A3); quizá los path de `routes` no sean correctos |
| Cada ruta solo tiene bootstrap/locale | Códigos de permiso incompletos → reconstrucción del árbol de permisos de la sección I; revisa el stub doble `role_permissions` + `permissions/all` |
| La barra lateral tiene elementos pero las subpáginas están en blanco | Al tree le faltan nodos intermediate o el code no coincide con `userRouteAuth` |
| Todas las API saltan al login | Puerta del interceptor → confirma `neutralize`; los campos anidados requieren ampliar la lógica de walk |
| 0 tramas de WS | Solo hace subscribe tras una interacción del usuario; aumenta `perRouteMs` |
| Cuerpo de la respuesta vacío | Solo hay respuestas reales con `forward: true` |
| Falta Chromium | Instala chromium o define `config.chromium` / `CHROMIUM` |
| Muchos Mock y aun así vuelve al login | El Hook llega demasiado tarde o falta el setter de `location.href` → document-start + preload |
| Todas las listas vacías | Es normal que L3 devuelva arreglos vacíos; sigue haciendo clic en Tab/configuración/detalle |
| Se toman acciones de Redux por rutas | Filtra los path internos que contengan get/set/change/clear/toggle/upload |
| Vue sigue saltando al login | preload no se inyecta en document-start → cambia el momento de inyección; o, con `neutralizeVueRouter: false`, limpia las guardias manualmente |
| La respuesta contiene URL que no llegaron al log | Activa `extractUrlsFromResponse`; o extráelas manualmente de `__API_RECON_DETAIL__` |
| No se conoce el nombre del encabezado Authorization | Activa `observe.xhrHeaders` o mira los encabezados de la solicitud en DevTools |
| runtime muy lento / agota el tiempo | Cambia a `waitUntil: domcontentloaded`; reduce `routeTimeout`; no uses `networkidle2` |
| Falla la conexión del proxy | Revisa `proxy` / las variables de entorno; Puppeteer y curl deben usar el mismo puerto de proxy |

---

## G. Objetivos hardened

Cuando el servidor valida la sesión en cada paso (cookie firmada que no se puede forjar, menús renderizados en el servidor que no admiten stub), runtime se queda detenido en el shell. Comportamiento esperado:

- **El análisis estático basta para enumerar endpoints** — los path de los módulos están en el código
- Si la autorización lo permite, ejecuta el mismo harness con una **sesión real**: `forward: true`, sin necesidad de neutralize, para capturar methods/params/responses reales

---

## H. Lista de verificación de una tarea

1. Confirma el alcance autorizado
2. **Lee** `scripts/harvest_static.py` → ajústalo al objetivo → ejecútalo → revisa `api_static.txt` y `routes.txt`
3. **Phase 1b**: ampliación de ventana alrededor del path + capa de enlace → `param_candidates.json` (sección J)
4. Ingeniería inversa de A1/A2/A3 → escribe el `config.json` específico del sitio
5. **Lee y ajusta** `runtime_harvest.js` / `preload.js` antes de ejecutarlos
6. `runtimeMode=depth`: `npm install` → ejecuta el script harvest ajustado
7. `runtimeMode=coverage/both`: inyecta en document-start el preload ajustado → enumeración dinámica con browser MCP + **matriz de activación de parámetros**
8. Los módulos no se renderizan → **reconstrucción del árbol de permisos de la sección I** → patch de los stubs → vuelve a ejecutar
9. diff de varias muestras de parámetros + deducción a partir de errores → `params_merged.json`
10. Combina → `site_map.json` + `api_merged.txt`, indicando con honestidad la cobertura, las carencias y los cambios en los scripts

---

## I. Reconstrucción del árbol de permisos (profundización de la Phase 4)

Úsala cuando forjar un simple `menus: [{ path, show: true }]` no surte efecto y los submódulos siguen sin hacer mount.

### I1. Localizar el módulo auth

```bash
grep -l 'userRouteAuth' js/*.js
grep -l 'routeMap\|routeLink' js/*.js
grep -rhoaE 'getResultTree|role_permissions|permissions/all' js | head
```

Anota: el **path de la API de permisos**, los **nombres de los campos de la respuesta** y el **nombre de archivo del chunk consumidor**.

### I2. Extraer routeMap

```bash
python3 scripts/extract_route_map.py recon/js recon/
# genera recon/route_map.json
```

Si aparece `[!] no se encontró ningún patrón routeMap`: amplía la regex de `extract_route_map.py`, o usa grep manualmente:

```bash
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head -20
```

### I3. Construir el árbol de permisos + stub

```bash
python3 scripts/build_perm_tree.py recon/js recon/ --config recon/config.json
```

Lógica del script:
1. Analiza `userRouteAuth={MONITOR:{url:...},...}` (incluidos los alias de webpack `He=o.DASHBOARD`)
2. Usa `route_map.json` para resolver alias → path real
3. Infiere el parent por el prefijo del code (`MONITOR_ALERT` → `MONITOR`)
4. Genera `permissions_tree.json`, `permissions_all_stub.json` y `role_permissions_stub.json`
5. Con `--config`, escribe automáticamente los `stubs` de `config.json` y amplía `routes`

**Ajusta según el objetivo** (al inicio del script):
- `DEFAULT_ROOTS`: lista de code de los módulos de nivel superior
- `DEFAULT_PREFIX_PARENT`: mapeo `PREFIX_` → parent
- `DEFAULT_EXTRA_PARENT`: nodos orphan cuya relación no depende del prefijo

### I4. Verificar la coherencia de los stubs

```bash
# la cantidad de permissions debe ser ≈ el número de entradas de userRouteAuth
wc -l recon/perm_codes_all.txt
# routes debe cubrir todos los link de route_map
python3 -c "import json; m=json.load(open('recon/route_map.json')); r=set(json.load(open('recon/config.json'))['routes']); print('missing', [v['link'] for v in m.values() if v['link'] not in r])"
```

### I5. Volver a ejecutar runtime y comparar

```bash
node recon/runtime_harvest.js recon/config.json
# compara el número de entradas de runtime_api.json antes y después del forge; revisa si /attack, /asset, etc. muestran API de módulos
```

| Antes del forge | Después del forge (con éxito) |
|---|---|
| Las mismas 3–5 entradas de bootstrap en cada ruta | Rutas distintas activan distintas module API |
| Solo `/api/locale/language` | Aparecen endpoints de módulos `/api/web/...` |
| `routes.txt` con menos de diez rutas | `routes` con 80–110+ procedentes de route_map |

### I6. Si sigue fallando

- **Modo coverage**: haz clic en la barra lateral + Tab; el gating de permisos quizá solo haga la solicitud tras la interacción
- **Campos del stub**: compara el nesting de la API real (curl + session real) con el del stub
- **Guardias adicionales**: busca con grep comprobaciones a nivel de botón como `hasPermission|checkRole|func.` y amplía `role_permissions.permissions`
- **Respaldo estático**: los path de API de los módulos siguen en `api_static.txt` y runtime solo completa METHOD/body; para los parámetros conserva `param_candidates.json` + las muestras ya grabadas

---

## J. Ingeniería inversa de parámetros (Phase 1b / 5b / 5c)

**Es una metodología, no un script genérico.** Para hallar path se usan regex; para hallar parámetros, ampliación de ventana alrededor de un ancla + cadena de enlace de la UI + diff de varias muestras + deducción a partir de errores.

### J1. Ampliación de ventana — del path al objeto que arma la solicitud

```bash
# usa como ancla los path ya conocidos de la Phase 1
grep -n '"/api/user/list"' js/*.js
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' js | head
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' js | head
grep -rhoaE '(get|post|put|delete|patch)\([^,]+,\s*\{' js | head
```

### J2. Capa de envoltura y forma de transmisión

```bash
# axios / request unificado
grep -rhoaE '(axios|request)\.(get|post|put|delete|patch)\(' js | head
grep -rhoaE 'interceptors\.(request|response)' js | head

# GraphQL
grep -rhoaE '(query|mutation)\s+\w+|gql`|graphql\(' js | head
grep -rhoaE '\$[a-zA-Z_]+\s*:\s*(Int|String|Boolean|\[)' js | head

# FormData / multipart
grep -rhoaE 'FormData|\.append\(' js | head

# parámetros de ruta
grep -rhoaE 'path:\s*"/[^"]*:[^"]+"' js | head
grep -rhoaE 'useParams|route\.params|\$route\.params' js | head
```

### J3. Puerta de validación — obligatorio / formato / enumeración

```bash
grep -rhoaE '(required|message|pattern|enum|validator)\s*:' js | head
grep -rhoaE 'yup\.|zod\.|async-validator|Form\.Item|a-form-item|el-form-item' js | head
grep -rhoaE 'rules\s*:\s*\[|name:\s*["\'][a-zA-Z_]+["\']' js | head
grep -rhoaE 'label.*value|options\s*:\s*\[' js | head
```

### J4. Capa de enlace — formulario → API

```bash
grep -rhoaE 'onFinish|handleSubmit|getFieldsValue|validateFields' js | head
grep -rhoaE '(pick|omit|transform|dayjs|moment)\(' js | head
```

Complemento con runtime: DevTools → Network → solicitud → **Iniciador** (call stack); desde `fetch`/`send`, sube hasta la función que arma la solicitud.

### J5. Parámetros cifrados

```bash
grep -rhoaE 'encrypt|decrypt|sign|CryptoJS|sm2|sm3|sm4|RSA|AES' js | head
```

**No adivines campos sobre el texto cifrado** — haz Hook de los **argumentos de entrada** de la función de cifrado y graba el payload plaintext antes de cifrar; escribe la conclusión en `config.json` / `param_candidates.json`.

### J6. Matriz de activación de parámetros (obligatoria en la Phase 3)

Para cada módulo, graba una vez cada operación y haz diff del body/query de las solicitudes:

| Operación | Qué observar |
|---|---|
| Primera pantalla de la lista | valores predeterminados de paginación |
| Búsqueda | keyword, filters |
| Filtro avanzado | campos optional |
| Crear/editar | entity completa |
| Lote/exportar | `ids[]`, `exportType` |
| Ordenar/cambiar de página | `sortField`, `order` |

Genera `param_samples.json`: `[{ "path", "method", "action": "search", "body", "query", "headers" }]`

### J7. Reglas de confianza

| Confianza | Condición |
|---|---|
| **Alta** | callsite estático + ≥2 muestras de runtime coincidentes |
| **Media** | solo estático, o solo 1 vez en runtime |
| **Baja** | deducido de la respuesta/error, sin una segunda verificación |
| **Pendiente de activar** | campo conocido por análisis estático al que la UI/los permisos no llegaron |

### J8. Configuración rápida por escenario

| Escenario | Orden |
|---|---|
| Página de lista REST | J1 objeto que arma la solicitud → J6 cuatro diff → J3 rules |
| Formulario de crear/editar | J3 Form name → J4 cadena de submit → envío en runtime + dejar campos vacíos a propósito para ver el 400 |
| GraphQL | J2 declaración de variables → en runtime, graba las variables de cada operation |
| body cifrado | J5 Hook de los argumentos de entrada → los campos antes de cifrar son los params reales |

### J9. Correspondencia con las fases de api-recon

| api-recon | recon de parámetros |
|---|---|
| Phase 1 estática | J1 ampliación de ventana alrededor del ancla |
| Phase 2 A2 interceptor | campos inyectados globalmente (tenantId, sign) |
| Phase 3 runtime | J6 matriz de activación + `param_samples.json` |
| Phase 4 árbol de permisos | cada módulo tiene formularios distintos → solo con permisos suficientes se activan todos los campos |
| Phase 5 combinación | `params_merged.json` + confianza; no decidas qué es obligatorio con una sola muestra |

### J10. Solución de problemas

| Síntoma | Solución |
|---|---|
| El análisis estático da un nombre de campo que nunca aparece en runtime | Márcalo como «Pendiente de activar»; completa el árbol de permisos / haz clic en el filtro avanzado / recorre cada option de los select vinculados |
| Mismo path con distintas formas de body | Es normal — regístralas por separado según `action`, sin forzar un schema único |
| La respuesta del stub es falsa pero quieres ver los params | **Mira el body/headers de la solicitud outbound**; no los deduzcas de la respuesta del stub |
| Un 400 informa un nested field | Presta atención a la envoltura externa `data`/`bizData`/`variables` |
| En GraphQL solo se ve el nombre de la operation | Expande el JSON de `variables`; en el análisis estático busca `$var: Type` |

---
