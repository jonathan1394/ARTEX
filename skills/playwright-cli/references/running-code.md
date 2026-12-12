# Ejecutar código propio de Playwright

Usa `run-code` para ejecutar cualquier código de Playwright en escenarios avanzados que los comandos del CLI no cubren.

## Sintaxis

```bash
playwright-cli run-code "async page => {
  // tu código de Playwright aquí
  // usa page.context() para operar sobre el contexto del navegador
}"
```

También puedes cargar la función desde un archivo:

```bash
playwright-cli run-code --filename=./my-script.js
```


El código tiene que ser una sola expresión de función; se envuelve en `(...)` y se evalúa.
No se admite la sintaxis import/export/require.

## Geolocalización

```bash
# concede el permiso de geolocalización y fija la ubicación
playwright-cli run-code "async page => {
  await page.context().grantPermissions(['geolocation']);
  await page.context().setGeolocation({ latitude: 37.7749, longitude: -122.4194 });
}"

# fija la ubicación en Londres
playwright-cli run-code "async page => {
  await page.context().grantPermissions(['geolocation']);
  await page.context().setGeolocation({ latitude: 51.5074, longitude: -0.1278 });
}"

# quita la geolocalización simulada
playwright-cli run-code "async page => {
  await page.context().clearPermissions();
}"
```

## Permisos

```bash
# concede varios permisos
playwright-cli run-code "async page => {
  await page.context().grantPermissions([
    'geolocation',
    'notifications',
    'camera',
    'microphone'
  ]);
}"

# concede permisos para un origen concreto
playwright-cli run-code "async page => {
  await page.context().grantPermissions(['clipboard-read'], {
    origin: 'https://example.com'
  });
}"
```

## Emulación de medios

```bash
# emula el esquema de color oscuro
playwright-cli run-code "async page => {
  await page.emulateMedia({ colorScheme: 'dark' });
}"

# emula el esquema de color claro
playwright-cli run-code "async page => {
  await page.emulateMedia({ colorScheme: 'light' });
}"

# emula movimiento reducido
playwright-cli run-code "async page => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
}"

# emula el medio de impresión
playwright-cli run-code "async page => {
  await page.emulateMedia({ media: 'print' });
}"
```

## Estrategias de espera

```bash
# espera a que la red quede inactiva
playwright-cli run-code "async page => {
  await page.waitForLoadState('networkidle');
}"

# espera un elemento concreto
playwright-cli run-code "async page => {
  await page.locator('.loading').waitFor({ state: 'hidden' });
}"

# espera a que una función devuelva true
playwright-cli run-code "async page => {
  await page.waitForFunction(() => window.appReady === true);
}"

# espera con tiempo límite
playwright-cli run-code "async page => {
  await page.locator('.result').waitFor({ timeout: 10000 });
}"
```

## Frames e iframes

```bash
# trabaja con un iframe
playwright-cli run-code "async page => {
  const frame = page.locator('iframe#my-iframe').contentFrame();
  await frame.locator('button').click();
}"

# obtiene todos los frames
playwright-cli run-code "async page => {
  const frames = page.frames();
  return frames.map(f => f.url());
}"
```

## Descarga de archivos

```bash
# maneja la descarga de un archivo
playwright-cli run-code "async page => {
  const downloadPromise = page.waitForEvent('download');
  await page.getByRole('link', { name: 'Download' }).click();
  const download = await downloadPromise;
  await download.saveAs('./downloaded-file.pdf');
  return download.suggestedFilename();
}"
```

## Portapapeles

```bash
# lee el portapapeles (requiere permiso)
playwright-cli run-code "async page => {
  await page.context().grantPermissions(['clipboard-read']);
  return await page.evaluate(() => navigator.clipboard.readText());
}"

# escribe en el portapapeles
playwright-cli run-code "async page => {
  await page.evaluate(text => navigator.clipboard.writeText(text), 'Hello clipboard!');
}"
```

## Información de la página

```bash
# obtiene el título de la página
playwright-cli run-code "async page => {
  return await page.title();
}"

# obtiene la URL actual
playwright-cli run-code "async page => {
  return page.url();
}"

# obtiene el contenido de la página
playwright-cli run-code "async page => {
  return await page.content();
}"

# obtiene el tamaño del viewport
playwright-cli run-code "async page => {
  return page.viewportSize();
}"
```

## Ejecución de JavaScript

```bash
# ejecuta JavaScript y devuelve el resultado
playwright-cli run-code "async page => {
  return await page.evaluate(() => {
    return {
      userAgent: navigator.userAgent,
      language: navigator.language,
      cookiesEnabled: navigator.cookieEnabled
    };
  });
}"

# pasa argumentos a evaluate
playwright-cli run-code "async page => {
  const multiplier = 5;
  return await page.evaluate(m => document.querySelectorAll('li').length * m, multiplier);
}"
```

## Manejo de errores

```bash
# try-catch dentro de run-code
playwright-cli run-code "async page => {
  try {
    await page.getByRole('button', { name: 'Submit' }).click({ timeout: 1000 });
    return 'clicked';
  } catch (e) {
    return 'element not found';
  }
}"
```

## Flujos complejos

```bash
# inicia sesión y guarda el estado
playwright-cli run-code "async page => {
  await page.goto('https://example.com/login');
  await page.getByRole('textbox', { name: 'Email' }).fill('user@example.com');
  await page.getByRole('textbox', { name: 'Password' }).fill('secret');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL('**/dashboard');
  await page.context().storageState({ path: 'auth.json' });
  return 'Login successful';
}"

# extrae datos de varias páginas
playwright-cli run-code "async page => {
  const results = [];
  for (let i = 1; i <= 3; i++) {
    await page.goto(\`https://example.com/page/\${i}\`);
    const items = await page.locator('.item').allTextContents();
    results.push(...items);
  }
  return results;
}"
```
