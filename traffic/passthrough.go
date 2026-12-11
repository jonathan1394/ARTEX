package traffic

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Un host cuya intercepción falló se tuneliza sin registrar solo durante un tiempo. El error
// que lo provoca lo produce la propia respuesta del objetivo, así que una exclusión
// permanente permitiría que un objetivo desactivara su propio registro con una sola respuesta
// defectuosa.
const (
	passBase = time.Minute
	passMax  = 10 * time.Minute
	// maxPassHosts limita la memoria que puede usar un escaneo con muchos hosts defectuosos.
	maxPassHosts = 4096
)

type passEntry struct {
	since    time.Time // primera suspensión
	until    time.Time // fin de la más reciente
	failures int
}

// Gap es un host con un período cuyo tráfico no se registró.
type Gap struct {
	Host     string `json:"host"`
	Since    int64  `json:"since"` // milisegundos unix
	Until    int64  `json:"until"` // milisegundos unix
	Active   bool   `json:"active"`
	Failures int    `json:"failures"`
}

// tunneled indica si host está excluido de la intercepción en este momento.
func (t *Traffic) tunneled(host string, now time.Time) bool {
	t.passMu.Lock()
	defer t.passMu.Unlock()
	e := t.pass[host]
	return e != nil && now.Before(e.until)
}

// suspend excluye a host de la intercepción y devuelve por cuánto tiempo, duplicándolo en cada
// repetición hasta passMax. Devuelve 0 cuando el host ya está suspendido.
func (t *Traffic) suspend(host string, now time.Time) time.Duration {
	t.passMu.Lock()
	defer t.passMu.Unlock()
	e := t.pass[host]
	if e == nil {
		if t.pass == nil {
			t.pass = map[string]*passEntry{}
		}
		if len(t.pass) >= maxPassHosts {
			t.evictOldestGap()
		}
		e = &passEntry{since: now}
		t.pass[host] = e
	} else if now.Before(e.until) {
		return 0
	}
	d := passMax
	if e.failures < 4 {
		d = min(passBase<<e.failures, passMax)
	}
	e.failures++
	e.until = now.Add(d)
	return d
}

func (t *Traffic) evictOldestGap() {
	oldest := ""
	for h, e := range t.pass {
		if oldest == "" || e.until.Before(t.pass[oldest].until) {
			oldest = h
		}
	}
	delete(t.pass, oldest)
}

// Gaps lista los hosts con períodos sin registrar desde el arranque, del más reciente al más
// antiguo.
func (t *Traffic) Gaps() []Gap {
	now := time.Now()
	t.passMu.Lock()
	defer t.passMu.Unlock()
	out := make([]Gap, 0, len(t.pass))
	for h, e := range t.pass {
		out = append(out, Gap{Host: h, Since: e.since.UnixMilli(), Until: e.until.UnixMilli(), Active: now.Before(e.until), Failures: e.failures})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Until != out[j].Until {
			return out[i].Until > out[j].Until
		}
		return out[i].Host < out[j].Host
	})
	return out
}

// gapNote advierte al agente de que el registro del host por el que preguntó (host solo,
// host:port o URL) está incompleto, para que un intercambio faltante no se interprete como
// «nunca se solicitó». Vacío cuando no hay ningún hueco.
func (t *Traffic) gapNote(target string) string {
	host := strings.TrimSpace(target)
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		host = u.Host
	}
	host, _, _ = strings.Cut(host, "/")
	host = hostOnly(host)
	t.passMu.Lock()
	defer t.passMu.Unlock()
	e := t.pass[host]
	if e == nil {
		return ""
	}
	return fmt.Sprintf("\n\n[Aviso] La grabación de %s está incompleta: la intercepción falló %d vez/veces entre %s y %s, y en esos períodos hubo solicitudes sin grabar. Que falte tráfico no demuestra que no se haya enviado.",
		host, e.failures, e.since.Format("15:04:05"), e.until.Format("15:04:05"))
}
