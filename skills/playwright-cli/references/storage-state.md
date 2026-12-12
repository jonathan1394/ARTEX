# Administrar el almacenamiento

Administra las cookies, localStorage, sessionStorage y el estado de almacenamiento del navegador.

## Estado de almacenamiento

Guarda y restaura el estado completo del navegador, incluidas las cookies y el almacenamiento.

### Guardar el estado

```bash
# guarda con un nombre generado automáticamente (storage-state-{timestamp}.json)
playwright-cli state-save

# guarda con un nombre de archivo concreto
playwright-cli state-save my-auth-state.json
```

### Restaurar el estado

```bash
# carga el estado desde un archivo
playwright-cli state-load my-auth-state.json

# recarga la página para aplicar las cookies
playwright-cli open https://example.com
```

### Formato del archivo de estado

El archivo guardado contiene:

```json
{
  "cookies": [
    {
      "name": "session_id",
      "value": "abc123",
      "domain": "example.com",
      "path": "/",
      "expires": 1893456000,
      "httpOnly": true,
      "secure": true,
      "sameSite": "Lax"
    }
  ],
  "origins": [
    {
      "origin": "https://example.com",
      "localStorage": [
        { "name": "theme", "value": "dark" },
        { "name": "user_id", "value": "12345" }
      ]
    }
  ]
}
```

## Cookies

### Listar todas las cookies

```bash
playwright-cli cookie-list
```

### Filtrar cookies por dominio

```bash
playwright-cli cookie-list --domain=example.com
```

### Filtrar cookies por ruta

```bash
playwright-cli cookie-list --path=/api
```

### Obtener una cookie concreta

```bash
playwright-cli cookie-get session_id
```

### Crear una cookie

```bash
# cookie básica
playwright-cli cookie-set session abc123

# cookie con opciones
playwright-cli cookie-set session abc123 --domain=example.com --path=/ --httpOnly --secure --sameSite=Lax

# cookie con vencimiento (marca de tiempo Unix)
playwright-cli cookie-set remember_me token123 --expires=1893456000
```

### Borrar una cookie

```bash
playwright-cli cookie-delete session_id
```

### Borrar todas las cookies

```bash
playwright-cli cookie-clear
```

### Avanzado: varias cookies u opciones propias

Para casos complejos, como agregar varias cookies a la vez, usa `run-code`:

```bash
playwright-cli run-code "async page => {
  await page.context().addCookies([
    { name: 'session_id', value: 'sess_abc123', domain: 'example.com', path: '/', httpOnly: true },
    { name: 'preferences', value: JSON.stringify({ theme: 'dark' }), domain: 'example.com', path: '/' }
  ]);
}"
```

## Local Storage

### Listar todos los elementos de localStorage

```bash
playwright-cli localstorage-list
```

### Obtener un valor

```bash
playwright-cli localstorage-get token
```

### Asignar un valor

```bash
playwright-cli localstorage-set theme dark
```

### Asignar un valor JSON

```bash
playwright-cli localstorage-set user_settings '{"theme":"dark","language":"en"}'
```

### Borrar un elemento

```bash
playwright-cli localstorage-delete token
```

### Vaciar localStorage

```bash
playwright-cli localstorage-clear
```

### Avanzado: varias operaciones

Para casos complejos, como asignar varios valores a la vez, usa `run-code`:

```bash
playwright-cli run-code "async page => {
  await page.evaluate(() => {
    localStorage.setItem('token', 'jwt_abc123');
    localStorage.setItem('user_id', '12345');
    localStorage.setItem('expires_at', Date.now() + 3600000);
  });
}"
```

## Session Storage

### Listar todos los elementos de sessionStorage

```bash
playwright-cli sessionstorage-list
```

### Obtener un valor

```bash
playwright-cli sessionstorage-get form_data
```

### Asignar un valor

```bash
playwright-cli sessionstorage-set step 3
```

### Borrar un elemento

```bash
playwright-cli sessionstorage-delete step
```

### Vaciar sessionStorage

```bash
playwright-cli sessionstorage-clear
```

## IndexedDB

### Listar bases de datos

```bash
playwright-cli run-code "async page => {
  return await page.evaluate(async () => {
    const databases = await indexedDB.databases();
    return databases;
  });
}"
```

### Borrar una base de datos

```bash
playwright-cli run-code "async page => {
  await page.evaluate(() => {
    indexedDB.deleteDatabase('myDatabase');
  });
}"
```

## Patrones habituales

### Reutilizar el estado de autenticación

```bash
# paso 1: inicia sesión y guarda el estado
playwright-cli open https://app.example.com/login
playwright-cli snapshot
playwright-cli fill e1 "user@example.com"
playwright-cli fill e2 "password123"
playwright-cli click e3

# guarda el estado autenticado
playwright-cli state-save auth.json

# paso 2: más tarde, restaura el estado y sáltate el login
playwright-cli state-load auth.json
playwright-cli open https://app.example.com/dashboard
# ¡ya tienes la sesión iniciada!
```

### Guardar y restaurar de punta a punta

```bash
# prepara el estado de autenticación
playwright-cli open https://example.com
playwright-cli eval "() => { document.cookie = 'session=abc123'; localStorage.setItem('user', 'john'); }"

# guarda el estado en un archivo
playwright-cli state-save my-session.json

# ... más tarde, en una sesión nueva ...

# restaura el estado
playwright-cli state-load my-session.json
playwright-cli open https://example.com
# ¡se restauraron las cookies y el localStorage!
```

## Notas de seguridad

- Nunca subas al repositorio archivos de estado que contengan tokens de autenticación
- Agrega `*.auth-state.json` al `.gitignore`
- Borra los archivos de estado cuando termine la automatización
- Usa variables de entorno para los datos sensibles
- Por defecto, las sesiones corren en memoria, lo que es más seguro para operaciones sensibles
