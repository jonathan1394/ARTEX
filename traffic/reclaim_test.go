package traffic

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bulkRecord llena el índice con cuerpos en línea, que son los que realmente hacen crecer
// index.sqlite. El tipo de contenido binario los mantiene fuera del índice de texto completo para
// que la prueba siga siendo rápida; el lado FTS lo cubre TestReclaimMergesFTSTombstones.
func bulkRecord(tr *Traffic, host string, n, size int) {
	body := []byte(strings.Repeat("A", size))
	for i := 0; i < n; i++ {
		tr.record(newFlow(host, "GET", fmt.Sprintf("/blob/%d", i), nil, body,
			withRespType("application/octet-stream")))
	}
}

func TestNewIndexEnablesIncrementalVacuum(t *testing.T) {
	tr, _ := openTraffic(t)
	if !tr.incrementalVacuum {
		t.Fatal("el índice recién creado no tiene activada la recuperación incremental")
	}
	var mode int
	if err := tr.DB().QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != autoVacuumIncremental {
		t.Fatalf("auto_vacuum=%d, debería ser %d", mode, autoVacuumIncremental)
	}
}

// TestDeleteReclaimsIndexSpace es la prueba de regresión: borrar tráfico dejaba index.sqlite para
// siempre en su tamaño máximo alcanzado, porque SQLite solo encadena las páginas liberadas en su
// freelist y nada las devolvía al sistema de archivos.
func TestDeleteReclaimsIndexSpace(t *testing.T) {
	tr, _ := openTraffic(t)
	const host = "bulk.example.com"
	// 30 × 200KB queda por debajo de maxInlineBody, así que cada cuerpo termina en la propia base de
	// datos y no en el almacén de blobs: ahí es donde el crecimiento era invisible.
	bulkRecord(tr, host, 30, 200*1024)
	grown := tr.indexBytes()
	if grown < 5<<20 {
		t.Fatalf("el índice solo tiene %d bytes, la muestra no basta para verificar la recuperación", grown)
	}

	if n, err := tr.DeleteHostsExact([]string{host}); err != nil || n != 30 {
		t.Fatalf("DeleteHostsExact=(%d,%v), debería ser (30,nil)", n, err)
	}
	tr.reaping.Wait() // la recuperación se hace por bloques en segundo plano

	after := tr.indexBytes()
	if after > grown/4 {
		t.Fatalf("tras el borrado el índice sigue ocupando %d bytes (antes del borrado %d); el espacio no se devolvió al sistema de archivos", after, grown)
	}
	// Unas cuantas páginas que incremental_vacuum no pudo mover al final del archivo son un residuo
	// normal; las ~1500 que liberó el borrado deben haber desaparecido.
	var free int
	if err := tr.DB().QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if free > 64 {
		t.Fatalf("aún quedan %d páginas libres sin recuperar", free)
	}
}

// TestReclaimMergesFTSTombstones cubre la segunda mitad de la fuga: ex_fts es un índice
// contentless_delete, así que un DELETE solo escribe tombstones. Sin una fusión, el índice sigue
// creciendo con cada borrado: borrar tráfico lo hacía más grande.
func TestReclaimMergesFTSTombstones(t *testing.T) {
	tr, _ := openTraffic(t)
	if !tr.fts {
		t.Skip("el driver no tiene FTS5 activado")
	}
	// Se borra por lotes, que es lo que deja tombstones repartidos en muchos segmentos en lugar de
	// vaciar el índice de una sola vez.
	for round := 0; round < 4; round++ {
		host := fmt.Sprintf("fts%d.example.com", round)
		for i := 0; i < 20; i++ {
			tr.record(newFlow(host, "GET", fmt.Sprintf("/p/%d", i), nil,
				[]byte(strings.Repeat("secret token 中文正文 padding ", 200))))
		}
		if _, err := tr.DeleteHostsExact([]string{host}); err != nil {
			t.Fatal(err)
		}
		tr.reaping.Wait()
	}

	var exchanges, segments int
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&exchanges); err != nil {
		t.Fatal(err)
	}
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM ex_fts_data`).Scan(&segments); err != nil {
		t.Fatal(err)
	}
	if exchanges != 0 {
		t.Fatalf("quedan %d registros de tráfico", exchanges)
	}
	// Un índice contentless vacío y completamente fusionado conserva solo sus filas de estructura.
	if segments > 8 {
		t.Fatalf("el índice de texto completo conserva %d filas de datos de segmentos; los tombstones no se fusionaron ni recuperaron", segments)
	}
}

// TestReclaimOnLegacyIndexIsHarmless cubre las instalaciones creadas antes de que
// auto_vacuum=incremental fuera el valor predeterminado: ahí incremental_vacuum no hace nada y no
// avisa, así que la recuperación debe informar la situación y terminar, en lugar de quedarse
// girando o fallar. Solo una compactación completa puede convertir un archivo así.
func TestReclaimOnLegacyIndexIsHarmless(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "_index"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Primero se crean las tablas, con auto_vacuum en su valor predeterminado 0: exactamente la forma
	// que Open dejaba antes.
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "_index", "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(indexSchema); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	if tr.incrementalVacuum {
		t.Fatal("una base antigua no debería indicar que tiene activada la recuperación incremental")
	}

	const host = "legacy.example.com"
	bulkRecord(tr, host, 8, 200*1024)
	if n, err := tr.DeleteHostsExact([]string{host}); err != nil || n != 8 {
		t.Fatalf("DeleteHostsExact=(%d,%v), debería ser (8,nil)", n, err)
	}
	tr.reaping.Wait() // debe converger; no puede quedarse atascada en el presupuesto

	// El freelist sigue con contenido: esa es toda la razón por la que se necesita un punto de entrada
	// de compactación para las bases de datos ya existentes.
	var free int
	if err := tr.DB().QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if free == 0 {
		t.Fatal("la base antigua recuperó páginas libres, así que la prueba no construyó realmente una base antigua")
	}
}

// TestDeleteAllPurgesAndCompacts cubre la acción de vaciar todo de la página: no debe dejar nada
// atrás, incluidos los directorios de host que el índice ya no conoce, y debe devolver el espacio
// del índice, porque un índice vacío es el único momento en que una reescritura completa es barata.
func TestDeleteAllPurgesAndCompacts(t *testing.T) {
	tr, dir := openTraffic(t)
	bulkRecord(tr, "a.example.com", 10, 200*1024)
	bulkRecord(tr, "b.example.com", 10, 200*1024)
	// Un cuerpo de texto para que el índice de texto completo tenga contenido real, y uno volcado para
	// que exista un blob que recoger.
	tr.record(newFlow("c.example.com", "GET", "/page", nil, []byte(strings.Repeat("secret-token ", 500))))
	tr.record(newFlow("c.example.com", "GET", "/big", nil,
		[]byte(strings.Repeat("B", maxInlineBody+1024)), withRespType("application/sql")))
	// Un directorio heredado huérfano: ninguna fila del índice apunta a él, así que solo vaciar todo
	// debería llevárselo.
	orphan := filepath.Join(dir, "orphan.example.com")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	grown := tr.indexBytes()
	if grown < 5<<20 {
		t.Fatalf("el índice solo tiene %d bytes, la muestra no basta", grown)
	}

	deleted, reclaimed, err := tr.DeleteAll()
	if err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	if deleted != 22 {
		t.Fatalf("deleted=%d, debería ser 22", deleted)
	}
	tr.reaping.Wait()

	if reclaimed < grown/2 {
		t.Fatalf("solo se recuperaron %d bytes (índice antes del borrado: %d)", reclaimed, grown)
	}
	if after := tr.indexBytes(); after > grown/8 {
		t.Fatalf("tras vaciarlo, el índice sigue ocupando %d bytes (antes del borrado %d)", after, grown)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM exchanges`,
		`SELECT COUNT(*) FROM exchange_bodies`,
		`SELECT COUNT(*) FROM blob_refs`,
	} {
		var c int
		if err := tr.DB().QueryRow(q).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c != 0 {
			t.Fatalf("%s = %d, debería ser 0", q, c)
		}
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("no se limpió el directorio de host histórico huérfano: %v", err)
	}
	// El registro debe seguir funcionando con el archivo recién reescrito.
	tr.record(newFlow("d.example.com", "GET", "/after", nil, []byte("tras vaciar se puede seguir registrando")))
	if n, err := tr.Count(); err != nil || n != 1 {
		t.Fatalf("tras vaciar, Count=(%d,%v), debería ser (1,nil)", n, err)
	}
}

// TestDeleteAllConvertsLegacyIndex explica por qué la purga compacta en lugar de solo borrar:
// auto_vacuum no se puede activar después salvo mediante un VACUUM, y un índice vacío es el lugar
// más barato para pagarlo. A partir de ahí, los borrados normales recuperan espacio por sí solos.
func TestDeleteAllConvertsLegacyIndex(t *testing.T) {
	dir := t.TempDir()
	old := openLegacyIndex(t, dir)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	if tr.incrementalVacuum {
		t.Fatal("una base antigua no debería indicar que tiene activada la recuperación incremental")
	}

	bulkRecord(tr, "legacy.example.com", 10, 200*1024)
	if _, _, err := tr.DeleteAll(); err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	if !tr.incrementalVacuum {
		t.Fatal("tras vaciarla, la base antigua no se convirtió al modo de recuperación incremental")
	}

	// La base de datos convertida ya recupera espacio con un borrado de host normal.
	bulkRecord(tr, "again.example.com", 10, 200*1024)
	grown := tr.indexBytes()
	if _, err := tr.DeleteHostsExact([]string{"again.example.com"}); err != nil {
		t.Fatal(err)
	}
	tr.reaping.Wait()
	if after := tr.indexBytes(); after > grown/4 {
		t.Fatalf("tras la conversión, un borrado normal sigue sin recuperar espacio: %d bytes (antes del borrado %d)", after, grown)
	}
}
