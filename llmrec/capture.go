package llmrec

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

type captureContextKey struct{}

// Capture reúne los cuerpos intactos, tal como viajan por la red, de una llamada lógica al
// LLM. El Recorder lo crea y lo pone en el contexto; el transporte HTTP por el que se conecta
// norma (agent.quotaAwareTransport) lo encuentra ahí y lo llena.
//
// Existe porque todo lo que ve el propio Recorder ya está normalizado:
// llm.CompletionRequest se vuelve a serializar, no es el cuerpo que envió buildBody(), y la
// respuesta llega como StreamEvents decodificados, no como tramas SSE. Para depurar un
// proveedor real, los bytes de la red son la única fuente de verdad.
//
// doStream de norma reintenta la fase de establecimiento de la petición, así que un Stream
// puede emitir varios intentos HTTP. Se conserva cada intento: los descartados (ver
// norma/llm/retry.go, que cierra sin leer los cuerpos que no son finales) son justo lo que
// permite diagnosticar los límites de velocidad y los fallos del gateway.
//
// El transporte escribe desde la goroutine de norma que lee el stream, mientras el Recorder
// toma el snapshot al final del stream, así que todo el estado está protegido con un mutex.
type Capture struct {
	mu       sync.Mutex
	request  string
	attempts []*attempt
}

type attempt struct {
	status int
	body   strings.Builder
}

// NewCapture devuelve un contexto que lleva un Capture nuevo, además del propio Capture.
func NewCapture(ctx context.Context) (context.Context, *Capture) {
	c := &Capture{}
	return context.WithValue(ctx, captureContextKey{}, c), c
}

// CaptureFrom devuelve el Capture asociado a ctx, o nil cuando la captura en crudo está
// desactivada. Quienes llaman deben tolerar nil: la grabación es un interruptor, y los
// proveedores no grabados se conectan por el mismo transporte.
func CaptureFrom(ctx context.Context) *Capture {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(captureContextKey{}).(*Capture)
	return c
}

// SetRequest guarda el cuerpo de la petición saliente. Los reintentos reenvían bytes
// idénticos, así que solo se conserva el cuerpo del primer intento.
func (c *Capture) SetRequest(body string) {
	if c == nil || body == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.request == "" {
		c.request = body
	}
}

// TeeResponse abre un intento nuevo y envuelve rc para que todo lo que se lea de él se copie
// en ese intento. Duplica la lectura en lugar de leer porque una respuesta correcta es un
// stream SSE que debe seguir transmitiéndose a quien llama.
func (c *Capture) TeeResponse(status int, rc io.ReadCloser) io.ReadCloser {
	if c == nil || rc == nil {
		return rc
	}
	a := &attempt{status: status}
	c.mu.Lock()
	c.attempts = append(c.attempts, a)
	c.mu.Unlock()
	return &teeBody{rc: rc, c: c, a: a}
}

// RawRequest devuelve el cuerpo de la petición tal como se envió, o "" si no se capturó nada.
func (c *Capture) RawRequest() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.request
}

// RawResponse devuelve los bytes de la respuesta tal como se recibieron. Un único intento da
// el original intacto (se puede copiar y pegar directamente en una repetición); si hay varios
// intentos, se concatenan precedidos por una línea de encabezado cada uno para que la
// secuencia de reintentos siga siendo legible.
func (c *Capture) RawResponse() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch len(c.attempts) {
	case 0:
		return ""
	case 1:
		return c.attempts[0].body.String()
	}
	var b strings.Builder
	for i, a := range c.attempts {
		fmt.Fprintf(&b, "===== attempt %d/%d — HTTP %d =====\n", i+1, len(c.attempts), a.status)
		body := a.body.String()
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Attempt es el código de estado y los bytes de respuesta de un viaje de ida y vuelta HTTP.
type Attempt struct {
	Status int
	Body   string
}

// Attempts devuelve todos los viajes de ida y vuelta en orden. A diferencia de RawResponse
// (que omite la línea de encabezado cuando hay un solo intento para que los bytes se puedan
// reproducir), esto siempre lleva el código de estado, para quienes deban informar
// "HTTP 401 + body".
func (c *Capture) Attempts() []Attempt {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Attempt, 0, len(c.attempts))
	for _, a := range c.attempts {
		out = append(out, Attempt{Status: a.status, Body: a.body.String()})
	}
	return out
}

// teeBody copia las lecturas en un intento de Capture, protegido por el mutex de Capture para
// que un snapshot tomado a mitad del stream nunca compita con quien escribe.
type teeBody struct {
	rc io.ReadCloser
	c  *Capture
	a  *attempt
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.rc.Read(p)
	if n > 0 {
		t.c.mu.Lock()
		t.a.body.Write(p[:n])
		t.c.mu.Unlock()
	}
	return n, err
}

func (t *teeBody) Close() error { return t.rc.Close() }
