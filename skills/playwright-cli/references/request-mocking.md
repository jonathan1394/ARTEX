# Simular solicitudes

Intercepta, simula, modifica y bloquea solicitudes de red.

## Comandos de rutas del CLI

```bash
# simula con un estado propio
playwright-cli route "**/*.jpg" --status=404

# simula con un cuerpo JSON
playwright-cli route "**/api/users" --body='[{"id":1,"name":"Alice"}]' --content-type=application/json

# simula con encabezados propios
playwright-cli route "**/api/data" --body='{"ok":true}' --header="X-Custom: value"

# quita encabezados de las solicitudes
playwright-cli route "**/*" --remove-header=cookie,authorization

# lista las rutas activas
playwright-cli route-list

# quita una ruta o todas
playwright-cli unroute "**/*.jpg"
playwright-cli unroute
```

## Patrones de URL

```
**/api/users           - Coincidencia exacta de la ruta
**/api/*/details       - Comodín dentro de la ruta
**/*.{png,jpg,jpeg}    - Coincide con extensiones de archivo
**/search?q=*          - Coincide con parámetros de query
```

## Simulación avanzada con run-code

Para respuestas condicionales, revisar el cuerpo de la solicitud, modificar la respuesta o agregar demoras:

### Respuesta condicional según la solicitud

```bash
playwright-cli run-code "async page => {
  await page.route('**/api/login', route => {
    const body = route.request().postDataJSON();
    if (body.username === 'admin') {
      route.fulfill({ body: JSON.stringify({ token: 'mock-token' }) });
    } else {
      route.fulfill({ status: 401, body: JSON.stringify({ error: 'Invalid' }) });
    }
  });
}"
```

### Modificar la respuesta real

```bash
playwright-cli run-code "async page => {
  await page.route('**/api/user', async route => {
    const response = await route.fetch();
    const json = await response.json();
    json.isPremium = true;
    await route.fulfill({ response, json });
  });
}"
```

### Simular fallos de red

```bash
playwright-cli run-code "async page => {
  await page.route('**/api/offline', route => route.abort('internetdisconnected'));
}"
# opciones: connectionrefused, timedout, connectionreset, internetdisconnected
```

### Respuesta con demora

```bash
playwright-cli run-code "async page => {
  await page.route('**/api/slow', async route => {
    await new Promise(r => setTimeout(r, 3000));
    route.fulfill({ body: JSON.stringify({ data: 'loaded' }) });
  });
}"
```
