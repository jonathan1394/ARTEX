# Grabación de video

Graba en video las sesiones de automatización del navegador para depurar, documentar o verificar. Genera WebM (códec VP8/VP9).

## Grabación básica

```bash
# primero abre el navegador
playwright-cli open

# empieza a grabar
playwright-cli video-start demo.webm

# agrega una marca de capítulo para los cambios de sección
playwright-cli video-chapter "Primeros pasos" --description="Abriendo la página de inicio" --duration=2000

# navega y haz las acciones
playwright-cli goto https://example.com
playwright-cli snapshot
playwright-cli click e1

# agrega otro capítulo
playwright-cli video-chapter "Completar el formulario" --description="Ingresando datos de prueba" --duration=2000
playwright-cli fill e2 "test input"

# detiene y guarda
playwright-cli video-stop
```

## Buenas prácticas

### 1. Usa nombres de archivo descriptivos

```bash
# incluye el contexto en el nombre del archivo
playwright-cli video-start recordings/login-flow-2024-01-15.webm
playwright-cli video-start recordings/checkout-test-run-42.webm
```

### 2. Graba guiones completos

Cuando grabes un video para el usuario o como prueba del trabajo, lo mejor es escribir un fragmento de código y ejecutarlo con run-code.
Así puedes poner pausas adecuadas entre las acciones y anotar el video. Playwright tiene API nuevas para eso.

1) Haz el escenario con el CLI y anota todos los locators y acciones. Vas a necesitar esos locators para pedir sus cajas y resaltarlas.
2) Crea un archivo con el guion del video (ver abajo). Usa pressSequentially con delay para que la escritura se vea bien, y haz pausas razonables.
3) Usa playwright-cli run-code --filename tu-guion.js

**Importante**: las superposiciones tienen `pointer-events: none`, así que no interfieren con las interacciones de la página. Puedes dejar superposiciones fijas visibles mientras haces clic, completas campos o cualquier otra acción.

```js
async page => {
  await page.screencast.start({ path: 'video.webm', size: { width: 1280, height: 800 } });
  await page.goto('https://demo.playwright.dev/todomvc');

  // Muestra una tarjeta de capítulo: desenfoca la página y muestra un diálogo.
  // Bloquea hasta que se cumple la duración y después se quita sola.
  // Úsala en los casos simples, pero siéntete libre de armar tu propia
  // superposición con await page.screencast.showOverlay().
  await page.screencast.showChapter('Agregar tareas', {
    description: 'Vamos a agregar varias tareas a la lista.',
    duration: 2000,
  });

  // Hace la acción
  await page.getByRole('textbox', { name: 'What needs to be done?' }).pressSequentially('Walk the dog', { delay: 60 });
  await page.getByRole('textbox', { name: 'What needs to be done?' }).press('Enter');
  await page.waitForTimeout(1000);

  // Muestra el capítulo siguiente
  await page.screencast.showChapter('Verificar el resultado', {
    description: 'Comprobamos que la tarea aparece en la lista.',
    duration: 2000,
  });

  // Agrega una anotación fija que se mantiene mientras haces acciones.
  // Las superposiciones tienen pointer-events: none, así que no bloquean los clics.
  const annotation = await page.screencast.showOverlay(`
    <div style="position: absolute; top: 8px; right: 8px;
      padding: 6px 12px; background: rgba(0,0,0,0.7);
      border-radius: 8px; font-size: 13px; color: white;">
      ✓ Tarea agregada
    </div>
  `);

  // Hace más acciones mientras se ve la anotación
  await page.getByRole('textbox', { name: 'What needs to be done?' }).pressSequentially('Buy groceries', { delay: 60 });
  await page.getByRole('textbox', { name: 'What needs to be done?' }).press('Enter');
  await page.waitForTimeout(1500);

  // Quita la anotación al terminar
  await annotation.dispose();

  // También puedes resaltar locators y agregar anotaciones con contexto.
  const bounds = await page.getByText('Walk the dog').boundingBox();
  await page.screencast.showOverlay(`
    <div style="position: absolute;
      top: ${bounds.y}px;
      left: ${bounds.x}px;
      width: ${bounds.width}px;
      height: ${bounds.height}px;
      border: 1px solid red;">
    </div>
    <div style="position: absolute;
      top: ${bounds.y + bounds.height + 5}px;
      left: ${bounds.x + bounds.width / 2}px;
      transform: translateX(-50%);
      padding: 6px;
      background: #808080;
      border-radius: 10px;
      font-size: 14px;
      color: white;">Mira, está justo arriba de este texto
    </div>
  `, { duration: 2000 });

  await page.screencast.stop();
}
```

Sé creativo: las superposiciones dan mucho juego.

### Resumen de la API de superposiciones

| Método | Para qué sirve |
|--------|----------|
| `page.screencast.showChapter(title, { description?, duration?, styleSheet? })` | Tarjeta de capítulo a pantalla completa con fondo desenfocado: ideal para cambios de sección |
| `page.screencast.showOverlay(html, { duration? })` | Superposición HTML propia: para globos, etiquetas y resaltados |
| `disposable.dispose()` | Quita una superposición fija agregada sin duración |
| `page.screencast.hideOverlays()` / `page.screencast.showOverlays()` | Oculta o muestra temporalmente todas las superposiciones |

## Traza o video

| Característica | Video | Traza |
|---------|-------|---------|
| Resultado | Archivo WebM | Archivo de traza (se ve en Trace Viewer) |
| Muestra | Grabación visual | Snapshots del DOM, red, consola, acciones |
| Uso | Demostraciones, documentación | Depuración, análisis |
| Tamaño | Mayor | Menor |

## Limitaciones

- La grabación hace un poco más lenta la automatización
- Las grabaciones grandes pueden ocupar mucho espacio en disco
