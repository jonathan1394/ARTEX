# Trazas (tracing)

Captura trazas detalladas de la ejecución para depurar y analizar. Las trazas incluyen snapshots del DOM, capturas de pantalla, actividad de red y mensajes de la consola.

## Uso básico

```bash
# empieza a grabar la traza
playwright-cli tracing-start

# haz las acciones
playwright-cli open https://example.com
playwright-cli click e1
playwright-cli fill e2 "test"

# detiene la grabación de la traza
playwright-cli tracing-stop
```

## Archivos que genera la traza

Al empezar una traza, Playwright crea un directorio `traces/` con varios archivos:

### `trace-{timestamp}.trace`

**Registro de acciones**: el archivo principal de la traza, que contiene:
- Cada acción realizada (clics, completado de campos, navegaciones)
- Snapshots del DOM antes y después de cada acción
- Capturas de pantalla de cada paso
- Información de tiempos
- Mensajes de la consola
- Ubicaciones en el código fuente

### `trace-{timestamp}.network`

**Registro de red**: toda la actividad de red:
- Todas las solicitudes y respuestas HTTP
- Encabezados y cuerpos de las solicitudes
- Encabezados y cuerpos de las respuestas
- Tiempos (DNS, conexión, TLS, TTFB, descarga)
- Tamaño de los recursos
- Solicitudes fallidas y errores

### `resources/`

**Directorio de recursos**: recursos en caché:
- Imágenes, fuentes, hojas de estilo, scripts
- Cuerpos de respuesta para reproducir
- Recursos necesarios para reconstruir el estado de la página

## Qué capturan las trazas

| Categoría | Detalle |
|----------|---------|
| **Acciones** | Clics, completado de campos, hover, teclado, navegaciones |
| **DOM** | Snapshot completo del DOM antes y después de cada acción |
| **Capturas** | Estado visual en cada paso |
| **Red** | Todas las solicitudes, respuestas, encabezados, cuerpos y tiempos |
| **Consola** | Todos los mensajes console.log, warn y error |
| **Tiempos** | Tiempo preciso de cada operación |

## Casos de uso

### Depurar acciones que fallan

```bash
playwright-cli tracing-start
playwright-cli open https://app.example.com

# este clic falla: ¿por qué?
playwright-cli click e5

playwright-cli tracing-stop
# abre la traza para ver el estado del DOM cuando se intentó el clic
```

### Analizar el rendimiento

```bash
playwright-cli tracing-start
playwright-cli open https://slow-site.com
playwright-cli tracing-stop

# mira la cascada de red para encontrar los recursos lentos
```

### Capturar evidencia

```bash
# graba un flujo de usuario completo para documentarlo
playwright-cli tracing-start

playwright-cli open https://app.example.com/checkout
playwright-cli fill e1 "4111111111111111"
playwright-cli fill e2 "12/25"
playwright-cli fill e3 "123"
playwright-cli click e4

playwright-cli tracing-stop
# la traza muestra la secuencia exacta de eventos
```

## Traza, video o captura de pantalla

| Característica | Traza | Video | Captura |
|---------|-------|-------|------------|
| **Formato** | archivo .trace | video .webm | imagen .png/.jpeg |
| **Inspección del DOM** | Sí | No | No |
| **Detalle de red** | Sí | No | No |
| **Reproducción paso a paso** | Sí | Continua | Un solo cuadro |
| **Tamaño** | Mediano | Grande | Chico |
| **Ideal para** | Depurar | Demostraciones | Capturas rápidas |

## Buenas prácticas

### 1. Empieza la traza antes del problema

```bash
# traza todo el flujo, no solo el paso que falla
playwright-cli tracing-start
playwright-cli open https://example.com
# ... todos los pasos que llevan al problema ...
playwright-cli tracing-stop
```

### 2. Borra las trazas viejas

Las trazas pueden ocupar mucho espacio en disco:

```bash
# borra las trazas de más de 7 días
find .playwright-cli/traces -mtime +7 -delete
```

## Limitaciones

- Las trazas hacen más lenta la automatización
- Las trazas grandes pueden ocupar mucho espacio en disco
- Algunos contenidos dinámicos pueden no reproducirse con exactitud
