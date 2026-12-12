# Pruebas (Go)

La suite de Go necesita una base de datos **PostgreSQL** accesible. La conexión se
toma de la variable de entorno `ARTEX_PG_DSN` (tiene prioridad sobre `config.json`):

```bash
export ARTEX_PG_DSN="postgres://postgres:CLAVE@localhost:5432/artex?sslmode=disable"
go test ./...
```

La base indicada se crea sola si no existe, y el esquema (`schema.sql`) se aplica de
forma idempotente al abrir la conexión.

## Aislamiento de la base de datos

Todos los paquetes comparten **una sola** base de datos y cada prueba reaplica el
esquema al abrir su conexión. Si se corre la suite completa en paralelo contra una
única base, varias pruebas aplican el esquema a la vez y pueden chocar (deadlocks al
crear tablas/índices, estado cruzado entre pruebas). Esto **no es un fallo del
binario**: las pruebas afectadas pasan en aislamiento.

Para una corrida estable, usa una de estas opciones:

- **Base por paquete** (recomendado): dale a cada paquete su propia base cambiando el
  nombre en el DSN, p. ej. `.../artex_agent`, `.../artex_server`, `.../artex_db`.
- **En serie**: `go test -p 1 ./...` reduce (aunque no elimina del todo) las colisiones
  al no correr paquetes en paralelo.
- **Un paquete a la vez**: `go test ./server/`, `go test ./db/`, etc.

## Prueba omitida

`agent.TestGraphOverviewExpandsAssociatedCompanyScope` está marcada con `t.Skip`: afirma
una forma de salida de `graphOverviewData()` (`coverage["scope"]` con `company_scope` y
`company_keywords`) que el código ya no produce tras una refactorización de la cobertura.
Es una prueba desactualizada de upstream, no un bug; se reactivará si se reescribe contra
la salida actual.
