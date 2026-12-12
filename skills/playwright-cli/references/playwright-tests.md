# Correr pruebas de Playwright

Para correr pruebas de Playwright, usa el comando `npx playwright test` o un script del gestor de paquetes. Para que no se abra el informe HTML interactivo, define la variable de entorno `PLAYWRIGHT_HTML_OPEN=never`.

```bash
# corre todas las pruebas
PLAYWRIGHT_HTML_OPEN=never npx playwright test

# corre todas las pruebas con un script de npm propio
PLAYWRIGHT_HTML_OPEN=never npm run special-test-command
```

# Depurar pruebas de Playwright

Para depurar una prueba de Playwright que falla, córrela con la opción `--debug=cli`. El comando pausa la prueba al principio e imprime las instrucciones de depuración.

**IMPORTANTE**: corre el comando en segundo plano y revisa la salida hasta que aparezca "Debugging Instructions". Asegúrate de detener el comando cuando termines.

Cuando se impriman las instrucciones con un nombre de sesión, usa `playwright-cli` para conectarte a esa sesión y explorar la página.

```bash
# corre la prueba
PLAYWRIGHT_HTML_OPEN=never npx playwright test --debug=cli
# ...
# ... instrucciones de depuración para la sesión "tw-abcdef" ...
# ...

# se conecta a la prueba
playwright-cli attach tw-abcdef
```

Deja la prueba corriendo en segundo plano mientras exploras y buscas la solución.
La prueba está pausada al principio, así que avanza paso a paso o pausa en el lugar
donde es más probable que esté el problema.

Cada acción que haces con `playwright-cli` genera el código TypeScript de Playwright correspondiente.
Ese código aparece en la salida y se puede copiar directamente a la prueba. Casi siempre hay que actualizar un locator o una expectativa, pero también puede ser un error de la aplicación. Usa tu criterio.

Después de corregir la prueba, detén la ejecución en segundo plano. Vuelve a correrla para comprobar que pasa.
