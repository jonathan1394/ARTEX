package server

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain toma un bloqueo consultivo de PostgreSQL (7337741002) durante toda la
// suite de pruebas de server, para evitar las condiciones de carrera de los DELETE de limpieza con los
// paquetes db/agent al ejecutar `go test ./...`.
func TestMain(m *testing.M) {
	// Los motores sobreviven a algunas pruebas; sin esto, sus rondas fallidas se seguirían
	// reintentando contra una base de datos cerrada. Las pruebas sobre el reintento fijan el suyo.
	plannerRetryBase = time.Hour
	dsn, _, err := db.DSN()
	if err != nil {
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
