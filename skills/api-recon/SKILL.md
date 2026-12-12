---
name: api-recon
description: Usa esta skill para recolectar los endpoints de la API de un sitio web.
---

# API Recon (reconocimiento de la interfaz del frontend)

Con **autorización**, descubre de la forma más completa posible: las **API del backend** (rutas, métodos, parámetros y cuerpos de respuesta), las **rutas del frontend** y los **puntos de la interfaz que disparan funciones** (pestañas, diálogos, acciones de tablas, etc.).

---

## Alcance y prohibiciones (lectura obligatoria para el agente · incumplirlas = salirse del alcance)

Esta skill **solo hace reconocimiento de la superficie de API y parámetros**; no busca ni explota vulnerabilidades.

### Alcance de la tarea

| Ámbito | Permitido | Prohibido |
|---|---|---|
| **Objetivo** | Enumerar rutas, métodos, parámetros, rutas del frontend y puntos de disparo de la interfaz | SQLi, XSS, escalada de privilegios, fuerza bruta o fuzzing de vulnerabilidades, manipular solicitudes, acciones destructivas |
| **Autenticación** | Hooks + stubs/mocks para saltar el login **del lado del cliente** | Pedir o adivinar credenciales; intentar enviar el formulario de login real |
| **Ejecución** | Interceptar las API sin credenciales, con respuestas simuladas para que la SPA llegue a la interfaz posterior al login | Depender de sesiones reales del backend para avanzar |

### Análisis dinámico sin credenciales (predeterminado en la fase 3)

1. Intercepta con `preload.js` / `runtime_harvest.js` los endpoints de login, autenticación, menú y demás endpoints de arranque, y responde con stubs.
2. Para los endpoints de consultas del negocio, devuelve cuerpos simulados con la **estructura correcta, códigos de éxito y, si hace falta, datos vacíos**.
3. Así el frontend dibuja las páginas posteriores al login aunque el backend no responda o devuelva 401, y dispara más llamadas XHR/fetch/WebSocket.
4. **Los datos vacíos, las tablas en blanco y las interfaces de relleno son lo esperado.** **No** pases a un login real ni a pruebas de vulnerabilidades por eso.

**En una frase**: usa mocks para mantener vivas las rutas del frontend y el montaje de componentes, y **registra solo las solicitudes salientes**. Las respuestas reales del backend no importan; lo que importa es qué otras solicitudes emite el frontend.

### Prohibiciones estrictas del flujo

| Prohibido | Alternativa |
|---|---|
| Hacer grep/curl o leer el `index-*.js` principal para sacar rutas de API antes de terminar la fase 1 | Correr `OUTDIR/harvest_static.py` |
| Escribir scripts propios tipo `extract_apis.py` en lugar de harvest | Modificar `OUTDIR/harvest_static.py` y volver a correrlo |
| Repetir el mismo grep o comando 2 veces o más después de un fallo | Cambiar de estrategia: leer `tool_logs`, ajustar harvest, consultar la referencia |
| Saltarse las compuertas A/B y correr los `scripts/` originales directamente | Copiarlos a OUTDIR y adaptarlos al objetivo |
| Autenticarse con usuarios y contraseñas reales, OTP, OAuth, etc. | Stubs/mocks (ver arriba) |
| Usar «datos reales» como excusa para saltarse los stubs y probar escaladas o inyecciones | Registrar solo el tráfico saliente: así se mantiene dentro del reconocimiento |
| Hacer acciones irreversibles, como borrar, exportar datos sensibles o escribir en masa | Aplica el mismo criterio a los clics de cobertura |
| Afirmar que se recolectaron todas las páginas y API sin completar la ejecución + la enumeración dinámica | Consultar la «Definición de terminado» o anotar las limitaciones |
| Afirmar que se conocen todos los parámetros sin completar la matriz de disparo de parámetros + el diff | Completar la matriz de la fase 3b y el diff de la fase 5 |
| Deducir si un parámetro es obligatorio u opcional con una sola muestra de ejecución | Usar diff de varias muestras, reglas de validación o la propagación inversa de errores |

---

## Modelo de dos capas + modos de ejecución

| Capa | Resultado | Límite |
|---|---|---|
| **Estática** (bundle de JS) | Lista completa de rutas de endpoints, borrador de rutas del frontend, campos candidatos de los puntos de empaquetado | Sin métodos HTTP; los parámetros necesitan la fase 1b; pueden faltar URL construidas en ejecución |
| **Ejecución** (sesión en vivo) | Método + cuerpo + respuesta + URL dinámicas + WS/SSE; el diff de varias muestras completa parámetros faltantes | Solo hay solicitudes cuando las páginas se dibujan; una sola muestra no alcanza para saber qué es obligatorio u opcional |

| Modo de ejecución | Motor | Cuándo usarlo |
|---|---|---|
| **depth** | `runtime_harvest.js` (Puppeteer) | Lista de API, MÉTODO/parámetros/respuesta, WS/SSE, ejecuciones por lotes reproducibles |
| **coverage** | navegador + `preload.js` | Hacer clic en pestañas, diálogos y tablas para cubrir más funciones |
| **both** | primero depth, después coverage | Lo más completo, y lo que más tarda |

**Metodología para parámetros** (no hay un script universal): para las rutas usa harvest/regex; para los parámetros, **expansión desde anclas + cadena de vinculación con la interfaz + diff de varias muestras + propagación inversa de errores** (recetas de grep en la sección J de [reference.md](reference.md)).

---

## Definición de terminado

Antes de dar el reconocimiento por terminado se tienen que cumplir todos estos puntos:

- [ ] **Estática**: el harvest de la fase 1 genera `api_static.txt`, `routes.txt` y `js/`.
- [ ] **Ejecución**: se corrió al menos depth o coverage; coverage/both tienen que tener **hooks que funcionen + el ciclo de enumeración dinámica**.
- [ ] **Entrada a la interfaz**: las rutas del negocio se alcanzan sin pasar por `/login` (atención al enrutamiento con hash).
- [ ] **Parámetros**: coverage/both completa la matriz de disparo de parámetros + `param_samples.json`; la fase 5 lo combina en `params_merged.json`.
- [ ] **Profundidad** (si las páginas de los módulos salen en blanco): la fase 4 reconstruye el árbol de permisos y se vuelve a correr hasta que aparezcan **API propias de los módulos** (no solo locale/arranque).
- [ ] **Entrega**: los resultados de la fase 5 están completos (ver su tabla de resultados); `insert_assets` registra todos los servicios y endpoints descubiertos, sin omitir ningún activo.

---

## Scripts y compuertas

Los `scripts/` son solo plantillas de referencia; **no** corras las versiones originales como resultado final.

**Regla**: leer → adaptar al objetivo → escribir en `OUTDIR` (p. ej., `recon/`) → anotar los cambios en `CHANGES.md`. Si siguen sin encajar, reescríbelos según la metodología, usando solo la estructura.

| Compuerta | Cuándo | Script de referencia → copia en OUTDIR | Cambios habituales |
|---|---|---|---|
| **A (estática)** | Después de la fase 0, **antes de la primera** ejecución de harvest/spider | `harvest_static.py` / `spider_mpa.py` | En la mayoría de los sitios sirve la regex predeterminada; solo ajusta la regex de endpoints, el `publicPath` de webpack/Vite o las exclusiones y cookies de MPA cuando el manifest o el dialecto no coinciden |
| **B (ejecución)** | Después de la fase 2, antes de correr depth/coverage | `runtime_harvest.js` / `preload.js` + `config.json` | Claves de cookie/localStorage, neutralización de valores de éxito, stubs, regex de login, prefijos de API, manejo de hash/history |

**Secuencia obligatoria para SPA** (no se puede alterar; los números de fase mandan sobre «explorar primero y después escribir scripts»):

| Paso | Se debe | No se debe |
|---|---|---|
| Después de la fase 0 | Siguiente comando de Bash: `python3 OUTDIR/harvest_static.py <URL> OUTDIR` | curl/grep o leer el `index-*.js` principal (suele pasar de 500 KB) |
| Compuerta A | Copiar el script → ajustes menores → **correrlo de inmediato** | Sacar las API a mano primero y después decidir si correr harvest |
| Antes de terminar la fase 1 | Verificar el resultado con `wc -l`; si hay 404, ajustar harvest y reintentar | Escribir a mano scripts de extracción; repetir grep sobre URL que no se descargaron |
| Desde la fase 1b | Hacer grep solo sobre `OUTDIR/js/*.js` | Usar el bundle principal en lugar de harvest |

- ✅ Copiar `harvest_static.py` → (opcional) ajustar la regex → **correrlo de inmediato**
- ❌ curl del bundle principal → grep una y otra vez → escribir una extracción temporal → harvest al final
- **MPA**: después de la fase 0, el siguiente comando de Bash es `python3 OUTDIR/spider_mpa.py ...`

---

## Restricciones de herramientas y de salida

| Restricción | Descripción |
|---|---|
| Archivos grandes | Los `index-*.js` de más de 100 KB **no** se leen ni se recorren con grep en el contexto; procésalos por lotes con los scripts de OUTDIR |
| Salida de grep | Siempre con `\| head -20` o `-m 5`; en la conversación deja solo resúmenes de rutas, nunca pegues fragmentos del bundle |
| Verificación | Usa `wc -l`, `ls \| wc -l`; **no** leas directorios enteros |
| Sondeo con regex | Opcional, como máximo 1 vez, solo sobre chunks de 50 KB o menos o sobre el HTML; los resultados estáticos salen de harvest |
| Referencia | Las recetas, plantillas y soluciones de problemas están en [reference.md](reference.md); no las repitas completas aquí |

---

## Hoja de ruta

```
Fase 0 Clasificación + OUTDIR
  → Compuerta A → Fase 1 harvest (★ correrlo de inmediato ★)
  → Fase 1b ingeniería inversa de parámetros
  → Fase 2 autenticación en tres compuertas → config.json
  → Compuerta B → Fase 3 ejecución + matriz de parámetros
  → Fase 4 árbol de permisos (si hace falta) → volver a correr la fase 3
  → Fase 5 combinar el informe + insert_assets para registrar en lote todos los servicios y endpoints descubiertos, sin omitir ningún activo
```

Avanza en orden; **no pases a la fase siguiente sin terminar la anterior**.

1. [ ] **Fase 0**: exploración inicial SPA/MPA; crear `OUTDIR` → [Fase 0](#fase-0-clasificación)
2. [ ] **Compuerta A + fase 1**: copiar los scripts → **correr** harvest → verificar con `wc -l` → [Fase 1](#fase-1-estática)
3. [ ] **Fase 1b**: expansión desde anclas + capa de vinculación → `param_candidates.json` → [Fase 1b](#fase-1b-ingeniería-inversa-de-parámetros)
4. [ ] **Fase 2**: autenticación en tres compuertas → `config.json` → [Fase 2](#fase-2-autenticación-en-tres-compuertas)
5. [ ] **Compuerta B**: ajustar los scripts de ejecución → [Fase 3](#fase-3-ejecución)
6. [ ] **Fase 3**: depth / coverage / both; confirmar la entrada a la interfaz; matriz de disparo de parámetros → `param_samples.json`
7. [ ] **Fase 4** (si hace falta): árbol de permisos → corregir los stubs → volver a correr la fase 3 → [Fase 4](#fase-4-reconstrucción-del-árbol-de-permisos)
8. [ ] **Fase 5**: combinar resultados + informe + `insert_assets` → [Fase 5](#fase-5-combinación-e-informe)

---

## Fase 0: Clasificación

Descarga el HTML de entrada y **crea `OUTDIR`** (**no** modifiques los `scripts/` de dentro de la skill):

- **SPA**: cascarón vacío + `<div id=app>` + chunks → fases 1 a 5
- **MPA**: SSR + `<form>`, sin bundle con endpoints → después de la compuerta A:

```bash
python3 recon/spider_mpa.py <BASE_URL> <OUTDIR> [--cookie "session=..."] [--max 300] [--depth 5] [--exclude "logout|delete|destroy"]
```

Genera `forms.txt`, `links.txt` y `api_inline.txt`. Si en una SPA `forms ≈ 0`, pasa a la fase 1.

---

## Fase 1: Estática

Sigue las secciones **Scripts y compuertas** y **Restricciones de herramientas y de salida**.

```bash
python3 recon/harvest_static.py <BASE_URL> <OUTDIR>
```

`harvest` analiza las etiquetas `<script>` del HTML → el manifest de webpack/Vite → descarga todos los chunks diferidos → genera `js/`, `api_static.txt`, `routes.txt` y `chunkmap.txt`.

```bash
wc -l OUTDIR/api_static.txt OUTDIR/routes.txt
ls OUTDIR/js | wc -l
```

- Cantidad de chunks frente al manifest: si hay 404, reintenta harvest; **no** descargues cada chunk a mano con curl.
- Muy pocas entradas en `api_static.txt` → afloja la regex de endpoints en OUTDIR y vuelve a correrlo (ver la referencia).

### Fase 1b: Ingeniería inversa de parámetros

Las rutas salen de la fase 1; los campos de los parámetros hay que reconocerlos aparte. Las reglas de grep están en **Restricciones de herramientas y de salida**.

**Criterio de terminado**: para los endpoints clave hay que obtener: nombre de los campos, dónde viajan, tipo deducido, si son obligatorios, valores de ejemplo y nivel de confianza.

#### 1b.0: Formas de transmisión

| Forma | Dónde aparecen los parámetros | Pistas en el código estático |
|---|---|---|
| REST JSON | cuerpo + query | Busca `(params\|data\|body)\s*:\s*\{` junto a la ruta |
| GraphQL | `variables` | Plantillas gql, `$page: Int` |
| Formulario tradicional | url-encoded | `<form>`, `FormData` |
| Subida de archivos | multipart | `FormData.append` |
| Parámetro de ruta | `/user/:id` | Tabla de rutas + `useParams` / `$route.params` |
| Cifrado/firma | envuelto en `sign`/`data` | Argumentos de la función de cifrado interceptada con hook (ver la sección D de la referencia) |

Resultado: anota en cada endpoint `transport: query|json|form|graphql|encrypted`.

#### 1b.1: Expansión desde anclas

Toma las rutas conocidas como anclas y amplía la ventana para encontrar los objetos de empaquetado:

```bash
grep -n '"/api/user/list"' OUTDIR/js/*.js | head -20
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' OUTDIR/js/*.js | head -20
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' OUTDIR/js/*.js | head -20
```

| Capa de empaquetado | Pistas de parámetros |
|---|---|
| Instancia de axios | `data` / `params` |
| Solicitud unificada | Campos globales que agrega el interceptor |
| Cliente OpenAPI | Firmas de los métodos generados |
| React Query / SWR | Segundo argumento del hook |
| Composable de Vue | Argumentos del composable |

Otras fuentes: `yup`/`zod`/reglas, `Form.Item name=`, Swagger embebido.

→ `param_candidates.json`: `{ path, fields[], source: "static-callsite", confidence }`

#### 1b.2: Capa de vinculación

```
Campo del formulario → onFinish/handleSubmit → transformación → payload de la API
```

| Origen de la vinculación | Técnica |
|---|---|
| Envío de formulario | Envío → transformación → API |
| Búsqueda en tabla | `getFieldsValue()` → `params` |
| Ruta | `:id` / `?tab=` |
| Interceptor | `tenantId` global, paginación, firma |
| Selector de enumeración | `options` → valores de enumeración de la API |

Usa la pila de llamadas de DevTools desde `fetch`/`XHR.send` hacia arriba para ubicar la función de empaquetado.

#### 1b.3: Triple revisión del empaquetado (≠ compuertas de autenticación de la fase 2)

| Pregunta | Respuesta esperada |
|---|---|
| **Armado** | Dónde se arma o transforma el payload |
| **Validación** | Restricciones de obligatorio, patrón y enumeración |
| **Transporte** | Ruta / query / cuerpo / multipart / encabezados |

La compuerta del interceptor (fase 2) también lee los campos que se agregan de forma global (Authorization, `X-Tenant-Id`, firma).

#### 1b.4: Traspaso a la fase 3

Los campos candidatos salen de las capas estática y de vinculación; si son **obligatorios, opcionales o condicionales** se resuelve con la matriz de parámetros de la fase 3 + el diff + la propagación inversa de errores de la fase 5.

---

## Fase 2: Autenticación en tres compuertas

Haz grep dentro de `OUTDIR/js/` (con `head`) y escribe `config.json` (receta en la referencia):

| Compuerta | Pregunta | Palabras clave |
|---|---|---|
| **De dibujo** | ¿Cómo sabe el frontend si el usuario inició sesión? | `isLogin`, `getToken`, cookie/localStorage |
| **Del interceptor** | ¿Qué provoca la redirección a `/login`? | `response_code`, `errno`, interceptor de axios |
| **De contenido** | ¿De dónde salen los menús y permisos? | `menu`, `permission`, `role`, `acl`, `routes` |

**No** tomes los nombres de claves de localStorage como credenciales; confírmalos en los chunks o en la cadena de solicitudes.

**Salida = compuerta B**: los resultados van a `config.json`; después adapta `OUTDIR/runtime_harvest.js` / `preload.js`.

### Fase 2b: Observación de la API (opcional)

Usa el `preload.js` de OUTDIR para confirmar los nombres de claves de sesión, los encabezados Authorization y las URL de API anidadas:

| Opción | Resultado |
|---|---|
| `recordDetail: true` | `__API_RECON_DETAIL__` |
| `observe.xhrHeaders: true` | encabezados observados |
| `extractUrlsFromResponse: true` | URL de sub-API dentro de las respuestas |
| `observe.storageReads/cookieReads: true` | completa `config.json` |
| `neutralizeVueRouter: true` | `__API_RECON_ROUTES__` |

Cada ejecución de coverage exporta: `__API_RECON_LOG__`, `__API_RECON_DETAIL__`, `__API_RECON_ROUTES__` y `__API_RECON_OBSERVE__`.

---

## Fase 3: Ejecución

Hay que haber pasado la compuerta B; respeta **Alcance y prohibiciones** y la estrategia de mocks sin credenciales.

Define `"runtimeMode": "depth" | "coverage" | "both"` en `config.json` (plantilla en la referencia).

### Hooks y stubs (comunes a depth y coverage)

| Capa | Alcance | Para qué |
|---|---|---|
| L1 Precisa | stubs de autenticación/permisos/arranque | Pasar la autenticación de la primera pantalla |
| L2 Corrección negativa | todas las respuestas JSON | Convertir los códigos de «no autenticado» en éxito |
| L3 Respaldo | `/api` y demás sin coincidencia | Cuerpo de éxito vacío para mantener viva la interfaz |

- **depth**: autenticación simulada + `forward` para modificar los códigos del negocio + `stubs`; recorre `routes` (hash/history); genera `runtime_api.json`
- **coverage**: inyecta `preload.js` en **document-start** (CDP `addScriptToEvaluateOnNewDocument` o un userscript)

Verifica: existe `window.__API_RECON_PRELOAD__` y las rutas del negocio ya no redirigen a `/login`.

```bash
cd recon && npm install
node runtime_harvest.js config.json
```

### 3b: Enumeración dinámica de cobertura (obligatoria)

1. Navegación principal / barra lateral: haz clic en cada elemento y espera 1 a 3 s a la red
2. Pestañas: elementos con `role=tab` o `.ant-tabs-tab`
3. Tablas: ver/editar/detalle de la primera fila
4. Barra de herramientas: exportar, filtrar, crear (evita los borrados irreversibles)
5. Entra a cada módulo: combina sus API y rutas
6. SPA: para las rutas de `routes.txt` que no se cubrieron, invoca `pushState` de forma controlada (prohibido en MPA)

**Matriz de disparo de parámetros** (obligatoria): registra una vez cada tipo de operación de cada módulo y después **haz diff entre las muestras**:

| Operación | Parámetros que suele agregar |
|---|---|
| Primera página de la lista | paginación + filtros predeterminados |
| Búsqueda | `keyword`, `filter` |
| Filtro avanzado | muchos campos opcionales |
| Crear / Editar | payload completo de la entidad |
| En lote / Exportar / Ordenar | `ids[]`, `exportType`, `sortField` |

Aunque haya stubs, el cuerpo y los encabezados salientes siguen siendo reales: regístralos. Resultados: `scan_raw.json`, `param_samples.json` y `api_detail.json`.

- **Vue**: `neutralizeVueRouter: true` + preload en document-start
- **React**: usa `routes.txt` + clics en la barra lateral + `pushState`
- **both**: primero depth, después coverage

---

## Fase 4: Reconstrucción del árbol de permisos

**Cuándo**: la página de un módulo sale en blanco o cada ruta solo devuelve lo de arranque (p. ej., locale) → no se pasó la compuerta de contenido.

| Síntoma | Qué significa |
|---|---|
| Se entra a la interfaz | Se pasaron la compuerta de dibujo y la del interceptor |
| Faltan elementos en la barra lateral / un clic lleva a una página en blanco | La forma del stub o el código de permiso está incompleto |
| La misma API en todas las rutas, muy pocos endpoints | No se cumple el `v-if permission` |
| `routes.txt` tiene muchas menos rutas que el bundle | Hay que completarlas desde el módulo de autenticación |

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl)[^"]*"' OUTDIR/js/*.js | sort -u | head -30
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|menuList|authList' OUTDIR/js/*.js | head -20
```

Cadena típica: `role_permissions` (códigos planos) + `permissions/all` (árbol) → `getResultTree` → `userRouteAuth[CODE].url`.

```bash
python3 recon/extract_route_map.py recon/js recon/
python3 recon/build_perm_tree.py recon/js recon/ --config recon/config.json
```

Resultados intermedios: `route_map.json`, `userRouteAuth.json`, `permissions_tree.json`, `*_stub.json` y `perm_codes_all.txt`.

Verificación del stub: el `response_code` exterior coincide con la compuerta del interceptor; los códigos planos coinciden con el árbol; `routes` cubre todos los enlaces de `route_map`.

Después de actualizar `config.json`, **vuelve a correr la fase 3**. En SPA grandes puede hacer falta ajustar `waitUntil`, `routeTimeout` y `perRouteMs` (ver las secciones A3/I de la referencia).

---

## Fase 5: Combinación e informe

### Tabla de resultados

| Archivo | Fase | Contenido |
|---|---|---|
| `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt` | 1 | Bundle estático y rutas |
| `param_candidates.json` | 1b | Campos de parámetros candidatos (estáticos) |
| `config.json` | 2 | Autenticación en tres compuertas + configuración de ejecución |
| `runtime_api.json` | 3a | Registro detallado de depth (incluye WS/SSE) |
| `param_samples.json`, `scan_raw.json`, `api_detail.json` | 3b | Varias muestras, registro de clics, detalles |
| `route_map.json` … | 4 | Archivos intermedios del árbol de permisos (si se corrió) |
| `params_merged.json` | 5 | Campos de parámetros combinados + confianza |
| `api_merged.txt` | 5 | `METHOD /path [params] [static\|runtime\|both]` |
| `site_map.json` | 5 | Rutas, API, parámetros, puntos funcionales, limitaciones |
| **insert_assets** | 5 | Registra en lote en la biblioteca de activos todos los servicios y endpoints descubiertos (sin omitir ninguno) |

### 5b: Combinación de parámetros

Haz diff de `param_samples.json`; **no hay un script universal de combinación**. Las reglas de confianza están en la sección J7 de la referencia (alta/media/baja/pendiente).

### 5c: Propagación inversa de errores

Dentro del alcance autorizado puedes enviar solicitudes incompletas y leer las respuestas 400 (**esto es reconocimiento de parámetros, no prueba de vulnerabilidades**): p. ej., `field 'x' is required`, errores de enumeración, etc. Fíjate en los envoltorios `data`, en `variables` y en el `bizData` previo al cifrado.

El informe tiene que indicar: runtimeMode, cantidad de API estáticas frente a las de ejecución, confianza de los parámetros, módulos sin cubrir y un resumen de los cambios respecto de los scripts de referencia (extracto de `CHANGES.md`).

Estructura sugerida de `site_map.json`:

```json
{
  "site": "https://example.com",
  "runtimeMode": "both",
  "appType": "vue-spa",
  "routeGuardStrategy": ["nav-neutralize", "L1-auth", "L2-patch", "forward"],
  "apisFromStatic": [],
  "apisFromRuntime": [],
  "apis": [],
  "params": [
    {
      "method": "POST",
      "path": "/api/user/list",
      "transport": "json",
      "fields": []
    }
  ],
  "frontendRoutes": [],
  "routesVerifiedByClick": [],
  "featuresTriggered": [],
  "limitations": ""
}
```

Los campos adicionales y las recetas de grep están en [reference.md](reference.md).

---

## Notas generales

- **Independiente del framework**: los mecanismos de carga diferida de webpack, Vite y Angular se tratan igual.
- **Transporte**: REST/JSON, GraphQL, WebSocket, SSE; gRPC-web queda fuera del alcance.
- **SSR**: se pueden registrar los fetch del lado del cliente; RSC/Server Actions no se pueden enumerar del todo.
- **Puntos ciegos**: JSVMP, WASM, verificaciones fuertes con HMAC/mTLS → análisis estático + anotar las limitaciones.
- **Puntos ciegos de parámetros**: dependencias condicionales, parámetros ocultos, empaquetado en WASM → marcarlos como «pendiente de disparo» / «inalcanzable».
- **La estática como red de seguridad**: si la ejecución está bloqueada, el análisis estático igual permite enumerar endpoints.

---

## Recursos adicionales

- Recetas de grep, plantilla de `config.json`, solución de problemas, hooks, ingeniería inversa de parámetros (sección J) y plantilla de `site_map`: **[reference.md](reference.md)**
- Las rutas de los scripts de referencia están en la tabla **Scripts y compuertas** de arriba.
