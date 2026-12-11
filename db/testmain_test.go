package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain adquiere un advisory lock de PostgreSQL (7337741002) para toda la suite de
// pruebas de db. Los paquetes agent y server toman el mismo lock, así que las ejecuciones
// paralelas de `go test ./...` se serializan entre paquetes sobre la BD de desarrollo
// compartida y se evitan condiciones de carrera de limpieza entre paquetes (p. ej., que
// DELETE FROM assets WHERE id > X de un paquete borre activos creados por otro).
func TestMain(m *testing.M) {
	dsn, _, err := DSN()
	if err != nil {
		// No hay BD configurada: las pruebas que necesitan PG se omiten solas.
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	defer conn.Close()
	if _, err := conn.Exec(`SELECT pg_advisory_lock(7337741002)`); err != nil {
		os.Exit(m.Run())
	}
	defer conn.Exec(`SELECT pg_advisory_unlock(7337741002)`) //nolint:errcheck
	os.Exit(m.Run())
}
