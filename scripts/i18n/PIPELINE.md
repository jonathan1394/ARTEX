# Flujo de i18n

Cadena de modelos: `gpt-oss-120b-medium` (principal), `gemini-3.8-flash-low` (respaldo).
Cada herramienta de traducción recurre al respaldo en cada llamada cuando el modelo principal da error, devuelve una salida vacía o agota el tiempo límite.

- `extract3.py`: extrae secuencias CJK atómicas de web/src -> strings3.jsonl
- `retry2.py`: traduce cadenas por lotes (JSON schema, reanudable) -> translations2.json
- `apply3.py`: aplica en web/src el reemplazo de secuencias completas, de la más larga a la más corta
- `translate_md.py`: traductor de un solo archivo markdown (skills, etc.)
- `translate_prompts2.py`: plantillas de prompt de agentes de la base de datos -> prompts_en.json
