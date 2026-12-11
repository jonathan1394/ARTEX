package traffic

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// flowOpt ajusta el flujo sintético construido por newFlow.
type flowOpt func(*mproxy.Flow)

func withRespType(ct string) flowOpt {
	return func(f *mproxy.Flow) { f.Response.Header.Set("Content-Type", ct) }
}

// newFlow construye el flujo mínimo que necesita record(): una solicitud con URL, método y cuerpo,
// más una respuesta con estado y cuerpo.
func newFlow(host, method, path string, reqBody, respBody []byte, opts ...flowOpt) *mproxy.Flow {
	u, err := url.Parse("http://" + host + path)
	if err != nil {
		panic(err)
	}
	f := &mproxy.Flow{
		Request: &mproxy.Request{
			Method: method,
			URL:    u,
			Proto:  "HTTP/1.1",
			Header: http.Header{"Content-Type": []string{"application/json"}},
			Body:   reqBody,
		},
		Response: &mproxy.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       respBody,
		},
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

func openTraffic(t *testing.T) (*Traffic, string) {
	t.Helper()
	dir := t.TempDir()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr, dir
}

func onlyExchangeID(t *testing.T, tr *Traffic) string {
	t.Helper()
	var id string
	if err := tr.DB().QueryRow(`SELECT id FROM exchanges`).Scan(&id); err != nil {
		t.Fatalf("leer el id de exchange: %v", err)
	}
	return id
}

// TestRecordKeepsBodiesInIndex es el núcleo del cambio de almacenamiento: un intercambio registrado
// no genera ningún directorio por solicitud, y sus cuerpos se sirven desde SQLite.
func TestRecordKeepsBodiesInIndex(t *testing.T) {
	tr, dir := openTraffic(t)

	tr.record(newFlow("api.example.com", "POST", "/v1/login",
		[]byte(`{"user":"admin","password":"P@ssw0rd"}`),
		[]byte(`{"token":"abc123","note":"cuenta de prueba de la intranet"}`)))

	// El árbol que replicaba las URL ya no existe: ni directorio de host ni segmentos de ruta anidados.
	if _, err := os.Stat(filepath.Join(dir, "api.example.com")); !os.IsNotExist(err) {
		t.Fatalf("record sigue creando en disco el directorio del host (stat err=%v)", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "_") {
			t.Fatalf("apareció un directorio no interno %q en el directorio data; se sigue escribiendo el árbol de archivos", e.Name())
		}
	}

	id := onlyExchangeID(t, tr)
	req, resp, err := tr.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"POST /v1/login HTTP/1.1", "Host: api.example.com", `"password":"P@ssw0rd"`} {
		if !strings.Contains(req, want) {
			t.Fatalf("falta %q en el texto original de la solicitud, contenido real:\n%s", want, req)
		}
	}
	for _, want := range []string{"HTTP 200", `"token":"abc123"`, "cuenta de prueba de la intranet"} {
		if !strings.Contains(resp, want) {
			t.Fatalf("falta %q en el texto original de la respuesta, contenido real:\n%s", want, resp)
		}
	}
}

// TestFullTextSearchMatchesBodies cubre lo que aporta el índice trigram frente a la búsqueda
// anterior solo por URL: subcadenas arbitrarias y CJK, en los cuerpos de solicitud y respuesta.
func TestFullTextSearchMatchesBodies(t *testing.T) {
	tr, _ := openTraffic(t)
	if !tr.fts {
		t.Skip("el driver no tiene FTS5 activado")
	}
	const host = "api.example.com"
	tr.record(newFlow(host, "POST", "/v1/login",
		[]byte(`{"user":"admin","password":"P@ssw0rd"}`),
		[]byte(`{"token":"abc123","note":"内网测试账号"}`)))
	tr.record(newFlow(host, "GET", "/v1/health", nil, []byte(`{"status":"ok"}`)))

	hits := func(term string) int {
		t.Helper()
		rows, err := tr.query(host, "", term, 0, 10)
		if err != nil {
			t.Fatalf("error al buscar %q en el cuerpo: %v", term, err)
		}
		return len(rows)
	}
	if n := hits("password"); n != 1 {
		t.Fatalf("la búsqueda de password dio %d resultados, debería dar 1", n)
	}
	// Subcadena dentro de un token: el tokenizador unicode61 predeterminado no puede hacer esto.
	if n := hits("ssw0r"); n != 1 {
		t.Fatalf("la búsqueda de la subcadena ssw0r dio %d resultados, debería dar 1", n)
	}
	if n := hits("内网测试"); n != 1 {
		t.Fatalf("la búsqueda en chino dio %d resultados, debería dar 1", n)
	}
	if n := hits("nonexistent-marker"); n != 0 {
		t.Fatalf("una palabra clave sin relación dio %d resultados, debería dar 0", n)
	}

	// Los términos demasiado cortos se informan, no se tratan en silencio como «sin coincidencias».
	if _, err := tr.query(host, "", "ab", 0, 10); err == nil {
		t.Fatal("una palabra clave de dos caracteres para el cuerpo debería devolver un error claro")
	}
}

// TestLargeBodySpillsButStaysSearchable es el caso que motivó indexar desde la memoria: el cuerpo
// vive en el almacén de blobs, solo hay una vista previa en línea, y la parte posterior a la vista
// previa se sigue pudiendo encontrar.
func TestLargeBodySpillsButStaysSearchable(t *testing.T) {
	tr, dir := openTraffic(t)
	if !tr.fts {
		t.Skip("el driver no tiene FTS5 activado")
	}
	const host = "dump.example.com"
	const marker = "DB_PASSWORD=hunter2"
	// El marcador está muy por detrás de blobPreview, así que solo el índice de texto completo puede
	// encontrarlo.
	big := []byte(strings.Repeat("-- MySQL dump\n", maxInlineBody/14+2000) + marker)
	if len(big) <= maxInlineBody+blobPreview {
		t.Fatalf("los datos de prueba no son lo bastante grandes: %d bytes", len(big))
	}
	tr.record(newFlow(host, "GET", "/backup.sql", nil, big, withRespType("application/sql")))

	// Guardado en un solo nivel de buckets, con el hash como nombre.
	var hash string
	if err := tr.DB().QueryRow(`SELECT resp_blob FROM exchange_bodies`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if len(hash) != 64 {
		t.Fatalf("resp_blob=%q, debería ser un sha256 de 64 caracteres", hash)
	}
	blob := filepath.Join(dir, "_blobs", "sha256", hash[:2], hash+".bin")
	st, err := os.Stat(blob)
	if err != nil {
		t.Fatalf("el blob no se escribió en el bucket de un solo nivel %s: %v", blob, err)
	}
	if st.Size() != int64(len(big)) {
		t.Fatalf("tamaño del blob %d, debería ser %d", st.Size(), len(big))
	}

	// La referencia queda registrada, que es lo que consulta el GC.
	var refs int
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM blob_refs WHERE hash=?`, hash).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 {
		t.Fatalf("blob_refs tiene %d filas, debería tener 1", refs)
	}

	// En línea: una vista previa legible más el puntero, no el cuerpo completo.
	_, resp, err := tr.Get(onlyExchangeID(t, tr))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp, "-- MySQL dump") {
		t.Fatalf("falta la vista previa inicial en la respuesta:\n%s", clip(resp, 300))
	}
	if !strings.Contains(resp, "@blob sha256:"+hash) {
		t.Fatalf("falta el puntero al blob en la respuesta:\n%s", clip(resp, 300))
	}
	if strings.Contains(resp, marker) {
		t.Fatal("la vista previa no debería incluir contenido más allá de blobPreview")
	}
	if len(resp) > blobPreview*2 {
		t.Fatalf("el contenido en línea ocupa %d bytes, muy por encima del límite de la vista previa", len(resp))
	}

	// Se puede buscar aunque viva en disco: el índice se alimentó desde la memoria.
	rows, err := tr.query(host, "", marker, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("la palabra clave del cuerpo de gran tamaño dio %d resultados, debería dar 1", len(rows))
	}

	// Y se puede obtener por páginas.
	data, total, err := tr.BlobRange(hash, int64(len(big)-len(marker)), 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != int64(len(big)) {
		t.Fatalf("BlobRange total=%d, debería ser %d", total, len(big))
	}
	if string(data) != marker {
		t.Fatalf("BlobRange leyó %q, debería ser %q", data, marker)
	}
	if _, _, err := tr.BlobRange("../../etc/passwd", 0, 10); err == nil {
		t.Fatal("un hash inválido debería rechazarse")
	}
}

// TestBinaryBodyStaysOutOfIndex hace que el índice se gaste en cosas que vale la pena buscar: los
// contenidos binarios no aportan más que una etiqueta de tipo.
func TestBinaryBodyStaysOutOfIndex(t *testing.T) {
	tr, _ := openTraffic(t)
	if !tr.fts {
		t.Skip("el driver no tiene FTS5 activado")
	}
	const host = "cdn.example.com"
	const marker = "SECRETINIMAGE"
	png := append([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00},
		[]byte(strings.Repeat("x", maxInlineBody)+marker)...)
	tr.record(newFlow(host, "GET", "/logo.png", nil, png, withRespType("image/png")))

	rows, err := tr.query(host, "", marker, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("un cuerpo binario no debería entrar en el índice de texto completo, pero dio %d resultados", len(rows))
	}
	_, resp, err := tr.Get(onlyExchangeID(t, tr))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp, "[binary image/png") || !strings.Contains(resp, "magic=89504e47") {
		t.Fatalf("un cuerpo binario debería mostrar el tipo y los bytes mágicos, contenido real:\n%s", clip(resp, 300))
	}
}

// TestGetFallsBackToLegacyTree mantiene legibles las capturas previas a la migración: sus filas
// llevan un path y sus cuerpos siguen siendo archivos .http en disco.
func TestGetFallsBackToLegacyTree(t *testing.T) {
	tr, dir := openTraffic(t)
	const host = "old.example.com"
	const id = "1-0001"
	rel := filepath.Join(host, "GET", id)
	exDir := filepath.Join(dir, rel)
	if err := os.MkdirAll(exDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "request.http"), []byte("GET / HTTP/1.1\nHost: old.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "response.http"), []byte("HTTP 200\n\nlegacy body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, 1, host, "GET", "/", "http://"+host+"/", 200, "text/html", 0, 11, rel); err != nil {
		t.Fatal(err)
	}

	req, resp, err := tr.Get(id)
	if err != nil {
		t.Fatalf("los registros históricos deberían seguir siendo legibles: %v", err)
	}
	if !strings.Contains(req, "Host: old.example.com") {
		t.Fatalf("texto original de la solicitud histórica incorrecto: %q", req)
	}
	if !strings.Contains(resp, "legacy body") {
		t.Fatalf("texto original de la respuesta histórica incorrecto: %q", resp)
	}
}

// TestGCCollectsBlobsAndEmptyBuckets cubre las dos mitades del recolector: la consulta de
// referencias ahora proviene de blob_refs, y los buckets vacíos se eliminan en lugar de acumularse
// para siempre.
func TestGCCollectsBlobsAndEmptyBuckets(t *testing.T) {
	tr, dir := openTraffic(t)
	const host = "dump.example.com"
	big := []byte(strings.Repeat("A", maxInlineBody+1024))
	tr.record(newFlow(host, "GET", "/big.bin", nil, big, withRespType("application/sql")))

	var hash string
	if err := tr.DB().QueryRow(`SELECT resp_blob FROM exchange_bodies`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(dir, "_blobs", "sha256", hash[:2])
	if _, err := os.Stat(filepath.Join(bucket, hash+".bin")); err != nil {
		t.Fatal(err)
	}

	if n, err := tr.DeleteHostsExact([]string{host}); err != nil || n != 1 {
		t.Fatalf("DeleteHostsExact=(%d,%v), debería ser (1,nil)", n, err)
	}
	if _, err := os.Stat(filepath.Join(bucket, hash+".bin")); !os.IsNotExist(err) {
		t.Fatalf("no se recolectó el blob que perdió sus referencias: %v", err)
	}
	if _, err := os.Stat(bucket); !os.IsNotExist(err) {
		t.Fatalf("no se limpió el directorio de bucket vacío: %v", err)
	}
	// Los cuerpos y las filas de texto completo se van con el intercambio.
	for _, q := range []string{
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
	if tr.fts {
		var c int
		if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM ex_fts WHERE ex_fts MATCH ?`, ftsQuote("AAAA")).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c != 0 {
			t.Fatalf("quedan %d entradas residuales en el índice de texto completo", c)
		}
	}
}

// TestPageSearchesBodies comprueba que el cuadro de búsqueda de la interfaz también use el índice
// de texto completo, no solo las columnas de metadatos.
func TestPageSearchesBodies(t *testing.T) {
	tr, _ := openTraffic(t)
	if !tr.fts {
		t.Skip("el driver no tiene FTS5 activado")
	}
	tr.record(newFlow("api.example.com", "POST", "/v1/login", nil, []byte(`{"error":"invalid credentials"}`)))
	tr.record(newFlow("api.example.com", "GET", "/v1/health", nil, []byte(`{"status":"ok"}`)))

	rows, total, err := tr.Page(PageQuery{Query: "invalid credentials", RespMin: -1, RespMax: -1}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("palabra clave del cuerpo: total=%d rows=%d, debería ser 1/1", total, len(rows))
	}
	// La coincidencia por metadatos sigue funcionando junto con ella.
	if _, total, err := tr.Page(PageQuery{Query: "health", RespMin: -1, RespMax: -1}, 0, 100); err != nil || total != 1 {
		t.Fatalf("palabra clave de la URL: total=%d err=%v, debería ser 1", total, err)
	}
}

// TestPageFiltersAndSort cubre lo agregado en el issue #177: filtrado por clase de estado o estado
// exacto, límites de tamaño de la respuesta, filtrado por ruta (url_template) y ordenación del
// lado del servidor por resp_len.
func TestPageFiltersAndSort(t *testing.T) {
	tr, _ := openTraffic(t)
	status := func(code int) flowOpt { return func(f *mproxy.Flow) { f.Response.StatusCode = code } }
	// Tres intercambios con códigos de estado y tamaños de respuesta distintos.
	tr.record(newFlow("api.example.com", "GET", "/api/users", nil, make([]byte, 10), status(200)))
	tr.record(newFlow("api.example.com", "GET", "/api/admin", nil, make([]byte, 100), status(404)))
	tr.record(newFlow("api.example.com", "GET", "/api/users/1", nil, make([]byte, 50), status(500)))

	// Rango de la clase de estado.
	if rows, _, err := tr.Page(PageQuery{Status: "4xx", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 404 {
		t.Fatalf("status=4xx debería encontrar 1 registro 404, se obtuvieron %d err=%v", len(rows), err)
	}
	// Estado exacto.
	if rows, _, err := tr.Page(PageQuery{Status: "500", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 500 {
		t.Fatalf("status=500 debería encontrar 1 registro, se obtuvieron %d err=%v", len(rows), err)
	}
	// Límite inferior del tamaño de la respuesta (>=60 conserva solo la fila de 100 bytes).
	if rows, _, err := tr.Page(PageQuery{RespMin: 60, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].RespLen != 100 {
		t.Fatalf("resp_min=60 debería encontrar 1 registro de 100B, se obtuvieron %d err=%v", len(rows), err)
	}
	// El filtro por ruta (url_template) restringe al intercambio de /api/admin.
	if rows, _, err := tr.Page(PageQuery{Path: "/api/admin", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 404 {
		t.Fatalf("path=/api/admin debería encontrar 1 registro, se obtuvieron %d err=%v", len(rows), err)
	}
	// Ordena por longitud de la respuesta, primero ascendente y luego descendente.
	asc, _, err := tr.Page(PageQuery{RespMin: -1, RespMax: -1, Sort: "resp_len", Order: "asc"}, 0, 100)
	if err != nil || len(asc) != 3 {
		t.Fatalf("resp_len asc debería devolver 3 registros, se obtuvieron %d err=%v", len(asc), err)
	}
	if asc[0].RespLen != 10 || asc[1].RespLen != 50 || asc[2].RespLen != 100 {
		t.Fatalf("orden incorrecto de resp_len asc: %d,%d,%d", asc[0].RespLen, asc[1].RespLen, asc[2].RespLen)
	}
	desc, _, err := tr.Page(PageQuery{RespMin: -1, RespMax: -1, Sort: "resp_len", Order: "desc"}, 0, 100)
	if err != nil || len(desc) != 3 || desc[0].RespLen != 100 || desc[2].RespLen != 10 {
		t.Fatalf("orden incorrecto de resp_len desc err=%v", err)
	}
}

func TestQueryHostPortAndURLForms(t *testing.T) {
	tr, _ := openTraffic(t)
	tr.record(newFlow("api.example.com:8082", "GET", "/admin", nil, []byte("8082")))
	tr.record(newFlow("api.example.com:8088", "GET", "/admin", nil, []byte("8088")))
	tr.record(newFlow("[2001:db8::1]:8443", "GET", "/admin", nil, []byte("8443")))

	for _, tc := range []struct {
		name string
		host string
		want int
	}{
		{name: "bare host", host: "api.example.com", want: 2},
		{name: "host and port", host: "api.example.com:8082", want: 1},
		{name: "full URL", host: "http://api.example.com:8088/admin", want: 1},
		{name: "IPv6 host and port", host: "[2001:db8::1]:8443", want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := tr.query(tc.host, "", "", 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != tc.want {
				t.Fatalf("query(%q) returned %d rows, want %d", tc.host, len(rows), tc.want)
			}
		})
	}
}

func TestNormalizeSearchHost(t *testing.T) {
	for _, tc := range []struct {
		raw, host, port string
	}{
		{raw: "API.Example.com", host: "api.example.com"},
		{raw: "api.example.com:8088", host: "api.example.com", port: "8088"},
		{raw: "https://[2001:db8::1]:8443/path", host: "2001:db8::1", port: "8443"},
		{raw: "[2001:db8::1]", host: "2001:db8::1"},
	} {
		host, port, err := normalizeSearchHost(tc.raw)
		if err != nil {
			t.Fatalf("normalizeSearchHost(%q): %v", tc.raw, err)
		}
		if host != tc.host || port != tc.port {
			t.Fatalf("normalizeSearchHost(%q)=(%q,%q), want (%q,%q)", tc.raw, host, port, tc.host, tc.port)
		}
	}
}

// TestTruncateUTF8 protege el corte de la vista previa: nunca partir una runa multibyte.
func TestTruncateUTF8(t *testing.T) {
	s := "内网测试账号"
	for n := 0; n <= len(s); n++ {
		got := truncateUTF8([]byte(s), n)
		if !strings.HasPrefix(s, got) {
			t.Fatalf("n=%d el resultado del corte %q no es prefijo de la cadena original", n, got)
		}
		if len(got) > n {
			t.Fatalf("n=%d tras el corte quedan %d bytes, supera el límite", n, len(got))
		}
	}
	if got := truncateUTF8([]byte("abc"), 10); got != "abc" {
		t.Fatalf("si es más corta que el límite debería devolverse tal cual, se obtuvo %q", got)
	}
}

// TestIsBinaryBody documenta la clasificación: los tipos binarios declarados y la comprobación de
// NUL como última defensa para todo lo mal etiquetado.
func TestIsBinaryBody(t *testing.T) {
	cases := []struct {
		ct   string
		body string
		want bool
	}{
		{"application/json", `{"a":1}`, false},
		{"text/html; charset=utf-8", "<html>", false},
		{"application/sql", "-- dump", false},
		{"", "plain text", false},
		{"image/png", "whatever", true},
		{"application/zip", "PK", true},
		{"APPLICATION/PDF", "%PDF", true},
		{"text/plain", "has\x00nul", true},
	}
	for _, c := range cases {
		if got := isBinaryBody(c.ct, []byte(c.body)); got != c.want {
			t.Errorf("isBinaryBody(%q, %q)=%v, debería ser %v", c.ct, c.body, got, c.want)
		}
	}
}

// TestRecordConcurrent ejercita la ruta de escritura con contención: los id siguen siendo únicos y
// cada intercambio llega a las tres tablas.
func TestRecordConcurrent(t *testing.T) {
	tr, _ := openTraffic(t)
	const n = 50
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			tr.record(newFlow("api.example.com", "GET", fmt.Sprintf("/item/%d", i),
				nil, fmt.Appendf(nil, `{"id":%d}`, i)))
		})
	}
	wg.Wait()
	var exchanges, bodies int
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&exchanges); err != nil {
		t.Fatal(err)
	}
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM exchange_bodies`).Scan(&bodies); err != nil {
		t.Fatal(err)
	}
	if exchanges != n || bodies != n {
		t.Fatalf("tras la escritura concurrente exchanges=%d bodies=%d, cada uno debería ser %d", exchanges, bodies, n)
	}
}
