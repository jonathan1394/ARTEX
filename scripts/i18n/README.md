# Flujo de traducción de i18n

1. **Extraer**: ejecuta `extract3.py` para extraer secuencias CJK atómicas de `web/src`.
2. **Traducir**: ejecuta `retry2.py` para traducir cadenas por lotes mediante `agy gpt-oss-120b-medium`, con `gemini-3.8-flash-low` como respaldo.
3. **Aplicar**: ejecuta `apply3.py` para reemplazar de forma atómica, de la más larga a la más corta, las cadenas localizadas en los archivos fuente.
4. **Verificar**: comprueba los cambios con el formato y el linting de Biome, las comprobaciones del compilador de TypeScript (`tsc`) y `next build`.
5. **Diccionario**: la única fuente del diccionario en tiempo de ejecución está en `scripts/i18n/locale-zh.json` (y `orch/locale-zh.json`).
