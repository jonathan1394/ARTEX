package db

import "time"

// Salud de la conmutación por error de LLM: una fila por perfil que registra el estado de su
// cortacircuitos.
// La copia autoritativa vive en memoria (llmpool.Registry); esta tabla solo sirve para sobrevivir a
// un reinicio, de modo que este no borre en silencio una ventana de enfriamiento.

// LLMHealth es el estado del cortacircuitos de un perfil.
type LLMHealth struct {
	ProfileID int64      `json:"profile_id"`
	Fails     int        `json:"fails"`      // fallos consecutivos; se pone en cero al tener éxito
	Trips     int        `json:"trips"`      // total de disparos; determina los escalones de la espera progresiva
	OpenUntil *time.Time `json:"open_until"` // nil/pasado = cerrado (sano)
	LastError string     `json:"last_error"`
	LastAt    time.Time  `json:"last_at"`
}

// LoadLLMHealth devuelve los perfiles que siguen en una ventana de enfriamiento NO VENCIDA.
// Las filas vencidas se omiten a propósito: tras un reinicio, un perfil que ya terminó de enfriarse
// debe tratarse de nuevo como sano y volver a probarse en su próxima llamada, no resucitar como
// averiado.
func (d *DB) LoadLLMHealth() ([]LLMHealth, error) {
	rows, err := d.Query(`SELECT profile_id,fails,trips,open_until,COALESCE(last_error,''),last_at
FROM llm_profile_health WHERE open_until IS NOT NULL AND open_until > now()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMHealth
	for rows.Next() {
		var h LLMHealth
		if err := rows.Scan(&h.ProfileID, &h.Fails, &h.Trips, &h.OpenUntil, &h.LastError, &h.LastAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SaveLLMHealth inserta o actualiza (upsert) el estado del cortacircuitos de un perfil.
func (d *DB) SaveLLMHealth(h LLMHealth) error {
	_, err := d.Exec(`
INSERT INTO llm_profile_health(profile_id,fails,trips,open_until,last_error,last_at)
VALUES ($1,$2,$3,$4,$5,now())
ON CONFLICT (profile_id) DO UPDATE SET
  fails=EXCLUDED.fails, trips=EXCLUDED.trips, open_until=EXCLUDED.open_until,
  last_error=EXCLUDED.last_error, last_at=now()`,
		h.ProfileID, h.Fails, h.Trips, h.OpenUntil, h.LastError)
	return err
}

// ClearLLMHealth elimina el estado de un perfil («recuperar ahora» manual desde la UI).
func (d *DB) ClearLLMHealth(profileID int64) error {
	_, err := d.Exec(`DELETE FROM llm_profile_health WHERE profile_id=$1`, profileID)
	return err
}
