# Generación de pruebas (planificar → generar → reparar)

Flujo de punta a punta para escribir y mantener pruebas de Playwright con `playwright-cli`. Cada acción de `playwright-cli` emite el código TypeScript de Playwright equivalente, y ese código generado es la materia prima de cada prueba. Las secciones de abajo se pueden usar por separado:

- **Cómo funciona la generación**: el mecanismo base del que depende todo lo demás: las acciones se convierten en TypeScript, y cómo agregar aserciones.
- **Planificar**: explorar la aplicación y producir un archivo de especificación que describa qué probar.
- **Generar**: convertir una especificación en archivos de prueba de Playwright. Actualiza la especificación si es vaga o está desactualizada.
- **Reparar**: diagnosticar las pruebas que fallan, corregir el código y conciliar la especificación con la realidad.

Planificar, generar y reparar se apoyan en el mismo mecanismo: corre `npx playwright test --debug=cli` en segundo plano y después `playwright-cli attach tw-XXXX` para manejar la página pausada de forma interactiva. Consulta [playwright-tests.md](playwright-tests.md) para el detalle de debug/attach.

---

## 0. Cómo funciona la generación

Cada acción que haces con `playwright-cli` genera el código TypeScript de Playwright correspondiente. Ese código aparece en la salida y se puede copiar directamente a tus archivos de prueba.

```bash
# inicia una sesión
playwright-cli open https://example.com/login

# toma un snapshot para ver los elementos
playwright-cli snapshot
# la salida muestra: e1 [textbox "Email"], e2 [textbox "Password"], e3 [button "Sign In"]

# completa los campos del formulario: genera el código automáticamente
playwright-cli fill e1 "user@example.com"
# Ran Playwright code:
# await page.getByRole('textbox', { name: 'Email' }).fill('user@example.com');

playwright-cli fill e2 "password123"
# Ran Playwright code:
# await page.getByRole('textbox', { name: 'Password' }).fill('password123');

playwright-cli click e3
# Ran Playwright code:
# await page.getByRole('button', { name: 'Sign In' }).click();
```

### Armar un archivo de prueba

Reúne el código generado en una prueba de Playwright:

```typescript
import { test, expect } from '@playwright/test';

test('login flow', async ({ page }) => {
  // Código generado en la sesión de playwright-cli:
  await page.goto('https://example.com/login');
  await page.getByRole('textbox', { name: 'Email' }).fill('user@example.com');
  await page.getByRole('textbox', { name: 'Password' }).fill('password123');
  await page.getByRole('button', { name: 'Sign In' }).click();

  // Agrega las aserciones
  await expect(page).toHaveURL(/.*dashboard/);
});
```

### Usa locators semánticos

El código generado usa locators por rol cuando puede, que son más resistentes:

```typescript
// Generado (bien: semántico)
await page.getByRole('button', { name: 'Submit' }).click();

// Evitar (frágil: selectores CSS)
await page.locator('#submit-btn').click();
```

### Explora antes de grabar

Toma snapshots para entender la estructura de la página antes de grabar acciones:

```bash
playwright-cli open https://example.com
playwright-cli snapshot
# revisa la estructura de elementos
playwright-cli click e5
```

### Agrega las aserciones a mano

El código generado captura las acciones, pero no las aserciones. Agrega las expectativas en tu prueba con alguno de los matchers recomendados:

- `toBeVisible()`: el elemento está dibujado y visible
- `toHaveText(text)`: el texto del elemento coincide
- `toHaveValue(value) / toBeEmpty()`: el valor del input/select coincide
- `toBeChecked() / toBeUnchecked()`: el estado de la casilla coincide
- `toMatchAriaSnapshot(snapshot)`: la página (o el locator) coincide con un snapshot parcial de accesibilidad

Usa `playwright-cli generate-locator <target>` para obtener la expresión del locator de la aserción, y los comandos snapshot/eval para capturar el valor esperado.

Al comprobar el texto, asegúrate de que el locator generado no contenga el texto del propio elemento. `getByTestId()` o `getByLabel()` suelen funcionar bien para comprobar texto. Si el locator se basa en texto, prefiere `toBeVisible()`.

El snapshot a comparar no tiene que contener toda la información: captura solo lo necesario para la aserción. Puedes usar expresiones regulares para los valores que cambian.

```bash
# obtiene un locator estable para la ref de un elemento, para usarlo en la aserción
playwright-cli --raw generate-locator e5
# getByRole('button', { name: 'Submit' })

# captura el texto esperado para toHaveText
playwright-cli --raw eval "el => el.textContent" e5

# captura el valor esperado del input para toHaveValue/toBeEmpty
playwright-cli --raw eval "el => el.value" e5

# captura el snapshot aria esperado para toMatchAriaSnapshot/toBeChecked
# (toda la página, o usa una ref para limitarlo a una zona)
playwright-cli --raw snapshot
playwright-cli --raw snapshot e5
```

```typescript
// Acción generada
await page.getByRole('button', { name: 'Submit' }).click();

// Aserciones manuales con las salidas de arriba:
await expect(page.getByRole('alert', { name: 'Success' })).toBeVisible();
await expect(page.getByTestId('main-header')).toHaveText('Welcome, user');
await expect(page.getByRole('textbox', { name: 'Email' })).toHaveValue('user@example.com');
await expect(page.getByRole('checkbox', { name: 'Enable notifications' })).toBeChecked();

// toMatchAriaSnapshot sobre toda la página: encuentra una zona que coincida
await expect(page).toMatchAriaSnapshot(`
  - heading "Welcome, user"
  - link /\\d+ new messages?/
  - button "Sign out"
`);

// toMatchAriaSnapshot limitado a una zona
await expect(page.getByRole('navigation')).toMatchAriaSnapshot(`
  - link "Home"
  - link /\\d+ new messages?/
  - link "Profile"
`);
```

---

## 1. Planificar

Objetivo: producir un archivo de especificación (p. ej., `specs/<feature>.plan.md`) que enumere los escenarios a probar. **Siempre** escribe la especificación en un archivo.

### 1.1 Requisito: espacio de trabajo

Antes que nada, comprueba que el espacio de trabajo tenga Playwright instalado:

```bash
# cualquiera de estos confirma que hay un espacio de trabajo:
test -f playwright.config.ts || test -f playwright.config.js
npx --no-install playwright --version
```

Si Playwright no está instalado, instálalo y deja que el usuario elija las opciones:

```bash
npm init playwright@latest
```

### 1.2 Requisito: prueba semilla

Una **prueba semilla** (seed) es una prueba mínima que deja la página en el estado del que parte cada escenario: navegar a la aplicación, el login si hace falta, flags de funcionalidades, etc. Los escenarios suponen un arranque limpio *después* de la semilla. `--debug=cli` pausa *dentro* de esta prueba, así que la semilla es donde empieza cada sesión de planificación y de generación.

Semilla mínima:

```ts
// tests/seed.spec.ts
import { test } from '@playwright/test';

test('seed', async ({ page }) => {
  await page.goto('https://example.com/');
});
```

Preferible: lleva la navegación a un fixture para que las pruebas de escenarios la reutilicen:

```ts
// tests/fixtures.ts
import { test as baseTest } from '@playwright/test';
export { expect } from '@playwright/test';

export const test = baseTest.extend({
  page: async ({ page }, use) => {
    await page.goto('https://example.com/');
    await use(page);
  },
});
```

```ts
// tests/seed.spec.ts
import { test } from './fixtures';

test('seed', async ({ page }) => {
  // El fixture ya navega. Este cuerpo vacío indica a los agentes dónde empezar.
});
```

Si no hay semilla, crea una que al menos navegue a la aplicación.

### 1.3 Explora la aplicación

Lanza la aplicación mediante la semilla en segundo plano y conéctate:

```bash
PLAYWRIGHT_HTML_OPEN=never npx playwright test tests/seed.spec.ts --debug=cli
# espera "Debugging Instructions" y el nombre de sesión tw-XXXX
playwright-cli attach tw-XXXX
```

Reanuda para que corra la semilla y después explora la aplicación:

```bash
playwright-cli resume                   # reanuda para que la semilla corra completa
playwright-cli snapshot                 # inventario de elementos interactivos
playwright-cli click e5                 # sigue un flujo
playwright-cli eval "location.href"     # lee la URL / el estado
playwright-cli show --annotate          # pide al usuario que señale algo
```

Haz un mapa de:

- Superficies interactivas (formularios, botones, listas, filtros, modales).
- Los recorridos principales del usuario, de punta a punta.
- Casos límite: estados vacíos, errores de validación, entradas muy largas, valores en los bordes.
- Persistencia: recarga, almacenamiento local/de sesión, fragmentos de URL.
- Navegación: qué controles cambian la URL, comportamiento de atrás/adelante.

**Importante**: no abras simplemente la URL de la aplicación con playwright-cli; pasa siempre por la prueba para capturar cualquier preparación propia que haga.
**Importante**: detén la prueba en segundo plano cuando termines de explorar.

### 1.4 Escribe el archivo de especificación

Guárdalo en `specs/<feature>.plan.md`. Usa esta estructura (deja tal cual las etiquetas `**Seed:**`, `**File:**`, `**Steps:**` y `- expect:`, que se usan en la generación):

```markdown
# Plan de pruebas de <funcionalidad>

## Descripción de la aplicación

<Un párrafo que describa qué hace la funcionalidad y por qué importa.>

## Escenarios de prueba

### 1. <Nombre del grupo>

**Seed:** `tests/seed.spec.ts`

#### 1.1. <nombre-del-escenario-en-kebab-case>

**File:** `tests/<grupo>/<nombre-del-escenario-en-kebab-case>.spec.ts`

**Steps:**
  1. <Paso concreto del usuario>
    - expect: <resultado observable>
    - expect: <otro resultado observable>
  2. <Paso siguiente>
    - expect: <resultado>

#### 1.2. <siguiente-escenario>
...

### 2. <Siguiente grupo>

**Seed:** `tests/seed.spec.ts`
...
```

Pautas:

- Cada escenario es independiente y parte del estado limpio de la semilla: nunca encadenes escenarios.
- Los nombres de escenario van en kebab-case y coinciden con el nombre del archivo de prueba (`should-add-single-todo` → `should-add-single-todo.spec.ts`).
- Cubre el camino feliz, los casos límite, la validación, los flujos negativos y la persistencia.
- Escribe los pasos a nivel de usuario («Escribe 'Buy milk' en el campo»), no a nivel de API («llama a `fill`»).
- Pon los resultados observables en viñetas `- expect:`; cada una se convierte en una aserción durante la generación.

---

## 2. Generar

Objetivo: tomar un archivo de especificación y producir archivos de prueba de Playwright. Si la especificación quedó desfasada, actualízala.

### 2.1 Entradas

- **Archivo de especificación**, p. ej., `specs/basic-operations.plan.md`.
- **Objetivo**: un solo escenario (p. ej., `1.2`), un grupo entero (`1`) o todos.
- **Archivo semilla**, que se lee de la línea `**Seed:**` del grupo del escenario.

### 2.2 Generar un escenario

Para cada escenario objetivo, en orden (nunca en paralelo: los escenarios comparten la sesión de la semilla):

```bash
PLAYWRIGHT_HTML_OPEN=never npx playwright test <seed-file> --debug=cli   # en segundo plano
playwright-cli attach tw-XXXX
# reanuda
```

**No** abras simplemente la URL de la aplicación con playwright-cli; pasa siempre por la prueba para capturar cualquier preparación propia que haga.

Recorre los `Steps:` del escenario uno por uno con `playwright-cli`, tomando la especificación como plan y la aplicación en vivo como fuente de verdad. Si un paso es vago («haz clic en el botón»: ¿cuál?), menciona un elemento que ya no existe o contradice el comportamiento real de la aplicación, usa tu criterio: actualiza la especificación para que refleje lo que la aplicación hace de verdad y sigue. Es normal editar la especificación en medio de la generación.

Cada acción imprime el TypeScript de Playwright equivalente (ver [Cómo funciona la generación](#0-cómo-funciona-la-generación)):

```bash
playwright-cli snapshot                         # busca las refs
playwright-cli fill e3 "John Doe"               # -> page.getByRole('textbox', {...}).fill(...)
playwright-cli press Enter
playwright-cli click e7
```

Por cada viñeta `- expect:`, agrega una aserción explícita. Ver [Cómo funciona la generación](#0-cómo-funciona-la-generación) para los detalles.

Reúne el código generado y escribe el archivo de prueba en la ruta que indica la especificación:

```ts
// spec: specs/basic-operations.plan.md
// seed: tests/seed.spec.ts
import { test, expect } from './fixtures';   // o '@playwright/test' si no hay archivo de fixtures

test.describe('Signing in and out', () => {
  test('should sign in', async ({ page }) => {
    // 1. Navegar a la aplicación
    // (lo hace el fixture de la semilla)

    // 2. Escribir 'John Doe' en el campo de usuario
    await page.getByRole('textbox', { name: 'username' }).fill('John Doe');

    // 3. Escribir la contraseña
    await page.getByRole('textbox', { name: 'password' }).fill('TestPassword');

    // 4. Pulsar Enter para enviar
    await page.getByRole('textbox', { name: 'password' }).press('Enter');

    await expect(page.getByRole('heading')).toContainText('Welcome, John Doe!');
  });
});
```

Reglas:

- **Una prueba por archivo.** La ruta del archivo, el nombre del describe y el de la prueba salen textuales de la especificación (sin el número de orden).
- Antes de las acciones de cada paso numerado, pon un comentario `// N. <texto del paso>`.
- Usa el nombre del grupo de la especificación, textual, en el describe (sin el número `1.`).
- Importa desde `./fixtures` si el proyecto lo tiene; si no, desde `@playwright/test`.
- **Importante**: cierra la sesión del CLI y detén la prueba en segundo plano antes de pasar al siguiente escenario.

### 2.3 Generar varios escenarios

Repite 2.2 sobre los escenarios objetivo de a uno, reiniciando la semilla entre cada uno para que cada prueba parta de una página limpia. Se puede paralelizar sin problema gracias a los nombres de sesión únicos que se generan; solo asegúrate de detener cada ejecución.

### 2.4 Correr las pruebas generadas

Después de generar, corre las pruebas nuevas una vez:

```bash
PLAYWRIGHT_HTML_OPEN=never npx playwright test tests/<group>/<scenario>.spec.ts
```

Cualquier fallo pasa a la sección 3.

---

## 3. Reparar

Objetivo: corregir las pruebas que fallan y actualizar la especificación si cambió el comportamiento previsto de la aplicación.

### 3.1 Encontrar las pruebas que fallan

```bash
PLAYWRIGHT_HTML_OPEN=never npx playwright test
```

Anota la lista de entradas `<archivo>:<línea>` que fallan y trátalas de a una. No intentes correcciones en paralelo: el estado compartido y la única sesión del CLI lo vuelven frágil.

### 3.2 Depurar un fallo

Corre la prueba que falla en modo debug y en segundo plano, y después conéctate:

```bash
PLAYWRIGHT_HTML_OPEN=never npx playwright test tests/<group>/<scenario>.spec.ts:<line> --debug=cli
# espera "Debugging Instructions" y el nombre de sesión tw-XXXX
playwright-cli attach tw-XXXX
```

La prueba está pausada al principio. Avanza paso a paso o corre hasta justo antes de la acción o aserción que falla, y diagnostica:

```bash
playwright-cli snapshot                # ¿el elemento cambió, se movió o se renombró?
playwright-cli console                 # ¿errores en la aplicación?
playwright-cli requests                # ¿solicitud fallida? ¿payload incorrecto?
playwright-cli show --annotate         # pide al usuario que señale algo
```

Causas habituales: selectores que cambiaron, un elemento envolvente nuevo, etiquetas o ARIA renombradas, tiempos (transiciones, carga asíncrona), texto de la aserción cambiado en la aplicación, datos de prueba que se filtran entre ejecuciones.

Ensaya la interacción corregida con `playwright-cli`: el código generado en la salida es lo que pegas de vuelta en la prueba.

### 3.3 Aplicar la corrección

Edita el archivo de prueba: actualiza el locator, la aserción, el orden de los pasos o las entradas para que coincidan con el comportamiento correcto. Detén la ejecución de debug en segundo plano. Vuelve a correr esa prueba para confirmar que pasa.

Nunca te saltes los hooks ni agregues esperas fijas como corrección. Nunca uses `networkidle`.

### 3.4 Conciliar con la especificación

Abre la especificación indicada en el encabezado `// spec:` del archivo de prueba y ubica el escenario que corresponde a la prueba.

- **La corrección fue puramente técnica** (locator que cambió, una aserción mejor planteada) y el comportamiento a nivel de usuario de la especificación sigue coincidiendo con la aplicación → no toques la especificación.
- **La corrección cambió pasos, entradas, orden o resultados esperados visibles para el usuario** que la especificación describe → actualiza la especificación para que refleje la realidad. Mantén estables el id del escenario y la ruta del archivo; solo cambian las líneas de pasos / expect.
- **No está claro si el cambio en la aplicación es intencional** (la especificación está desactualizada) **o una regresión** (la prueba tenía razón y la aplicación está mal) → **detente y pregúntale al usuario**. Indica:
  - el id del escenario (p. ej., `2.3`),
  - las líneas de la especificación que ya no coinciden,
  - el comportamiento observado de la aplicación (cita un fragmento del snapshot o un resultado concreto).

Solo cuando el usuario responda, actualiza la especificación (cambio intencional) o registra/marca la prueba como cubriendo un error (regresión).

### 3.5 Iterar y saber cuándo parar

- Corrige los fallos de a uno; vuelve a correr después de cada uno.
- Si después de investigar a fondo estás seguro de que la prueba está bien y la aplicación mal, *y* el usuario confirmó que es un error: marca la prueba con `test.fixme(...)` y un comentario que apunte a la decisión del usuario o al enlace del issue. Nunca la omitas en silencio.

---

## Referencias cruzadas

| Para… | Ver |
|---|---|
| Detalle de `--debug=cli` / attach | [playwright-tests.md](playwright-tests.md) |
| Simular solicitudes al explorar o generar | [request-mocking.md](request-mocking.md) |
| Administrar la sesión de navegador del CLI | [session-management.md](session-management.md) |
