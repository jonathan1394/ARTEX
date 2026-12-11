package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/norma/llm"
)

// Que un suscriptor se vaya mientras se registran líneas no debe provocar un panic del proceso.
func TestLogSinkUnsubscribeWhileLogging(t *testing.T) {
	s := &logSinkT{cap: 10, subs: map[chan LogLine]struct{}{}}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					s.add(LogLine{Text: "x"})
				}
			}
		}()
	}
	for range 20000 {
		_, unsub := s.subscribe()
		unsub()
		unsub() // idempotente
	}
	close(stop)
	wg.Wait()

	ch, unsub := s.subscribe()
	s.add(LogLine{Text: "hola"})
	if l := <-ch; l.Text != "hola" {
		t.Fatalf("línea recibida: %+v", l)
	}
	unsub()
	if _, ok := <-ch; ok {
		t.Fatal("el canal debía quedar cerrado")
	}
}

func TestLimitBodies(t *testing.T) {
	var read int64
	var readErr error
	h := limitBodies(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		read, readErr = io.Copy(io.Discard, r.Body)
	}))
	for _, c := range []struct {
		path    string
		size    int64
		limited bool
	}{
		{"/api/auth/login", 1 << 10, false},
		{"/api/auth/login", maxAuthBody + 1, true},
		{"/api/auth/init", 200 << 20, true},
		{"/api/workspace/write", 4 << 20, false},
		{"/api/workspace/write", maxAPIBody + 1, true},
		{"/api/workspace/upload", maxAPIBody + 1, false},
	} {
		body := io.LimitReader(zeros{}, c.size)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", c.path, io.NopCloser(body)))
		var tooLarge *http.MaxBytesError
		if got := errors.As(readErr, &tooLarge); got != c.limited {
			t.Errorf("%s con %d bytes: limitado=%v (leídos %d, %v)", c.path, c.size, got, read, readErr)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// Sin importar qué comillas puso el autor alrededor de un marcador, el valor debe llegar al
// comando como simples datos.
func TestRenderCommandNeverRunsValues(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("requiere bash")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "INYECTADO")
	evil := []string{
		"; touch " + marker + " #",
		"$(touch " + marker + ")",
		"`touch " + marker + "`",
		"'; touch " + marker + "; '",
		`"; touch ` + marker + `; "`,
		`\'; touch ` + marker + `; '`,
		"{b}", "{a}", "a\n touch " + marker,
	}
	templates := map[string]string{ // plantilla → salida esperada para a, b
		`printf '%s|%s' {a} {b}`:                    "A|B",
		`printf '%s|%s' '{a}' "{b}"`:                "A|B",
		`printf '%s' "x/{a}/{b}"`:                   "x/A/B",
		`printf '%s' 'x/{a}/{b}'`:                   "x/A/B",
		`printf '%s|%s' ${a} "${b}"`:                "A|B",
		`printf '%s' "$(printf '%s|%s' {a} '{b}')"`: "A|B",
		`printf '%s' $'x\'{a}'{b}`:                  "x'AB",
		`printf '%s' "\"{a}\""{b}`:                  `"A"B`,
		`(printf '%s' "{a}"); printf '%s' {b}`:      "AB",
	}
	for tmpl, want := range templates {
		for _, a := range evil {
			for _, b := range evil {
				cmd := renderCommand(tmpl, map[string]any{"a": a, "b": b})
				out, err := exec.Command("bash", "-c", cmd).CombinedOutput()
				if _, e := os.Stat(marker); e == nil {
					t.Fatalf("inyección con %q a=%q b=%q: %s", tmpl, a, b, cmd)
				}
				exp := strings.NewReplacer("A", a, "B", b).Replace(want)
				if err != nil || string(out) != exp {
					t.Fatalf("%q: salida %q, se esperaba %q (%v)\n%s", tmpl, out, exp, err, cmd)
				}
			}
		}
	}
	// El texto que no es un parámetro queda intacto.
	for _, tmpl := range []string{`awk '{print $1}' f`, `echo ${HOME} {x,y}`, `echo \{a}`} {
		if got := renderCommand(tmpl, map[string]any{"a": "v"}); got != tmpl {
			t.Errorf("%q se alteró: %q", tmpl, got)
		}
	}
}

func TestRenderTemplateSinglePass(t *testing.T) {
	for range 100 {
		got := renderTemplate("{a} {b}", map[string]any{"a": "{b}", "b": "x"}, identity)
		if got != "{b} x" {
			t.Fatalf("se volvió a expandir un valor: %q", got)
		}
	}
}

func TestWorkspaceConfinedToRoot(t *testing.T) {
	base := t.TempDir()
	dir, outside := filepath.Join(base, "data"), filepath.Join(base, "fuera")
	for _, d := range []string{dir, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "jwt.key")
	mustWrite := func(p, c string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(secret, "SECRETO")
	mustWrite(filepath.Join(dir, "nota.txt"), "hola")
	for link, target := range map[string]string{
		"clave": secret, "dir": outside, "rel": "../fuera/jwt.key", "nuevo": filepath.Join(outside, "nuevo"), "interno": "nota.txt",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Skip(err)
		}
	}
	s := &Server{m: &Manager{dir: dir}, skillDir: dir}
	do := func(h http.HandlerFunc, method, url, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
		return rec
	}

	for _, p := range []string{"clave", "dir/jwt.key", "rel", "../fuera/jwt.key"} {
		for name, h := range map[string]http.HandlerFunc{"read": s.wsRead, "download": s.wsDownload} {
			if rec := do(h, "GET", "/?path="+p, ""); rec.Code == 200 || strings.Contains(rec.Body.String(), "SECRETO") {
				t.Errorf("%s %s: %d %s", name, p, rec.Code, rec.Body)
			}
		}
		do(s.wsWrite, "POST", "/", `{"path":"`+p+`","content":"PISADO"}`)
	}
	do(s.wsWrite, "POST", "/", `{"path":"nuevo","content":"x"}`)
	do(s.wsMkdir, "POST", "/", `{"path":"dir/sub"}`)
	do(s.wsDelete, "DELETE", "/?path=dir/jwt.key", "")
	if rec := do(s.wsList, "GET", "/?path=dir", ""); rec.Code == 200 {
		t.Errorf("se listó una carpeta externa: %s", rec.Body)
	}
	upload := func(h http.HandlerFunc, url string) int {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", "subido.txt")
		_, _ = fw.Write([]byte("x"))
		mw.Close()
		req := httptest.NewRequest("POST", url, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec.Code
	}
	upload(s.wsUpload, "/?path=dir")
	if err := os.MkdirAll(filepath.Join(dir, "sessions", "s1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sessions", "s1", "uploads")); err != nil {
		t.Fatal(err)
	}
	if code := upload(s.chatUpload, "/?scope=session&id=s1"); code == 200 {
		t.Error("el adjunto se guardó a través del enlace")
	}
	ents, _ := os.ReadDir(outside)
	if data, _ := os.ReadFile(secret); string(data) != "SECRETO" || len(ents) != 1 {
		t.Fatalf("se modificó la carpeta externa: %q %v", data, ents)
	}

	// El uso normal, incluidos los enlaces internos, sigue funcionando.
	if rec := do(s.wsRead, "GET", "/?path=interno", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "hola") {
		t.Errorf("enlace interno: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.wsWrite, "POST", "/", `{"path":"a/b/c.txt","content":"ok"}`); rec.Code != 200 {
		t.Errorf("escritura normal: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.wsDownload, "GET", "/?path=a/b/c.txt", ""); rec.Code != 200 || rec.Body.String() != "ok" {
		t.Errorf("descarga normal: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.wsList, "GET", "/?path=/a/../a", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"path":"a/b"`) {
		t.Errorf("listado normal: %d %s", rec.Code, rec.Body)
	}
	if code := upload(s.wsUpload, "/?path=a"); code != 200 {
		t.Errorf("carga normal: %d", code)
	}
	if code := upload(s.chatUpload, "/?scope=session&id=s2"); code != 200 {
		t.Errorf("adjunto normal: %d", code)
	}
	// Eliminar un enlace quita el enlace, no aquello a lo que apunta.
	if rec := do(s.wsDelete, "DELETE", "/?path=clave", ""); rec.Code != 200 {
		t.Errorf("borrar enlace: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.wsDelete, "DELETE", "/?path=/", ""); rec.Code == 200 {
		t.Error("se pudo borrar la raíz")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatal(err)
	}
}

func TestSkillFilesConfinedToRoot(t *testing.T) {
	base := t.TempDir()
	skills := filepath.Join(base, "skills")
	if err := os.MkdirAll(filepath.Join(skills, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(base, "jwt.key")
	if err := os.WriteFile(secret, []byte("SECRETO"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(skills, "demo", "x.md")); err != nil {
		t.Skip(err)
	}
	s := &Server{skillDir: skills}
	do := func(h http.HandlerFunc, method, file, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.SetPathValue("name", "demo")
		req.SetPathValue("file", file)
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	if rec := do(s.fsReadFile, "GET", "x.md", ""); rec.Code == 200 {
		t.Errorf("lectura externa: %s", rec.Body)
	}
	if rec := do(s.fsWriteFile, "PUT", "x.md", `{"content":"PISADO"}`); rec.Code == 200 {
		t.Error("escritura externa aceptada")
	}
	if rec := do(s.fsWriteFile, "PUT", "scripts/a.md", `{"content":"ok"}`); rec.Code != 200 {
		t.Errorf("escritura normal: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.fsReadFile, "GET", "scripts/a.md", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ok") {
		t.Errorf("lectura normal: %d %s", rec.Code, rec.Body)
	}
	if rec := do(s.fsReadFile, "GET", "no-existe.md", ""); rec.Code != 404 {
		t.Errorf("archivo inexistente: %d", rec.Code)
	}
	if data, _ := os.ReadFile(secret); string(data) != "SECRETO" {
		t.Fatalf("se pisó el archivo externo: %q", data)
	}
}

func TestPlannerRetryDelay(t *testing.T) {
	for n, want := range map[int]time.Duration{1: 15 * time.Second, 2: 30 * time.Second, 5: 4 * time.Minute, 6: 5 * time.Minute, 1000: 5 * time.Minute} {
		if got := plannerRetryDelay(15*time.Second, n); got != want {
			t.Errorf("fallo %d: %v, se esperaba %v", n, got, want)
		}
	}
}

// failingProvider falla en todas las llamadas y conserva los prompts que recibió.
type failingProvider struct {
	calls   atomic.Int32
	mu      sync.Mutex
	prompts []string
}

func (p *failingProvider) Stream(_ context.Context, r llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.calls.Add(1)
	var b strings.Builder
	for _, m := range r.Messages {
		for _, c := range m.Content {
			b.WriteString(c.Text)
		}
	}
	p.mu.Lock()
	p.prompts = append(p.prompts, b.String())
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("proveedor caído"))
	}
}

func (p *failingProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, errors.New("proveedor caído")
}

// Una ronda fallida conserva los cambios que la dispararon y se reintenta antes del latido.
func TestPlannerRetriesAndKeepsTriggers(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skip(err)
	}
	defer m.Close()
	tk, err := m.CreateTask("reintento", "reintento", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Store.AddGoal(map[string]any{"text": "meta"}, "human"); err != nil {
		t.Fatal(err)
	}
	p := &failingProvider{}
	e := NewEngine(m)
	e.plannerRetry = 200 * time.Millisecond
	pl := agent.NewPlanner(p, "m", m.dir, nil, 0, 0)
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return pl, nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.plannerLoop(ctx, tk) }()
	defer func() { cancel(); <-done }()

	tk.NotifyFinding(1, "hallazgo importante")
	deadline := time.Now().Add(60 * time.Second)
	rounds := func() int { v, _ := e.plannerRound.Load(tk.ID); n, _ := v.(int); return n }
	for rounds() < 3 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if rounds() < 3 {
		t.Fatalf("rondas=%d llamadas=%d: no se reintentó", rounds(), p.calls.Load())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, s := range p.prompts {
		if !strings.Contains(s, "hallazgo importante") {
			t.Errorf("la llamada %d perdió el aviso", i+1)
		}
	}
}

func TestRequeueTriggersKeepsOrder(t *testing.T) {
	tk := &Task{pendingTriggers: []agent.TriggerEvent{{IntentID: 1}, {IntentID: 2}}}
	ev := tk.drainTriggers()
	tk.pendingTriggers = append(tk.pendingTriggers, agent.TriggerEvent{IntentID: 3})
	tk.requeueTriggers(ev)
	got := tk.drainTriggers()
	if len(got) != 3 || got[0].IntentID != 1 || got[2].IntentID != 3 {
		t.Fatalf("orden: %+v", got)
	}
}
