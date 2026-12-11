package db

import "database/sql"

// Settings es un pequeño almacén clave-valor para la configuración global de la aplicación que la
// UI cambia en tiempo de ejecución (p. ej., traffic_capture). Las claves ausentes recurren a los
// valores predeterminados de quien llama.

// GetSetting devuelve el valor guardado, y ok=false cuando la clave no está configurada.
func (d *DB) GetSetting(key string) (value string, ok bool, err error) {
	err = d.QueryRow(`SELECT value FROM settings WHERE key=$1`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetSetting inserta o actualiza (upsert) el valor de un ajuste.
func (d *DB) SetSetting(key, value string) error {
	_, err := d.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, value)
	return err
}

// GetBool devuelve el ajuste booleano, o def cuando no está configurado o no se puede interpretar.
func (d *DB) GetBool(key string, def bool) bool {
	v, ok, err := d.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	return v == "true" || v == "1"
}

// SetBool guarda un ajuste booleano como "true"/"false".
func (d *DB) SetBool(key string, val bool) error {
	if val {
		return d.SetSetting(key, "true")
	}
	return d.SetSetting(key, "false")
}
