package traffic

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSuspendIsTemporaryAndBacksOff(t *testing.T) {
	tr := &Traffic{}
	now := time.Now()
	want := []time.Duration{1, 2, 4, 8, 10, 10}
	for i, w := range want {
		w *= time.Minute
		if d := tr.suspend("h", now); d != w {
			t.Fatalf("fallo %d: %v, se esperaba %v", i+1, d, w)
		}
		if tr.suspend("h", now) != 0 {
			t.Fatal("un host ya excluido no debe sumar otro fallo")
		}
		if !tr.tunneled("h", now.Add(w-time.Second)) || tr.tunneled("h", now.Add(w)) {
			t.Fatal("la exclusión debe durar exactamente el plazo")
		}
		now = now.Add(w)
	}
	if g := tr.Gaps(); len(g) != 1 || g[0].Failures != len(want) {
		t.Fatalf("huecos: %+v", g)
	}
	for _, target := range []string{"h", "h:8443", "https://h:8443/ruta", "h/ruta"} {
		if !strings.Contains(tr.gapNote(target), "incompleta") {
			t.Errorf("sin aviso para %q", target)
		}
	}
	if n := tr.gapNote("otro"); n != "" {
		t.Errorf("aviso indebido: %s", n)
	}
}

// Una sola respuesta mal formada no debe desactivar el registro para siempre.
func TestRecordingResumesAfterMalformedResponse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	tr, err := Open(t.TempDir(), addr)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	go tr.Start()
	var bad atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if bad.Load() {
			c, _, _ := w.(http.Hijacker).Hijack()
			_, _ = c.Write([]byte("BASURA NO HTTP\r\n\r\n"))
			c.Close()
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, _ := url.Parse(tr.ProxyAddr())
	get := func() bool {
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
		r, err := c.Get(srv.URL)
		if err != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	}
	wait := func(ok func() bool) bool {
		for range 100 {
			if ok() {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}
	count := func(n int) func() bool {
		return func() bool { c, _ := tr.Count(); return int(c) == n }
	}
	if !wait(get) || !wait(count(1)) {
		t.Fatal("la captura normal no funcionó")
	}
	bad.Store(true)
	get()
	bad.Store(false)
	if !wait(func() bool { return tr.tunneled("127.0.0.1", time.Now()) }) {
		t.Fatal("el host debía pasar a modo transparente")
	}
	before, _ := tr.Count()
	if !get() {
		t.Fatal("en modo transparente la solicitud debía llegar al objetivo")
	}
	// Termina el plazo: la grabación se reanuda sola.
	tr.passMu.Lock()
	tr.pass["127.0.0.1"].until = time.Now()
	tr.passMu.Unlock()
	if !get() || !wait(count(int(before)+1)) {
		c, _ := tr.Count()
		t.Fatalf("la grabación no se reanudó: %d registros", c)
	}
}
