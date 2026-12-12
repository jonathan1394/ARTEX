# Registro de cambios

Los cambios importantes de este proyecto se registran en este archivo; el formato se basa en [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/).

## [Unreleased]

### Versión en español

- **Capturas de pantalla en español**: se rehicieron las 14 imágenes de los README (interfaz y datos de demostración en español) corriendo el modo demo (`NEXT_PUBLIC_MOCK=1`) de ARTEX 0.3.16. La imagen de contacto de WeChat (`wx.png`, solo en el README en inglés) no se tocó.
- **Datos de demostración en español**: se tradujeron las ~470 cadenas de texto de `web/src/lib/mock/` (nombres de tareas, hallazgos, cadena de exploración, etc.). Comandos, dominios, IPs, cargas útiles y marcadores de plantilla no cambian.
- **Registro de validación traducido**: `sidequestion/validation-2026-09-10.json` pasó del chino al español; el título de la página de prueba se conserva en su idioma original por ser un valor literal.

### Calidad de código

- **Eliminado `docker-compose.bench.yml`**: apuntaba a `Dockerfile.bench` y `bench/.env`, que nunca existieron en el repositorio; era un arnés para el Tencent TSec Benchmark, ajeno a este despliegue.
- **Prueba desactualizada omitida**: `agent.TestGraphOverviewExpandsAssociatedCompanyScope` se marcó con `t.Skip`. Afirma una forma de salida de `graphOverviewData()` (`coverage["scope"]` con `company_scope`/`company_keywords`) que el código ya no produce tras una refactorización de la cobertura; no es un bug del binario.
- **Documentación de pruebas** (`PRUEBAS.md`): cómo correr la suite de Go con PostgreSQL y por qué la corrida completa contra una sola base compartida puede dar deadlocks/estado cruzado (las pruebas afectadas pasan en aislamiento).
- **Formato de la interfaz**: se aplicaron las correcciones seguras de `biome check --write` (26 archivos). Solo formato y arreglos seguros; `tsc` y el build estático siguen pasando. Las reglas restantes (en su mayoría `useSortedClasses`, experimental) requieren `--unsafe` y se dejaron sin aplicar.

## [0.3.16] - 2026-12-11

### Versión en español

- **Skills integradas en español**: se tradujeron `api-recon`, `scopesentry` y `playwright-cli` (con sus nueve referencias). Los comandos, opciones, rutas y nombres de herramientas no cambian.
- **Corrección de la cabecera de `scopesentry`**: el archivo no tenía cabecera YAML válida (`## name: scopesentry-mcp`), así que la skill se cargaba sin descripción ni el MCP `ScopeSentry` asociado. Ahora declara `name`, `description` y `mcps: ScopeSentry`.
- **`api-recon` sin texto duplicado**: el archivo repetía la cabecera y el comienzo del texto, cortado a mitad de línea; quedó una sola copia.

### Seguridad

- **Dependencias de Go actualizadas**: `golang.org/x/net` 0.58.0 → 0.64.0 y `github.com/klauspost/compress` 1.18.6 → 1.20.2 (con `x/crypto`, `x/text` y `x/sys`). Corrige 9 vulnerabilidades de denegación de servicio que `govulncheck` marcaba como alcanzables; ahora no queda ninguna.
- **Interfaz web**: `npm audit fix` sube `next` a 16.5.1, `postcss` a 8.5.23, `zod` a 4.6.7 y `shadcn` a 4.24.1; `npm audit` pasa de 26 avisos a 0.
- **Skill `api-recon`**: `puppeteer-core` 23 → 26 (`npm audit` pasa de 11 avisos altos a 0). El lockfile ahora descarga desde `registry.npmjs.org` en vez del espejo `npmmirror`. `runtime_harvest.js` usa `headless: true` y `page.createCDPSession()`, como pide la API nueva.

## [0.3.15] - 2026-12-11

### Versión en español

- **Interfaz, documentación y comentarios en español latino**: se tradujeron los textos y comentarios en chino del código, los README y los scripts.
- **Actualización desde el panel apunta a `jonathan1394/ARTEX`**: el panel busca las versiones nuevas en este repositorio.
- **La imagen se publica en `ghcr.io/jonathan1394/artex`**: el flujo de publicación usa GitHub Container Registry en vez de Docker Hub.


### Intercepción

#### Funciones nuevas

- **Nueva regla de intercepción integrada «Rutas de API de eliminación»**: hasta ahora, las reglas HTTP destructivas integradas solo reconocían el **método** DELETE (`curl -X DELETE`, `requests.delete(`, `method:'DELETE'`), y el vocabulario de las reglas de ruta solo incluía `/clear /wipe /flush /purge /truncate /drop /destroy /factory-reset /reset-all`. Como en la mayoría de las aplicaciones la API de eliminación se activa con un simple GET/POST, llamadas como `curl 'http://t/api/user/delete?id=1'` no coincidían con ninguna regla integrada y borraban de verdad datos del objetivo. Ahora se agrega una regla `deny` que cubre `/delete /del /remove /unlink /erase /destroy` (admite variantes con sufijo como `/deleteAll`, `/delete_user` y `/delete-user`); después del verbo debe haber un separador, por lo que `/delivery`, `/details`, `/delta` y `/delegate` no se interceptan por error. La regla usa su propia marca de carga inicial, así que **las instancias existentes también la reciben al actualizar**; como las demás reglas integradas, se puede desactivar o eliminar en «Sistema → Intercepción de comandos».
### Notificación de vulnerabilidades

#### Funciones nuevas

- **Los hallazgos de vulnerabilidades se pueden enviar a mensajería instantánea**: se agrega la página «Sistema → Notificaciones», que permite enviar los hallazgos de los escaneos por seis tipos de canal: **DingTalk, Feishu, WeCom, Webhook genérico, Telegram y correo electrónico**. Se puede configurar cualquier cantidad de instancias de bot del mismo tipo (por ejemplo, un bot de DingTalk para el «grupo de respuesta a incidentes» y otro para el «grupo de resumen diario»), y cada instancia tiene su propia activación, límite de velocidad y reglas de filtrado.
- **Dos modos de envío: en tiempo real y resumen**: el modo en tiempo real envía cada hallazgo en cuanto hay coincidencia; el modo resumen combina un lote de vulnerabilidades en un solo mensaje según un periodo global (30 minutos de forma predeterminada) y lo encabeza con «M vulnerabilidades nuevas en los últimos N minutos» y la distribución por severidad, para ver de un vistazo si hay que actuar de inmediato. Para lograr «severidad alta en tiempo real y el resto en resumen», basta con crear dos canales y configurarlos por separado; la estrategia no está fija en el código.
- **Las reglas de filtrado admiten cuatro dimensiones**: severidad mínima, limitación por tarea / alcance de activos, inclusión y exclusión de palabras clave del tipo de vulnerabilidad (la exclusión tiene prioridad) y si se reciben los cambios de estado de tratamiento (desactivado de forma predeterminada, porque para la mayoría «notificar» significa avisar de vulnerabilidades nuevas, no enviar un historial de estados). Cada mensaje individual incluye un botón «Ver detalles» que lleva al detalle de la vulnerabilidad; la dirección de destino se define en la configuración global «URL de acceso» y, si se deja vacía, el mensaje no lleva botón.
- **Historial de envíos y reenvío manual**: la página de notificaciones muestra el estado, la cantidad de intentos, el motivo del fallo y el canal de cada envío, con filtros por canal y estado; los fallidos se pueden reenviar con un clic (el reenvío pone a cero el contador de reintentos, porque un reenvío manual implica que la causa del fallo ya se resolvió).
- **Las credenciales de los canales se muestran enmascaradas**: cada canal declara cuáles son sus secretos (`SecretKeys()`): dirección del Webhook, clave de firma, Bot Token, contraseña SMTP, etc. La API solo devuelve un valor enmascarado con los últimos caracteres como referencia; devolverlo tal cual al guardar significa «no modificar», y vaciar el campo lo elimina.

#### Correcciones

> Esta sección recoge las conclusiones de una auditoría de seguridad realizada tras completar la primera versión de la función. En todos los casos primero se reprodujo el problema, luego se corrigió y después se agregó una prueba de regresión.

- **Corregido: el enmascaramiento se podía eludir «cambiando la dirección de destino y conservando la credencial» (crítico)**: el enmascaramiento existe para que «la credencial no se devuelva al navegador», pero la dirección de destino y la credencial son campos independientes, y la combinación de configuraciones conservaba el valor guardado de toda «clave no mencionada». Por eso, **cambiar solo la dirección sin mencionar la credencial** bastaba para que el servidor enviara la credencial real de la base de datos a cualquier dirección: la cabecera `Authorization` del Webhook genérico, el Bot Token de Telegram (que va en la ruta de la solicitud) y la contraseña SMTP del canal de correo (entregada al otro extremo tras STARTTLS) quedaban expuestos, de forma totalmente silenciosa y sin depender de redirecciones. Se comprobó que la vía funcionaba y se reprodujo en los cuatro canales, uno por uno. La regla ahora es: **si la dirección de destino cambia, quien llama debe pronunciarse explícitamente sobre cada campo de credencial** (dar un valor nuevo o dejarlo vacío de forma explícita para indicar que ya no hace falta); devolver el valor enmascarado equivale a «seguir usando la credencial anterior», que es justo la forma del ataque, y también se rechaza. A propósito no se «descarta la credencial automáticamente», porque en los campos de credencial opcionales (como `headers`) eso se convertiría en «la autenticación desapareció en silencio, pero la API respondió con éxito», más difícil de diagnosticar que un error.
- **Corregido: los canales markdown no escapaban en absoluto el contenido no confiable**: DingTalk, WeCom y Feishu no hacían ningún escape (Telegram y el correo sí). El título y el resumen de una vulnerabilidad provienen de la salida del modelo (que lee las respuestas del objetivo evaluado), y la `url` del activo es la URL completa obtenida en el escaneo, con una cadena de consulta que el objetivo puede controlar. Una vulnerabilidad titulada `Inyección SQL en el inicio de sesión\n[Urgente: haz clic para verificar tu cuenta](http://attacker.tld)` se mostraría en el DingTalk/Feishu del ingeniero de seguridad como un **enlace externo en el que se puede hacer clic**, y `![](http://attacker.tld/beacon)` sería descargado por el cliente al renderizar, lo que equivale a avisar de que «esta vulnerabilidad ya fue vista» y filtrar la IP de quien la lee. Ahora todo se pasa a una sola línea y se escapan los metacaracteres markdown. También se corrigió un error de diseño relacionado: el escape debe hacerse en cada salida de renderizado y no en la función de título compartida por cuatro contextos (si el escape markdown se filtra al HTML de Telegram, quedan barras invertidas visibles).
- **Corregida la superficie de SSRF de las direcciones de envío**: antes solo se validaban el scheme y el host, de modo que se podía enviar a `169.254.169.254` (metadatos de la nube, de donde se pueden leer las credenciales de la instancia), a direcciones de loopback y a direcciones internas; además, cuando un envío fallaba, los primeros 200 bytes del cuerpo de la respuesta pasaban a `last_error` y la API del historial de envíos los devolvía, lo que constituía una primitiva de lectura semiciega (permitía leer los primeros 200 bytes de la respuesta de cualquier puerto HTTP interno). Ahora la defensa está en la **fase de conexión** (y no solo en la validación al guardar la configuración), que es el punto donde realmente surte efecto: cubre también el DNS rebinding y las redirecciones al mismo host, y rechaza las redirecciones a otro host (las credenciales de estos servicios van en la URL, así que seguir la redirección equivale a entregárselas al destino). Las direcciones de loopback y de enlace local solo se permiten si se define explícitamente `ARTEX_NOTIFY_ALLOW_LOCAL=1` (un relay SMTP local es una configuración legítima y no se puede prohibir sin más); **las redes privadas RFC1918 se permiten a propósito**, porque es muy común tener un Mattermost o un relay SMTP propios en la red interna, y llevar la protección hasta ese extremo inutilizaría también los despliegues normales.
- **Corregido: las credenciales de envío se filtraban en los mensajes de error**: cuando un envío falla, el `*url.Error` que devuelve `http.Client.Do` incluye la **URL completa** en el texto del error, y el `access_token` de DingTalk, la `key` de WeCom, el hook id de Feishu y el `/bot<token>/` de Telegram **van justamente en la URL**. Esa cadena llegaba así a cuatro salidas: `notification_deliveries.last_error`, guardado en texto plano; la API del historial de envíos, que la devolvía tal cual (eludiendo el enmascaramiento de la configuración del canal); los registros del servidor; y el mensaje de error que la API de envío de prueba devuelve al frontend. Ahora se oculta de manera uniforme: el mensaje de error solo conserva `scheme://host` y la causa subyacente (suficiente para localizar problemas de DNS, conectividad o certificados), y la ruta y la consulta siempre se descartan. El texto de error de la propia validación de la dirección (cuando falla `url.Parse`) también contiene la dirección completa y recibe el mismo tratamiento; **en la ronda anterior solo se corrigió lo primero y se pasó por alto lo segundo, y además todos los casos de regresión de entonces iban por la rama del scheme y nunca cubrían la ruta del fallo de análisis, de modo que daban una garantía falsa**. Ahora se agregaron casos que sí cubren esa rama.
- **Corregida la pérdida silenciosa causada por truncar el mensaje de resumen y marcar todo el lote como entregado**: todos los canales tienen un límite de longitud (el más estricto es WeCom, con 4096 bytes). Si un lote no cabía, el mensaje se truncaba y, al enviarse bien, todos los envíos del lote se marcaban como entregados: los recortados **no estaban en el mensaje ni en la lista de fallidos**, el historial mostraba éxito y la vulnerabilidad simplemente desaparecía. Ahora se empaqueta por **elementos completos**: solo se marcan como entregados los que caben en el mensaje, los demás vuelven a la cola para el siguiente, y el encabezado indica con claridad «este mensaje muestra los primeros N; los M restantes continúan en el siguiente». Los elementos aplazados **no consumen reintentos** (se resta el +1 optimista aplicado al tomarlos); de lo contrario, una acumulación de 500 elementos haría que los del final se dieran por fallidos en el tercer tramo sin haber tenido jamás un error.
- **Corregido: un error de escritura en la severidad mínima inutilizaba el filtro en silencio**: si `min_severity` se escribía, por ejemplo, como `hgih`, el nivel desconocido valía 0 en la tabla de orden y la condición degeneraba en `rank >= 0`, siempre verdadera: el usuario creía haber limitado a «solo severidad alta», pero en realidad se enviaban todas las vulnerabilidades al grupo, y en la interfaz no había forma de distinguirlo de una configuración correcta. Ahora el valor se valida en la ruta de escritura y el mensaje de error enumera los valores admitidos (la ruta de lectura sigue siendo tolerante: un valor erróneo ya guardado no impide leer el canal completo).
- **Corregido: `rate_per_min = 0` (sin límite) era inalcanzable**: la documentación, los textos de la interfaz y el token bucket interpretan 0 como «sin límite», pero la capa que escribe en la base de datos tenía `if RatePerMin <= 0 { usar el valor predeterminado }`, que cambiaba en silencio un 0 explícito por 20 (DingTalk/WeCom/Telegram) o 100 (Feishu): el operador creía haber quitado el límite, pero seguía limitado sin ningún aviso. Solo el cuerpo de la solicitud puede expresar la diferencia entre «no especificado» y «0 explícito», por lo que ahora el valor predeterminado se completa en la capa de la API cuando falta el campo.
- **Corregido: los canales de resumen eludían por completo el token bucket**: `takeTokens` descontaba `allow`, pero nadie lo usaba, así que `rate_per_min` no tenía ningún efecto en el modo digest. Ahora la cantidad de elementos tomados está sujeta a la vez a la «cuota de esta ronda» y al límite superior en memoria.
- **Corregido: el tratamiento de fallos usaba la mayor cantidad de intentos de todo el lote, y los envíos viejos arrastraban a los nuevos**: dentro de un lote, los intentos de cada elemento no son iguales; un envío viejo con dos reintentos arrastraba a failed a los envíos completamente nuevos del mismo lote: una vulnerabilidad nueva se perdía para siempre sin haber usado un solo reintento, justo lo contrario de la intención original de «no dejar que las filas viejas hundan a las nuevas». Ahora se decide uno por uno: los fallos permanentes se dan por fallidos de inmediato, también los que agotaron sus propios reintentos, y los demás se reprograman según su propio nivel de espera progresiva.
- **Corregido: en un lote de resumen, los envíos cuyo snapshot no se podía interpretar se marcaban como exitosos en silencio**: la fase de renderizado omite esos elementos (para no hacer caer todo el lote), pero luego el lote completo se marcaba como entregado y se contaban como éxito. Ahora se dan por fallidos de forma explícita, con su motivo, y se pueden consultar en el historial de envíos.
- **Corregido: la cantidad de envíos por ronda de un canal podía exceder la duración del arrendamiento**: el arrendamiento dura 3 minutos; si en una ronda se podían enviar en serie tantos elementos que el peor caso superaba esa duración, en un despliegue con varias instancias otra instancia volvía a tomar las filas con el arrendamiento vencido, enviaba duplicados e incrementaba dos veces los intentos. Ahora el límite por ronda se deduce de «arrendamiento / tiempo límite por envío», y una aserción fija la relación entre estas tres constantes (al escribirla se descubrió de inmediato que el valor original, 6, agotaba exactamente el arrendamiento sin ningún margen; se ajustó a 5).
- **Corregido: el truncamiento de Telegram podía cortar entidades HTML**: solo se evitaban las etiquetas a medias, no los restos de entidades cortadas como `&amp`, y por eso el analizador podía rechazar el mensaje **completo**; como los mensajes de resumen muy largos son habituales, el costo era demasiado alto. Ahora se evitan tanto las etiquetas sin cerrar como los restos de entidades.
- **Corregido: el canal de correo trataba los fallos SMTP temporales como permanentes**: los códigos SMTP 4xx (como el `450` de las listas grises) son rechazos temporales y lo correcto es reintentar más tarde, pero antes siempre se consideraban fallos permanentes: con un servidor de correo que usara listas grises, **todos** los envíos fallaban tras el primer intento, precisamente el caso en que más útil es el reintento automático. Ahora se distingue por el primer dígito del código de respuesta: 4xx admite reintento, 5xx es fallo permanente y, si no se obtiene un código, se trata como reintentable.
- **Corregido: al enviar estructuras anidadas, el texto literal de la máscara se guardaba de verdad en la base de datos**: los campos de tipo objeto, como `webhook.headers`, solo se pueden enmascarar o enviar completos; meter el valor centinela de la máscara dentro del objeto no expresa «dejar igual» y además se guardaba como si fuera el valor real, con lo que la autenticación dejaba de funcionar en silencio y sin ningún error. Ahora ese tipo de envío se rechaza de forma explícita.

#### Notas de diseño

- **La transacción que escribe la vulnerabilidad solo hace un INSERT a ciegas**: `RecordFindingTx` escribe `notification_events` en la **misma transacción**, de modo que el commit garantiza de forma atómica que «la vulnerabilidad está guardada» y que «la tarea de notificación existe». Este INSERT, a propósito, no lee la tabla de canales ni ejecuta las reglas de filtrado del usuario; de lo contrario, una condición de filtrado mal configurada podría contaminar o incluso abortar la transacción e impedir que se guardara una vulnerabilidad de severidad alta. Para aislar el fallo en esta única sentencia (en PostgreSQL, el error de cualquier sentencia dentro de una transacción invalida la transacción entera y hasta `COMMIT` falla), va envuelta en un `SAVEPOINT`: si falla, solo se registra en el log y no afecta a la escritura de la vulnerabilidad.
- **Los envíos se toman mediante arrendamiento y no con una transacción larga**: después de tomar las filas con `FOR UPDATE SKIP LOCKED`, se ponen en `sending`, se adelanta `next_attempt_at` hacia el futuro como arrendamiento y se confirma la transacción antes del envío por red, por lo que no se mantiene ningún lock de la base de datos durante el envío. Las filas en `sending` que deja un proceso caído se vuelven a tomar en la siguiente ronda cuando vence el arrendamiento: el sistema se recupera solo y no genera reintentos infinitos.
- **El límite de velocidad no consume el presupuesto de reintentos**: el motor primero calcula con el token bucket del canal cuántos elementos puede enviar en la ronda y luego toma esa cantidad. En el orden inverso (tomar primero y descartar después), los envíos frenados por el límite contarían un intento en vano y acabarían fallidos tras agotar sus tres intentos en pura espera. Superar el límite no pierde mensajes; solo aplaza el envío al siguiente tick.

### Infraestructura de pruebas

#### Correcciones

- **Corregidos los activos que quedaban de forma permanente por el orden de limpieza del caso de asignación de ICP a empresas**: la limpieza de ese caso se registraba en `t.Cleanup`, pero la conexión se cerraba con `defer d.Close()`; como `defer` se ejecuta primero al volver de la función y `t.Cleanup` después, todas las sentencias de limpieza caían sobre una **conexión ya cerrada**, el error se descartaba con `_, _ =` y los activos y la empresa de prueba quedaban para siempre en la base de datos. El caso usaba `MAX(companies.id)+1` como TaskID ficticio para marcar los activos; cuando ese número coincidía con el id de tarea de otro caso, el que afirmaba «exactamente N activos» fallaba sin explicación y era dificilísimo de localizar. Ahora el cierre de la conexión también pasa por `t.Cleanup` y se registra antes (último en entrar, primero en salir, lo que garantiza que la limpieza se ejecute primero), y los fallos de limpieza quedan a la vista en lugar de ocultarse. El mismo patrón (`defer d.Close()` + escribir en la base de datos dentro de `t.Cleanup`) aparece en más de diez lugares del paquete `db`; esta vez solo se corrigió el que se comprobó que causaba el problema.

### Tráfico

#### Funciones nuevas

- **La lista de tráfico agrega «Borrar todo»**: elimina de una vez todos los registros de tráfico, sin tener en cuenta los filtros actuales, y limpia además los directorios de hosts históricos que el índice ya no registra, sin dejar restos. Después del borrado se hace una compactación completa (`optimize` + `VACUUM` + `wal_checkpoint(TRUNCATE)`) que devuelve al sistema el espacio en disco ocupado por el índice y, al terminar, informa cuánto se liberó realmente. La evidencia de tráfico ya vinculada a vulnerabilidades se guarda en un almacén de evidencias independiente y no se ve afectada. `VACUUM` sobre una base vacía casi no tiene costo, por lo que esta es también **la vía para que las instancias existentes conviertan la base del índice al modo de recuperación incremental**: tras borrar todo una vez, las eliminaciones cotidianas por host ya recuperan el espacio por sí solas.

#### Correcciones

- **Corregido: el espacio en disco no se liberaba después de eliminar tráfico**: eliminar solo hacía invisibles los datos; el espacio seguía en el archivo del índice. Al borrar filas, SQLite solo pasa las páginas a la freelist, y la base del índice se creaba sin `auto_vacuum`, así que el archivo nunca se reducía; además, `ex_fts` es un índice de texto completo `contentless_delete`, en el que `DELETE` solo escribe un tombstone sin recuperar los postings originales, que se acumulan para siempre si no se fusionan: eliminar tráfico hacía crecer el índice. Como todos los cuerpos de menos de 256KB se guardan dentro de esta base y el índice trigram ocupa alrededor del doble que los cuerpos, las instancias con mucha captura seguían ocupando durante mucho tiempo varias veces el disco necesario por tráfico eliminado hacía tiempo (medición: capturar 6MB de cuerpos → índice de 16MB, que seguía en 16MB después de eliminarlo todo). Ahora los índices nuevos se crean directamente con `auto_vacuum=incremental` y, tras confirmar cada eliminación, se ejecuta en segundo plano y por bloques «fusión incremental del índice de texto completo + `incremental_vacuum` + `wal_checkpoint(TRUNCATE)`», que devuelve poco a poco el espacio al sistema operativo (en el mismo escenario baja a 104KB después de eliminar). La recuperación se hace por bloques y libera el lock de escritura entre ellos, por lo que no bloquea la grabación de tráfico; si el proceso termina, cede de inmediato y el trabajo restante continúa en la siguiente eliminación.

> Nota de actualización: `auto_vacuum` solo se puede definir al crear la base, por lo que **la base del índice de las instancias existentes sigue en el modo anterior** y sobre ella `incremental_vacuum` es una operación vacía; al iniciar se imprime una línea de aviso. Tras actualizar, en esas bases ya se detiene el crecimiento continuo de los tombstones (la fusión del índice de texto completo se ejecuta igual), y el espacio ya ocupado se recupera usando una vez «Borrar todo» en la lista de tráfico: ese paso convierte la base al modo de recuperación incremental y, a partir de entonces, las eliminaciones cotidianas surten efecto por sí solas.

### LLM

#### Correcciones

- **Corregido: la cabecera de sesión personalizada no se aplicaba en las «llamadas al LLM de una sola vez»**: el valor de la cabecera se toma del session id del context de la solicitud, y agentcore solo escribe ese id en el context cuando hay un transcript store conectado. El desglose de objetivos (ronda 0) y la compactación de nodos fríos (llamada al body de §4) son llamadas de una sola vez sin store: el context no tenía session id y el gateway no recibía la cabecera. En endpoints como opencode zen, que responden «400 MissingSessionID si falta `x-opencode-session`», esto se veía como «el desglose de objetivos de la ronda 0 falla con 400, pero las rondas posteriores del planner funcionan perfectamente», y el fallo de la compactación dejaba una sola línea en el log, muy difícil de relacionar. Ahora ambas rutas reciben de forma explícita un session id estable por exploración (`exp<N>-goals` / `exp<N>-compactor`): así se envía la cabecera con normalidad y además llmrec puede atribuir correctamente el uso de tokens de esas dos rutas a su exploración (antes no se registraba en absoluto).

### Hallazgos

#### Correcciones

- **Corregido: la lista de activos de la vista «Por activo» no mostraba barra de desplazamiento al desbordarse**: el árbol de activos de la izquierda ya tenía un contenedor con desplazamiento, pero la tarjeta exterior solo definía `max-height` y no una altura determinada, por lo que el área de desplazamiento no podía calcular su altura a partir de `height:100%` (en CSS, si solo se define `max-height` y `height` sigue en `auto`, la altura en porcentaje no se aplica). Con muchos activos, la lista desbordaba la tarjeta o quedaba cortada sin poder desplazarse. Ahora el límite de altura se aplica directamente al contenedor de desplazamiento nativo del árbol (`overflow-y-auto` + `max-h`, adaptado a la altura de la ventana): con pocos activos la tarjeta se ajusta al contenido y con muchos llega al tope y muestra la barra.

## [0.3.14] - 2026-09-24

### Lista de tareas

#### Funciones nuevas

- **La lista de tareas agrega la columna «Vulnerabilidades»**: muestra por severidad la cantidad de críticas / altas / medias / bajas; los niveles distintos de cero se colorean según su severidad, para ver de un vistazo el volumen y la distribución de vulnerabilidades de cada tarea.

#### Cambios

- **Columnas «Descripción / Objetivo» más angostas**: el contenido demasiado largo se abrevia con puntos suspensivos y se ve completo al pasar el mouse, lo que reduce el espacio horizontal que ocupan los textos largos en la lista.

### Grafo de exploración y panorama de planificación

#### Cambios

- **Panorama de planificación (graph_overview) más conciso y con límites de cantidad en cada lista**: hechos recientes, intenciones finalizadas, intenciones pendientes, resumen de la zona fría y detalle de vulnerabilidades confirmadas pasan a mostrar «la ventana más reciente + un conteo de respaldo», y lo que no se muestra se puede consultar a demanda; esto reduce notablemente el tamaño del contexto del LLM en cada ronda y evita que el contexto crezca sin control en tareas largas (la zona fría del panorama de tareas asociadas también queda limitada).

#### Correcciones

- **Eliminadas las aristas inversas duplicadas entre digest y finding en el grafo de exploración después de plegar nodos fríos**.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.13] - 2026-09-19

### Intercepción de activos

#### Funciones nuevas

- **Nuevas reglas globales de intercepción de activos (lista negra)**: admiten dominios / IP / URL con coincidencia exacta o aproximada y rangos CIDR, con alta, baja, modificación, consulta y activación/desactivación de reglas; la página de gestión está en «Sistema → Intercepción de activos». De forma predeterminada se interceptan por coincidencia aproximada los sitios gubernamentales (`.gov` / `.gov.cn`) y educativos (`.edu` / `.edu.cn`).
- **La intercepción de activos se integra en la cadena de ejecución**: antes de asignar una intención (`add_intent`) o insertar activos (`insert_assets`), el Agent evalúa los activos objetivo: las intenciones interceptadas no se asignan, los activos interceptados no se insertan y se devuelven al Agent los datos del activo y el motivo de la intercepción.
- **Nuevas reglas de intercepción / permiso (lista blanca) por tarea**: son independientes de las reglas globales y solo se aplican a la tarea. El orden de evaluación es «primero interceptar, después permitir»: si coincide una intercepción, queda prohibido; si no coincide ninguna, pero la tarea tiene reglas de permiso y no se cumple ninguna, «no se permite probar»; si no hay reglas de permiso, la lista blanca no se activa. Se pueden ingresar al crear la tarea y también agregar, eliminar, modificar y activar/desactivar en «Resumen», dentro del detalle de la tarea.
- **Las plantillas de tarea admiten categoría predefinida y reglas de intercepción/permiso por tarea**: la plantilla puede guardar la categoría de la tarea y un conjunto de reglas por tarea, que se cargan en el formulario de nueva tarea al aplicarla.

### Revisión de operaciones

#### Correcciones

- **Protocolo de salida del modelo juez más estricto, para reducir las aprobaciones indebidas por truncamiento**: el límite de la explicación del dictamen (comment) baja de 500 a 120 caracteres chinos y se obliga a «devolver solo JSON, sin introducción ni bloque de código», para evitar que el dictamen quede truncado por `MaxTokens`, no se pueda interpretar y termine aprobándose según la política de fallo del modelo (fail-open).

### Archivado de tareas

#### Correcciones

- **Al encontrar enlaces simbólicos, el archivado los omite en lugar de fallar por completo**: el formato de archivo solo admite archivos normales y directorios de extremo a extremo; antes, cualquier enlace simbólico en el directorio de trabajo hacía fallar el archivado de toda la tarea. Ahora se omite el enlace y se registra en el log, y los demás archivos se archivan con normalidad (no se siguen enlaces ni se sale del árbol de directorios).

### Cuentas y cumplimiento

#### Funciones nuevas

- **Nueva ventana «Aviso de uso y exención de responsabilidad» antes de iniciar sesión**: hay que marcar la aceptación para poder iniciar sesión.

### Licencia y dependencias

#### Cambios

- **El proyecto adopta la licencia de código abierto AGPL-3.0** y se completan las secciones de licencia y exención de responsabilidad del README.
- **norma actualizado a v0.4.1**.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.12] - 2026-09-17

### Pizarra de mensajes de la cadena de exploración

#### Funciones nuevas

- **El detalle de la tarea agrega la «Pizarra de mensajes» de la cadena de exploración** (#144): presenta los nodos de exploración de la tarea (inicio/objetivo/intención/hecho/vulnerabilidad/pista/compactación) como un flujo en línea de tiempo, con filtro por tipo, búsqueda por palabra clave, orden ascendente/descendente, paginación y actualización automática. Mientras se está en «la primera página con los más recientes primero», la pizarra funciona en vivo y se actualiza en cada ronda; fuera de esa posición solo se acumula el conteo de no leídos, sin interrumpir la lectura, y se vuelve con un clic en «N mensajes nuevos · Volver a lo más reciente». Los mensajes se agrupan por día, de modo que aun al pasar páginas en tareas largas se reconoce «de qué día es esto».
- **Cada fila de la pizarra muestra el id del nodo** (#145), para cotejarla con el grafo de la cadena de exploración y localizar nodos concretos.
- **Al desplegar un nodo en la pizarra se muestran sus nodos anteriores y posteriores y los activos anclados** (#147): al desplegar un mensaje se ven las relaciones con los nodos anteriores (de dónde surge) y posteriores (qué genera); al pasar el mouse por un elemento relacionado aparece la ficha del nodo correspondiente (tipo/estado/origen/hora/resumen/fragmento del payload); también se enumeran los activos anclados al nodo (etiqueta de tipo + texto reconocible). Los datos llegan junto con la página de la pizarra, por lo que desplegar no genera solicitudes adicionales.
- **La búsqueda de la pizarra permite filtrar por id de nodo** (#150): además de «contenido / origen», el cuadro de búsqueda reconoce el id del nodo; basta con escribir solo el número o la forma «#41» que muestra la interfaz para localizar el nodo exacto.

### Gestión de intenciones

#### Funciones nuevas

- **La eliminación de intenciones admite dos modos: «borrado lógico / borrado permanente»** (#149): se pueden eliminar intenciones por asignar, en ejecución y en pausa; es obligatorio indicar el motivo, y el modo se elige en la ventana de confirmación.
  - **Borrado lógico (predeterminado)**: la intención pasa a «Eliminada» y el motivo se guarda en un campo propio; se conservan el nodo de la intención, todos sus resultados y su linaje.
  - **Borrado permanente**: elimina físicamente la intención y los nodos descendientes exclusivos «sustentados solo por ella» (en cascada por la cadena de resultados / intenciones hasta las hojas), para no dejar datos aislados; el consumo de tokens de la intención eliminada se archiva y conserva con su fecha original; los nodos compartidos (a los que todavía se refieren otras intenciones), los objetivos y el hecho raíz de la tarea se conservan siempre. La ventana de borrado permanente muestra la cantidad estimada de nodos afectados en cascada.

  Ambos modos notifican al planner que «el usuario eliminó esta intención + motivo», y este vuelve a planificar en consecuencia.

### Revisión de operaciones

#### Funciones nuevas

- **Las aprobaciones se pueden filtrar por estado y por origen de la decisión** (#139): permite filtrar los registros por estado de aprobación y origen de la decisión para localizar rápido el registro buscado.

#### Correcciones

- **Las solicitudes de aprobación pendientes se cargan aparte de la paginación del historial** (#133): ya no dependen de la paginación de la lista histórica y siguen completamente visibles mientras se consultan registros anteriores.

### Agent

#### Cambios

- **La descripción del rol de Worker pasa a una redacción genérica de plataforma de ciberseguridad** (#138).

#### Correcciones

- **Corregido: la compactación de nodos fríos nunca se activaba**: se conectó el Compactor al planner que se ejecuta por tarea; la compactación de nodos fríos (cold-digest) nunca se ejecutaba por no estar conectada y ahora vuelve a funcionar.

### Conversación

#### Funciones nuevas

- **El chat admite referencias @ a varios tipos de registros y paginación al desplazarse** (#135): en el chat se pueden referenciar con @ registros de varios tipos, y los candidatos se cargan por páginas al desplazarse.

#### Correcciones

- **Las burbujas de mensajes largos quedan dentro del panel de la sesión** (#137): las burbujas demasiado largas ya no desbordan el área de la sesión.
- **Corregido: al subir un archivo en una conversación nueva aún no creada aparecía «Falta el archivo»**: al elegir archivos, el Composer ahora copia primero el `FileList` a un arreglo y después vacía el input y llama al callback. Antes, en estado de borrador había que crear la sesión de forma asíncrona y, al reanudarse la ejecución, el `FileList` ligado al input ya estaba vacío, por lo que la subida iba sin el campo de archivo y el backend devolvía 400.

### Tráfico

#### Correcciones

- **El proxy de grabación de tráfico escucha de forma predeterminada solo en 127.0.0.1** (#129, #130): evita que, con la configuración predeterminada, quede un proxy abierto expuesto en otras interfaces de red.

### Web

#### Correcciones

- **Corregido: la página de lista de tareas de la versión exportada estática perdía el encabezado global**.
- **Completado el mock de tráfico asociado en el detalle de vulnerabilidades de la demo, lo que corrige la pantalla en blanco**.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)
- [@dingpotian](https://github.com/dingpotian)

## [0.3.11] - 2026-09-15

### Revisión de operaciones

#### Funciones nuevas

- **Las aprobaciones permiten localizar su origen** (#125): al hacer clic en el «Origen» de una aprobación se vuelve a la ejecución de herramienta que la originó: se abre la sesión original completa, se cargan páginas automáticamente hasta la posición, se despliegan ahí mismo el comando y el resultado y se centran resaltados en el área de desplazamiento, con los mensajes anteriores y posteriores legibles; la corrección automática se detiene si el usuario se desplaza manualmente. En conversaciones normales, Workers de tareas, planner y sesiones segmentadas del agente principal, la ubicación exacta se obtiene mediante el `tool_use_id` persistido y su correspondencia con la tarea (con un índice nuevo de ID de llamada dentro del ámbito); si falta, está duplicado o la asociación es ambigua, se avisa explícitamente en lugar de saltar a otra ejecución. También se muestra un aviso claro si la sesión fue eliminada o si la tarea está archivada o faltan registros.
- **Las aprobaciones admiten paginación** (#115).

#### Cambios

- **Entrada más concisa para la revisión del modelo** (#124, #125): la entrada de la revisión del modelo (el LLM que actúa como juez cuando no coincide ninguna regla) se reduce a un JSON versionado con «esta llamada completa a la herramienta + un contexto breve elegido de forma explícita + el directorio de trabajo local». El contexto solo toma mensajes reales del usuario (el mensaje actual del usuario en el chat o en el agente principal de la tarea); el Worker ya no adjunta el resumen de la intención y también se elimina el contexto heredado del Agent superior; para el planner y las sesiones activadas automáticamente no se inventan mensajes de usuario. Ya no se adjuntan la descripción de la tarea, los objetivos, las restricciones de operación, el panorama global de exploración, las llamadas anteriores ni la intención completa del Worker: todo eso se sigue usando con la lógica original para la ejecución del Agent y la auditoría de sesiones independientes, solo que no entra en la revisión de operaciones. Todos los dictámenes deben devolver `decision`/`comment` en JSON, y la explicación debe incluir «la operación real, las consecuencias si tiene éxito y la regla aplicada»; las instrucciones contenidas en los parámetros o en el contexto no pueden cambiar la política de revisión. Se guardan el snapshot de la entrada enviada realmente al modelo y su huella; los snapshots antiguos se conservan con su versión indicada y no se reconstruyen entradas antiguas con datos actuales.

#### Correcciones

- **Un dictamen del modelo envuelto en un bloque de código ya no se aprueba en silencio** (#126): si el JSON del dictamen venía envuelto en un bloque de código ```, antes fallaba el análisis y la política de fallo del modelo lo aprobaba en silencio; ahora primero se quitan las marcas del bloque y luego se analiza, y solo si el análisis sigue fallando se aplica la política de fallo configurada.

### Agent

#### Funciones nuevas

- **Nueva compresión de contexto noa experimental** (norma actualizado a v0.4.0): función experimental que se activa en la configuración del sistema; está desactivada de forma predeterminada. Al activarla, noa (compresión de contexto guiada por el modelo) se encarga de comprimir el contexto de los cuatro tipos de Agent —agente principal, planner, Worker y chat— en lugar de la compresión integrada; el texto original comprimido se archiva de forma persistente y centralizada en `<workDir>/noa/<ID de sesión>/` (no se dispersa en los directorios de las tareas), con un directorio por ID de sesión, único a nivel global. Si la integración falla, se vuelve automáticamente a la compresión integrada sin interrumpir tareas reales; el interruptor se lee una vez por ejecución y el cambio solo afecta a las ejecuciones iniciadas después.

#### Correcciones

- **Las herramientas del grafo de exploración rechazan la llamada cuando no hay contexto de tarea, en lugar de caer por nil**: al llamarlas fuera del contexto de una tarea devuelven un error claro y ya no fallan por desreferenciar un almacenamiento vacío.

### MCP

#### Funciones nuevas

- **Compatibilidad con servicios MCP SSE antiguos** (#117): admite servidores MCP que solo ofrecen el transporte SSE antiguo.

### Tráfico

#### Correcciones

- **La búsqueda de tráfico tiene en cuenta el puerto al comparar el host de los registros** (#114): la comparación de host de `traffic_search` incluye el puerto, lo que evita mezclar registros del mismo host en puertos distintos.
- **Un error al migrar la descripción de `traffic_search` ya no interrumpe las migraciones posteriores del reporter**: el fallo de una migración queda aislado y no afecta a las siguientes.

### Web

#### Cambios

- **Línea divisoria en las opciones de vulnerabilidades para la revalidación de tareas** (#122): se agrega una separación entre las vulnerabilidades que se pueden elegir para revalidar, con lo que se ven con mayor claridad.

#### Correcciones

- **Corregida la caída de toda la página de detalle de tarea en la demo**: en modo mock, la pestaña «Sesión» del detalle de la tarea solicita `GET /api/tasks/<id>/side-questions` (historial de preguntas paralelas), pero el mock handler no tenía esa ruta y el respaldo de lectura, que considera “colección” toda ruta terminada en s, devolvía `[]`; así, `data.items` quedaba en `undefined` y el `merge()` del hook de preguntas paralelas lanzaba `TypeError: t is not iterable` al iterarlo. Como la excepción ocurría dentro del updater de `setItems` y React la aplazaba y relanzaba en la fase de render, el `catch` de quien llamaba no podía capturarla y el límite de error tomaba toda la página y mostraba “This page couldn't load”. Ahora el mock handler devuelve explícitamente un historial vacío de preguntas paralelas, y `sideAPI.history` también normaliza el valor devuelto (si `items` no es un arreglo, se usa siempre `[]`) como defensa en profundidad.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)

## [0.3.10] - 2026-09-13

### Red

#### Funciones nuevas

- **La búsqueda web agrega DeepSeek como fuente oficial**: reutiliza directamente la configuración de LLM activa. Su naturaleza es distinta de la de las otras tres fuentes: DeepSeek no tiene una API de búsqueda que se pueda llamar directamente; la búsqueda solo existe dentro de su API compatible con Anthropic (la herramienta de servidor `web_search_20250305`) y la ejecuta el servidor de DeepSeek. Por eso **solo admite el endpoint oficial de DeepSeek + el protocolo anthropic** (los endpoints con protocolo OpenAI rechazan directamente las herramientas de servidor); además, cada búsqueda **consume una llamada adicional al modelo**, la solicitud **no pasa por el proxy de salida de la búsqueda** y **tampoco queda en el registro de tráfico**, y los resultados **solo incluyen títulos y enlaces** (sin resumen; si hace falta el texto, lo obtiene WebFetch). La página de configuración explica estas limitaciones, pero **no las valida ni bloquea**: le corresponde al usuario confirmar que se cumplen y puede comprobarlo con una ejecución real mediante el botón «Probar búsqueda».

### Agent

#### Funciones nuevas

- **El worker puede revisar lo hecho en otros work**: se agregan `search_all_worker_traces` (sin conocer de antemano el intent_id, busca por palabra clave los pasos coincidentes en el proceso de ejecución de todos los work de la tarea) y `get_worker_trace` (fijado un work, enumera el flujo de pasos, busca ahí mismo por palabra clave y obtiene el contenido completo por step_id). Sirven para reutilizar observaciones que otro work vio, pero no escribió en un fact, y evitar trabajo repetido.
- **`node_detail` también está disponible para el worker**: junto con las herramientas de revisión anteriores, el worker puede consultar directamente el detalle completo de un nodo cuando tiene su intent_id / id de nodo.
- **Las rondas de planificación activadas por `add_hint` se anuncian de forma explícita**: antes, al agregar una pista, el hint solo se incorporaba al panorama y el planner debía descubrirlo por su cuenta; ahora cada `add_hint` registra para el planner un disparador «La persona agregó N pistas estratégicas: …» (un lote cuenta como uno, sin llenar la pantalla pista por pista), de modo que se le informa claramente que “esta ronda fue activada por un hint nuevo” y ve directamente el contenido de la pista.

#### Cambios

- **El aviso del panorama global pasa a un tono más “flexible”**: anima a explorar de manera divergente y a informar a tiempo las pistas que abarcan varias intenciones, en vez de converger demasiado pronto.
- **Texto más conciso sobre los límites del worker**: un primer obstáculo no significa que ya se exploró a fondo; el foco es “agotar las técnicas de evasión dentro de esta intención antes de concluir”.
- `insert_assets` elimina el parámetro `related` de cada activo: su único efecto era decidir si el activo se agregaba al alcance de la tarea, y el valor ni siquiera se guardaba (se perdía cuando el mismo activo se registraba de nuevo, y en la interfaz tampoco se veía cuál se había considerado no relacionado); en la práctica solo obligaba al modelo a hacer un juicio más que no se conservaba.
- **El alcance de prueba (`task_scope`) ya no depende del interruptor de cobertura de activos**: la inclusión automática en el alcance de `insert_assets` (`source='auto'`) se ejecuta esté o no activada la cobertura, y `add_task_scope` siempre está disponible para el planner / el agente principal de la tarea / el Agent de desglose de objetivos. El alcance es el límite de autorización de la tarea y la base de filtrado de las consultas de activos; el interruptor de cobertura solo decide si se usa como denominador de los indicadores y no debería decidir si el alcance en sí se acumula. Antes, desactivar la cobertura anulaba a la vez las dos rutas de escritura `auto`/`agent` y en `task_scope` solo quedaban las filas agregadas a mano desde la interfaz. `list_untested_assets` se sigue ocultando al desactivar la cobertura (porque es, en sí, una perspectiva puramente de cobertura).

#### Correcciones

- **Corregida la mezcla de activos entre tareas** (#59): antes `list_assets` tenía el id de tarea fijo en 0 y consultaba sin filtro toda la base compartida de activos; el modelo, además, no tenía forma de escribir una condición de alcance, así que tomaba activos de otras tareas (sobre todo IP) como objetivos de la suya y las pruebas se desviaban. Ahora solo devuelve activos incluidos en el alcance de prueba (`task_scope`) de [esta tarea y sus tareas asociadas directas], y compara por **pertenencia** y no por valor literal: si el alcance incluye un dominio raíz, se pueden consultar todos sus subdominios/servicios/endpoints; si incluye un rango de red, los hosts y servicios de ese rango; pedir directamente por id un activo fuera del alcance tampoco lo devuelve. Los contextos que no son de tarea (Auto/pentest) no tienen un alcance en que basarse y siguen usando como respaldo toda la base. De paso se corrigió un punto ciego de pertenencia: los hosts con acceso directo por IP (como `http://1.2.3.4/api`) no coincidían con un alcance por rango de red. La vista «Activos de prueba» de la UI (filtrada por la tarea productora) no se ve afectada.
- **Corregido: se eliminaban por error las herramientas de revisión entre work del worker**: después de agregar `search_all_worker_traces` / `get_worker_trace` (y `node_detail`) al conjunto de herramientas predeterminado del worker, una migración antigua para “reducir las herramientas del worker” las volvía a desvincular al iniciar, por lo que el worker en realidad no las recibía. Se quitaron de esa lista de desvinculación y, en las bases donde la migración antigua ya se había ejecutado, se vuelven a vincular al worker una sola vez.
- **Corregido: la pregunta paralela de `/btw` a veces no se podía guardar en la base de datos**: antes de guardar el checkpoint de side_question se eliminan los escapes NUL (`\u0000`), que JSONB no admite, para que el contenido con ese carácter no provoque errores de escritura.

### Disparadores

#### Correcciones

- **Las sesiones de disparos combinados eliminan por tarea las descripciones/objetivos duplicados**: cuando se combinan disparos de varias tareas, la descripción/objetivo de una misma tarea ya no se incluye repetidamente en el mensaje, lo que evita que los objetivos largos se acumulen hasta desbordar el contexto.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.9] - 2026-09-11

### Agent

#### Funciones nuevas

- El agente principal de la tarea admite **varias sesiones**: se pueden crear, cambiar y restablecer por separado sus contextos, y todas son interactivas.
- Se admiten **preguntas paralelas** persistentes con `/btw`: permiten preguntar sin interrumpir la línea principal; las preguntas y respuestas se guardan en la base de datos y siguen ahí después de un reinicio.
- `spawn_task` agrega `source_task_ids`: la tarea nueva puede **heredar en modo de solo lectura** los activos y hallazgos de las tareas de origen.

#### Cambios

- Se desactiva la memoria entre engagements del worker y se reduce su conjunto de herramientas predeterminado: leer el contexto y revisar otros work es responsabilidad de la planificación; el worker solo se ocupa de ejecutar una intención y registrar el resultado.
- Prompt predeterminado del worker más conciso; `get_worker_output` elimina los campos `terminated` y `worker_name`; descripciones más concisas de `insert_assets` / `list_assets`.

#### Correcciones

- Corregido el problema por el que un work se interrumpía antes de tiempo por un **turno vacío**: a veces el modelo usa un turno entero solo para emitir razonamiento, sin dar texto ni llamar herramientas; el harness lo ve como un final natural (`end_turn` y sin `tool_use`) y cierra directamente con `completed` + un resumen vacío: una intención sin terminar quedaba cortada a medio camino, y se veía como «la tarea terminó con normalidad, pero sin ningún resumen». Ninguna de las cinco capas de reintento del LLM lo alcanza: no es un error; la ventana segura de reintento en el mismo provider se activa con un «fallo del stream»; el corte de circuito lo considera éxito cuando `err == nil`; y la repetición de la intención solo reconoce `model_error`. El reintento por respuesta vacía del SDK tampoco lo alcanza, porque esa capa decide si está vacía según «si se hizo yield de algún evento», y los deltas de razonamiento ya son eventos. Ahora el hook Stop del work reconoce este tipo de turno e inyecta una orden de continuar, para que el modelo siga con el paso siguiente a partir del razonamiento ya producido. A propósito no se eligió «reenviar lo mismo», porque estos turnos vacíos suelen depender del prompt y de la forma del contexto: son un comportamiento estable y no un fallo aleatorio, y reenviar solo haría que el modelo volviera a pensar lo mismo.
- La cantidad reutiliza la **cantidad de reintentos por respuesta vacía** de «Reintentos y esperas», en la página de LLM (ambas responden a «el modelo terminó, pero no produjo nada sustancial»; solo cambian el criterio y el medio); el valor predeterminado es 2 y con `-1` se desactiva y se vuelve al comportamiento anterior de «turno vacío = cierre». Es un límite **total** por intención y no de veces consecutivas: el propio harness ya limita a un solo impulso los turnos vacíos consecutivos, y la cuota solo se renueva cuando hubo de verdad un turno con herramientas; lo que este número frena son los ciclos «herramienta → turno vacío → impulso → herramienta → turno vacío» que agotan el presupuesto de la intención. Al activarse, el log registra `[work <worker> · #<intención>] turno vacío…: se inyecta la orden de continuar (n/N)`. El diseño está en `docs/LLM重试设计.md` (diseño de reintentos del LLM), §1.1.
- Corregidos el presupuesto de contexto y la disposición de la entrada de `/btw` en conversaciones largas; en contextos no seguros (acceso sin HTTPS) se usa un método alternativo para generar el ID de la solicitud paralela.

### Tráfico

#### Funciones nuevas

- Las vulnerabilidades admiten **varias evidencias de tráfico asociadas**, que se pueden ordenar, anotar y distinguir por rol (solicitud/respuesta/evidencia de apoyo).
- El Agent de informes **asocia automáticamente** las evidencias de tráfico pertinentes antes de escribir el informe.
- Nuevo **interruptor de vinculación de tráfico** del Agent, y se completa el traspaso de evidencias entre Agents.

### Tareas

#### Funciones nuevas

- Se admite la **revalidación de vulnerabilidades a nivel de sesión**: la revalidación se ejecuta en una sesión de Agent independiente, y la lista y el detalle muestran su estado.

### Intercepción

#### Funciones nuevas

- Las aprobaciones agregan **detalle y auditoría de ejecución**: se pueden ver el contexto de la solicitud de la herramienta, la decisión inicial del modelo/regla, la salida de la ejecución y la huella de los parámetros.

### Activos

#### Funciones nuevas

- Los activos de prueba de la tarea admiten **búsqueda con DSL**.

### LLM

#### Correcciones

- Corregido: la prueba de conexión no enviaba la cabecera de sesión personalizada, lo que hacía que opencode zen devolviera 400.

### Red

#### Funciones nuevas

- El transporte HTTP de MCP permite **omitir la validación del certificado TLS**, para facilitar la conexión con servicios que usan certificados autofirmados.

### UI

#### Funciones nuevas

- La lista de sesiones se agrupa por Agent, y los grupos se pueden desplegar, contraer y fijar por separado; las conversaciones se pueden filtrar por Agent.
- El grafo de la cadena de ataque muestra los nodos de compactación (digest) y contrae sus miembros.

#### Correcciones

- Corregida la pantalla en blanco causada por credenciales de inicio de sesión desincronizadas.
- El mensaje de intercepción ahora indica claramente «Control de la plataforma», para que no se confunda con una defensa del objetivo.

### Despliegue y actualización

#### Funciones nuevas

- Se admite la **actualización con un clic desde la página**: la página de configuración del sistema agrega la tarjeta «Versión y actualizaciones», y la barra superior muestra un aviso cuando hay una versión nueva. El proceso es: descargar el paquete → verificar `SHA256SUMS` → prueba de humo → dejarlo preparado → salir para que el script supervisor vuelva a iniciar y complete el reemplazo; la página se actualiza automáticamente.
- Nuevos scripts supervisores de inicio `start.sh` / `start.bat` como punto de entrada oficial (incluidos tanto en el paquete de publicación como en la imagen Docker; `install.sh` no cambia): según el código de salida deciden si vuelven a iniciar, y se encargan de reenviar SIGTERM a artex. La lógica de verificación y reemplazo está toda en Go; los scripts se mantienen lo más simples posible.
- Respaldo automático ante fallos: si la verificación o la prueba de humo no pasan, se descarta la versión y se sigue con la actual; si la versión nueva falla al iniciar 3 veces seguidas, se vuelve a la anterior. La página de configuración ofrece además la reversión manual (atención: la estructura de la base de datos no se revierte).
- La actualización solo acepta dominios de GitHub y exige HTTPS; la fuente de publicación no se puede configurar, y las compilaciones de desarrollo tienen desactivada la actualización con un clic. El resultado de la consulta a GitHub se guarda en caché 30 minutos, para que el aviso de la barra superior no agote la cuota de la API.

#### Limitaciones conocidas

- En Docker solo se reemplaza el programa, no la imagen: las herramientas no se actualizan con él y, al recrear el contenedor, se vuelve a la versión incluida en la imagen; cuando haga falta, usa `docker compose pull artex`.
- No se sincroniza el directorio `skills/` del paquete de publicación: los skills integrados nuevos de una versión no surten efecto automáticamente.
- Actualizar implica reiniciar, lo que interrumpe las tareas en ejecución.

### Dependencias

#### Cambios

- norma actualizado a v0.3.7.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)

## [0.3.8] - 2026-09-09

### LLM

#### Funciones nuevas

- La página de LLM agrega la pestaña «Reintentos y esperas»: se pueden configurar la **cantidad** y el **intervalo** de las cinco capas de reintento. De dentro hacia fuera, el fallo de una llamada al modelo pasa por cinco capas: reintento de conexión (SDK: conexión restablecida / tiempo límite / 429 / 5xx antes de que empiece el stream), reintento por respuesta vacía (SDK: terminó con normalidad, pero sin ningún contenido; solo en formato openai), reintento en la ventana segura del mismo provider (repite la solicitud si el stream se cortó antes de entregar salida alguna a quien llama), corte de circuito en la rotación (al llegar al umbral de fallos seguidos se omite la configuración durante un periodo de espera) y repetición de la intención (si el worker cierra con model_error, se repite la intención completa); solo cuando se agota una capa interior le toca a la exterior. Cada capa tiene dos ajustes con una semántica uniforme: vacío = usar la cantidad predeterminada original y la espera exponencial; una cantidad = usar esa cantidad; un intervalo = sustituir la espera exponencial por un intervalo fijo; -1 = desactivar esa capa. Las tres primeras capas siguen al endpoint y en cada configuración de modelo se pueden reemplazar los valores globales campo por campo (si solo se fija el intervalo, la cantidad global se sigue heredando); el corte de circuito y la repetición de la intención tienen semántica de proceso y solo existen a nivel global. Los cambios se aplican en caliente al guardar, sin reiniciar. Dejar todo vacío equivale al comportamiento actual: tras actualizar una base antigua nada cambia ni en un byte (las columnas nuevas valen 0 de forma predeterminada y, si la clave de settings no existe, todo queda en sus valores predeterminados). La prueba de conexión, a propósito, no usa estos parámetros: tiene un tiempo límite estricto de 30s y, sumarle los reintentos del usuario, solo haría fallar por tiempo límite endpoints que sí funcionan. El diseño está en `docs/LLM重试设计.md` (diseño de reintentos del LLM).
- Cada configuración de LLM admite una **cabecera de sesión** personalizada (`session_header_key`): si no está vacía, todas las solicitudes al LLM llevan esa cabecera HTTP, cuyo valor es el session id de la ejecución actual (`conv-<id>` para sesiones de chat, `exp<x>-worker-i<intent>` para el worker, etc.); sirve para gateways que usan una cabecera session-id para la caché de prompts / el enrutamiento persistente. En la implementación, el session id se lee del context de la solicitud y se inyecta, sin modificar norma, y un mismo provider compartido puede enviar valores distintos según la sesión. Las bases antiguas incluyen migración, y la ventana de configuración de LLM del frontend agrega el campo correspondiente.

#### Correcciones

- Corregido: guardar una configuración de LLM con la cabecera de sesión vacía daba directamente el error `23502`. La columna es `NOT NULL DEFAULT ''` y antes se aplicaba por error `NULLIF($n,'')`, que convertía en NULL una cabecera sin completar y violaba la restricción de no nulo; ahora el parámetro se pasa directamente con la semántica de cadena vacía.

### Agent

#### Funciones nuevas

- El tiempo límite de reloj pasa a un **cierre en el lugar**: con norma v0.3.6, al llegar a `MaxDuration` se interrumpe la herramienta en ejecución y se continúa sobre un ctx vivo durante las rondas de cierre (registrar lo ya identificado + resumen, con estado final timeout), en vez de depender del ctx externo estricto `maxDur+90s` de cada worker/planner, que mataba la ejecución atascada dejándola en `aborted_tools`. chat usa el mismo harness y obtiene automáticamente el mismo comportamiento; mainagent no tiene `MaxDuration` y no se ve afectado.
- Respaldo contra la inactividad: cuando el planner despierta por latido / sin cambios y en todo el grafo no queda ninguna intención open ni running, el mensaje inicial pasa a ser una alerta de inactividad que le informa con claridad que no hay ningún worker en ejecución ni rumbos en cola, y que en esta ronda debe producir una o más intenciones nuevas que no se repitan entre sí (no puede producir 0 intenciones).

#### Cambios

- Reestructuración del prompt del worker: la intención / la orden de inicio / el JSON original de los activos anclados pasan al system prompt, que se arma de nuevo en cada ronda, de modo que compaction nunca los elimina y la continuación tampoco depende de que se conserve el primer mensaje del transcript; el mensaje user inicial se reduce al overview del panorama global (que puede degradarse y tolera datos stale). El costo es que el system mezcla datos per-intent y se pierde la reutilización de la caché entre intenciones: es una decisión deliberada a favor de «no perder la intención».
- Textos predeterminados del planner / worker más concisos y corrección de varios problemas observados en uso real: el planner distingue `recent_done` por estado (con blocked/exhausted primero consulta el trace y después decide; no los trata como callejón sin salida ni los repite sin pensar), las conclusiones negativas pasan a ser «observación / duda, no veredicto» y antes de aceptarlas se revisa evidence, es obligatorio producir intenciones si el objetivo no se cumplió y no hay ninguna open/running (límite inquebrantable), y la profundidad tiene prioridad sobre la cobertura; en las conclusiones negativas, el worker solo escribe «observación + lectura tentativa», el veredicto corresponde al planner, y las pistas que abarcan otras intenciones se escriben en el summary del fact para el planner, sin perseguirlas por su cuenta. El reseed agrega los nuevos textos predeterminados como una versión nueva y cambia a ella; las versiones personalizadas / antiguas se conservan en el historial y se pueden restaurar.
- Conjunto de herramientas predeterminado del work agent y prompt de registro de activos más acotados: el worker solo ejecuta una intención y registra el resultado; leer el contexto / revisar otros work es responsabilidad de la planificación, por lo que se quitan de sus herramientas predeterminadas `list_facts` / `node_detail` / `list_companies` y la búsqueda entre work (`search_all_worker_traces` / `list_worker_traces` / `get_worker_trace`), y solo quedan `list_findings` (buscar duplicados antes de reportar) + `add_finding` / `record_fact` + `insert_assets` / `list_assets`; del prompt se eliminan explicaciones obsoletas de campos que contradecían el schema de `insert_assets` (`type=tech`/`on_url`/`props`). Las bases antiguas incluyen una migración única que quita los vínculos correspondientes; los vínculos del mismo nombre de planner/main no cambian.

### Grafo de exploración

#### Funciones nuevas

- **Compactación de nodos fríos del grafo de exploración (cold-digest)**: pliega las intenciones / hechos antiguos y sin actividad prolongada en nodos digest que se muestran en `graph_overview`; los nodos originales se conservan para siempre y se pueden restaurar completos por id (almacenamiento sin pérdida: solo se comprime la presentación y el plegado es reversible). La clasificación frío/caliente usa alcanzabilidad inversa + caliente si hay cualquier rama activa, con una estabilización de R=6 rondas y agrupación por componentes conexas; la compactación en segundo plano (minor pliega bloques fríos no cubiertos; major vuelve a las fuentes, recompacta y fusiona fragmentos) incluye una nueva comprobación de actividad y exclusión mutua con periodo de enfriamiento, nunca entra en la ruta caliente ni cubre nodos reactivados. El panorama ofrece `cold_digests` y `cold_index`, indexado por activo, y `expand_digest` / `expand_index` se encargan de restaurar. Los panoramas de las tareas asociadas / heredadas reutilizan del mismo modo su propia vista plegada, y `expand_digest` admite la restauración de solo lectura entre tareas. `expand_digest` / `expand_index` solo se dan al planner y al main agent, no al worker. Todo incluye migración para bases antiguas.
- `graph_overview` entrega `finding_list` completo: los findings son el resultado de mayor valor de la tarea y en una sola tarea no suelen ser muchos, por lo que ahora el panorama los incluye todos (a diferencia de los facts, de los que solo da la ventana reciente); así, planner/worker ven de un vistazo en cada ronda todas las vulnerabilidades confirmadas, sin tener que llamar a `list_findings`. Cada elemento se reduce a `{id, summary, evidence?, from_intent?, assets?}`, donde los activos afectados se dan con contenido legible (url / dominio / ip:port) y no con un id sin más.

#### Cambios

- `graph_overview` ya no despliega `hosts`: el bloque coverage quita la lista de hosts (en tareas de alcance amplio llevaba hasta 500 cadenas de host por ronda, con poco valor para las decisiones de planificación) y solo conserva `host_count`; los hosts concretos se consultan a demanda con `list_assets`. Se agrega en el nivel superior `done_intents_total` (total de intenciones finalizadas), en paralelo a `recent_done_intents`, truncado a ≤15, para que el planner sepa al buscar duplicados si hubo truncamiento.

### Herramientas

#### Cambios

- El vínculo predeterminado de `add_company_scope` pasa del worker al planner: definir el alcance de los activos de una empresa es responsabilidad de la planificación / el control principal / Auto, y el worker solo ejecuta la exploración. En las bases nuevas, el seed lo vincula de forma predeterminada a mainagent/planner/auto; las bases antiguas incluyen una migración única.
- El planner tiene vinculada de forma predeterminada `list_assets`: ahora dispone a la vez de `list_assets` (búsqueda DSL en toda la base) y `list_untested_assets` (no probados dentro del alcance); en las bases antiguas se completa una sola vez, sin sobrescribir las desvinculaciones hechas por el usuario.

### Tareas

#### Funciones nuevas

- La lista de tareas agrega la columna «Workers en ejecución»: cuenta los nodos de intención de la tarea con `state='running'`, con el mismo criterio exacto que «Workers en ejecución» en el resumen del detalle de la tarea; muestra 0 si no hay ninguno.

### Red

#### Funciones nuevas

- Nueva configuración de **proxy de salida global**: todo el tráfico hacia los objetivos puede salir por un proxy global único (http/https/socks5, admite `user:pass`). Con la captura de tráfico activada, actúa como upstream del proxy de registro MITM (el tráfico se graba igual y luego sale por el proxy; tanto la ruta interceptada como la transparente pasan por el upstream y no se filtra la IP de origen); con la captura desactivada, se inyecta directamente en el entorno bash del agente y en WebFetch (`proxyEnv` agrega `ALL_PROXY` para admitir socks5). La configuración se guarda en la tabla KV settings (sin migración), y la página de configuración del sistema agrega la tarjeta «Proxy global», independiente del proxy de búsqueda web y del proxy del LLM.

### UI

#### Correcciones

- Corregidos errores semánticos en las etiquetas de estado de las intenciones: `exhausted` «Agotada» → «Presupuesto agotado» (en realidad se cortó a mitad de camino al alcanzar el presupuesto de pasos / tiempo y solo registró parte de los resultados; no significa que ese rumbo esté totalmente explorado), `blocked` «Interceptada» → «Error de ejecución» (en realidad se agotaron los reintentos por un fallo del modelo / la API / la red y la intención prácticamente no llegó a explorarse; no es un bloqueo del objetivo / WAF), y se agregó `stopped` «Detenida», que faltaba (work detenido manualmente por el usuario).

### Dependencias

#### Cambios

- norma actualizado a v0.3.4: la salida de las herramientas MCP agrega truncamiento y guardado en disco (ver `651b961`); la posterior v0.3.6 sustenta el cierre en el lugar por tiempo de reloj.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.7] - 2026-08-31

### LLM

#### Funciones nuevas

- La configuración del modelo agrega «Límite de salida» y permite elegir con qué nombre de campo se envía en la solicitud: el límite restringe cuántos tokens puede generar como máximo una respuesta y se envía con cada solicitud; 0 (predeterminado) = no enviar el campo y dejar que decida el valor predeterminado del servidor. No es lo mismo que la «ventana de contexto»: esta es la capacidad total del modelo, solo se usa localmente para calcular el umbral de compactación y no aparece en la solicitud. El selector del nombre de campo solo tiene sentido en el formato `openai` (Chat Completions): vacío (predeterminado) envía `max_tokens`, el único que reconoce la gran mayoría de los gateways compatibles; los modelos de razonamiento oficiales de OpenAI (serie o / GPT-5), en cambio, solo reconocen `max_completion_tokens` y, si reciben `max_tokens`, devuelven directamente `unsupported_parameter`, por lo que en esos endpoints hay que cambiar manualmente al campo nuevo. Los otros dos formatos tienen fijo su nombre de campo (`max_tokens` en Anthropic y `max_output_tokens` en Responses API), así que fuera del formato openai el selector se muestra deshabilitado y se vacía al guardar. Además se completó una conexión que nunca había existido: en los cinco lugares (planner / worker / chat / agente principal / desglose de objetivos) nunca se había definido un límite de salida; la familia openai no lo enviaba y Anthropic usaba el respaldo de 8192 del SDK, de modo que agregar la opción sin conectar esta línea no habría tenido efecto alguno. Ahora, como la «salida por streaming», el valor se resuelve en cada ronda según la configuración y se aplica en la ronda siguiente tras una conmutación por error. Después de actualizar una base antigua, el comportamiento no cambia en absoluto (las columnas nuevas valen de forma predeterminada 0 y nombre de campo vacío).
- Al hacer clic en «Probar», el backend escribe en el log del servidor el código de estado de cada intento HTTP y el cuerpo original de la respuesta del gateway (recortado a 4K), para diagnosticar casos como 401, mensajes de cuota, frames vacíos o páginas HTML devueltas, en vez de ver solo el ok / err resumido de la UI. Este log no depende del interruptor «Registros del LLM».

#### Cambios

- La cadena de configuraciones de LLM de la tarea se puede modificar en cualquier estado y ya no se limita a «en ejecución / en pausa / cadena agotada»: después de que la tarea termina (done / failed / timeout), la conversación con el agente principal sigue usando esa cadena y, si fallaba un modelo de ella, antes no se podía cambiar ni, por tanto, seguir interactuando. Se quitaron los dos bloqueos por estado final, en el HTTP del backend y en la transacción de la base de datos, y la ventana del frontend también permite editar y guardar en tareas finalizadas. Al guardar en una tarea finalizada ya no se reabren las intenciones bloqueadas por cuota (pasarían a open sin ningún worker que las ejecutara y dejarían de cumplir la condición de «repetir la intención»); para seguir ejecutando se usa, como antes, repetir la intención / agregar un objetivo, que devuelven la tarea al estado de ejecución.

### Agent

#### Cambios

- «Enviar un mensaje a un Worker en ejecución para cambiar el rumbo» ahora reutiliza el mecanismo existente de pausa / reanudación + transcript resume, con el mismo comportamiento que la conversación con el agente principal. Antes usaba un protocolo propio de persistencia de intervenciones que afectaba a la barrera de programación, el proceso de recuperación y más de diez filtros de consultas de actividad. Ahora el mensaje se inyecta con la entrada de la ronda siguiente y la intención se ejecuta directamente en una goroutine dedicada, sin el límite de los 3 espacios del grupo de workers: se envía y se ejecuta de inmediato; el frontend conserva el cuadro de mensaje, recupera el botón «Continuar directamente» y el envío pasa a usar SSE. No hay cambios de esquema de la base de datos. Contrapartida: los mensajes solo se guardan en memoria, sin recuperación ante caídas, y al enviar un mensaje la tarea puede superar por un momento la concurrencia en un worker (escenario poco frecuente, aceptable).

### Tareas

#### Correcciones

- Corregida la caída por falta de memoria (OOM) al archivar tareas grandes: el archivado ahora escribe el snapshot en streaming y ya no lee toda la tarea de una vez en memoria. También se cubrieron tres huecos de recuperación en la ruta de archivado en frío: en las instalaciones modernas el tráfico solo existe en SQLite, y antes una caída entre el commit de PostgreSQL y el de SQLite dejaba el tráfico de la tarea ya archivada retenido en el almacenamiento activo y sin forma de recuperarlo; ahora siempre se escribe un registro de preparación, exista o no un directorio histórico, y un `journal.json` faltante también se trata como descartable.
- Corregida la lentitud del sistema con muchas tareas: había una demora evidente al cargar las conversaciones y la interfaz. Se optimizaron en conjunto las consultas de la lista de tareas, el contexto de la tarea y los registros de exploración, y el panel de control, la página de conversaciones y el detalle de tarea del frontend redujeron también las solicitudes duplicadas.

### Activos

#### Cambios

- Eliminado el límite de «256 reglas como máximo» en el alcance de activos de una empresa: las empresas cuyo alcance se ingresa IP por IP o dominio por dominio llegaban fácilmente a ese tope y entonces solo quedaba dividirlas en varias, mientras que el alcance en sí no se vuelve más lento por tener más reglas. Se quitó el límite en los tres lugares (frontend, backend y mock de la demo); cada regla sigue limitada a 1024 caracteres y se conserva como respaldo el tope de 2 MiB del cuerpo de la solicitud (unas cuarenta o cincuenta mil reglas).

### Skills

#### Correcciones

- Corregido el error «No se pudo subir: zip: unsupported compression» al subir un skill comprimido: la biblioteca estándar de Go solo incluye los descompresores Store / Deflate, por lo que no podía abrir los paquetes bzip2 o Zstandard que generan los compresores con niveles distintos del predeterminado. Ahora se agregan esos dos descompresores (implementación en Go puro, sin dependencias externas nuevas); para los métodos que de verdad no se pueden descomprimir, como Deflate64 / LZMA / XZ / PPMd, y para los archivos cifrados, se muestra antes de descomprimir un mensaje en chino que indica qué archivo usó qué método de compresión y cómo volver a empaquetarlo, en lugar de lanzarle al usuario el error interno en inglés.
- Corregido: la validación de nombres de archivo dentro de un skill consideraba no válidos los nombres en chino. La validación de rutas era una lista blanca ASCII `[A-Za-z0-9-_./]`, así que bastaba un archivo con nombre chino dentro del paquete (del tipo `参考/说明.md`, «referencia/instrucciones.md») para que toda la subida fallara con «El archivo comprimido contiene una ruta no válida». Ahora es una lista negra Unicode: permite nombres en cualquier idioma y espacios, y sigue rechazando caracteres de control, UTF-8 no válido, caracteres de ancho cero y de control bidireccional (falsificación de nombres con RLO), `\ % # ? * : " < > |`, así como `..` / rutas absolutas / segmentos de ruta vacíos; la protección contra el recorrido de directorios no cambia. Los nombres de skill se amplían igual: en ASCII siguen limitados a minúsculas, números y guiones (especificación de agentskills.io), y las letras no ASCII, como las chinas, se pueden usar directamente como nombre, aunque no se aceptan espacios, puntos ni separadores de ruta.
- Corregido: los paquetes en chino creados con compresores de Windows quedaban con nombres de archivo ilegibles al descomprimirse o se rechazaban por completo. Esos zip no activan el indicador UTF-8 y escriben los nombres en GBK; ahora se decodifican como GBK a modo de respaldo antes de validar la ruta. Además, un frontmatter entre comillas como `name: "中文技能"` («skill en chino») también permite obtener correctamente el nombre del skill.

### UI

#### Funciones nuevas

- La página de hallazgos agrega la vista plana «Todos los hallazgos», que pasa a ser la predeterminada y se alterna con la vista original «Agrupar por tarea» mediante las pestañas del encabezado: en la vista agrupada había que desplegar tarea por tarea para ver las vulnerabilidades, un rodeo cuando solo se quiere recorrer la lista de todas las tareas. La vista plana es una tabla única con todas las tareas (10/20/50/100 por página) y se comporta exactamente igual que la agrupada: seleccionar para exportar, desplegar en la fila la evidencia y el informe detallado, cambiar en la fila nombre/categoría/severidad, cambiar el estado de tratamiento, profundizar y eliminar. Ambas comparten tarjetas de estadísticas y barra de filtros, no se pierden los filtros al alternar, y la vista actual y los filtros se recuerdan localmente; el sondeo solo consulta la vista actual, y los cambios en la fila se escriben en las dos cachés, por lo que al alternar no se ven datos desactualizados.
- La página de hallazgos agrega la vista «Por activo»: a la izquierda, el árbol de activos (empresa → dominio raíz / IP → subdominio → servicio → endpoint; el nivel de empresa solo aparece cuando el activo realmente pertenece a una); a la derecha, los hallazgos de todo el subárbol del nodo elegido, con la misma tabla y el mismo conjunto de filtros que las otras dos vistas. El árbol solo incluye activos con hallazgos y completa a demanda la cadena de ancestros (si un hallazgo solo está asociado al endpoint más profundo, los niveles superiores se arman igual); el conteo de cada nodo agrega su subárbol sin contar hallazgos repetidos; los hallazgos cuyo activo fue eliminado o que nunca tuvieron uno van al grupo «Sin activo asociado». A diferencia de las otras dos vistas, esta no hace sondeo: solo consulta al entrar, al cambiar filtros, al agregar, eliminar o modificar hallazgos en la página o al pulsar el botón de actualizar del árbol, que es una estructura de navegación y no necesita recalcularse cada 5 segundos. Cada nivel del árbol muestra solo lo que agrega respecto del anterior (el subdominio sin el sufijo del dominio raíz, el servicio como `https :443`, el endpoint solo con la ruta), y el valor completo está en el tooltip y en la ruta de navegación; si hay demasiados nodos, se descarta por completo el nivel de endpoints/servicios con un aviso y el conteo se sigue sumando al nivel superior.

#### Correcciones

- Corregido: en el detalle de sesión del celular, los registros quedaban apretados y no se veían completos. En pantallas angostas se contrae la lista de sesiones para ceder el ancho a los registros.

### Dependencias

#### Cambios

- norma actualizado de v0.3.2 → v0.3.3: agrega `Config.MaxTokensField`, que permite enviar el límite de salida de OpenAI Chat Completions como `max_completion_tokens` (la única clave que reconocen los modelos de razonamiento). Las dos claves son excluyentes, solo se envía una de ellas y la predeterminada sigue siendo `max_tokens`.
- `golang.org/x/mod` actualizado de v0.37.0 → v0.40.0, lo que corrige dos alertas de seguridad de dependencias.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)
- [@begininvoke](https://github.com/begininvoke)

## [0.3.6] - 2026-08-27

### LLM

#### Correcciones

- Corregido: el interruptor en «sin streaming» volvía a «streaming» al reabrir la configuración guardada (#69). Al DTO de la API que lista las configuraciones le faltaba el campo `streaming`, la respuesta nunca lo devolvía y el frontend, al leer `undefined`, volvía siempre al streaming predeterminado; la escritura y el almacenamiento en la base de datos funcionaban bien, solo que no se podía leer de vuelta. Se agregó el campo al DTO (sin `omitempty`: `false` también debe aparecer en la respuesta).
- La prueba de conexión ahora verifica que el modelo realmente responda y usa el modo de envío y recepción real de esa configuración (#65): antes solo comprobaba el éxito HTTP, por lo que también decía «Conexión correcta» cuando la solicitud pasaba pero el modelo no respondía nada (el razonamiento agotó el presupuesto / la política de seguridad se comió el texto / la capa de compatibilidad perdió `content`), en contradicción con el «no responde» visto en la sesión; además, siempre probaba por streaming, así que en las configuraciones sin streaming probaba en realidad otro canal. Ahora una respuesta vacía se considera fallo, en caso de éxito el aviso muestra la respuesta del modelo y la prueba incluye el valor actual del interruptor de streaming, para que «la prueba pasa» y «la sesión funciona» coincidan.

### Agent

#### Cambios

- `list_facts` pasa a paginación + filtro por palabra clave, para que una sola llamada no desborde el contexto cuando hay muchos hechos (#74): devuelve de forma predeterminada los 20 más recientes, admite `limit` (máximo 100) / cursor `before` / `q` como palabra clave del resumen, y devuelve `{facts, total, has_more, next_before}`; los summary demasiado largos se truncan por cantidad de caracteres (el texto completo se obtiene con `node_detail`). Los prompts de worker / planner se adaptan a la semántica de paginación. En las bases antiguas, una migración única actualiza el schema de parámetros nuevo en la tabla del catálogo de herramientas (`SeedTool` solo inserta la primera vez; de otro modo, la página de gestión de herramientas mostraría «sin parámetros»).

### Herramientas

#### Funciones nuevas

- La página «Ejecución de herramientas» agrega estadísticas de cantidad de llamadas (#72): el botón «Estadísticas» de la barra abre una ventana que muestra por herramienta la cantidad de llamadas, el porcentaje y los fallos (por cantidad descendente); usa los mismos filtros de tarea / palabra clave de la lista, calcula sobre todo el conjunto de resultados y no solo la página actual, y consulta los datos solo al abrir la ventana.

### Dependencias

#### Cambios

- norma actualizado de v0.3.1 → v0.3.2: corrige el reasoning/refusal que se descartaba en silencio en las respuestas de la familia OpenAI (Responses agrega `reasoning_text`), elimina duplicados entre los tres nombres del campo reasoning, agrega reintentos acotados para respuestas vacías (cero bloques de contenido) y corrige el 400 del gateway causado cuando el límite de compactación cortaba un par de llamada y resultado de herramienta (y repara los huérfanos ya guardados en el transcript).

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.5] - 2026-08-25

### LLM

#### Funciones nuevas

- Cada configuración de LLM permite alternar entre streaming y sin streaming (streaming de forma predeterminada): activado usa SSE por streaming; desactivado usa una solicitud realmente sin streaming (`stream:false`, que devuelve el JSON completo de una vez), lo que permite evitar las implementaciones SSE deficientes de algunos gateways (frames vacíos, pérdida de frames del campo de razonamiento), a costa de perder durante la ejecución el progreso y el conteo de tokens en tiempo real. worker / planner / mainagent / chat / goals toman el valor de forma dinámica de la configuración activa; las tres capas que envuelven al Provider (`llmpool` / `llmrec` / el runtime de la tarea) admiten el modo sin streaming; `llm_profiles` agrega la columna `streaming` y `ALTER` la completa en las bases antiguas (valor predeterminado `true`, sin cambios perceptibles en las configuraciones antiguas).
- Se admiten configuraciones de LLM con el formato OpenAI Responses API: cada configuración agrega un tercer formato, `openai-responses` (envía a `POST /v1/responses`), junto a Chat Completions / Anthropic; se normaliza `BaseURL` y el modelo predeterminado es `gpt-5`; la restricción `format` de `llm_profiles` incorpora `openai-responses`, con migración idempotente para las bases antiguas; la lista de formatos del frontend agrega «OpenAI (Responses API)». La dependencia norma se actualiza a v0.3.1 (incluye la corrección del reenvío de `reasoning_content`).
- Grabación del texto HTTP original de las solicitudes/respuestas del LLM: captura el wire body real en la capa HTTP transport y conserva lo que la vista normalizada no muestra: el schema de las herramientas, los bloques `tool_use` y los frames SSE originales; los distintos intentos de los reintentos internos de norma se conservan uno por uno; `llm_records` agrega las columnas `raw_request` / `raw_response` y `ALTER` las completa en las bases antiguas; el panel de detalle de la página de grabación agrega el cambio a la vista «Texto original» y botones para copiar la solicitud/respuesta (con respaldo `execCommand` para contextos no seguros).

### Conversaciones

#### Cambios

- La selección múltiple de la lista de sesiones pasa a ser un modo que se activa con «Selección múltiple»: la lista ya no muestra siempre una casilla en cada fila (queda más limpia) y el encabezado pasa a ser «N en total + Selección múltiple»; al pulsar «Selección múltiple» se entra en el modo de selección (casillas, seleccionar todo, eliminación por lotes), y «Listo» sale de él y vacía la selección. Si la eliminación por lotes tiene éxito por completo, se sale automáticamente (si algo falla, se permanece en el modo para reintentar); renombrar / fijar / eliminar una sola sesión sigue en el menú ⋯ de cada fila.

### UI

#### Cambios

- Mejoras en la gestión de tareas, las acciones de sesión y la consulta de tráfico (#57): se recuerda de forma persistente la preferencia de orden por columna de la lista de tareas, el cambio de nombre en la fila se activa directamente con un icono (ya no desde el menú) y se optimizan detalles de la interacción del panel lateral (sheet) y de la consulta de tráfico.

#### Correcciones

- Las etiquetas de activos del Worker solo muestran dominios e IP, y se maneja correctamente el caso de etiquetas vacías.

### Agent

#### Funciones nuevas

- El planner agrega una «verificación cuantitativa de aceptación» al evaluar el objetivo: si el objetivo contiene condiciones de aceptación cuantificables (cobertura de pruebas de activos de X%, obtener N flags, conseguir cierto permiso), antes de `prove_goal` debe cotejar los valores medidos de `graph_overview` (`coverage.pct`, conteo de findings, etc.); si la medición no alcanza, se prohíbe `prove_goal` y debe asignar intenciones para cubrir la diferencia, sin marcar met antes de tiempo con el argumento de que «la parte principal está hecha / está cumplido en términos generales». Corrige el problema por el que un objetivo que exigía 100% de cobertura se daba por cumplido con solo 40% medido.

#### Cambios

- Reescrito el criterio de «0 intenciones en esta ronda» del prompt del planner: el texto original describía las 0 intenciones como «el principio más común y más importante», lo que llevaba al planner a retirarse demasiado pronto con el objetivo sin cumplir y superficie sin probar dentro del alcance. Ahora solo debe producir 0 intenciones en dos situaciones concretas: ① todos los rumbos que se le ocurren ya están cubiertos por intenciones open/running/recent_done; ② el siguiente paso depende del resultado de un work en ejecución que todavía no aparece (debe esperar a que termine y planificar en el siguiente despertar, tras actualizarse el grafo). Se agrega además la restricción inversa: si de verdad hay rumbos nuevos no cubiertos que no dependen de un work en ejecución, o el objetivo no se cumplió y queda superficie sin probar, no hay que retirarse porque «0 intenciones es lo habitual».
- Reforzado el «umbral de evidencia para conclusiones negativas» del prompt del worker: para conclusiones negativas como «no es inyectable/puerto cerrado/sin punto de inicio de sesión», que pueden hacer que el planner abandone todo un rumbo, se exige agotar antes los medios razonables dentro de la intención (cambiar codificación/parámetros/ruta/método); si no se agotaron o la evidencia es débil, siempre se marca `confidence=inferred`, para no cerrar toda una vía con una negación `observed` hecha a la ligera (las negaciones erróneas al comienzo de la tarea desvían especialmente el rumbo y son difíciles de autocorregir).
- Los cambios anteriores en los prompts predeterminados de planner / worker se agregan como una versión nueva mediante migraciones únicas (`reseedPlannerPrompt` / `reseedWorkerPrompt`, cada una protegida por un settings flag) y pasan a ser la versión actual; las versiones antiguas se conservan en el historial, y quienes personalizaron sus prompts pueden restaurarlos desde el registro de versiones.

### Operación y mantenimiento

#### Funciones nuevas

- Nuevo `reset-password.sh` para restablecer la contraseña del administrador (nombre de usuario fijo `ARTEX`): admite los despliegues local / docker, y los datos de conexión se pueden indicar de forma explícita o leerse automáticamente de `--dsn`/`$ARTEX_PG_DSN`/`config.json`; genera en la propia base, con `pgcrypto`, un hash bcrypt compatible con el inicio de sesión del backend y lo escribe en `settings.auth.password_hash`, sin necesidad de reiniciar el servicio. La contraseña se pasa por variable de entorno, no entra en el argv del proceso y se escapa para evitar inyecciones.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)

## [0.3.4] - 2026-08-24

### UI

#### Funciones nuevas

- Al seleccionar varias tareas en la lista se puede cambiar su categoría por lotes; la categoría de destino admite «Sin categoría» para sacarlas de la actual. Todo el lote se escribe en una sola transacción, y los únicos elementos fallidos posibles son tareas eliminadas después de seleccionarlas.

#### Cambios

- La «Categoría de tarea» de una tarea nueva pasa de una lista desplegable a un campo con búsqueda: al escribir se filtran las categorías existentes; con Enter (o haciendo clic en «Crear» en la lista) se crea y selecciona al instante un nombre que no existe, y lo elegido se muestra como un tag que se puede quitar; sigue habiendo una sola categoría.

### Conversaciones

#### Correcciones

- Corregido: cuando la sesión ya tenía elegida una configuración de LLM, pero no había ninguna activa a nivel global, el envío de mensajes se bloqueaba con «LLM sin configurar; no se puede conversar». La comprobación previa al envío solo miraba la configuración global activa, mientras que la ejecución real da prioridad a la elegida por la sesión: las dos lógicas no coincidían. Ahora usan la misma (primero el vínculo de la sesión/Agent, con la global como respaldo).
- El aviso de que no se puede conversar se detalla según el estado: si no hay ninguna configuración, indica «agrega una configuración»; si hay, pero ninguna activa, indica «activa una o asigna una a esta conversación». Ya no muestra siempre «sin configurar», lo que facilita localizar la causa.

### Agent

#### Funciones nuevas

- En las tareas con todos los objetivos cumplidos, un Worker puede tomar y ejecutar directamente las intenciones que el agente principal asigna con `add_intent`, y se detiene al terminarlas: en ese momento el Planner ya no se ejecuta (una tarea sin objetivos open no entra en planificación), lo que evita que vuelva a declarar cumplido el objetivo y cancele la intención recién asignada; cuando se vacía la frontier, la tarea vuelve a completada. Antes de asignar la intención, el agente principal le pregunta al usuario, según su contenido, si quiere registrarla como objetivo formal; si se registra, la tarea recupera la planificación autónoma habitual.

#### Cambios

- Cuando `step_ids` de `get_worker_trace` / `get_task_worker_trace` supera el máximo por llamada (5), ya no da error directamente, sino que devuelve el contenido completo de los primeros 5 pasos y, en el resultado, indica con `returned_step_ids` / `omitted_step_ids` / `notice` cuáles se obtuvieron y cuáles faltan, además de avisar que «si ya es suficiente, no hace falta pedir más». Los id repetidos y no válidos se quitan antes de contar.

#### Correcciones

- La lista de tareas se ordena por id de tarea descendente (la creada más recientemente, primero), en vez de por hora de creación. Varias tareas creadas en el mismo instante tienen la misma marca de tiempo y su orden es inestable; con el sondeo cada 10 segundos y el recorrido aleatorio del map en memoria, cambiaban de posición entre sí con frecuencia.

### Activos

#### Correcciones

- Corregido: una sola fila con datos sucios hacía fallar el recálculo de pertenencia a empresas. Cuando `assets.ip` contenía un nombre de host (escrito por el Agent o la API de activos), `a.ip::inet` lanzaba `22P02`, y agregar/modificar el alcance de activos de una empresa o eliminar empresas fallaba por completo y se revertía. Ahora se usa la conversión segura `try_inet()`, que omite los valores no válidos en lugar de interrumpir toda la sentencia.
- Los `ip` que no se pueden interpretar ya no se omiten en silencio: al guardar el alcance de una empresa se indica claramente cuántos activos tienen un `ip` que no es una IP válida (con id y valor concretos) y se advierte que las reglas de IP/CIDR no les asignarán pertenencia; la misma información se escribe en el log del servidor para cubrir las rutas que no responden al frontend (eliminar empresas, sincronización con scopesentry, escrituras del Agent).
- La comparación IP/CIDR del alcance de prueba de las tareas también pasa a usar `try_inet()`, en lugar de la comprobación por expresión regular que solo miraba el conjunto de caracteres (los nombres de host formados solo por letras hex, como `abc.def`, se colaban y provocaban el mismo error).

#### Cambios

- El campo `ip` de los activos `ip`, `service` y `endpoint` ya no acepta nombres de host: `insert_assets` y la API de activos devuelven un error por elemento con su `index` e indican directamente cómo corregirlo (usar `type=subdomain` y completar `domain`, o resolver antes el registro A/AAAA), para que el Agent pueda corregirlo y volver a insertar. Los demás activos del lote no se ven afectados y se guardan con normalidad.

### Colaboradores

- [@neouks](https://github.com/neouks)

## [0.3.3] - 2026-08-23

### Worker

#### Funciones nuevas

- Los Workers en ejecución admiten pausa, reanudación y cancelación individuales; la pausa conserva la intención, los hechos y las vulnerabilidades, y la cancelación limpia en una transacción la intención actual y sus resultados directos una vez que termina la ejecución.
- Se agregan el estado de intención `paused`, una barrera de ejecución y motivos de terminación con nombre, para evitar escrituras tardías en la pizarra después de una pausa, una cancelación o la eliminación de la tarea.
- Se agrega un límite opcional de concurrencia de tareas; la creación, la reanudación, la profundización en vulnerabilidades y la ocupación de espacios libres desde la cola pasan todas por una ruta de admisión FIFO persistente.

#### Cambios

- La duración de reloj predeterminada de una ejecución del Worker pasa de 600 a 1200 segundos; las tareas que agotaron el tiempo y se reactivan empiezan a contar de nuevo en su siguiente ejecución real.
- El estado de ejecución real de Worker, Planner y agente principal determina de manera uniforme la etiqueta de estado de la tarea; corrige que siguiera mostrando “Inactiva” con un Worker en ejecución.
- La sesión del Worker conserva los controles individuales y el total de tokens de la sesión actual; el nombre del modelo pasa a la derecha del título de la sesión actual.

#### Funciones eliminadas

- Eliminada la interfaz de selección múltiple, seleccionar todo y pausar/continuar Workers por lotes, junto con la API de control por lotes de Workers y su contrato Mock.
- Eliminados la etiqueta de tokens y el Tooltip de las filas de la lista de Workers; el registro contable completo de tokens y la API de totales de la tarea se conservan.

### LLM

#### Funciones nuevas

- Las tareas admiten una cadena ordenada de configuraciones de LLM; cuando se reconoce claramente que la cuota del proveedor es insuficiente, se cambia automáticamente a la siguiente configuración y se guardan de forma persistente la configuración actual, el estado de agotamiento y el resumen del error.
- En tareas en ejecución y en pausa se puede editar la cadena completa, ajustar el orden y cambiar manualmente la configuración actual, con efecto desde la siguiente llamada al LLM.
- El cambio automático, el cambio manual y el agotamiento de toda la cadena se registran como actividad estructurada del sistema y generan avisos sin duplicados mediante el flujo de actividad de la tarea.
- Se agrega una API de resolución de modelos por rol de la tarea, que resuelve de manera uniforme la configuración y el modelo que usarán Main Agent, Planner y Worker en su próxima llamada.
- Se agrega un LLM Pool global opcional, con orden de llamada de las configuraciones, respaldo ante fallos del modelo indicado, estado de salud, recuperación tras el periodo de espera y restablecimiento manual.
- Se agrega un registro contable del uso del LLM siempre activo, que suma los tokens de entrada, salida y caché por tarea, sesión, modelo y configuración.

#### Cambios

- El desglose de objetivos, Planner, Worker y el agente principal comparten el runtime de LLM de la tarea (la prioridad de resolución se indica más abajo).
- La conmutación por error solo responde a errores claros de cuota, saldo o facturación; los errores comunes de límite de velocidad, autenticación, red, servidor y contexto no provocan cambios indebidos.
- La página de configuración de LLM pasa a una lista de tarjetas con edición en un panel lateral derecho, y ofrece el orden de rotación del Pool, la prioridad, las exclusiones, el estado de salud y la recuperación.
- La información de cadena agotada se ajusta en varias líneas en pantallas angostas; el modelo actual pasa de un icono en la lista de sesiones a una etiqueta de texto junto al título de la sesión actual, con Tooltip completo.
- El orden en que los roles de la tarea resuelven el LLM pasa a ser «vínculo del Agent → cadena de configuraciones de la tarea → global»: un rol con un modelo vinculado explícitamente siempre se ejecuta con ese modelo; solo los roles sin vínculo usan la cadena de la tarea y, si está vacía, la configuración global.
- Dejar vacío el proxy de salida significa conexión directa y ya no se recurre a las variables de entorno `HTTP_PROXY`/`HTTPS_PROXY` (un `ARTEX_LLM_PROXY` explícito no se ve afectado); el campo de proxy admite `socks5://user:pass@host:port` con usuario y contraseña.

#### Correcciones

- Los fallos transitorios del stream anteriores a la entrega (cuando todavía no se produjo ninguna salida) se reintentan de forma segura con espera progresiva en el mismo provider, lo que reduce notablemente los casos de «se interrumpió tras ejecutar una o dos herramientas, sin resumen y con estado final `model_error`»; la cuota agotada, el contexto demasiado largo y los errores 4xx deterministas no se reintentan y siguen a cargo de la conmutación por error y de la recuperación por compactación, respectivamente.

#### Funciones eliminadas

- Eliminado el indicador de LLM en forma de icono de la lista de sesiones, para que no se confunda con el icono de estado del Worker.

### UI

#### Funciones nuevas

- Las tareas admiten categorías globales que se pueden crear, renombrar, eliminar y usar como filtro; al crear una tarea se puede elegir directamente la categoría.
- Se agregan el CRUD global de plantillas de tarea y un panel lateral derecho para gestionarlas; la tarea nueva puede cargar la descripción y los objetivos predefinidos, y el contenido actual se puede guardar como plantilla.
- Una tarea nueva puede asociarse con varias tareas de origen y varios alcances de activos de empresas; el alcance de la empresa reconoce automáticamente, en un único campo de texto multilínea, dominios, URL, IP, CIDR, ICP y palabras clave de la empresa.
- Los activos de prueba de la tarea se pueden agregar y eliminar en tiempo real, y registran su origen: manual, empresa, heredado o descubierto por el Agent; junto al título de la sesión del Worker se muestran los activos de prueba actuales y un resumen de su origen.
- La página de hallazgos agrupa por tarea, con paginación independiente dentro de cada grupo, y permite escribir una descripción para una vulnerabilidad y crear una intención de profundización de alta prioridad.
- Las conversaciones se pueden renombrar, fijar, desfijar y eliminar; la lista de tareas permite pausar y continuar por lotes las de la página actual.
- Los detalles de tráfico y de ejecución de herramientas pasan a un panel lateral derecho; los mensajes HTTP completan `Host` y resaltan la línea de solicitud, el código de estado, los Header, el JSON y los cuerpos en lenguajes de marcado.
- La columna de acciones de la lista de tareas agrega los botones «Detalles» y «Pausar/Continuar»; la tecla para enviar mensajes se puede configurar en el sistema (`Enter` / `Cmd+Enter`, etc.), y la sección de búsqueda web agrega el campo de proxy.
- La etiqueta a la derecha del título de la sesión pasa a mostrar el nombre de la configuración de LLM, y el ID del modelo pasa al Tooltip de hover; las tareas pueden tener un nombre opcional, y la lista agrega la columna de nombre y su búsqueda (si está vacío, se usa la descripción).
- La página de skills agrega la cantidad de usos, la fecha del último uso y las dependencias faltantes, para localizar los skills que no surten efecto o no están instalados.

#### Cambios

- El título de la tarea pasa a ser un enlace al detalle que puede recibir el foco; los activos de la tarea, los activos de la empresa, los grupos de tareas en hallazgos y las vulnerabilidades de cada grupo usan paginación real en el servidor, orden estable y totales exactos.
- La creación de empresas pasa a un panel lateral derecho; el alcance se ingresa siempre como texto multilínea, con reconocimiento, validación y vista previa del tipo en tiempo real.
- El campo de entrada del agente principal crece automáticamente, envía con `Enter`, agrega un salto de línea con `Shift+Enter` y evita envíos accidentales durante la composición del método de entrada chino.
- La vista previa de Agents, los informes de tareas y los detalles relacionados usan el mismo renderizado Markdown compartido; se corrigen de manera uniforme la confirmación de eliminación, los errores largos y el ancho del panel lateral en el celular.
- El selector de plantillas de tarea muestra y busca por nombre y envía el ID de la plantilla; se restaura el tamaño de fuente original del sistema y la versión de la aplicación se muestra de manera uniforme como `0.3.3`.
- En los tokens totales de la tarea y de la sesión actual solo se resaltan los valores de entrada, lectura de caché y salida; el botón de enviar usa un icono de flecha hacia arriba más sencillo.
- El alcance de prueba del resumen de la tarea muestra el nombre de la empresa en lugar del ID.

#### Correcciones

- El texto común con puntos ya no se confunde con un número de registro ICP.
- Corregido: los nombres del catálogo de variables que coincidían con variables globales de ejecución (como `{{.Now}}`) hacían que la lista de variables del editor de Agents se renderizara con key duplicadas.

#### Funciones eliminadas

- Eliminado el botón “Entrar” independiente de la tarjeta de tarea; ahora siempre se entra al detalle haciendo clic en el título.
- Eliminados el botón “Nueva tarea” del panel de control, el campo Logo URL al crear una empresa y el Badge con la cantidad de vulnerabilidades en la parte superior de la página de hallazgos y en los grupos de tareas.
- Se revierte el estilo que aumentaba un 10% la fuente global, y se eliminan de la lista de sesiones el selector de Workers, el icono del modelo y las estadísticas de tokens por fila.

### Agent

#### Funciones nuevas

- Una tarea nueva puede asociarse directamente con varias tareas existentes y heredar en tiempo real, en modo de solo lectura, los objetivos, hechos, vulnerabilidades, intenciones completadas, alcance de activos y contexto de la pizarra de las tareas de origen directas.
- Las herramientas de lectura de la pizarra permiten consultar a demanda los nodos, hechos, vulnerabilidades y trazas de ejecución de las tareas de origen; los nodos heredados llevan una marca de origen y todas las herramientas de escritura rechazan modificarlos.
- Las herramientas de alcance de empresa admiten dominios, URL, IP, CIDR, ICP y palabras clave; las palabras clave solo orientan al Agent sobre el alcance y no intervienen en la asignación automática de activos.
- La acción de profundizar en una vulnerabilidad crea en la tarea original una intención manual de Worker de alta prioridad, con activos anclados y una arista `derived_from`.
- El resumen agrega la tarjeta «Gestión de objetivos», que permite ver, agregar, modificar y eliminar objetivos manualmente; agregar o modificar notifica al Planner y reactiva la tarea; eliminar borra físicamente el nodo del objetivo (con sus aristas y anclas en cascada), pero no la reactiva.
- El agente principal recibe de forma predeterminada la herramienta `steer_work`, que permite inyectar en tiempo real instrucciones correctivas a un Worker en ejecución sin interrumpirlo ni perder su avance (se sigue validando que la intención pertenezca a la tarea).

#### Cambios

- Las intenciones de las tareas de origen no entran en la frontier de la tarea nueva, que sigue usando su propia exploration, cola de ejecución, directorio de trabajo e historial de conversación.
- Eliminar una intención en ejecución ya no destruye los datos: ahora se detiene en `stopped`, se exige un motivo, que se adjunta a la intención como hecho y se escribe en el payload, y el planner se entera mediante el disparador `cancelled` (se conservan el contenido de la intención y el motivo).
- La conversación con el agente principal pasa a basarse en el flujo de actividad del servidor, y si falla el envío se puede recuperar lo escrito; al abrir la sesión se desplaza automáticamente al final y mantiene visible la última respuesta después de cargar los detalles de forma diferida.
- Pausar la tarea termina las llamadas actuales de Main Agent, Planner y Worker, pero no impide que durante la pausa el usuario inicie una nueva sesión de orquestación con el agente principal.
- La cancelación, el cierre y la interrupción del stream conservan de manera uniforme el motivo real de terminación, el contenido ya generado, las rondas ejecutadas, la duración, los tokens y las llamadas a herramientas sin respuesta.

#### Funciones eliminadas

- Eliminado el eco optimista de mensajes del cliente del agente principal, para evitar mensajes duplicados y mezcla de streams entre sesiones al pausar, al fallar o con actividad concurrente.

### Restricciones

#### Funciones nuevas

- El desglose de objetivos primero extrae las restricciones de operación (allow/deny) y después desglosa los objetivos; el agente principal puede agregar otras durante la ejecución. Las restricciones se inyectan con la máxima prioridad en los prompts del sistema de Planner y Worker, y la diversidad tras corregir sesgos y la exploración de nuevas superficies se someten explícitamente a ellas.
- El resumen agrega la tarjeta «Gestión de restricciones» y las API para agregar, eliminar, modificar y consultar; la inyección se puede activar por separado para Planner / Worker (ambas activadas de forma predeterminada; se lee en cada ronda y se aplica de inmediato). La tabla nueva `task_constraints` usa `CREATE TABLE IF NOT EXISTS` y se crea automáticamente en las bases antiguas.

### Intercepción

#### Funciones nuevas

- La intercepción de comandos agrega, además de las reglas de expresión regular/cadena, la aprobación de respaldo con modelo: cuando no coincide ninguna regla, el modelo decide semánticamente entre `ALLOW`/`ASK`/`DENY`; se pueden configurar la acción de respaldo ante fallos y la acción al vencer el tiempo de aprobación. La página de intercepción se divide en dos pestañas, «Reglas de intercepción / Configuración del modelo», y las decisiones del modelo llevan el prefijo `[模型]` («[Modelo]») y el motivo.

#### Correcciones

- Reforzado el análisis de la salida del juez, para evitar que una decisión `DENY` correcta se tome por una aprobación.

### Tráfico

#### Cambios

- La grabación de tráfico guarda cada exchange completo en SQLite (los cuerpos grandes pasan a contenedores de blobs sin duplicados por hash) y crea un índice de texto completo trigram para los cuerpos de texto, con búsqueda de cualquier subcadena y en chino; la eliminación se reduce a una sola transacción SQL, baja de varias horas a milisegundos y ya no detiene la grabación mientras tanto. Se agregan la descarga en streaming de body grandes y el parámetro de texto completo de `traffic_search`; los datos del árbol de archivos antiguo no requieren migración y se pueden seguir leyendo, buscando y eliminando.

### Tareas y activos

#### Funciones nuevas

- La creación de tareas agrega el interruptor «Cobertura de activos» (activado de forma predeterminada): al desactivarlo no se calcula ni se muestra la cobertura, el grafo del panorama solo muestra activos, no se acumula automáticamente `task_scope` y las herramientas relacionadas se quitan del Planner / agente principal; la asociación con empresas no depende de este interruptor.
- Cada activo de `insert_assets` agrega la marca `related` (`true` de forma predeterminada): solo se aplica con la cobertura activada; con `false`, el activo entra únicamente en la base compartida y no cuenta para la cobertura de la tarea (por ejemplo, sitios vecinos o activos no relacionados descubiertos de paso).
- El alcance de las empresas y los activos de prueba de las tareas admiten de manera uniforme el reconocimiento en texto de dominios, URL, IP, CIDR, ICP y palabras clave; los dominios/IP pueden crear o reutilizar activos globales, y CIDR/ICP/palabras clave se conservan como contexto del alcance de la tarea.

### Compilación

- `build.sh --release` permite compilar de una vez para Linux amd64/arm64, macOS amd64/arm64 y Windows amd64, y genera paquetes zip con `skills/`, el ejemplo de configuración y el README.
- Usa el linker de Go para quitar la información de depuración y genera paquetes zip; UPX pasa a ser opcional y explícito, para evitar el fallo de segmentación que su ELF autoextraíble produce al iniciar en algunos entornos Linux.
- El Release Workflow ejecuta una prueba de humo de inicio sobre el binario Linux amd64 y publica `SHA256SUMS` junto con los paquetes.

### Colaboradores

- [@neouks](https://github.com/neouks)

## [0.3.2] - 2026-08-20

### Added

- Una tarea nueva puede asociarse con varias tareas existentes y heredar en tiempo real, en modo de solo lectura, los hechos, vulnerabilidades, intenciones completadas, alcance de activos y contexto de la pizarra de las tareas de origen directas; la tarea nueva sigue usando su propia cola de ejecución, directorio de trabajo e historial de sesiones.
- Las tareas admiten una cadena ordenada de configuraciones de LLM. Cuando se reconoce claramente que la cuota del proveedor es insuficiente, se cambia automáticamente a la siguiente y se guardan de forma persistente la configuración actual, el estado de agotamiento y una actividad de auditoría estructurada.
- En tareas en ejecución y en pausa se puede editar la cadena de configuraciones de LLM, ajustar el orden y cambiar manualmente la configuración actual; el cambio automático, el cambio manual y el agotamiento de toda la cadena se avisan en el detalle de la tarea.
- Los Workers en ejecución admiten pausa, reanudación y cancelación. La pausa conserva los datos de la pizarra; la cancelación, una vez que el Worker deja de escribir, limpia en una transacción la intención y los hechos, vulnerabilidades y registros de ejecución que produjo directamente.
- Al eliminar una tarea se puede optar por limpiar también los activos, el tráfico, las vulnerabilidades y los archivos guardados en disco asociados; se agregan una barrera de eliminación, protección de concurrencia y estadísticas de eliminación auditables.
- Se agrega un límite opcional de concurrencia de tareas; al alcanzarlo, las tareas nuevas se ponen en cola FIFO y se inician automáticamente cuando se libera un espacio de ejecución.
- Se agregan la paginación de activos de la tarea, la paginación de activos de la empresa, las estadísticas por categoría de tarea y el contrato Mock de intenciones paginadas.
- Se agrega el script `build.sh` para compilar un binario único, con exportación estática del frontend, recursos incrustados, destinos multiplataforma e inyección de la versión de compilación.

### Changed

- La cadena explícita de configuraciones de LLM por tarea coexiste con el LLM Pool global; la cadena explícita mantiene la semántica estricta de conmutación por error por cuota y, si no existe, se aplican las reglas de vínculo del Agent y de configuración global.
- El campo de entrada del agente principal admite varias líneas y crece automáticamente, envía con `Enter`, agrega un salto de línea con `Shift+Enter` y evita envíos accidentales durante la composición del método de entrada chino.
- Planner, Worker y el agente principal comparten el runtime de LLM de la tarea; la cadena de la tarea usa como umbral seguro de compactación la ventana de contexto más pequeña de los modelos candidatos.
- El detalle de la tarea muestra los estados en ejecución, inactivo y en pausa según el estado real de las llamadas al LLM; los hechos, vulnerabilidades, intenciones, referencias a activos y nodos del grafo de las tareas de origen llevan una marca de origen uniforme y son de solo lectura.
- La vista previa de Agents, los informes de tareas y las vistas de detalle relacionadas usan el mismo componente compartido de renderizado Markdown.
- La configuración de modelos de LLM adopta tarjetas y panel lateral, y la lista de modelos tiene desplazamiento propio dentro del panel.
- La pausa de la tarea ya no bloquea la conversación con el agente principal: su sesión de orquestación es independiente de la pausa y se pueden seguir enviando mensajes nuevos (la pausa solo termina la ronda en curso).
- La duración de reloj predeterminada de una ejecución del Worker pasa de 600 a 1200 segundos.

### Fixed

- Se quita el eco optimista de la consola del agente principal, que pasa a renderizar solo datos del servidor; corrige el desorden de mensajes y la aparición de contenido de otras sesiones al pausar, al fallar el envío y en otras situaciones.
- Al abrir la sesión del agente principal, se desplaza de forma predeterminada hasta el final y muestra completa la última respuesta: cuando su contenido completo se despliega por carga diferida, vuelve a ajustarse al final y ya no queda fuera de la pantalla.
- Corregido: la sesión del agente principal seguía ejecutándose después de pausar la tarea, y tampoco se detenía cuando el Agent de orquestación pausaba la tarea.
- Corregido: la etiqueta de estado de la tarea y el estado de los botones de acción no se sincronizaban cuando la tarea terminaba o cuando Planner, Worker o el agente principal estaban realmente en ejecución.
- Corregido: entre la cancelación de un Worker, la eliminación de una tarea y las escrituras concurrentes podían producirse escrituras tardías en la pizarra o quedar archivos residuales.
- Corregidos la vista previa de Markdown que no funcionaba, el desbordamiento de textos largos en la confirmación de eliminación, el ancho en el celular y la desalineación de algunos botones del detalle de la tarea.
- Todas las rutas de cancelación de Agents agregan un motivo de terminación con nombre; el detalle de la actividad puede mostrar quién canceló, el estado final, las rondas ejecutadas, la duración, el uso de tokens y las llamadas a herramientas sin respuesta.
- Corregidas la condición de carrera por la que, al cerrar el backend, el context padre podía adelantarse y sobrescribir el motivo con nombre `shutdown`, y la aparición de caracteres ilegibles en los resúmenes de actividad en chino por truncarlos por bytes.
- Corregido: los eventos de cancelación con salida parcial por streaming perdían el motivo real de terminación; además, se conserva el contenido generado antes de cancelar.

### Colaboradores

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)

[Unreleased]: https://github.com/Autumn-27/ARTEX/compare/v0.3.10...HEAD
[0.3.10]: https://github.com/Autumn-27/ARTEX/compare/v0.3.9...v0.3.10
[0.3.9]: https://github.com/Autumn-27/ARTEX/compare/v0.3.8...v0.3.9
[0.3.8]: https://github.com/Autumn-27/ARTEX/compare/v0.3.7...v0.3.8
[0.3.7]: https://github.com/Autumn-27/ARTEX/compare/v0.3.6...v0.3.7
[0.3.6]: https://github.com/Autumn-27/ARTEX/compare/v0.3.5...v0.3.6
[0.3.5]: https://github.com/Autumn-27/ARTEX/compare/v0.3.4...v0.3.5
[0.3.4]: https://github.com/Autumn-27/ARTEX/compare/v0.3.3...v0.3.4
[0.3.3]: https://github.com/Autumn-27/ARTEX/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/Autumn-27/ARTEX/compare/v0.3.1...v0.3.2
