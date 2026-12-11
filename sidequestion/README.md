# ARTEX `/btw`

El chat normal, el MainAgent de la tarea y los Workers propios de la tarea actual admiten preguntas paralelas independientes. Basta con escribir `/btw pregunta` en el campo de entrada principal para enviarla; un `/btw` vacío o el botón “Pregunta paralela” abren el historial. En el escritorio se usa una barra lateral de ancho ajustable, y en dispositivos móviles, un Drawer.

La respuesta paralela se genera a partir del snapshot del contexto del Agent en el momento del envío, y admite visualización por streaming, preguntas de seguimiento, detención y vaciado. Cerrar el panel, actualizar la página o cortar el SSE no cancela la solicitud al modelo. Detener solo afecta a la pregunta paralela actual; vaciar cancela la pregunta paralela y elimina su historial, pero conserva el snapshot del contexto principal.

## Límites de la implementación

Se mantienen Go, norma v0.3.7, Next.js y los componentes existentes Markdown / ResizablePanel / Drawer / AlertDialog; no se modificó el código fuente de norma ni se agregaron dependencias para las preguntas paralelas. El Planner, los Workers heredados de otras tareas y la ampliación a subtareas de tipo herramienta quedan fuera de este alcance.

```mermaid
flowchart LR
    A[QueryDeps del Agent principal] --> B[Vínculo con el Provider real]
    B --> C[Snapshot estructurado inmutable]
    B --> D[Ciclo normal de herramientas del Agent principal]
    C --> E[(Último snapshot en PostgreSQL)]
    E --> F[Snapshot + últimas preguntas y respuestas paralelas exitosas + pregunta]
    F --> G[SideQuestionService: una sola solicitud al Provider]
    G --> H[(Historial y uso paralelos independientes)]
    H --> I[SSE con la respuesta acumulada / panel de preguntas paralelas]
```

- `capture.go` solo marca las solicitudes del ciclo principal en `Options.Deps.CallModel / CallModelSync`. El decorador del Provider está dentro del modelo concreto, después de la selección en la capa exterior del grupo de enrutamiento, por lo que registra el modelo realmente elegido; las solicitudes de compactación y de resumen no sobrescriben el snapshot.
- Se publica un snapshot al iniciar la solicitud, con cada respuesta completa del modelo y en el estado final de la ejecución. Las respuestas a medio generar no se publican; las llamadas a herramientas se mantienen emparejadas mediante `MessagesForAPI` de norma, y sus resultados entran en el snapshot con la siguiente solicitud al modelo principal o con el estado final de la ejecución. Si el stream se interrumpe, se conserva el último límite válido.
- El snapshot conserva, mediante una copia profunda en JSON, los mensajes estructurados, el prompt del sistema, las definiciones de herramientas y los parámetros de generación. La inferencia del modelo no retiene el lock del snapshot ni transacciones de la base de datos.
- `SideQuestionService` llama al Provider concreto y, si hace falta, genera antes un resumen paralelo; la respuesta final solo permite recortar y reintentar una vez si es la primera vez que se supera el límite de contexto y todavía no se emitió texto ni llamadas a herramientas. No crea una agent session, no se conecta al ejecutor de herramientas, al transcript principal, al flujo de actividad ni al grafo de la tarea, y tampoco pasa por la cadena de cambio de modelos de la tarea. La respuesta conserva las definiciones de herramientas para ser compatible con el contexto estructurado existente; las solicitudes de resumen no ofrecen herramientas. Las nuevas llamadas a herramientas que se devuelvan no tienen ninguna ruta de ejecución.
- Cada sesión padre tiene una solicitud en ejecución, un solo proceso del servicio admite cuatro como máximo y el tiempo límite de cada una es de 120 segundos. Las preguntas paralelas usan un contexto de cancelación independiente ligado al ciclo de vida del servicio.
- La solicitud paralela conserva la referencia a la configuración del modelo y un resumen de identidad sin datos sensibles; las credenciales se obtienen de la configuración existente al hacer la solicitud. Si la configuración se eliminó o cambiaron campos de identidad como el modelo, el protocolo o la dirección, se exige ejecutar antes el Agent principal para actualizar el snapshot. Las pruebas no cambian el modelo predeterminado del producto.

## Persistencia y recuperación

`db/schema.sql` crea automáticamente `side_question_sessions` y `side_question_requests`. La primera guarda el recurso padre, el último snapshot, el número de ejecución, la versión y la versión de limpieza; la segunda guarda la pregunta, la respuesta acumulada, el estado, el modelo, la hora del snapshot, el uso, el número de evento y el número de paginación.

La clave de la sesión padre usa el conversation ID o task ID + exploration ID + intent ID. Los Workers no se nombran por el espacio de ejecución, que es reutilizable.

Los snapshots se escriben combinados por sesión padre y se vuelcan cada 250 ms; la base de datos compara `(run_id, version)` para evitar que una versión antigua sobrescriba otra. Antes de enviar la pregunta paralela se vuelve a guardar el snapshot elegido. Cuando se guarda bien, se libera el snapshot grande de la memoria; si falla, se conserva la versión pendiente de escritura. El contenido acumulado de la respuesta se escribe como máximo una vez cada 250 ms a medida que llegan eventos del stream, y el estado final se guarda de inmediato, con reintentos limitados ante errores de la base de datos.

Al iniciar, el servicio marca como `interrupted` las solicitudes que quedaron en `running`, conserva la respuesta parcial y el uso ya guardados y no repite las solicitudes automáticamente. El último contexto guardado con éxito se puede usar directamente en la siguiente pregunta. Si una sesión antigua no tiene snapshot, se exige ejecutar antes el Agent principal; el contexto no se reconstruye a partir de los registros de actividad de la UI.

Vaciar incrementa la versión de limpieza y elimina las solicitudes; las actualizaciones condicionales impiden que los callbacks tardíos vuelvan a escribirlas. La eliminación física del recurso padre depende de las claves foráneas en cascada; el borrado lógico de un Worker elimina los datos paralelos en la misma transacción y rechaza los snapshots tardíos posteriores. El archivado de la tarea primero impide solicitudes nuevas, espera a que se detenga el flujo principal, y cancela las preguntas paralelas y espera a que se guarden; el formato de archivo es v3 y también es compatible con v1/v2, que no incluyen las tablas paralelas.

El historial se guarda completo y se devuelven como máximo 20 elementos por página mediante un cursor por número de orden. Las solicitudes al modelo reproducen como máximo el texto original de los últimos 20 pares de pregunta y respuesta exitosos, con la cantidad limitada también por el presupuesto de tokens; los más antiguos se mantienen en un resumen acumulativo independiente. Cuando el contexto principal supera el presupuesto, solo se resume la parte antigua de la copia paralela y se conservan las llamadas a herramientas y los resultados estructurados recientes. El resumen, el progreso de la preparación y el uso quedan sujetos a los mismos límites de concurrencia, cancelación y tiempo de 120 segundos de las preguntas paralelas. Más detalles en [Presupuesto de contexto y referencias de código abierto](CONTEXT_BUDGET.md).

## Contrato HTTP

Las siguientes rutas actúan como `{parent}` y usan la autenticación y la validación de recursos existentes:

- `/api/conversations/{id}`
- `/api/tasks/{id}/chat`
- `/api/tasks/{id}/intents/{iid}`

| Solicitud | Respuesta y comportamiento |
| --- | --- |
| `GET {parent}/side-questions?before={ordinal}` | `items` ordenados de más nuevo a más antiguo, estado de ejecución independiente en `current`, metadatos en `snapshot` y `next_cursor`; un cursor 0 indica la página más reciente / que no hay página siguiente |
| `POST {parent}/side-questions` | JSON `{ "question": "…", "client_request_id": "UUID" }`; una solicitud nueva devuelve 202 y el objeto de la solicitud; con el mismo ID y la misma pregunta se devuelve el objeto existente con 200 |
| `DELETE {parent}/side-questions` | Cancela y vacía las preguntas y respuestas paralelas de la sesión padre actual |
| `GET /api/side-questions/{requestID}/events` | Eventos SSE `snapshot`; `id` es un número de orden creciente y `data` es el objeto acumulado completo de la solicitud; al vaciar se envía `cleared` |
| `POST /api/side-questions/{requestID}/cancel` | Cancelación explícita; el estado final se puede leer del historial o por SSE |

La pregunta tiene un límite de 4000 caracteres. La falta de snapshot, un cambio en la configuración del modelo, una sesión padre ocupada o un conflicto del ID de idempotencia devuelven 409; superar el límite global de concurrencia devuelve 429. Cada conexión SSE envía primero el estado acumulado, sin depender de los fragmentos de texto que el cliente haya recibido antes. El frontend combina los datos por ID de solicitud + número de orden y descarta los callbacks antiguos al cambiar de sesión padre o al vaciar.

## Verificación y referencias

Las comprobaciones automatizadas, el uso de modelos reales y las limitaciones conocidas están en [VALIDATION.md](VALIDATION.md).

La solicitud independiente toma como referencia [side-question.ts de Grok CLI (commit fijo)](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/utils/side-question.ts), y el aislamiento de la ejecución, [OpenCode (commit fijo)](https://github.com/anomalyco/opencode/tree/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b). El contexto de ARTEX usa los mensajes estructurados de norma; no se adoptó el método de concatenar texto a partir de los registros del frontend.
