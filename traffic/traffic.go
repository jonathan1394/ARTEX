// Package traffic implementa el subsistema de registro de solicitudes (docs §10): un proxy
// go-mitmproxy integrado cuyo addon escribe cada intercambio HTTP con el objetivo en un árbol
// de archivos navegable por personas, con un índice SQLite complementario para consultas
// paginadas. Captura completa, en texto plano (sin ocultar datos), solo HTTP del objetivo.
package traffic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
	_ "modernc.org/sqlite"
)

const indexSchema = `
CREATE TABLE IF NOT EXISTS exchanges (
  id           TEXT PRIMARY KEY,
  ts           INTEGER,
  host         TEXT,
  method       TEXT,
  url_template TEXT,
  url          TEXT,
  status       INTEGER,
  content_type TEXT,
  req_len      INTEGER,
  resp_len     INTEGER,
  path         TEXT
);
CREATE INDEX IF NOT EXISTS idx_ex_host ON exchanges(host);
CREATE INDEX IF NOT EXISTS idx_ex_tmpl ON exchanges(host, url_template);
CREATE INDEX IF NOT EXISTS idx_ex_ts   ON exchanges(ts);
CREATE INDEX IF NOT EXISTS idx_ex_status ON exchanges(status);
CREATE INDEX IF NOT EXISTS idx_ex_resp   ON exchanges(resp_len);

CREATE TABLE IF NOT EXISTS exchange_bodies (
  id        TEXT PRIMARY KEY,
  req_head  TEXT NOT NULL DEFAULT '',
  req_body  BLOB,
  req_blob  TEXT,
  resp_head TEXT NOT NULL DEFAULT '',
  resp_body BLOB,
  resp_blob TEXT
);

CREATE TABLE IF NOT EXISTS blob_refs (
  hash        TEXT NOT NULL,
  exchange_id TEXT NOT NULL,
  PRIMARY KEY (hash, exchange_id)
);
CREATE INDEX IF NOT EXISTS idx_blob_refs_ex ON blob_refs(exchange_id);
`

// ftsSchema se aplica por separado de indexSchema: una compilación del driver sin FTS5 debe
// degradarse a «sin búsqueda de texto completo» en lugar de tumbar todo el registrador.
// Se requiere trigram (no el unicode61 predeterminado) por dos razones de las que depende este
// subsistema: encuentra subcadenas arbitrarias («ssw0r» encuentra «P@ssw0rd») y maneja CJK,
// que unicode61 no tokeniza. Contentless (content=”) conserva solo el índice, ya que el
// texto en sí vive en exchange_bodies; contentless_delete permite borrar filas sin tener que
// volver a introducir el texto original.
const ftsSchema = `CREATE VIRTUAL TABLE IF NOT EXISTS ex_fts USING fts5(
  content, tokenize='trigram', content='', contentless_delete=1
);`

const (
	// maxInlineBody es el límite entre un cuerpo guardado en línea (columna de SQLite) y uno
	// volcado al almacén de blobs direccionado por contenido.
	maxInlineBody = 256 * 1024
	// blobPreview es la parte de un cuerpo volcado que permanece en línea para que los lectores
	// sepan qué es (forma JSON, encabezado de un volcado SQL, bytes mágicos de ZIP) sin obtenerlo.
	blobPreview = 8 * 1024
	// maxIndexBody limita lo que aporta un solo cuerpo al índice de texto completo. Por debajo de
	// este valor el texto se indexa completo; los binarios nunca llegan al índice.
	maxIndexBody = 4 * 1024 * 1024
	// minTrigram es el término más corto que puede encontrar el tokenizador trigram; las consultas
	// más cortas recurren a LIKE sobre los metadatos.
	minTrigram = 3
	// maxBlobRead limita una lectura de traffic_blob para que paginar un cuerpo grande nunca
	// inunde el contexto del agente.
	maxBlobRead = 8 * 1024
	// autoVacuumIncremental es el valor numérico de SQLite para auto_vacuum=incremental.
	autoVacuumIncremental = 2
	// reclaimChunkPages limita cuánto espacio del índice devuelve al sistema de archivos un paso
	// con el lock tomado (las páginas son de 4KiB, así que ~32MB). La recuperación mantiene el
	// lock de escritura, y record() se ejecuta antes de que go-mitmproxy responda al cliente, por
	// lo que una pasada sin límite bloquearía justo las solicitudes que se están registrando.
	reclaimChunkPages = 8192
	// reclaimMergePages limita la fusión de texto completo que se hace junto con cada bloque.
	// Borrar de un índice contentless_delete solo escribe tombstones; la fusión es lo que los
	// descarta y, si no se hace, el índice crece con cada borrado.
	reclaimMergePages = 256
	// reclaimMergeSteps limita cuántas fusiones realiza una recuperación. fts5 no ofrece forma de
	// preguntar si un índice ya se estabilizó (su INSERT especial registra un cambio de fila
	// propio, así que contar cambios no permite distinguir una fusión real de una operación sin
	// efecto), por lo que el presupuesto simplemente se gasta, y lo que quede pendiente pasa al
	// siguiente borrado.
	reclaimMergeSteps = 16
	// reclaimMaxSteps es el tope de seguridad del bucle. Según la documentación, tanto la fusión
	// como incremental_vacuum dejan de avanzar en algún momento, pero una recuperación que no
	// converge debe rendirse en lugar de seguir girando con el lock de escritura tomado.
	reclaimMaxSteps = 512
	// reclaimBudget limita una recuperación en segundo plano. Borrar un host muy activo puede
	// liberar gigabytes, y el siguiente borrado continúa donde se detuvo este.
	reclaimBudget = 5 * time.Minute
)

// TrafficSearchDescription se guarda en el catálogo de herramientas de las instalaciones
// nuevas y actualizadas. Mantenla en el paquete traffic para que la herramienta en ejecución
// y la migración del catálogo no puedan divergir.
const TrafficSearchDescription = "Consulta el tráfico del objetivo capturado por el proxy de grabación (es obligatorio indicar host; admite host solo, host:puerto o URL completa, y se puede filtrar además por subcadena de la URL o palabra clave del cuerpo). Si indicas el puerto, devuelve solo el tráfico de ese servicio, para no mezclar puertos distintos de la misma IP. body_contains busca en el texto completo de las cabeceras y cuerpos de las solicitudes/respuestas capturadas; admite cualquier subcadena y caracteres no latinos (mínimo 3 caracteres). Devuelve solo un índice muy ligero (id/method/url/status/resp_len), sin contenido de la respuesta; si hay resultados, es obligatorio comprobar uno por uno las solicitudes/respuestas con traffic_get y pasar a bind_finding_traffic solo los ID que de verdad respaldan la vulnerabilidad actual. Por defecto devuelve 3 resultados y 10 como máximo por página; si hay más, usa page."

// Traffic ejecuta el proxy de registro y es dueño del árbol de archivos + el índice.
type Traffic struct {
	dir   string
	addr  string
	db    *sql.DB
	wmu   sync.Mutex // serializa record() frente a DeleteHost (incl. GC de blobs)
	seq   atomic.Int64
	proxy *mproxy.Proxy
	// fts indica si el índice de texto completo está disponible. Es false en una compilación
	// del driver sin FTS5: el registro y la búsqueda de metadatos siguen funcionando, y la
	// búsqueda en cuerpos se degrada a «no compatible» en lugar de dar error.
	fts bool
	// reaping lleva la cuenta de la recuperación en segundo plano de los árboles heredados y del
	// espacio del índice, para que el apagado y las pruebas puedan esperarla en lugar de competir
	// con ella.
	reaping sync.WaitGroup
	// incrementalVacuum indica si el índice puede devolver por sí solo las páginas liberadas al
	// sistema de archivos. Es false en una base de datos creada antes de que esto fuera el valor
	// predeterminado: ahí PRAGMA incremental_vacuum no hace nada y no avisa, así que los borrados
	// no recuperan espacio hasta que una compactación completa explícita convierte el archivo.
	incrementalVacuum bool
	// reclaiming mantiene una sola recuperación en segundo plano en curso. Varias simultáneas
	// solo competirían por wmu, nunca terminarían antes.
	reclaiming atomic.Bool
	// closed lo cierra Close para que una recuperación abandone el presupuesto restante en lugar
	// de retrasar el apagado varios minutos. Es nil en el valor cero, que stopping() trata como
	// «no se está cerrando».
	closed    chan struct{}
	closeOnce sync.Once
	// pass contiene los hosts cuya intercepción MITM falló por un motivo del proxy o del
	// protocolo; las conexiones a ellos se tunelizan de forma transparente durante un tiempo
	// (fail-open) para que la solicitud llegue igual al objetivo, sin registrar, en lugar de
	// ser cortada. Consulta passthrough.go.
	passMu sync.Mutex
	pass   map[string]*passEntry // por nombre de host
	// upstream es el proxy de salida global por el que se reenvía cada solicitud capturada (nil =
	// conectar directamente con los objetivos). Lo respetan tanto la ruta interceptada como la de
	// paso transparente (getUpstreamConn de go-mitmproxy), así que ningún host lo evade. Se puede
	// cambiar en caliente durante la ejecución mediante SetUpstreamProxy.
	upstream atomic.Pointer[url.URL]
}

// Open inicializa el árbol de tráfico, el almacén de blobs y el índice SQLite en dir.
func Open(dir, addr string) (*Traffic, error) {
	for _, d := range []string{dir, filepath.Join(dir, "_index"), filepath.Join(dir, "_blobs"), filepath.Join(dir, "_ca")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	// busy_timeout es un ajuste por conexión, así que corresponde ponerlo en el DSN y no en un
	// Exec aislado: el pool abre conexiones según se necesitan, y un Exec solo configura la que
	// casualmente lo atendió, dejando que todas las demás fallen al instante en cuanto un
	// escritor tenga tomada la base de datos. El driver divide el DSN en el primer '?', por lo
	// que un directorio de datos que contenga uno apuntaría en silencio a otro archivo; en ese
	// caso se recurre a un DSN simple, donde initIndex igual aplica los pragmas a su propia
	// conexión.
	index := filepath.Join(dir, "_index", "index.sqlite")
	dsn := index
	if !strings.ContainsRune(index, '?') {
		dsn = "file:" + index + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	t := &Traffic{dir: dir, addr: addr, db: db, closed: make(chan struct{})}
	if err := t.initIndex(); err != nil {
		db.Close()
		return nil, err
	}

	p, err := mproxy.NewProxy(&mproxy.Options{
		Addr:        addr,
		SslInsecure: true,
		CaRootPath:  filepath.Join(dir, "_ca"),
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	// Selección del upstream. De forma predeterminada (sin proxy de salida global configurado) la
	// conexión con los objetivos es DIRECTA: el upstream predeterminado de go-mitmproxy usa
	// http.ProxyFromEnvironment, así que un HTTP_PROXY/HTTPS_PROXY en el entorno (un proxy de
	// VPN o del sistema) haría que reenviara las solicitudes al objetivo por ese proxy externo,
	// que no puede alcanzar el objetivo → 502. Devolver nil fuerza una conexión directa. Cuando
	// SÍ hay un proxy de salida global configurado (SetUpstreamProxy), cada solicitud capturada,
	// tanto interceptada COMO tunelizada de forma transparente, se reenvía por él, para que
	// ningún host revele la IP de origen real.
	p.SetUpstreamProxy(func(*http.Request) (*url.URL, error) { return t.upstream.Load(), nil })
	// Fail-open: de forma predeterminada se aplica MITM a todos los hosts, EXCEPTO a los que una
	// solicitud anterior demostró que no podemos interceptar sin romperlos (consulta
	// maybePassthrough). Esos se tunelizan de forma transparente durante un tiempo limitado, para
	// que la solicitud llegue igual al objetivo en lugar de ser cortada, y después se reanuda el
	// registro.
	p.SetShouldInterceptRule(func(req *http.Request) bool {
		return !t.tunneled(hostOnly(req.Host), time.Now())
	})
	p.AddAddon(&sink{t: t})
	t.proxy = p
	return t, nil
}

// initIndex aplica el esquema sobre una única conexión fijada. Fijarla es lo que hace confiable
// a auto_vacuum: solo se puede configurar mientras la base de datos aún no tiene tablas, y solo
// el VACUUM posterior lo escribe en el encabezado del archivo; son dos pasos que un *sql.DB con
// pool puede enviar a conexiones distintas, con lo que el ajuste se perdería en silencio.
//
// auto_vacuum=incremental es lo que permite que un borrado devuelva las páginas liberadas al
// sistema de archivos. Sin él, SQLite solo las encadena en su freelist, así que el archivo del
// índice nunca se reduce por mucho tráfico que se borre; y como todo cuerpo menor que
// maxInlineBody vive en ese archivo, además de un índice trigram de aproximadamente el doble
// del tamaño del texto que cubre, una instalación con muchas capturas termina ocupando
// gigabytes por tráfico que ya no tiene. En una base de datos que ya tiene tablas, el pragma
// no hace nada, según la documentación, así que las instalaciones creadas antes de esto
// conservan auto_vacuum=0 hasta que una compactación completa convierte el archivo;
// incrementalVacuum registra ese hecho para que reclaim pueda decirlo en lugar de fingir que
// recupera espacio.
func (t *Traffic) initIndex() error {
	ctx := context.Background()
	conn, err := t.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Se vuelven a aplicar en lugar de dejarlos solo en el DSN para que el respaldo con DSN simple
	// de Open siga siendo correcto: journal_mode persiste en el encabezado del archivo, que es lo
	// que lee toda conexión posterior.
	for _, p := range []string{`PRAGMA journal_mode=WAL`, `PRAGMA busy_timeout=5000`} {
		if _, err := conn.ExecContext(ctx, p); err != nil {
			return err
		}
	}
	var tables int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		for _, p := range []string{`PRAGMA auto_vacuum=incremental`, `VACUUM`} {
			if _, err := conn.ExecContext(ctx, p); err != nil {
				return err
			}
		}
	}
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	t.incrementalVacuum = mode == autoVacuumIncremental
	if !t.incrementalVacuum {
		log.Printf("[traffic] la base de índices no tiene activada la recuperación incremental (auto_vacuum=%d): borrar tráfico no reduce index.sqlite; hace falta compactar el almacenamiento una vez para convertirla", mode)
	}
	if _, err := conn.ExecContext(ctx, indexSchema); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, ftsSchema); err != nil {
		log.Printf("[traffic] el índice de texto completo no está disponible y la búsqueda en el cuerpo queda desactivada (la búsqueda por metadatos no se ve afectada): %v", err)
		return nil
	}
	t.fts = true
	return nil
}

// hostOnly quita un :port opcional, para que las claves de passthrough coincidan tanto si el
// host llega como "example.com:443" (CONNECT) como si llega como "example.com" (URL de la
// solicitud).
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

// ProxyAddr devuelve la dirección que los workers deben usar como HTTP(S)_PROXY. Un ":port"
// solo significa «escuchar en todas las interfaces» (valor predeterminado heredado), así que
// se convierte a loopback.
func (t *Traffic) ProxyAddr() string {
	if strings.HasPrefix(t.addr, ":") {
		return "http://127.0.0.1" + t.addr
	}
	return "http://" + t.addr
}

// SetUpstreamProxy dirige cada solicitud capturada a un proxy de salida global
// (http/https/socks5, con user:pass opcional en la URL). Una cadena raw vacía lo elimina y
// restaura la conexión directa. El cambio es atómico y tiene efecto en la siguiente conexión,
// sin reiniciar ni reconstruir el proxy. go-mitmproxy se conecta por sí mismo con los tres
// esquemas, así que socks5 funciona aquí de manera uniforme sin importar la herramienta usada
// contra el objetivo.
func (t *Traffic) SetUpstreamProxy(raw string) error {
	if strings.TrimSpace(raw) == "" {
		t.upstream.Store(nil)
		return nil
	}
	u, err := ValidateProxyURL(raw)
	if err != nil {
		return err
	}
	t.upstream.Store(u)
	return nil
}

// ValidateProxyURL analiza y comprueba una URL de proxy (http/https/socks5, con user:pass
// opcional) y devuelve la URL analizada. Se expone para que quien la llame pueda validar un
// proxy global antes de guardarlo, incluso cuando el propio proxy de tráfico está desactivado.
func ValidateProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("falló la interpretación de la dirección del proxy %q: %w", raw, err)
	}
	switch u.Scheme {
	case "http", "https", "socks5":
	case "":
		return nil, fmt.Errorf("Al proxy %q le falta el protocolo (usa http://, https:// o socks5://)", raw)
	default:
		return nil, fmt.Errorf("Protocolo de proxy no admitido %q (usa http, https o socks5)", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("Al proxy %q le falta la dirección del host", raw)
	}
	return u, nil
}

// CACertPath devuelve el certificado CA en PEM en el que los clientes deben confiar para
// verificar HTTPS a través del proxy MITM (go-mitmproxy lo escribe aquí en el primer arranque).
func (t *Traffic) CACertPath() string {
	return filepath.Join(t.dir, "_ca", "mitmproxy-ca-cert.pem")
}

// Start ejecuta el proxy (bloqueante); ejecútalo en una goroutine.
func (t *Traffic) Start() error { return t.proxy.Start() }

// Close espera a que termine la recuperación de árboles en segundo plano antes de cerrar el
// índice, para que el apagado nunca deje una goroutine eliminando archivos dentro de un
// directorio de datos ya borrado. Antes se avisa a la recuperación de espacio del índice que
// se detenga: tiene un presupuesto completo de varios minutos, y nunca vale la pena retrasar
// el apagado para terminarla; el siguiente borrado la reanuda.
func (t *Traffic) Close() error {
	if t.closed != nil {
		t.closeOnce.Do(func() { close(t.closed) })
	}
	t.reaping.Wait()
	return t.db.Close()
}

// stopping indica si ya se llamó a Close. Un canal nil (el valor cero) nunca está listo, así
// que esto se lee como «no se está cerrando» sin una comprobación aparte.
func (t *Traffic) stopping() bool {
	select {
	case <-t.closed:
		return true
	default:
		return false
	}
}
func (t *Traffic) DB() *sql.DB { return t.db }

// sink es el addon de go-mitmproxy que registra los intercambios completados.
type sink struct {
	mproxy.BaseAddon
	t *Traffic
}

func (s *sink) Response(f *mproxy.Flow) {
	if f.Request == nil || f.Response == nil {
		return
	}
	s.t.record(f)
}

// RequestError se activa cuando falla una solicitud a través de un túnel MITM establecido. Si
// el fallo parece causado por el proxy o el protocolo (rarezas de h2, HEAD con cuerpo, errores
// de protocolo) y no es un simple error de objetivo inalcanzable, marcamos el host para paso
// transparente durante un tiempo, de modo que los reintentos funcionen en lugar de fallar.
func (s *sink) RequestError(f *mproxy.Flow, err error) { s.t.maybePassthrough(f, err) }

// maybePassthrough marca un host para tunelizarlo de forma transparente en la siguiente
// conexión, pero solo por errores causados por el propio proxy: un objetivo que simplemente
// está caído o filtrado también fallaría sin nosotros, y debe seguir con MITM y registro.
func (t *Traffic) maybePassthrough(f *mproxy.Flow, err error) {
	if err == nil || f == nil || f.Request == nil || f.Request.URL == nil || !proxyCausedErr(err) {
		return
	}
	host := f.Request.URL.Hostname()
	if host == "" {
		return
	}
	if d := t.suspend(host, time.Now()); d > 0 {
		log.Printf("[traffic] error de MITM con %s; durante %s ese host conecta directo con el objetivo y NO se graba, después se reintenta la grabación: %v", host, d, err)
	}
}

// proxyCausedErr indica si err señala que la culpa es de la capa de intercepción (no del
// objetivo): manejo de HTTP/2, HEAD con cuerpo o una violación del protocolo.
func proxyCausedErr(err error) bool {
	s := strings.ToLower(err.Error())
	for _, p := range []string{"head request", "http2", "http/2", "protocol error", "protocol_error", "malformed"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// record guarda un intercambio por completo en SQLite: metadatos, cuerpos e índice de texto
// completo. No se escribe nada en un directorio por solicitud; solo los cuerpos que superan
// maxInlineBody se vuelcan al almacén de blobs direccionado por contenido.
func (t *Traffic) record(f *mproxy.Flow) {
	// El lock de escritura cubre las escrituras de blobs + índice, así que DeleteHost (y su GC de
	// blobs) puede ejecutarse con el mismo lock sin competir con un record simultáneo.
	t.wmu.Lock()
	defer t.wmu.Unlock()
	host := f.Request.URL.Hostname()
	method := f.Request.Method
	tmpl := db.TemplatePath(f.Request.URL.EscapedPath())
	n := t.seq.Add(1)
	now := time.Now()
	id := fmt.Sprintf("%d-%04d", now.Unix(), n%10000)

	ct := f.Response.Header.Get("Content-Type")
	url := f.Request.URL.String()
	reqHead := fmt.Sprintf("%s %s %s\n%s", method, f.Request.URL.RequestURI(), f.Request.Proto, requestHeaderLines(f.Request))
	respHead := fmt.Sprintf("HTTP %d\n%s", f.Response.StatusCode, headerLines(f.Response.Header))
	// Los cuerpos se vuelcan antes de abrir la transacción: escribir blobs es trabajo del sistema
	// de archivos y no debe quedar dentro del lock de escritura de SQLite.
	reqB := t.spill(f.Request.Body, f.Request.Header.Get("Content-Type"))
	respB := t.spill(f.Response.Body, ct)

	tx, err := t.db.Begin()
	if err != nil {
		log.Printf("[traffic] falló la grabación de %s (abrir la transacción): %v", url, err)
		return
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	// path queda vacío en los intercambios que residen en la base de datos; un path no vacío marca
	// una fila heredada cuyos cuerpos siguen en el antiguo árbol en disco (consulta Get).
	res, err := tx.Exec(`INSERT OR REPLACE INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`,
		id, now.Unix(), host, method, tmpl, url, f.Response.StatusCode, ct,
		len(f.Request.Body), len(f.Response.Body))
	if err != nil {
		log.Printf("[traffic] falló la grabación de %s (escribir el índice): %v", url, err)
		return
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		log.Printf("[traffic] falló la grabación de %s (obtener rowid): %v", url, err)
		return
	}

	if _, err := tx.Exec(`INSERT OR REPLACE INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`,
		id, reqHead, reqB.inline, nullIfEmpty(reqB.hash), respHead, respB.inline, nullIfEmpty(respB.hash)); err != nil {
		log.Printf("[traffic] falló la grabación de %s (escribir el cuerpo): %v", url, err)
		return
	}

	for _, h := range []string{reqB.hash, respB.hash} {
		if h == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`, h, id); err != nil {
			log.Printf("[traffic] falló la grabación de %s (registrar la referencia al blob): %v", url, err)
			return
		}
	}

	if t.fts {
		// El índice se alimenta desde la memoria, así que un cuerpo volcado a _blobs sigue siendo
		// totalmente buscable aunque solo su vista previa se guarde en línea.
		idx := strings.Join([]string{url, reqHead, reqB.index, respHead, respB.index}, "\n")
		if _, err := tx.Exec(`INSERT INTO ex_fts(rowid,content) VALUES(?,?)`, rowid, idx); err != nil {
			log.Printf("[traffic] falló la grabación de %s (escribir el índice de texto completo): %v", url, err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		log.Printf("[traffic] falló la grabación de %s (confirmar): %v", url, err)
	}
}

// storedBody es un cuerpo tras decidir si va en línea o se vuelca: inline es lo que va en la
// columna de SQLite (el cuerpo completo, o una vista previa si se volcó), hash identifica el
// blob cuando se volcó, e index es el texto que se entrega a FTS (vacío si es binario).
type storedBody struct {
	inline []byte
	hash   string
	index  string
}

// spill decide dónde vive un cuerpo. Los cuerpos pequeños quedan en línea. Los grandes se
// escriben en el almacén direccionado por contenido y conservan en línea una vista previa
// legible para que un lector pueda identificarlos sin obtener el blob. En ambos casos, los
// cuerpos de texto se entregan completos al índice de texto completo (hasta maxIndexBody): la
// indexación es independiente de dónde terminen los bytes.
func (t *Traffic) spill(body []byte, contentType string) storedBody {
	if len(body) == 0 {
		return storedBody{}
	}
	text := !isBinaryBody(contentType, body)
	indexText := func() string {
		if !text {
			return ""
		}
		return string(clipBytes(body, maxIndexBody))
	}
	if len(body) <= maxInlineBody {
		return storedBody{inline: body, index: indexText()}
	}

	sum := sha256.Sum256(body)
	h := hex.EncodeToString(sum[:])
	// Un solo nivel de buckets (256 buckets) basta para que cada directorio sea pequeño; el
	// almacén solo contiene cuerpos mayores que maxInlineBody, deduplicados por hash.
	blobDir := filepath.Join(t.dir, "_blobs", "sha256", h[:2])
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		log.Printf("[traffic] falló la creación del directorio de blobs: %v", err)
		return storedBody{inline: clipBytes(body, blobPreview), index: indexText()}
	}
	blobPath := filepath.Join(blobDir, h+".bin")
	if _, err := os.Stat(blobPath); os.IsNotExist(err) {
		if err := os.WriteFile(blobPath, body, 0o644); err != nil {
			log.Printf("[traffic] falló la escritura del blob %s: %v", h, err)
			return storedBody{inline: clipBytes(body, blobPreview), index: indexText()}
		}
	}
	sb := storedBody{hash: h, index: indexText()}
	if text {
		sb.inline = []byte(truncateUTF8(body, blobPreview))
	} else {
		sb.inline = []byte(binaryTag(contentType, body))
	}
	return sb
}

// binaryTypes son prefijos de content-type cuyos cuerpos nunca vale la pena indexar ni mostrar
// como texto en la vista previa. Todo lo que no esté en la lista se trata como texto (con una
// comprobación de bytes NUL como última defensa), para que tipos poco comunes pero buscables,
// como application/sql o un text/* simple, no queden fuera del índice en silencio.
var binaryTypes = []string{
	"image/", "audio/", "video/", "font/",
	"application/octet-stream", "application/zip", "application/gzip",
	"application/x-gzip", "application/x-tar", "application/x-7z-compressed",
	"application/x-rar", "application/pdf", "application/x-msdownload",
	"application/vnd.android.package-archive", "application/java-archive",
	"application/wasm", "application/x-shockwave-flash",
}

func isBinaryBody(contentType string, body []byte) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	for _, p := range binaryTypes {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	// Última defensa para tipos de contenido mal etiquetados o ausentes: el texto real no lleva
	// bytes NUL, así que un NUL al inicio del cuerpo significa binario sin importar lo demás.
	return bytes.IndexByte(clipBytes(body, 512), 0) >= 0
}

// binaryTag describe en una línea un cuerpo binario volcado, incluidos los bytes mágicos
// iniciales, para que un lector pueda reconocer el formato sin descargarlo.
func binaryTag(contentType string, body []byte) string {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	magic := hex.EncodeToString(clipBytes(body, 4))
	return fmt.Sprintf("[binary %s, %d bytes, magic=%s]", ct, len(body), magic)
}

func clipBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// truncateUTF8 corta b a un máximo de n bytes sin partir una runa multibyte, para que una vista
// previa nunca termine en medio carácter CJK.
func truncateUTF8(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	b = b[:n]
	// Una runa ocupa como máximo 4 bytes, así que retroceder 3 bytes siempre encuentra el límite
	// (salvo que la entrada ya fuera UTF-8 inválido, en cuyo caso conservamos el corte).
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size != 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return string(b)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func headerLines(h map[string][]string) string {
	var b strings.Builder
	for k, vs := range h {
		for _, v := range vs {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// requestHeaderLines restaura el encabezado HTTP Host, que net/http guarda en Request.Host en
// lugar de en Header. Conservarlo en request.http hace que la captura sin procesar esté
// completa y se pueda reproducir directamente.
func requestHeaderLines(req *mproxy.Request) string {
	headers := req.Header.Clone()
	headers.Del("Host")
	host := req.URL.Host
	if raw := req.Raw(); raw != nil && strings.TrimSpace(raw.Host) != "" {
		host = raw.Host
	}
	var b strings.Builder
	if host = strings.TrimSpace(host); host != "" {
		b.WriteString("Host: ")
		b.WriteString(host)
		b.WriteByte('\n')
	}
	b.WriteString(headerLines(headers))
	return b.String()
}

func sanitize(s string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "*", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	out := r.Replace(s)
	if out == "" || out == "_" {
		return "root"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

var blobHashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// blobPath localiza un blob guardado. Las escrituras actuales usan un nivel de buckets; los
// blobs escritos antes de ese cambio usaban dos, así que se prueban ambas estructuras en lugar
// de migrarlos.
func (t *Traffic) blobPath(hash string) (string, error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	// Se valida que sea hexadecimal puro antes de tocar el sistema de archivos, para que un hash
	// manipulado nunca pueda salir del directorio de blobs.
	if !blobHashRe.MatchString(hash) {
		return "", fmt.Errorf("Hash de blob no válido")
	}
	for _, p := range []string{
		filepath.Join(t.dir, "_blobs", "sha256", hash[:2], hash+".bin"),
		filepath.Join(t.dir, "_blobs", "sha256", hash[:2], hash[2:4], hash+".bin"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("El blob %s no existe", hash)
}

// Blob abre un cuerpo volcado para leerlo en stream; quien lo llama debe cerrar el archivo.
// Aquí el stream es importante: el driver no expone una API de BLOB incremental, así que
// mantener en disco los cuerpos grandes es lo que permite servirlos sin cargarlos enteros.
func (t *Traffic) Blob(hash string) (*os.File, int64, error) {
	p, err := t.blobPath(hash)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// BlobRange lee como máximo length bytes de un blob a partir de offset e informa el tamaño
// total del blob. Lo usa la herramienta del agente para paginar un cuerpo grande sin llevarlo
// entero al contexto del modelo.
func (t *Traffic) BlobRange(hash string, offset, length int64) (data []byte, total int64, err error) {
	f, size, err := t.Blob(hash)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if offset < 0 {
		offset = 0
	}
	if offset >= size {
		return nil, size, nil
	}
	if length <= 0 || offset+length > size {
		length = size - offset
	}
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, size, err
	}
	return buf[:n], size, nil
}

// ExchangeMeta es una fila del índice (devuelta por Search).
type ExchangeMeta struct {
	ID          string `json:"id"`
	TS          int64  `json:"ts"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	URLTemplate string `json:"url_template"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	RespLen     int    `json:"resp_len"`
	Path        string `json:"path"`
}

// Search devuelve metadatos paginados de los intercambios (nunca los cuerpos).
func (t *Traffic) Search(host string, page, size int) ([]ExchangeMeta, error) {
	if size <= 0 || size > 500 {
		size = 100
	}
	q := `SELECT id,ts,host,method,url_template,url,status,content_type,resp_len,path FROM exchanges`
	args := []any{}
	if host != "" {
		q += ` WHERE host=?`
		args = append(args, host)
	}
	q += ` ORDER BY ts DESC LIMIT ? OFFSET ?`
	args = append(args, size, page*size)
	rows, err := t.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExchangeMeta
	for rows.Next() {
		var m ExchangeMeta
		if err := rows.Scan(&m.ID, &m.TS, &m.Host, &m.Method, &m.URLTemplate, &m.URL, &m.Status, &m.ContentType, &m.RespLen, &m.Path); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ftsFilter construye la condición SQL que restringe las filas a aquellas cuyo texto indexado
// coincide con term. ok es false cuando la búsqueda de texto completo no puede atender el
// término (no hay índice FTS en esta compilación, o tiene menos de tres caracteres, que el
// tokenizador trigram no puede encontrar), y deja que quien la llama recurra a la coincidencia
// por metadatos.
func (t *Traffic) ftsFilter(term string) (cond string, arg any, ok bool) {
	term = strings.TrimSpace(term)
	if !t.fts || utf8.RuneCountInString(term) < minTrigram {
		return "", nil, false
	}
	return `rowid IN (SELECT rowid FROM ex_fts WHERE ex_fts MATCH ?)`, ftsQuote(term), true
}

// ftsQuote envuelve un término como literal de cadena de FTS5 para que la puntuación y los
// operadores de consulta que contenga (comillas, AND/OR/NEAR, *, ^) se busquen literalmente en
// lugar de interpretarse como sintaxis de consulta.
func ftsQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// PageQuery agrupa los filtros opcionales y el orden para Page. Todos los filtros se combinan
// con AND; una cadena vacía omite ese filtro, y un valor -1 en RespMin/RespMax omite los
// límites de tamaño de la respuesta. Con Sort/Order vacíos, el valor predeterminado es del más
// reciente al más antiguo por marca de tiempo.
type PageQuery struct {
	Host    string // subcadena del host
	Method  string // método exacto (sin distinguir mayúsculas)
	Query   string // cuadro de búsqueda amplia: columnas de metadatos O texto capturado
	Body    string // cuadro de contenido: solo texto capturado de solicitud/respuesta (texto completo)
	Path    string // subcadena de url_template: la ruta de la vulnerabilidad
	Status  string // código exacto ("404") o grupo de clase ("4xx")
	RespMin int64  // resp_len mínimo, o -1 si no se definió
	RespMax int64  // resp_len máximo, o -1 si no se definió
	Sort    string // ts | status | resp_len (predeterminado: ts)
	Order   string // asc | desc (predeterminado: desc)
}

// sortColumns es la lista blanca de columnas por las que Page puede ordenar, para que el Sort
// recibido de quien la llama solo pueda llegar al SQL como uno de estos nombres fijos.
var sortColumns = map[string]string{"ts": "ts", "status": "status", "resp_len": "resp_len"}

// statusFilter convierte un token de estado en una condición SQL: un código exacto ("404")
// coincide con ese estado, y una clase "Nxx" ("4xx") coincide con toda la centena.
// ok es false si el token está vacío o no se reconoce.
func statusFilter(s string) (cond string, args []any, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", nil, false
	}
	if len(s) == 3 && s[0] >= '1' && s[0] <= '5' && s[1] == 'x' && s[2] == 'x' {
		base := int(s[0]-'0') * 100
		return "status>=? AND status<?", []any{base, base + 100}, true
	}
	if n, err := strconv.Atoi(s); err == nil {
		return "status=?", []any{n}, true
	}
	return "", nil, false
}

// Page devuelve una página de metadatos de intercambios para la lista de tráfico, filtrada por
// los criterios de f (todos opcionales, combinados con AND) y ordenada por la columna
// solicitada. Query es el cuadro de búsqueda amplia (columnas de metadatos O, cuando el término
// es lo bastante largo para el índice trigram, texto capturado de solicitud/respuesta); Body
// restringe a los intercambios cuyo texto capturado coincide, mediante ese mismo índice.
// También devuelve el número total de filas que coinciden con el filtro (para la paginación de
// la interfaz). Las filas nunca incluyen los cuerpos.
func (t *Traffic) Page(f PageQuery, page, size int) (rows []ExchangeMeta, total int, err error) {
	if size <= 0 || size > 500 {
		size = 100
	}
	if page < 0 {
		page = 0
	}
	where := ""
	var args []any
	add := func(cond string, vs ...any) {
		if where == "" {
			where = " WHERE "
		} else {
			where += " AND "
		}
		where += cond
		args = append(args, vs...)
	}
	if h := strings.TrimSpace(f.Host); h != "" {
		add("host LIKE ?", "%"+h+"%")
	}
	if m := strings.TrimSpace(f.Method); m != "" {
		add("method=?", strings.ToUpper(m))
	}
	if p := strings.TrimSpace(f.Path); p != "" {
		add("url_template LIKE ?", "%"+p+"%")
	}
	if cond, sargs, ok := statusFilter(f.Status); ok {
		add(cond, sargs...)
	}
	if f.RespMin >= 0 {
		add("resp_len>=?", f.RespMin)
	}
	if f.RespMax >= 0 {
		add("resp_len<=?", f.RespMax)
	}
	if s := strings.TrimSpace(f.Query); s != "" {
		like := "%" + s + "%"
		const meta = "host LIKE ? OR url LIKE ? OR url_template LIKE ? OR method LIKE ? OR content_type LIKE ? OR CAST(status AS TEXT) LIKE ?"
		// Coincidencia por metadatos O por texto completo: un solo cuadro de búsqueda con el mayor
		// alcance posible. Los términos demasiado cortos para trigram recurren en silencio solo a los
		// metadatos.
		if cond, arg, ok := t.ftsFilter(s); ok {
			add("(("+meta+") OR "+cond+")", like, like, like, like, like, like, arg)
		} else {
			add("("+meta+")", like, like, like, like, like, like)
		}
	}
	// Body es el cuadro dedicado al contenido: solo busca en el texto capturado de
	// solicitud/respuesta, así que va directo al índice de texto completo, sin recurrir a los
	// metadatos. Un término demasiado corto para el tokenizador trigram no se puede atender y se
	// omite en lugar de adivinar; la interfaz indica el mínimo de tres caracteres.
	if b := strings.TrimSpace(f.Body); b != "" {
		if cond, arg, ok := t.ftsFilter(b); ok {
			add(cond, arg)
		}
	}
	if err = t.db.QueryRow(`SELECT COUNT(*) FROM exchanges`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	col := sortColumns[strings.ToLower(strings.TrimSpace(f.Sort))]
	if col == "" {
		col = "ts"
	}
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(f.Order), "asc") {
		dir = "ASC"
	}
	// id incluye la marca de tiempo de la captura + una secuencia, así que un id DESC al final hace
	// que el orden sea total y la paginación estable, incluso cuando la columna de ordenación tiene
	// muchos empates.
	sel := `SELECT id,ts,host,method,url_template,url,status,content_type,resp_len,path FROM exchanges` +
		where + ` ORDER BY ` + col + ` ` + dir + `, id DESC LIMIT ? OFFSET ?`
	qargs := append(append([]any{}, args...), size, page*size)
	rs, err := t.db.Query(sel, qargs...)
	if err != nil {
		return nil, 0, err
	}
	defer rs.Close()
	for rs.Next() {
		var m ExchangeMeta
		if err := rs.Scan(&m.ID, &m.TS, &m.Host, &m.Method, &m.URLTemplate, &m.URL, &m.Status, &m.ContentType, &m.RespLen, &m.Path); err != nil {
			return nil, 0, err
		}
		rows = append(rows, m)
	}
	return rows, total, rs.Err()
}

// Get devuelve el texto completo de la solicitud y la respuesta de un intercambio. Los cuerpos
// provienen de la base de datos; las filas registradas antes de que los cuerpos pasaran a
// SQLite llevan un path no vacío y se leen del árbol heredado en disco, de modo que el historial
// sigue siendo legible sin migrarlo.
func (t *Traffic) Get(id string) (req, resp string, err error) {
	var reqHead, respHead string
	var reqBody, respBody []byte
	var reqBlob, respBlob sql.NullString
	var reqLen, respLen int
	err = t.db.QueryRow(`SELECT b.req_head,b.req_body,b.req_blob,b.resp_head,b.resp_body,b.resp_blob,e.req_len,e.resp_len
FROM exchange_bodies b JOIN exchanges e ON e.id=b.id WHERE b.id=?`, id).
		Scan(&reqHead, &reqBody, &reqBlob, &respHead, &respBody, &respBlob, &reqLen, &respLen)
	if err == nil {
		return assembleRaw(reqHead, reqBody, reqBlob, reqLen), assembleRaw(respHead, respBody, respBlob, respLen), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}

	var rel string
	if err = t.db.QueryRow(`SELECT path FROM exchanges WHERE id=?`, id).Scan(&rel); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(rel) == "" {
		return "", "", fmt.Errorf("El exchange %s no tiene un cuerpo registrado", id)
	}
	rb, _ := os.ReadFile(filepath.Join(t.dir, rel, "request.http"))
	pb, _ := os.ReadFile(filepath.Join(t.dir, rel, "response.http"))
	return string(rb), string(pb), nil
}

// assembleRaw reconstruye el texto HTTP sin procesar de uno de los lados: cabecera, línea en
// blanco, cuerpo. Un cuerpo volcado al almacén de blobs muestra su vista previa en línea seguida
// del puntero al blob, para que el lector vea qué es y obtenga el resto por hash.
func assembleRaw(head string, body []byte, blob sql.NullString, total int) string {
	var b strings.Builder
	b.WriteString(head)
	b.WriteByte('\n')
	b.Write(body)
	if blob.Valid && blob.String != "" {
		fmt.Fprintf(&b, "\n…[truncated] @blob sha256:%s (len=%d)", blob.String, total)
	}
	return b.String()
}

// HostCount es un host distinto registrado más su número de intercambios.
type HostCount struct {
	Host  string `json:"host"`
	Count int    `json:"count"`
}

// Hosts devuelve los hosts distintos registrados con su número de intercambios, primero los de
// actividad más reciente; alimenta el selector de objetivos de la página.
func (t *Traffic) Hosts() ([]HostCount, error) {
	rows, err := t.db.Query(`SELECT host, COUNT(*) AS n, MAX(ts) AS last FROM exchanges GROUP BY host ORDER BY last DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostCount
	for rows.Next() {
		var h HostCount
		var last int64
		if err := rows.Scan(&h.Host, &h.Count, &last); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Count devuelve el total de intercambios registrados.
func (t *Traffic) Count() (int, error) {
	var n int
	err := t.db.QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&n)
	return n, err
}

// DeleteHost elimina todos los intercambios registrados cuyo host contenga la subcadena dada,
// igual que el filtro por host de la interfaz, para que se borre exactamente lo que filtraste.
// Todo vive en SQLite, así que el borrado es una sola transacción sobre el índice, los cuerpos,
// el índice de texto completo y las referencias a blobs. Los blobs direccionados por contenido
// se comparten entre hosts, por lo que se recogen después con GC en lugar de borrarse por host.
// Devuelve las filas borradas.
func (t *Traffic) DeleteHost(host string) (int64, error) {
	like := "%" + host + "%"
	t.wmu.Lock()
	defer t.wmu.Unlock()
	// Se resuelve antes de que desaparezcan las filas: con una coincidencia por subcadena, el
	// índice es el único registro de qué directorios de host alcanzó realmente el filtro.
	legacy, err := t.hostTrees(`host LIKE ?`, like)
	if err != nil {
		return 0, err
	}
	tx, err := t.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed
	n, err := t.deleteWhere(tx, `host LIKE ?`, like)
	if err != nil {
		return 0, err
	}
	// Se apartan antes del commit para que un fallo del sistema de archivos aún pueda abortar todo
	// el borrado, y antes de gcBlobs para que la recolección de referencias vea el conjunto vivo
	// correcto: un árbol apartado es invisible para ella.
	stageDir, moves, err := t.stageTrees(legacy)
	if err != nil {
		return 0, errors.Join(err, restoreTrees(stageDir, moves))
	}
	if err := tx.Commit(); err != nil {
		return 0, errors.Join(fmt.Errorf("confirmar el borrado del índice de tráfico: %w", err), restoreTrees(stageDir, moves))
	}
	t.reapStage(stageDir)
	if n > 0 {
		t.reclaim()
		if err := t.gcBlobs(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// DeleteAll elimina todos los intercambios registrados: es la acción de vaciar todo de la
// página. Se diferencia de los borrados por host en dos aspectos. Recorre los directorios de
// hosts sin consultar el índice, porque «vaciar todo» no debe dejar nada atrás y, de otro modo,
// sobreviviría un directorio cuyas filas ya desaparecieron. Y termina con una compactación
// completa: el costo de VACUUM depende de lo que conserva, así que un índice vacío es el único
// momento en que sale gratis, y además es la única forma de activar auto_vacuum en una base de
// datos creada sin él.
//
// La evidencia ya vinculada a un hallazgo no se toca. Esos cuerpos se copiaron al almacén de
// evidencias al vincularlos, precisamente para poder borrar el tráfico desechable sin llevarse
// las pruebas.
//
// Devuelve el número de intercambios borrados y cuántos bytes del índice devolvió la
// compactación.
func (t *Traffic) DeleteAll() (deleted int64, reclaimed int64, err error) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	before := t.indexBytes()
	trees, err := t.allHostTrees()
	if err != nil {
		return 0, 0, err
	}
	tx, err := t.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed
	if deleted, err = t.deleteWhere(tx, `1=1`); err != nil {
		return 0, 0, err
	}
	// Se apartan antes del commit para que un fallo del sistema de archivos aún pueda abortar todo
	// el borrado, exactamente como en DeleteHost.
	stageDir, moves, err := t.stageTrees(trees)
	if err != nil {
		return 0, 0, errors.Join(err, restoreTrees(stageDir, moves))
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, errors.Join(fmt.Errorf("confirmar el borrado del índice de tráfico: %w", err), restoreTrees(stageDir, moves))
	}
	t.reapStage(stageDir)
	if err := t.gcBlobs(); err != nil {
		return deleted, 0, err
	}
	if err := t.compactIndex(); err != nil {
		// El borrado ya es duradero; la compactación afecta al espacio en disco, no a la corrección,
		// así que no debe convertir una purga completada en una fallida.
		log.Printf("[traffic] falló la compactación del índice: %v", err)
		return deleted, 0, nil
	}
	return deleted, before - t.indexBytes(), nil
}

// allHostTrees lista todos los directorios de host que dejó la estructura anterior a SQLite. A
// diferencia de hostTrees, no pasa por el índice, así que también encuentra directorios cuyas
// filas ya desaparecieron. Las entradas con prefijo de guion bajo son del propio almacén
// (_index, _blobs, _ca, _delete_staging) y nunca son hosts.
func (t *Traffic) allHostTrees() ([]string, error) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), "_") {
			dirs = append(dirs, filepath.Join(t.dir, e.Name()))
		}
	}
	return dirs, nil
}

// compactIndex reescribe el índice en un archivo nuevo, que es lo que realmente devuelve sus
// páginas al sistema de archivos. El tiempo de ejecución y el espacio temporal de VACUUM crecen
// con el contenido que conserva, así que solo se llega aquí justo después de que DeleteAll vació
// el índice, nunca como paso de rutina. También sirve como vía de conversión para una base de
// datos creada antes de auto_vacuum=incremental: ese pragma solo tiene efecto mediante el VACUUM
// que lo sigue, y ambos deben ejecutarse en la misma conexión. Quien la llama debe tener wmu.
func (t *Traffic) compactIndex() error {
	ctx := context.Background()
	conn, err := t.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if t.fts {
		// Una fusión completa, no la limitada que usa reclaim: con el índice vacío no queda nada que
		// fusionar, así que esto solo descarta los tombstones.
		if _, err := conn.ExecContext(ctx, `INSERT INTO ex_fts(ex_fts) VALUES('optimize')`); err != nil {
			return fmt.Errorf("combinar el índice de texto completo: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA auto_vacuum=incremental`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("compactar el índice: %w", err)
	}
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	// Una base de datos heredada se acaba de convertir, así que los borrados posteriores pueden
	// recuperar espacio por sí solos en lugar de esperar otra purga.
	t.incrementalVacuum = mode == autoVacuumIncremental
	if _, err := conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("truncar el WAL: %w", err)
	}
	return nil
}

// deleteWhere elimina todo rastro de los intercambios que cumplen la condición: filas del índice
// de texto completo, cuerpos, referencias a blobs y, por último, las filas del índice. El orden
// importa: cada subconsulta lee exchanges, así que esa tabla se vacía al final.
func (t *Traffic) deleteWhere(tx *sql.Tx, where string, args ...any) (int64, error) {
	if t.fts {
		// ex_fts es contentless y se direcciona por rowid, de ahí la subconsulta de rowid.
		if _, err := tx.Exec(`DELETE FROM ex_fts WHERE rowid IN (SELECT rowid FROM exchanges WHERE `+where+`)`, args...); err != nil {
			return 0, fmt.Errorf("borrar el índice de texto completo: %w", err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM exchange_bodies WHERE id IN (SELECT id FROM exchanges WHERE `+where+`)`, args...); err != nil {
		return 0, fmt.Errorf("borrar el cuerpo: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM blob_refs WHERE exchange_id IN (SELECT id FROM exchanges WHERE `+where+`)`, args...); err != nil {
		return 0, fmt.Errorf("borrar la referencia al blob: %w", err)
	}
	res, err := tx.Exec(`DELETE FROM exchanges WHERE `+where, args...)
	if err != nil {
		return 0, fmt.Errorf("borrar la fila del índice: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// hostTrees devuelve el directorio en disco de cada host que cumple la condición. Los
// intercambios registrados desde que los cuerpos pasaron a SQLite no tienen directorio, así que
// la mayoría de estas rutas simplemente no existirán; al apartarlas, esas se omiten. La consulta
// no se limita a propósito a las filas con path: un host cuyas filas del índice ya
// desaparecieron aún puede tener un directorio huérfano, y borrar el host debe llevárselo.
func (t *Traffic) hostTrees(where string, args ...any) ([]string, error) {
	rows, err := t.db.Query(`SELECT DISTINCT host FROM exchanges WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		dirs = append(dirs, filepath.Join(t.dir, sanitize(h)))
	}
	return dirs, rows.Err()
}

type stagedTrafficPath struct {
	source string
	staged string
}

type hostDeleteStageJournal struct {
	Version   int                   `json:"version"`
	ArchiveID int64                 `json:"archive_id,omitempty"`
	TaskID    int64                 `json:"task_id,omitempty"`
	Hosts     []string              `json:"hosts,omitempty"`
	Moves     []hostDeleteStageMove `json:"moves"`
}

type hostDeleteStageMove struct {
	Source string `json:"source"`
	Staged string `json:"staged"`
}

const hostDeleteStageJournalName = "journal.json"

// stageTrees aparta los directorios de host dentro del mismo sistema de archivos. El cambio de
// nombre es atómico e instantáneo, lo que aporta dos cosas que unlink no puede: el borrado sigue
// siendo reversible hasta el commit de la transacción, y el árbol deja de ser visible de
// inmediato para la recolección de referencias a blobs (legacyBlobRefs omite los directorios con
// prefijo de guion bajo, así que todo lo que está en _delete_staging ya quedó fuera del conjunto
// vivo). Se devuelve un stageDir vacío cuando no había nada que apartar.
func (t *Traffic) stageTrees(dirs []string) (stageDir string, moves []stagedTrafficPath, err error) {
	return t.stageTreesForArchive(dirs, nil, 0, 0)
}

func (t *Traffic) stageTreesForArchive(dirs, hosts []string, archiveID, taskID int64) (stageDir string, moves []stagedTrafficPath, err error) {
	seen := make(map[string]struct{}, len(dirs))
	planned := make([]stagedTrafficPath, 0, len(dirs))
	for _, source := range dirs {
		if _, dup := seen[source]; dup {
			continue
		}
		seen[source] = struct{}{}
		if _, err := os.Lstat(source); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return stageDir, moves, fmt.Errorf("revisar el directorio de tráfico histórico %s: %w", source, err)
		}
		planned = append(planned, stagedTrafficPath{source: source})
	}
	// En la ruta de archivado, aunque no exista ningún directorio de host histórico (en una
	// instalación nueva el tráfico solo queda en SQLite + _blobs), hay que dejar igualmente el
	// journal: si la caída ocurre entre el commit de PostgreSQL y el de SQLite, al reiniciar se
	// revierte la transacción de SQLite y solo este journal permite que el flujo de recuperación
	// complete el borrado de las filas del host. Sin él, el tráfico exclusivo de una tarea ya
	// pasada a frío quedaría para siempre en la base activa.
	uniqueHosts := uniqueArchiveHosts(hosts)
	if len(planned) == 0 && len(uniqueHosts) == 0 {
		return "", nil, nil
	}
	parent := filepath.Join(t.dir, "_delete_staging")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", nil, fmt.Errorf("crear el directorio temporal de tráfico: %w", err)
	}
	if stageDir, err = os.MkdirTemp(parent, "hosts-"); err != nil {
		return "", nil, fmt.Errorf("crear el directorio temporal de tráfico: %w", err)
	}
	journal := hostDeleteStageJournal{Version: 1, ArchiveID: archiveID, TaskID: taskID, Hosts: uniqueHosts}
	for i := range planned {
		planned[i].staged = filepath.Join(stageDir, fmt.Sprintf("%d-%s", i, filepath.Base(planned[i].source)))
		journal.Moves = append(journal.Moves, hostDeleteStageMove{Source: planned[i].source, Staged: planned[i].staged})
	}
	if err := writeHostDeleteStageJournal(filepath.Join(stageDir, hostDeleteStageJournalName), journal); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", nil, err
	}
	for _, move := range planned {
		source, staged := move.source, move.staged
		if err := os.Rename(source, staged); err != nil {
			return stageDir, moves, fmt.Errorf("mover el directorio de tráfico histórico %s: %w", source, err)
		}
		moves = append(moves, stagedTrafficPath{source: source, staged: staged})
	}
	return stageDir, moves, nil
}

func writeHostDeleteStageJournal(path string, journal hostDeleteStageJournal) error {
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// restoreTrees devuelve a su lugar los directorios apartados, empezando por el último movido, y
// elimina el directorio temporal cuando todo está de vuelta.
func restoreTrees(stageDir string, moves []stagedTrafficPath) error {
	var errs []error
	for i := len(moves) - 1; i >= 0; i-- {
		move := moves[i]
		if _, err := os.Lstat(move.source); err == nil {
			errs = append(errs, fmt.Errorf("restore destination already exists: %s", move.source))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("inspect restore destination %s: %w", move.source, err))
			continue
		}
		if err := os.Rename(move.staged, move.source); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", move.source, err))
		}
	}
	if len(errs) == 0 && stageDir != "" {
		if err := os.RemoveAll(stageDir); err != nil {
			errs = append(errs, fmt.Errorf("remove traffic stage: %w", err))
		}
	}
	return errors.Join(errs...)
}

// reapStage elimina en segundo plano un directorio temporal ya confirmado. Este es el paso que
// antes bloqueaba el registrador: un árbol heredado replica la ruta de la URL por solicitud y
// puede contener cientos de miles de archivos pequeños, y toda la eliminación se ejecutaba con
// el lock de escritura tomado. En este punto las filas ya no existen, así que perder esto por un
// apagado deja basura en _delete_staging, nunca un estado inconsistente.
func (t *Traffic) reapStage(stageDir string) {
	if stageDir == "" {
		return
	}
	t.reaping.Go(func() {
		if err := os.RemoveAll(stageDir); err != nil {
			log.Printf("[traffic] falló la limpieza del directorio de tráfico histórico %s: %v", stageDir, err)
		}
	})
}

// DeleteHostsExact elimina los intercambios registrados de un conjunto de hosts EXACTOS (la ruta
// por lotes para el borrado con selección múltiple de la página): filas del índice + árbol de
// archivos de cada host, y luego una pasada de GC de blobs. Coincidencia exacta, a diferencia de
// la subcadena de DeleteHost, así que elegir "api.example.com" nunca arrastra
// "api.example.com.cn". Devuelve las filas borradas. Los hosts duplicados no causan problemas
// (borrados idempotentes, una sola pasada por árbol).
func (t *Traffic) DeleteHostsExact(hosts []string) (int64, error) {
	stage, err := t.StageDeleteHostsExact(hosts)
	if err != nil {
		return 0, err
	}
	deleted := stage.Deleted()
	if err := stage.Commit(); err != nil {
		return deleted, err
	}
	return deleted, nil
}

// HostDeleteStage mantiene abierta la transacción de borrado de SQLite para poder coordinar el
// borrado de una tarea con PostgreSQL: el lado del tráfico se prepara aquí y solo se confirma
// cuando la transacción propia de quien lo llama tuvo éxito. El lock de escritura de Traffic se
// mantiene hasta Commit o Rollback, así que ningún registrador puede agregar filas ni una
// referencia a un blob de un host que se está borrando. Revertir es solo un rollback de la
// transacción, ahora que no se mueve nada en disco.
type HostDeleteStage struct {
	traffic  *Traffic
	tx       *sql.Tx
	stageDir string
	moves    []stagedTrafficPath
	deleted  int64
	done     bool
}

// Deleted informa el número de filas de intercambios seleccionadas por esta preparación.
func (s *HostDeleteStage) Deleted() int64 {
	if s == nil {
		return 0
	}
	return s.deleted
}

// StageDeleteHostsExact prepara un borrado reversible por host exacto. Quien la llama debe
// terminar toda preparación exitosa con Commit o Rollback.
func (t *Traffic) StageDeleteHostsExact(hosts []string) (*HostDeleteStage, error) {
	return t.stageDeleteHostsExact(hosts, 0, 0)
}

// StageDeleteHostsExactForArchive vincula el borrado reversible del tráfico a un archivo de
// tarea persistente. La recuperación al arrancar usa archiveCommitted para decidir si una
// preparación interrumpida debe completarse o revertirse.
func (t *Traffic) StageDeleteHostsExactForArchive(hosts []string, archiveID, taskID int64) (*HostDeleteStage, error) {
	if archiveID <= 0 || taskID <= 0 {
		return nil, errors.New("archive and task ids must be positive")
	}
	return t.stageDeleteHostsExact(hosts, archiveID, taskID)
}

func (t *Traffic) stageDeleteHostsExact(hosts []string, archiveID, taskID int64) (*HostDeleteStage, error) {
	t.wmu.Lock()
	stage := &HostDeleteStage{traffic: t}
	fail := func(cause error) (*HostDeleteStage, error) {
		if rollbackErr := stage.rollbackLocked(); rollbackErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("revertir el borrado de tráfico: %w", rollbackErr))
		}
		return nil, cause
	}
	abort := func(cause error) (*HostDeleteStage, error) {
		t.wmu.Unlock()
		stage.done = true
		return nil, cause
	}

	unique := make([]string, 0, len(hosts))
	seen := make(map[string]struct{}, len(hosts))
	for _, host := range hosts {
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		unique = append(unique, host)
	}

	// Los hosts exactos se conocen de antemano, así que sus directorios se derivan directamente en
	// lugar de consultarse: un host cuyas filas del índice ya desaparecieron aún puede tener un
	// directorio huérfano que este borrado debe llevarse.
	legacy := make([]string, 0, len(unique))
	for _, h := range unique {
		legacy = append(legacy, filepath.Join(t.dir, sanitize(h)))
	}

	tx, err := t.db.Begin()
	if err != nil {
		return abort(err)
	}
	stage.tx = tx
	for _, h := range unique {
		n, err := t.deleteWhere(tx, `host=?`, h)
		if err != nil {
			return fail(err)
		}
		stage.deleted += n
	}

	stage.stageDir, stage.moves, err = t.stageTreesForArchive(legacy, unique, archiveID, taskID)
	if err != nil {
		return fail(err)
	}
	return stage, nil
}

// RecoverHostDeleteStages resuelve los movimientos del sistema de archivos que dejó la salida
// del proceso. SQLite revierte las transacciones abiertas al reiniciar, mientras que el callback
// proporcionado identifica los archivos de tareas cuya compactación en PostgreSQL ya se confirmó.
func (t *Traffic) RecoverHostDeleteStages(archiveCommitted func(int64, int64) (bool, error)) error {
	if t == nil {
		return nil
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	parent := filepath.Join(t.dir, "_delete_staging")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	needsGC := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		stageDir := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(stageDir, hostDeleteStageJournalName))
		if os.IsNotExist(err) {
			// Las versiones anteriores no guardaban información suficiente para una recuperación sin
			// pérdidas. Conserva el directorio para inspección manual.
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var journal hostDeleteStageJournal
		if err := json.Unmarshal(raw, &journal); err != nil {
			errs = append(errs, fmt.Errorf("leer el registro temporal de tráfico %s: %w", stageDir, err))
			continue
		}
		if journal.Version != 1 {
			errs = append(errs, fmt.Errorf("El registro temporal de tráfico %s tiene una versión %d no admitida", stageDir, journal.Version))
			continue
		}
		moves := make([]stagedTrafficPath, 0, len(journal.Moves))
		for _, move := range journal.Moves {
			if !pathWithin(t.dir, move.Source) || !pathWithin(stageDir, move.Staged) {
				errs = append(errs, fmt.Errorf("El registro temporal de tráfico contiene una ruta fuera de los límites: %s", stageDir))
				moves = nil
				break
			}
			if _, err := os.Lstat(move.Staged); err == nil {
				moves = append(moves, stagedTrafficPath{source: move.Source, staged: move.Staged})
			} else if !os.IsNotExist(err) {
				errs = append(errs, err)
				moves = nil
				break
			}
		}
		if moves == nil {
			continue
		}
		committed := false
		if journal.ArchiveID > 0 {
			if archiveCommitted == nil {
				errs = append(errs, fmt.Errorf("El archivo de tráfico %d no tiene un resolutor de estado", journal.ArchiveID))
				continue
			}
			committed, err = archiveCommitted(journal.ArchiveID, journal.TaskID)
			if err != nil {
				errs = append(errs, err)
				continue
			}
		} else if len(journal.Hosts) > 0 {
			committed, err = t.hostsHaveNoExchanges(journal.Hosts)
			if err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if !committed {
			if err := restoreTrees(stageDir, moves); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := t.deleteArchivedHosts(journal.Hosts); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.RemoveAll(stageDir); err != nil {
			errs = append(errs, err)
			continue
		}
		needsGC = true
	}
	if needsGC {
		t.reclaim()
		if err := t.gcBlobs(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (t *Traffic) hostsHaveNoExchanges(hosts []string) (bool, error) {
	for _, host := range hosts {
		var count int
		if err := t.db.QueryRow(`SELECT count(*) FROM exchanges WHERE host=?`, host).Scan(&count); err != nil {
			return false, err
		}
		if count > 0 {
			return false, nil
		}
	}
	return true, nil
}

func (t *Traffic) deleteArchivedHosts(hosts []string) error {
	tx, err := t.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	for _, host := range hosts {
		if _, err := t.deleteWhere(tx, `host=?`, host); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func pathWithin(root, candidate string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	candidateAbs, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(rootAbs, candidateAbs)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// Rollback descarta el borrado preparado y deja intacto el almacén de tráfico.
func (s *HostDeleteStage) Rollback() error {
	if s == nil || s.done {
		return nil
	}
	return s.rollbackLocked()
}

func (s *HostDeleteStage) rollbackLocked() error {
	if s == nil || s.done {
		return nil
	}
	var errs []error
	if s.tx != nil {
		if err := s.tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			errs = append(errs, fmt.Errorf("revertir el índice de tráfico: %w", err))
		}
	}
	if err := restoreTrees(s.stageDir, s.moves); err != nil {
		errs = append(errs, err)
	}
	s.done = true
	s.traffic.wmu.Unlock()
	return errors.Join(errs...)
}

// Commit hace permanente el borrado preparado. SQLite solo se confirma después de que quien lo
// llama haya confirmado el borrado de la tarea en PostgreSQL.
func (s *HostDeleteStage) Commit() error {
	if s == nil || s.done {
		return nil
	}
	if err := s.tx.Commit(); err != nil {
		// Un commit fallido de SQLite normalmente revierte la transacción. Restaura los árboles para que
		// el almacén de tráfico siga siendo internamente consistente y recuperable.
		restoreErr := restoreTrees(s.stageDir, s.moves)
		s.done = true
		s.traffic.wmu.Unlock()
		return errors.Join(fmt.Errorf("confirmar el borrado del índice de tráfico: %w", err), restoreErr)
	}
	// Eliminar los árboles apartados es lo que antes mantenía el lock de escritura durante horas;
	// ahora se ejecuta en segundo plano, mientras que la recolección de abajo solo necesita que
	// estén fuera del árbol vivo, algo que el cambio de nombre al apartarlos ya garantizó.
	s.traffic.reapStage(s.stageDir)
	s.traffic.reclaim()
	var errs []error
	if err := s.traffic.gcBlobs(); err != nil {
		errs = append(errs, fmt.Errorf("recuperar los blobs de tráfico: %w", err))
	}
	s.done = true
	s.traffic.wmu.Unlock()
	return errors.Join(errs...)
}

// indexBytes es la huella real del índice en disco: la base de datos más su write-ahead log y el
// archivo de memoria compartida, porque eso es lo que un operador ve que ocupa el directorio de
// datos.
func (t *Traffic) indexBytes() int64 {
	base := filepath.Join(t.dir, "_index", "index.sqlite")
	var total int64
	for _, p := range []string{base, base + "-wal", base + "-shm"} {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}

// reclaim devuelve al sistema de archivos el espacio liberado por un borrado. Borrar filas solo
// las hace invisibles: SQLite encadena sus páginas en un freelist, y borrar del índice de texto
// completo contentless_delete escribe tombstones en lugar de eliminar los postings que ocultan.
// Ninguna de las dos cosas reduce un solo byte en disco, y como los cuerpos menores que
// maxInlineBody viven en ese mismo archivo, una instalación que captura mucho termina ocupando
// mucho más que el tráfico que aún tiene.
//
// El trabajo se hace en segundo plano, en pasos limitados que sueltan el lock de escritura entre
// uno y otro, porque es proporcional a lo borrado: liberar varios gigabytes con un solo lock
// bloquearía record(), que go-mitmproxy llama antes de responder al cliente, y por tanto
// bloquearía las solicitudes que se están registrando. Es seguro llamarla con wmu tomado: la
// pasada en segundo plano simplemente lo espera.
//
// Todo se hace en la medida de lo posible. No recuperar espacio cuesta disco, nunca corrección,
// así que los errores se registran en el log y el siguiente borrado reanuda el trabajo.
func (t *Traffic) reclaim() {
	if !t.reclaiming.CompareAndSwap(false, true) {
		return // una pasada a la vez; una segunda solo competiría por el lock
	}
	t.reaping.Go(func() {
		defer t.reclaiming.Store(false)
		// Una conexión fijada para toda la pasada: una recuperación larga emite cientos de sentencias, y
		// dejar que el pool asigne a cada una una conexión distinta generaría rotación de conexiones y
		// separaría las lecturas del freelist, que deciden cuándo parar, del vacuum que miden.
		ctx := context.Background()
		conn, err := t.db.Conn(ctx)
		if err != nil {
			log.Printf("[traffic] falló la recuperación de espacio del índice (obtener la conexión): %v", err)
			return
		}
		defer conn.Close()
		deadline := time.Now().Add(reclaimBudget)
		merges := reclaimMergeSteps
		for step := 0; ; step++ {
			t.wmu.Lock()
			progressed, err := t.reclaimChunk(ctx, conn, &merges)
			t.wmu.Unlock()
			if err != nil {
				log.Printf("[traffic] falló la recuperación de espacio del índice: %v", err)
				return
			}
			if !progressed {
				break
			}
			if t.stopping() {
				return // el apagado no debe esperar a que se agote el presupuesto restante
			}
			if step+1 >= reclaimMaxSteps {
				log.Printf("[traffic] la recuperación de espacio del índice quedó incompleta (se usó el límite de %d pasos); continuará en el próximo borrado", reclaimMaxSteps)
				return
			}
			if time.Now().After(deadline) {
				log.Printf("[traffic] la recuperación de espacio del índice quedó incompleta (se usó el presupuesto de %s); continuará en el próximo borrado", reclaimBudget)
				return
			}
		}
		// Truncar el log es lo que hace visible la recuperación en disco: en modo WAL las páginas
		// liberadas se registran primero ahí, y un checkpoint PASSIVE dejaría el propio log en su
		// tamaño máximo alcanzado.
		t.wmu.Lock()
		defer t.wmu.Unlock()
		if _, err := conn.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			log.Printf("[traffic] falló al truncar el WAL: %v", err)
		}
	})
}

// reclaimChunk hace un paso limitado e indica si hubo avance, que es la condición con la que
// itera quien la llama. merges lleva el presupuesto restante de fusiones de texto completo y se
// va gastando aquí. Quien la llama debe tener wmu.
func (t *Traffic) reclaimChunk(ctx context.Context, conn *sql.Conn, merges *int) (bool, error) {
	progressed := false
	if t.fts && *merges > 0 {
		// Un rank negativo es el presupuesto de páginas de fts5 para una fusión incremental.
		if _, err := conn.ExecContext(ctx, `INSERT INTO ex_fts(ex_fts, rank) VALUES('merge', ?)`, -reclaimMergePages); err != nil {
			return false, fmt.Errorf("combinar el índice de texto completo: %w", err)
		}
		*merges--
		progressed = true
	}
	if !t.incrementalVacuum {
		// incremental_vacuum no hace nada, y no avisa, en una base de datos creada con auto_vacuum=0;
		// solo una compactación completa puede convertirla. La fusión del índice de texto completo de
		// arriba sigue valiendo la pena, así que se detiene aquí y no antes.
		return progressed, nil
	}
	var before, after int
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&before); err != nil {
		return false, err
	}
	if before == 0 {
		return progressed, nil
	}
	// El presupuesto es una constante, y los argumentos de PRAGMA no se pueden pasar como parámetros.
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, reclaimChunkPages)); err != nil {
		return false, fmt.Errorf("recuperar las páginas libres del índice: %w", err)
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&after); err != nil {
		return false, err
	}
	// La condición de parada correcta es el avance, no un freelist vacío: incremental_vacuum solo
	// puede liberar las páginas que logra mover al final del archivo, así que un freelist residual
	// que no puede reducir es un resultado normal.
	return progressed || after < before, nil
}

// gcBlobs elimina los blobs que ningún intercambio restante referencia. Las referencias vivas
// provienen de blob_refs, así que la recolección es una consulta más un recorrido del directorio
// de blobs; nunca se lee el cuerpo de un intercambio. También se eliminan los directorios de
// bucket que quedan vacíos; el recolector anterior, que escaneaba archivos, solo borraba archivos
// y dejaba los buckets para siempre. En la medida de lo posible: los errores del recorrido solo
// omiten las entradas afectadas. Quien la llama debe tener wmu para que esto nunca compita con un
// record() simultáneo que escribe un blob nuevo + su referencia.
func (t *Traffic) gcBlobs() error {
	refs := make(map[string]struct{})
	rows, err := t.db.Query(`SELECT DISTINCT hash FROM blob_refs`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return err
		}
		refs[h] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := t.legacyBlobRefs(refs); err != nil {
		return err
	}

	root := filepath.Join(t.dir, "_blobs", "sha256")
	var buckets []string
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			if p != root {
				buckets = append(buckets, p)
			}
			return nil
		}
		h := strings.TrimSuffix(d.Name(), ".bin")
		if _, ok := refs[h]; !ok {
			os.Remove(p)
		}
		return nil
	}); err != nil {
		return err
	}
	// Primero los más profundos, para que un bucket de dos niveles de la estructura anterior
	// desaparezca por completo. Remove falla sin consecuencias en un directorio no vacío:
	// exactamente la protección necesaria para no borrar un bucket que aún contiene blobs vivos.
	sort.Slice(buckets, func(i, j int) bool { return len(buckets[i]) > len(buckets[j]) })
	for _, b := range buckets {
		os.Remove(b)
	}
	return nil
}

// legacyBlobRefs agrega los hashes referenciados por intercambios anteriores a SQLite, cuyos
// cuerpos siguen siendo archivos .http en disco con punteros "@blob sha256:<hex>". Sin esto, la
// primera recolección tras la actualización borraría blobs a los que el historial aún apunta. Se
// omite por completo cuando ya no quedan filas heredadas, que es el estado estable, así que el
// recorrido del árbol es transitorio y no un costo permanente.
func (t *Traffic) legacyBlobRefs(refs map[string]struct{}) error {
	var n int
	if err := t.db.QueryRow(`SELECT COUNT(*) FROM exchanges WHERE path<>''`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	blobRe := regexp.MustCompile(`@blob sha256:([0-9a-f]{64})`)
	return filepath.WalkDir(t.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil // omite las entradas ilegibles
		}
		if d.IsDir() {
			// _blobs/_index/_ca nunca contienen referencias; omite sus subárboles.
			if p != t.dir && strings.HasPrefix(d.Name(), "_") {
				return filepath.SkipDir
			}
			return nil
		}
		if nm := d.Name(); nm != "request.http" && nm != "response.http" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range blobRe.FindAllSubmatch(b, -1) {
			refs[string(m[1])] = struct{}{}
		}
		return nil
	})
}

// query devuelve una página de metadatos de intercambios filtrada por host y/o una subcadena de
// la url. El tamaño de página predeterminado es pequeño a propósito (3) para que los resultados
// de la herramienta sean ligeros, con un máximo de 10; page empieza en 0 (desplazamiento
// page*limit).
func (t *Traffic) query(host, contains, bodyContains string, page, limit int) ([]ExchangeMeta, error) {
	if limit <= 0 {
		limit = 3
	}
	if limit > 10 {
		limit = 10
	}
	if page < 0 {
		page = 0
	}
	q := `SELECT id,ts,host,method,url_template,url,status,content_type,resp_len,path FROM exchanges WHERE 1=1`
	args := []any{}
	if host != "" {
		hostName, port, err := normalizeSearchHost(host)
		if err != nil {
			return nil, err
		}
		q += ` AND host=?`
		args = append(args, hostName)
		if port != "" {
			// Históricamente, las filas registradas guardan URL.Hostname() (sin el puerto), así que se
			// restringe la autoridad de la URL original como respaldo de compatibilidad. De este modo, las
			// capturas nuevas y antiguas comparten el mismo contrato de búsqueda.
			authority := net.JoinHostPort(hostName, port)
			q += ` AND (url LIKE ? OR url LIKE ? OR url LIKE ?)`
			args = append(args,
				"%://"+authority+"/%",
				"%://"+authority+"?%",
				"%://"+authority,
			)
		}
	}
	if contains != "" {
		q += ` AND (url LIKE ? OR url_template LIKE ?)`
		args = append(args, "%"+contains+"%", "%"+contains+"%")
	}
	if b := strings.TrimSpace(bodyContains); b != "" {
		cond, arg, ok := t.ftsFilter(b)
		if !ok {
			if !t.fts {
				return nil, fmt.Errorf("Esta instancia no tiene habilitado el índice de texto completo; no se puede buscar en el cuerpo")
			}
			return nil, fmt.Errorf("La búsqueda en el cuerpo necesita al menos %d caracteres (ahora hay %d)", minTrigram, utf8.RuneCountInString(b))
		}
		q += ` AND ` + cond
		args = append(args, arg)
	}
	q += ` ORDER BY ts DESC LIMIT ? OFFSET ?`
	args = append(args, limit, page*limit)
	rows, err := t.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExchangeMeta
	for rows.Next() {
		var m ExchangeMeta
		if err := rows.Scan(&m.ID, &m.TS, &m.Host, &m.Method, &m.URLTemplate, &m.URL, &m.Status, &m.ContentType, &m.RespLen, &m.Path); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// normalizeSearchHost acepta las formas que los agentes suelen tener a mano y mantiene el host
// guardado (URL.Hostname()) como clave canónica del host. Si se indica un puerto, se aplica a la
// autoridad de la URL para que no se puedan mezclar capturas de distintos servicios en la misma
// IP.
func normalizeSearchHost(raw string) (host, port string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("host es obligatorio")
	}
	if strings.Contains(raw, "://") {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Host == "" {
			return "", "", fmt.Errorf("No se pudo interpretar host: %q", raw)
		}
		host, port = u.Hostname(), u.Port()
	} else if h, p, splitErr := net.SplitHostPort(raw); splitErr == nil {
		host, port = h, p
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
	} else {
		host = raw
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return "", "", fmt.Errorf("No se pudo interpretar host: %q", raw)
	}
	if port != "" {
		p, parseErr := strconv.Atoi(port)
		if parseErr != nil || p < 1 || p > 65535 {
			return "", "", fmt.Errorf("Puerto no válido: %q", port)
		}
		port = strconv.Itoa(p)
	}
	return strings.ToLower(host), port, nil
}

// Tools expone la consulta de tráfico a los agentes de trabajo para que consulten el tráfico ya
// capturado en lugar de volver a pedir el mismo recurso con curl (ahorro de tokens +
// deduplicación).
func (t *Traffic) Tools() []actool.CoreTool {
	allow := func(context.Context, json.RawMessage, permission.Context) permission.Decision {
		return permission.Allowed()
	}
	ro := func(json.RawMessage) bool { return true }

	search := actool.Build(actool.Spec{
		Name:        "traffic_search",
		Description: TrafficSearchDescription,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":          map[string]any{"type": "string", "description": "Filtra por host (obligatorio; p. ej., '107.172.96.177', '107.172.96.177:8082' o 'http://107.172.96.177:8082/path')"},
				"contains":      map[string]any{"type": "string", "description": "Filtra por subcadena de la URL (opcional, p. ej., 'api' / 'login')"},
				"body_contains": map[string]any{"type": "string", "description": "Búsqueda en el texto completo (opcional, mínimo 3 caracteres) de las cabeceras y cuerpos de solicitudes/respuestas, p. ej., 'password' / 'root:x:0' / 'prueba interna'"},
				"limit":         map[string]any{"type": "integer", "description": "Resultados por página, 3 por defecto, máximo 10"},
				"page":          map[string]any{"type": "integer", "description": "Número de página, desde 0, 0 por defecto (orden descendente por ts)"},
			},
			"required": []any{"host"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Host, Contains string
				BodyContains   string `json:"body_contains"`
				Limit          int
				Page           int
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Host) == "" {
				return actool.Errorf("host es obligatorio: indica un host solo, host:puerto o la URL completa para no recorrer toda la base."), nil
			}
			rows, err := t.query(a.Host, a.Contains, a.BodyContains, a.Page, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			gap := t.gapNote(a.Host)
			if len(rows) == 0 {
				return actool.Text("No hay tráfico que coincida." + gap), nil
			}
			// Reducido al índice mínimo: conserva solo los campos necesarios para localizar + el código y la
			// longitud de la respuesta, sin ningún contenido de la respuesta.
			type liteRow struct {
				ID      string `json:"id"`
				Method  string `json:"method"`
				URL     string `json:"url"`
				Status  int    `json:"status"`
				RespLen int    `json:"resp_len"`
			}
			lite := make([]liteRow, 0, len(rows))
			for _, r := range rows {
				lite = append(lite, liteRow{ID: r.ID, Method: r.Method, URL: r.URL, Status: r.Status, RespLen: r.RespLen})
			}
			b, _ := json.Marshal(lite)
			return actool.Text(string(b) + gap), nil
		},
	})

	get := actool.Build(actool.Spec{
		Name:        "traffic_get",
		Description: "Obtiene por id el original de una solicitud/respuesta capturada (si es muy grande se trunca). Úsala junto con traffic_search para no repetir curl.",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string", "description": "id devuelto por traffic_search"}},
			"required":   []any{"id"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct{ ID string }
			_ = json.Unmarshal(in, &a)
			req, resp, err := t.Get(a.ID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("=== REQUEST ===\n" + clip(req, 2500) + "\n\n=== RESPONSE ===\n" + clip(resp, 4000)), nil
		},
	})

	blob := actool.Build(actool.Spec{
		Name:        "traffic_blob",
		Description: "Lee por partes el original de cuerpos muy grandes de solicitud/respuesta. Lo que traffic_get muestra como '…[truncated] @blob sha256:<hash>' está guardado aquí; envía ese hash para obtener el contenido completo. Devuelve 8 KB como máximo por llamada; usa offset para seguir leyendo (el resultado indica la longitud total). Útil para revisar respuestas que superan el umbral de inclusión: copias de seguridad, código fuente filtrado, exportaciones JSON grandes, etc.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hash":   map[string]any{"type": "string", "description": "Los 64 caracteres hexadecimales que siguen a @blob sha256: en traffic_get"},
				"offset": map[string]any{"type": "integer", "description": "Byte inicial, 0 por defecto"},
				"length": map[string]any{"type": "integer", "description": "Bytes por leer, 8192 por defecto y como máximo"},
			},
			"required": []any{"hash"},
		},
		ReadOnly:    ro,
		Permissions: allow,
		Run: func(_ context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Hash   string
				Offset int64
				Length int64
			}
			_ = json.Unmarshal(in, &a)
			if a.Length <= 0 || a.Length > maxBlobRead {
				a.Length = maxBlobRead
			}
			data, total, err := t.BlobRange(a.Hash, a.Offset, a.Length)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(data) == 0 {
				return actool.Text(fmt.Sprintf("El desplazamiento %d supera la longitud del contenido (%d bytes en total).", a.Offset, total)), nil
			}
			head := fmt.Sprintf("[offset=%d leído=%d total=%d]\n", a.Offset, len(data), total)
			if isBinaryBody("", data) {
				return actool.Text(head + "Contenido binario; primeros 512 bytes en hexadecimal:\n" + hex.EncodeToString(clipBytes(data, 512))), nil
			}
			return actool.Text(head + truncateUTF8(data, len(data))), nil
		},
	})

	return []actool.CoreTool{search, get, blob}
}

// SeedToolMetas devuelve las herramientas de tráfico construidas sobre un receptor CERO, para
// inicializar el catálogo de herramientas (solo metadatos: Name/Description/InputSchema). Los
// manejadores capturan el receptor nil, pero nunca se invocan en esta instancia, así que es
// seguro.
func SeedToolMetas() []actool.CoreTool { return (&Traffic{}).Tools() }

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n... [truncado, %d bytes en total; completo en el árbol de archivos de tráfico] ...", len(s))
}
