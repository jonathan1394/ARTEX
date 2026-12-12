# Inspeccionar atributos de elementos

Cuando el snapshot no muestra el `id`, la `class`, los atributos `data-*` u otras propiedades del DOM de un elemento, usa `eval` para consultarlos.

## Ejemplos

```bash
playwright-cli snapshot
# el snapshot muestra un botón como e7, pero no su id ni sus atributos data

# obtiene el id del elemento
playwright-cli eval "el => el.id" e7

# obtiene todas las clases CSS
playwright-cli eval "el => el.className" e7

# obtiene un atributo concreto
playwright-cli eval "el => el.getAttribute('data-testid')" e7
playwright-cli eval "el => el.getAttribute('aria-label')" e7

# obtiene una propiedad de estilo calculada
playwright-cli eval "el => getComputedStyle(el).display" e7
```
