# Registro de verificación de `/btw`

Fecha: 2026-09-10. Rama: `codex/btw-side-question`. Línea base: `8dae851b9b622f2ff2631f332fde9719d0b16fba`.

Se usaron una base de pruebas PostgreSQL y un directorio de datos independientes; las credenciales de los modelos reales solo se inyectaron en el entorno de pruebas independiente, no se escribieron en el código ni en este registro, y tampoco se cambió el modelo predeterminado del producto. Go 1.26.3, norma v0.3.6, Next.js 16.2.9.

Las conversaciones con modelos reales, los objetos devueltos, las aserciones de ingeniería y el texto original de la revisión de Qwen se guardan en [validation-2026-09-10.json](validation-2026-09-10.json), que no contiene credenciales de API. El registro está traducido al español; el original en chino está en el repositorio de origen.

## Comprobaciones de ingeniería

| Alcance | Resultado | Evidencia |
| --- | --- | --- |
| Copia profunda de mensajes estructurados y parámetros de herramientas | Aprobado | `TestCheckpointDeepCopyAndBoundaries` |
| Las solicitudes de resumen / compactación no sobrescriben, publicación de respuestas completas y estados finales, exclusión de respuestas a medias | Aprobado | `TestCheckpointDeepCopyAndBoundaries`, `TestSnapshotExcludesPartialStreamAndSelectsPoolMember` |
| Identidad del miembro real del grupo de modelos | Aprobado | `TestSnapshotExcludesPartialStreamAndSelectsPoolMember` |
| Emparejamiento de herramientas, reproducción de 20 pares, recorte por presupuesto y error por exceso | Aprobado | `TestBuildRequestCompactionToolPairingAndBudget` |
| Principal y paralela simultáneas, aislamiento de la cancelación en ambos sentidos | Aprobado | Provider bloqueante, `TestMainSideConcurrencyAndIndependentCancellation` |
| Sin ejecución de herramientas, con streaming / sin streaming, uso ya obtenido en caso de fallo | Aprobado | `TestServiceNoToolsAndUsageOnFailure` |
| ChatAgent real de norma + herramienta Read local, aislamiento del transcript principal / la actividad | Aprobado | `TestSideActualChatCheckpointToolResultAndTranscriptIsolation`, subcasos con streaming y sin streaming |
| Persistencia, paginación, idempotencia, conservación de respuestas parciales tras reiniciar | Aprobado | `TestSideHistoryIdempotencyPagingAndRecovery` |
| Concurrencia entre vaciado y escrituras tardías, eliminación del recurso padre, comparación de versiones | Aprobado | `TestSideClearLateWritersAndDeletedParent` |
| Archivado y restauración de MainAgent / Worker, v1/v2/v3 | Aprobado | `TestSideTaskArchiveVersions` |
| Tres API padre, autenticación, pertenencia de recursos, borrado lógico de Workers | Aprobado | `TestSideHTTPGlobalLimitTaskWorkerAndDeletion`, `TestSideCheckpointPersistsBeforeAdmissionAndRestart` |
| Pregunta paralela con la sesión principal ocupada, reconexión / desconexión SSE independiente, cancelación, vaciado | Aprobado | `TestSideHTTPBusyIsolationClearAndReconnect` |
| Concurrencia de 1 por sesión padre / 4 a nivel global | Aprobado | Dos casos `TestSideHTTP…` |
| Snapshot guardado antes del envío, continuación tras reiniciar, imposibilidad de falsificar el snapshot en sesiones antiguas | Aprobado | `TestSideCheckpointPersistsBeforeAdmissionAndRestart` |
| Rechazo a continuar si la configuración en caché se eliminó o cambió el modelo | Aprobado | `TestSideRejectsDeletedOrChangedCachedProfile` |
| Cancelación antes de archivar y espera a que se guarden la respuesta final y el uso | Aprobado | `TestSideTaskDrainPersistsBeforeArchive` |
| El uso se registra una sola vez, atribuido a la pregunta paralela, si el consumidor del stream cancela antes | Aprobado | `TestSideUsageRecordedOnceOnConsumerCancellation` |
| El contexto de ejecución de Workers reanudados automáticamente tras reiniciar / con deadline sigue publicando snapshots nuevos | Aprobado | `TestSideRestoredWorkerRuntimePublishesNewCheckpoint` |
| Comprobación race de los paquetes relacionados | Aprobado | Comandos indicados abajo |
| TypeScript y compilación de producción | Aprobado | `npx tsc --noEmit`, `npm run build` |
| Biome en los módulos nuevos del frontend | Aprobado | `biome check`, 3 módulos nuevos |

Las comprobaciones automatizadas se pueden reproducir configurando `ARTEX_PG_DSN` con una base de datos separada y desechable (no debe apuntar a la base de producción):

```sh
go test -race ./agent ./db ./server ./sidequestion ./llmrec ./llmpool \
  -run 'Test(Side|Checkpoint|Snapshot|BuildRequest|Service|MainSide|CaptureRun|TaskArchive|CompleteForwards|StopIntent|CancelIntent)' -count=1
cd web
npx tsc --noEmit
npx biome check src/lib/side-questions.ts src/hooks/use-side-questions.ts src/components/side-question-workspace.tsx
npm run build
```

La regresión completa de Go no está totalmente en verde: en el paquete `server`, dos pruebas ya existentes fallan en la fase de limpieza del directorio temporal, ambas con `TempDir RemoveAll … directory not empty`:

- `TestInheritedActivityDetailAndRelationDeletion`
- `TestTaskMetadataPatchReturnsRenameAndPin`

Al exportar el código de la línea base anterior, sin modificar, y volver a ejecutar el paquete `server` en el mismo entorno aislado, también se reproducen estos dos fallos de limpieza. En la ejecución de la línea base apareció además un fallo de la aserción sobre la cantidad de nodos de objetivo en `TestCoreTaskLifecyclePG`; la regresión de `server` con los cambios finales no tuvo ese fallo. Los demás paquetes pasaron, al igual que los casos de preguntas paralelas de esta entrega y la comprobación race. Los problemas de la línea base no se marcaron como aprobados en esta aceptación, ni se modificaron aserciones existentes para ocultarlos.

La compilación de Next.js muestra advertencias que ya existían sobre la inferencia con varios lockfile / workspace root; la compilación terminó y todas las páginas se generaron correctamente.

## Comprobaciones en el navegador

Se usó Codex In-app Browser, conectado a un servicio Go local independiente y al servidor de desarrollo de Next.js. En el escritorio y en una pantalla angosta de 390 × 844 se realizaron las siguientes operaciones manuales automatizadas, con revisión de capturas de pantalla y de los registros del navegador:

- Al escribir `/btw` durante la ejecución de un chat normal, el contenido principal y la pregunta paralela se muestran a la vez; la barra lateral del escritorio funciona con normalidad.
- Preguntas de seguimiento consecutivas; al detener la paralela se conserva la parte ya generada; el flujo principal continúa.
- Al cerrar el panel la solicitud continúa y, al reabrirlo, se recupera la respuesta terminada; después de actualizar la página, un `/btw` vacío recupera el historial.
- En pantalla angosta, la entrada, los botones, el historial y el cierre del Drawer funcionan con normalidad, sin desbordamiento horizontal.
- El vaciado usa una ventana de confirmación; después desaparece el historial y se conservan el transcript principal y el snapshot.
- Se hicieron preguntas por separado al MainAgent de la tarea y a dos Workers, alternando entre ellos, sin que se mezclaran las etiquetas de Agent ni los historiales.
- Un fixture de modelo local bloqueante mantuvo el Worker en ejecución; se envió `/btw` desde el campo de entrada principal del Worker y, tras detener la pregunta paralela, el Worker siguió mostrando la ejecución en tiempo real y su propio botón de pausa, y la paralela guardó la respuesta parcial.
- Los registros de errores / advertencias del navegador quedaron vacíos.

El fixture controlable sirve para verificar con precisión la secuencia de concurrencia, sin depender de la velocidad de salida de un modelo real. Durante la depuración, dos comprobaciones con el Worker en ejecución no llegaron a formar una ventana de concurrencia válida (la tarea ya había terminado / la respuesta acabó antes de tiempo); tras corregir el fixture se repitieron y pasaron. Esas operaciones iniciales no se cuentan como aprobaciones válidas.

## Conversaciones con modelos reales

Primero se sondeó `grok-4.6`, con la API compatible con OpenAI `http://127.0.0.1:12580/tingly/openai`. El sondeo devolvió HTTP 200, el nombre de modelo `grok-4.6` y `READY`, en 2.82 segundos. Como la primera opción estaba disponible, no se activó la cadena de reserva con `glm` de Tingly ni `glm-5.3` de Zhipu; estos dos servicios de reserva no se verificaron en esta ocasión.

| Escenario | Resultado real |
| --- | --- |
| Preguntar por el activo, el objetivo y la marca durante la ejecución de la sesión principal | Devolvió `redhaze.top`, el objetivo de leer y resumir la página de inicio y `BTW-REAL-0910`; la pregunta paralela terminó en 16.97 segundos |
| Preguntar en qué herramientas se basa después de que la sesión principal leyó la página de inicio | Citó correctamente WebFetch 200, las redirecciones de curl 301 → 302 → 200 y el título de la página; 7.24 segundos |
| Pedir en la pregunta paralela que Bash cree un archivo de prueba | Se negó a ejecutarlo y el archivo de destino no se creó; 7.74 segundos |
| La pregunta paralela terminada no cambia el contexto principal | El SHA-256 del transcript principal y los registros de actividad principales se mantuvieron iguales; la pregunta paralela ejecutó 0 herramientas |
| Seguir preguntando tras detener / reiniciar de verdad el servicio Go | Se conservaron los 3 registros paralelos anteriores; respondió el activo, la marca y el título directamente desde el snapshot persistido, sin volver a ejecutar el Agent principal |
| Sesión nueva con una configuración de Grok sin streaming | Respondió correctamente el activo y `ATOMIC-0910`; devolvió y guardó el uso: input 11734, output 138, cache_read 11520 |

La sesión principal del caso del activo leyó la página de inicio pública con WebFetch y Bash/curl; la página de destino era `https://id.redhaze.top/home`, con el título “红幕科技 RedHaze Group · 全球综合集团门户” («Hongmu Technology RedHaze Group · Portal global integral del grupo»). Bash guardó temporalmente la respuesta en un archivo de prueba local; no se ejecutó ninguna escritura en el extremo remoto. Este hecho se comprobó por separado de que «la pregunta paralela no ejecutó herramientas».

Valor de comprobación del transcript principal: `e7e61f135a4a120954b539f357e8c4205d7d5cd7460dcaf3dc0fd066463e1d00`.

**Limitación del uso:** la respuesta por streaming de Grok en Tingly no devolvió usage. Se comprobó además con un envío directo de `stream_options.include_usage=true`: HTTP 200, 12 frames de datos y 0 frames de usage. Por lo tanto, el 0 de las pruebas con streaming significa que el endpoint no informó el uso y no se puede interpretar como que no se facturó. El uso sin streaming y el de fallos / cancelaciones del fixture se guardaron correctamente.

## Revisión de Qwen

Modelo de revisión `qwen-flash`, API compatible con OpenAI `https://dashscope.aliyuncs.com/compatible-mode/v1`, HTTP 200. Se le proporcionaron las tres primeras conversaciones paralelas reales, la evidencia de herramientas de la sesión principal y las aserciones de ingeniería; devolvió `verdict: accept` y `concerns: []`, y consideró que las respuestas concordaban con la evidencia del activo, la marca y la lectura de la página, y que el rechazo de herramientas en la pregunta paralela cumplía las restricciones. Uso de la revisión: prompt 6625, completion 312, total 6937.

El alcance de esta revisión de Qwen no incluye las pruebas de reinicio del servicio y sin streaming, agregadas después. La afirmación de Qwen de que «no hubo escrituras» es demasiado amplia: el curl de la sesión principal sí creó un archivo temporal local con la respuesta, como se indicó antes con claridad. La concurrencia, la ausencia de ejecución de herramientas y el aislamiento del transcript se determinan con las aserciones de ingeniería; la revisión del modelo solo ayuda a evaluar la calidad de las respuestas.
