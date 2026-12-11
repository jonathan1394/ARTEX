package traffic

import (
	"errors"
	"net/url"
	"testing"
	"time"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func TestHostOnly(t *testing.T) {
	cases := map[string]string{
		"example.com:443": "example.com",
		"example.com":     "example.com",
		"10.0.0.1:8080":   "10.0.0.1",
	}
	for in, want := range cases {
		if got := hostOnly(in); got != want {
			t.Errorf("hostOnly(%q)=%q want %q", in, got, want)
		}
	}
}

func TestProxyCausedErr(t *testing.T) {
	proxy := []string{
		"protocol error: received DATA on a HEAD request",
		"http2: server sent GOAWAY",
		"malformed HTTP response",
	}
	target := []string{ // los fallos del lado del objetivo NO deben activar passthrough
		"dial tcp 1.2.3.4:443: connect: connection refused",
		"read: connection reset by peer",
		"context deadline exceeded",
	}
	for _, s := range proxy {
		if !proxyCausedErr(errors.New(s)) {
			t.Errorf("expected proxy-caused: %q", s)
		}
	}
	for _, s := range target {
		if proxyCausedErr(errors.New(s)) {
			t.Errorf("expected NOT proxy-caused: %q", s)
		}
	}
}

func TestMaybePassthroughFlagsHostOnce(t *testing.T) {
	tr := &Traffic{}
	f := &mproxy.Flow{Request: &mproxy.Request{URL: &url.URL{Host: "target.test:443"}}}

	// Error causado por el objetivo → NO marcar (se mantienen MITM + registro).
	tr.maybePassthrough(f, errors.New("connection refused"))
	if tr.tunneled("target.test", time.Now()) {
		t.Fatal("target-caused error must not flag passthrough")
	}

	// Error causado por el proxy → marcar el host para paso transparente.
	tr.maybePassthrough(f, errors.New("protocol error: received DATA on a HEAD request"))
	if !tr.tunneled("target.test", time.Now()) {
		t.Fatal("proxy-caused error must flag passthrough")
	}

	// La regla shouldIntercept usa hostOnly(req.Host); el host de CONNECT lleva un puerto, así que
	// debe resolverse a la misma clave marcada → intercept=false (túnel).
	if !tr.tunneled(hostOnly("target.test:443"), time.Now()) {
		t.Fatal("flagged host must be recognized for the CONNECT form with port")
	}
}
