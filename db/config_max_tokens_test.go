package db

import "testing"

// TestProfileMaxTokensRoundTrip fija las columnas del tope de salida en toda la
// superficie de lectura/escritura: ambas listas de columnas (cargas de lista y cargas con clave) deben
// incluirlas, y una actualización no debe perderlas. Una lista de columnas mal contada desplaza en silencio
// todos los destinos de Scan posteriores, así que esta es la prueba que lo detecta.
func TestProfileMaxTokensRoundTrip(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	// Cerrar mediante Cleanup, registrado PRIMERO para que se ejecute AL FINAL: las limpiezas son LIFO, y un
	// simple `defer d.Close()` se ejecutaría antes que ellas; las limpiezas que borran filas
	// correrían entonces contra un pool cerrado y dejarían filas de prueba sin avisar.
	t.Cleanup(func() { d.Close() })

	id, err := d.SaveProfile(&LLMProfile{
		Name: "t-maxtok", Format: "openai", Model: "m", APIKey: "k",
		MaxTokens: 8192, MaxTokensField: "max_completion_tokens",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })

	// Carga de una sola fila con clave (profileColsKey).
	p, err := d.ProfileByID(id)
	if err != nil || p == nil {
		t.Fatalf("ProfileByID: %v, p=%v", err, p)
	}
	if p.MaxTokens != 8192 || p.MaxTokensField != "max_completion_tokens" {
		t.Fatalf("keyed load: max_tokens=%d field=%q", p.MaxTokens, p.MaxTokensField)
	}

	// Carga de lista (profileCols: la variante con hint, una lista de columnas aparte).
	ps, err := d.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	var found *LLMProfile
	for _, x := range ps {
		if x.ID == id {
			found = x
		}
	}
	if found == nil {
		t.Fatal("profile missing from ListProfiles")
	}
	if found.MaxTokens != 8192 || found.MaxTokensField != "max_completion_tokens" {
		t.Fatalf("list load: max_tokens=%d field=%q", found.MaxTokens, found.MaxTokensField)
	}

	// Actualizar con una clave en blanco toma la rama UPDATE de "conservar la clave existente", que
	// tiene su propia lista de columnas y es la más fácil de olvidar.
	p.APIKey = ""
	p.MaxTokens = 4096
	p.MaxTokensField = ""
	if _, err := d.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	after, err := d.ProfileByID(id)
	if err != nil || after == nil {
		t.Fatalf("reload: %v", err)
	}
	if after.MaxTokens != 4096 || after.MaxTokensField != "" {
		t.Fatalf("after update: max_tokens=%d field=%q", after.MaxTokens, after.MaxTokensField)
	}
	if after.APIKey != "k" {
		t.Fatalf("blank key on update must keep the stored one, got %q", after.APIKey)
	}
}

// Un perfil guardado sin tocar los campos nuevos debe leerse como "sin tope,
// nombre de campo clásico": el comportamiento previo a la función, que también tienen las filas antiguas.
func TestProfileMaxTokensDefaults(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	// Cerrar mediante Cleanup, registrado PRIMERO para que se ejecute AL FINAL: las limpiezas son LIFO, y un
	// simple `defer d.Close()` se ejecutaría antes que ellas; las limpiezas que borran filas
	// correrían entonces contra un pool cerrado y dejarían filas de prueba sin avisar.
	t.Cleanup(func() { d.Close() })

	id, err := d.SaveProfile(&LLMProfile{Name: "t-maxtok-default", Format: "openai", Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })

	p, err := d.ProfileByID(id)
	if err != nil || p == nil {
		t.Fatalf("ProfileByID: %v", err)
	}
	if p.MaxTokens != 0 || p.MaxTokensField != "" {
		t.Fatalf("defaults: max_tokens=%d field=%q, want 0 and \"\"", p.MaxTokens, p.MaxTokensField)
	}
}
