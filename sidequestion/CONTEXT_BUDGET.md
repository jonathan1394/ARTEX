# Conversaciones paralelas largas y presupuesto de contexto

Corregido el 2026-09-11. La implementación original trataba directamente la cantidad de caracteres del JSON de la solicitud como tokens y heredaba la reserva de salida de 32K de la tarea principal; por eso, cuando había mucho HTML, JS y resultados de herramientas, rechazaba antes de tiempo preguntas paralelas normales.

## Cotejo con implementaciones de código abierto

- [Contexto paralelo de Grok CLI](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/agent/agent.ts#L739): extrae fragmentos de los textos recientes del usuario y del asistente, con un presupuesto de unos 2000 caracteres y un recorte máximo de 400 caracteres por mensaje. En esta ruta no mantiene un historial continuo de preguntas y respuestas paralelas.
- [Solicitud independiente de Grok CLI](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/utils/side-question.ts): señal de cancelación independiente; límite de salida de 2048 tokens si el modelo lo admite; no ofrece herramientas.
- [Compactación de la sesión principal de Grok CLI](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/agent/compaction.ts): estima los tokens, conserva el contenido reciente, incorpora el contenido nuevo al resumen anterior y maneja los cortes entre turnos.
- [Compactación de sesiones de OpenCode](https://github.com/anomalyco/opencode/blob/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b/packages/core/src/session/compaction.ts): estimación de la solicitud completa, reserva para salida/margen, contenido reciente más resumen acumulativo y solicitud de resumen sin herramientas; esa implementación usa de forma predeterminada un presupuesto reciente de 8000 y un límite de salida del resumen de 4096 tokens.
- [Recuperación por desbordamiento de OpenCode](https://github.com/anomalyco/opencode/blob/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b/packages/core/src/session/runner/llm.ts): solo intenta recuperarse del desbordamiento si el asistente todavía no empezó a emitir salida, y la llamada posterior a la recuperación no vuelve a entrar en la misma ruta.

ARTEX toma de ellas el presupuesto de salida independiente, el contenido reciente con resumen acumulativo y la recuperación limitada. Mantiene los mensajes estructurados y el emparejamiento de herramientas de norma v0.3.6, sin copiar la extracción de texto de Grok, y no escribe en el transcript principal de ARTEX los eventos de compactación de la sesión principal de OpenCode.

## Presupuesto y ejecución de la solicitud

- Los mensajes siguen usando la estimación de norma por bytes UTF-8 de cada bloque de contenido y el margen de 4/3; además se cuentan el prompt del sistema, el schema de las herramientas y la sobrecarga de encapsulado de los mensajes. La estimación no es un conteo exacto de tokens del modelo.
- La salida paralela tiene un máximo predeterminado de 8192 tokens y tampoco supera el límite de salida ya definido en la configuración principal. Con la variable de entorno del servicio `ARTEX_BTW_MAX_OUTPUT_TOKENS` se puede fijar un límite de 256–32768; no modifica el modelo predeterminado del producto ni los parámetros de la tarea principal.
- El presupuesto de entrada es la ventana de contexto menos el límite de salida y el margen de seguridad; si la ventana se desconoce, se usa el valor predeterminado de la plataforma, 200K. El margen de seguridad es el 5% de la ventana, con un mínimo de 128 y un máximo de 8192 tokens.
- Las preguntas y respuestas exitosas se cargan por número de orden creciente, en lotes de 20 pares como máximo. Se conserva el texto original de 20 pares como máximo, con un presupuesto de tokens de hasta 1/4 del presupuesto de entrada, sin superar 16K.
- Las preguntas y respuestas que exceden el límite se incorporan al resumen acumulativo. El resumen indica el origen histórico y la hora del contexto; las respuestas anteriores del asistente no equivalen a evidencia nueva de herramientas y, en caso de conflicto, prevalece el último snapshot principal.
- Si el contexto principal sigue siendo demasiado largo, solo se resumen los mensajes antiguos de la copia, y de los recientes se conservan 8K tokens como máximo; el punto de corte no separa una llamada a herramienta de su resultado. Un grupo individual demasiado grande pasa completo al resumen.
- La entrada del resumen se divide en bloques seguros para UTF-8 según la ventana restante real, con un límite de salida de 2048 tokens; los resúmenes vacíos, truncados, con llamadas a herramientas o que superan el presupuesto del resumen no se escriben en la caché. Cada pregunta paralela hace 12 llamadas de resumen como máximo, sujetas al mismo tiempo límite de 120 segundos; al llegar al límite falla de forma explícita, sin ciclos infinitos.
- Si el modelo devuelve por primera vez que se superó el contexto y todavía no emitió texto ni llamadas a herramientas, se recorta más y se reintenta una vez como máximo; si el tamaño estimado no baja, la recuperación se detiene de inmediato. Otros errores del modelo y las salidas parciales por streaming no activan esta recuperación.
- Todo el uso obtenido, incluido el de resúmenes, intentos fallidos y cancelaciones, se suma a la misma solicitud paralela. Si el Provider no informa el uso, solo se puede seguir registrando cero; una estimación no se puede presentar como uso real.

## Persistencia e interfaz

`side_question_sessions.memory` guarda el resumen de preguntas y respuestas antiguas, el ordinal que cubre y el resumen del contexto principal en caché según la identidad del snapshot. `side_question_requests.context_info` guarda la fase de preparación, la cantidad real de pares reproducidos, el uso de resúmenes y la estimación del presupuesto.

El resumen solo se guarda si la solicitud original sigue en ejecución y coincide la versión de limpieza; vaciar también borra la caché, y las escrituras tardías no recuperan datos ya eliminados. Un snapshot nuevo no reutiliza el resumen de uno anterior. Los campos de resumen se guardan con el archivo v3 de la tarea; al restaurar un v3 antiguo sin esos campos se completan con un objeto vacío, y v1/v2 siguen siendo compatibles.

El POST primero admite y devuelve la solicitud; la preparación y la compactación se ejecutan en segundo plano, sin retener el lock de admisión ni transacciones de la base de datos. El SSE/historial muestra las fases de preparación, organización de preguntas y respuestas, compactación de la copia y respuesta; un fallo de compactación se guarda como estado final fallido de esa solicitud paralela. El frontend conserva el error y recupera el borrador de la pregunta fallida, sin tapar el campo de entrada con una notificación flotante; el sondeo del historial ya no borra el error de envío.

## Registro de verificación

- Reproducción de 19/20/21/50 pares, conservación de conclusiones antiguas más allá de 20 pares, reutilización de la caché de resúmenes tras reiniciar: pruebas automatizadas aprobadas.
- Respuestas en chino y contexto de código muy largos, presupuesto de solicitudes por bloques, emparejamiento de herramientas, snapshot sin cambios, invalidación de la caché con un snapshot nuevo: pruebas automatizadas aprobadas.
- Resumen con fallo/cancelación/truncamiento/exceso de longitud/devolución de herramientas, concurrencia con el vaciado, límite de llamadas, una sola recuperación por desbordamiento y sin reintento de streams parciales: pruebas automatizadas aprobadas.
- Con PostgreSQL independiente: paginación, reinicio, archivado v1/v2/v3, archivado y restauración de la caché de resúmenes y de los metadatos de presupuesto, v3 antiguo sin los campos nuevos, 20 sesiones padre que comparten cuatro espacios de concurrencia: aprobado.
- Compilación del servicio Go candidato, comprobación de TypeScript del frontend, comprobación con Biome de los componentes modificados y compilación de producción de Next.js en un directorio independiente: aprobado.
- En el navegador integrado, con un fixture de UI independiente, se verificaron en 1280×720 y 390×844 la fase de organización, el aviso del alcance del resumen, la recuperación del borrador tras un fallo, la ausencia de notificaciones de error flotantes, la ausencia de desbordamiento horizontal y la consola sin errores. El fixture temporal ya se eliminó.
- Reproducción en modo de solo lectura de snapshots de Workers existentes en el equipo local: la nueva comprobación de presupuesto pasa; por ejemplo, el snapshot de 293085 caracteres del Worker #3 ya no se rechaza por error debido al conteo local de caracteres. Esta prueba no hizo llamadas a modelos externos.
- La prueba de conversación real que enviaba a Grok snapshots privados de Workers fue rechazada por la revisión de aprobación automática; no se ejecutó y no se cuenta como aprobada.
- El 2026-09-11 a las 00:37 se reinició el backend local a pedido del usuario, con la base de datos, el directorio de datos y la configuración de inicio de sesión originales. El SHA-256 del archivo en ejecución coincide con el del binario candidato; `/api/health` respondió con normalidad tanto en el backend como a través del proxy del frontend.

Comandos de verificación (solo con una base de pruebas independiente):

```sh
go test -race ./sidequestion ./db ./server -run 'TestSide|TestCheckpoint|TestSnapshot|TestBuildRequest|TestService|TestMainSide|TestTaskArchive' -count=1
go build ./cmd/artex
npx tsc --noEmit
npm run build -- --webpack
```

La compilación de producción del frontend usa una copia independiente para no sobrescribir el `.next` de la vista previa actual. El servicio candidato está en `/private/tmp/artex-btw-budget-candidate`; se copió a `/private/tmp/artex-btw-preview/artex` y se inició. El binario original quedó respaldado en el mismo directorio como `artex.before-context-budget`.
