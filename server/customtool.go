package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// Este archivo implementa el ejecutor de herramientas personalizadas.
// Las filas de tools con system=false se despachan según kind: command (genera el comando →
// reutiliza el run de bajo nivel de Bash), script (solo Python; escribe un archivo temporal,
// stdin = parámetros en JSON + env TOOL_*, usa el intérprete configurado) y http (solicitud nativa +
// proxy opcional). A diferencia de las herramientas de tráfico/orquestación, no necesitan seed (ya
// están en la tabla tools); se inyectan mediante hostTools y se filtran por vinculación.

// ---------- CRUD de herramientas personalizadas ----------

type customToolReq struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"` // command | script | http
	Exec        json.RawMessage `json:"exec"`
	Deferred    bool            `json:"deferred"`
}

var reToolKey = reAgentKey // misma regla que la clave de agente: empieza con minúscula + minúsculas/dígitos/guion bajo

func (s *Server) pgCreateCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req customToolReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.Key = strings.TrimSpace(req.Key)
	if !reToolKey.MatchString(req.Key) {
		writeErr(w, 400, "key debe empezar con minúscula y contener solo minúsculas, números y guion bajo")
		return
	}
	if req.Kind != "command" && req.Kind != "script" && req.Kind != "http" && req.Kind != "shell" {
		writeErr(w, 400, "kind debe ser command / script / http / shell")
		return
	}
	if req.Kind == "http" && !hasSchemaProps(req.Schema) {
		writeErr(w, 400, "Una herramienta http debe incluir el JSON Schema de sus parámetros (no puede quedar vacío)")
		return
	}
	if exist, _ := pg.GetTool(req.Key); exist != nil {
		writeErr(w, 409, "Esa key ya existe (herramienta integrada o personalizada)")
		return
	}
	if err := pg.CreateCustomTool(&db.Tool{
		Key: req.Key, Description: req.Description, Schema: req.Schema, Agents: req.Agents,
		Enabled: req.Enabled, Kind: req.Kind, Exec: req.Exec, Deferred: req.Deferred,
	}); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"key": req.Key})
}

func (s *Server) pgUpdateCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	existing, err := pg.GetTool(key)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if existing == nil || existing.System {
		writeErr(w, 400, "Solo se pueden editar herramientas personalizadas")
		return
	}
	var req customToolReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Kind != "command" && req.Kind != "script" && req.Kind != "http" && req.Kind != "shell" {
		writeErr(w, 400, "kind debe ser command / script / http / shell")
		return
	}
	if req.Kind == "http" && !hasSchemaProps(req.Schema) {
		writeErr(w, 400, "Una herramienta http debe incluir el JSON Schema de sus parámetros (no puede quedar vacío)")
		return
	}
	if err := pg.UpdateCustomTool(&db.Tool{
		Key: key, Description: req.Description, Schema: req.Schema, Agents: req.Agents,
		Enabled: req.Enabled, Kind: req.Kind, Exec: req.Exec, Deferred: req.Deferred,
	}); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) pgDeleteCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	if err := pg.DeleteCustomTool(key); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": key})
}

// testToolReq es una solicitud de prueba desde el editor: ejecuta la especificación exec dada (quizá
// sin guardar) con parámetros de ejemplo, sin persistir la herramienta. Usa la misma ruta de
// ejecución que una llamada real: corre command/script/http arbitrarios en el servidor, algo que la
// función de herramientas personalizadas ya permite, por lo que no se concede ninguna capacidad nueva.
type testToolReq struct {
	Kind   string          `json:"kind"` // command | script | http
	Exec   json.RawMessage `json:"exec"`
	Params map[string]any  `json:"params"`
}

// pgTestCustomTool ejecuta una especificación exec una vez y devuelve su salida en bruto + el
// indicador de error, para que el editor pueda depurar una herramienta antes de guardarla. Los
// tiempos límite por kind de la especificación exec se siguen aplicando (con sus valores por
// defecto); el tope exterior es una última barrera estricta.
func (s *Server) pgTestCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req testToolReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "El cuerpo de la solicitud no es válido")
		return
	}
	params := req.Params
	if params == nil {
		params = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	tc := &actool.ToolContext{WorkingDir: s.m.dir} // se ejecuta en el directorio del proyecto, como una llamada real
	var res actool.Result
	switch req.Kind {
	case "command":
		res, _ = s.runCommandTool(ctx, req.Exec, params, tc)
	case "script":
		res, _ = s.runScriptTool(ctx, "test", req.Exec, params, tc)
	case "http":
		res, _ = s.runHTTPTool(ctx, req.Exec, params, tc)
	case "shell":
		writeErr(w, 400, "Una herramienta de tipo shell es una declaración del entorno bash; no tiene contenido ejecutable")
		return
	default:
		writeErr(w, 400, "Tipo de herramienta desconocido: "+req.Kind)
		return
	}
	writeJSON(w, 200, map[string]any{"output": res.Flatten(), "is_error": res.IsError})
}

// ---------- Intérprete de Python (detección + guardado en BD + sobrescritura) ----------

const settingPythonInterp = "python_interpreter"

// detectPython busca la ruta absoluta de un intérprete de python (se prefiere python3).
func detectPython() string {
	for _, c := range []string{"python3", "python"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// pythonInterpreter resuelve el intérprete: definido por el usuario > detección automática guardada
// > detección en vivo. "" solo cuando de verdad no se encuentra ninguno.
func (s *Server) pythonInterpreter() string {
	if v, ok, _ := s.m.pg.GetSetting(settingPythonInterp); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return detectPython()
}

// seedPythonInterpreter guarda al arrancar el intérprete detectado automáticamente si no hay uno
// definido (nunca pisa un valor definido por el usuario).
func (s *Server) seedPythonInterpreter() {
	if v, ok, _ := s.m.pg.GetSetting(settingPythonInterp); ok && strings.TrimSpace(v) != "" {
		return
	}
	if p := detectPython(); p != "" {
		_ = s.m.pg.SetSetting(settingPythonInterp, p)
		log.Printf("[custom-tool] Se detectó automáticamente el intérprete de python: %s", p)
	}
}

// ---------- especificación exec ----------

type commandExec struct {
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeout_ms"`
}
type scriptExec struct {
	Code      string `json:"code"`
	TimeoutMs int    `json:"timeout_ms"`
}
type httpExec struct {
	Method            string            `json:"method"`
	URL               string            `json:"url"`
	Headers           map[string]string `json:"headers"`
	Body              string            `json:"body"`
	TimeoutMs         int               `json:"timeout_ms"`
	Proxy             string            `json:"proxy"`
	UseRecordingProxy bool              `json:"use_recording_proxy"`
}

func timeoutOr(ms, def int) time.Duration {
	if ms <= 0 {
		return time.Duration(def) * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}

// ---------- construcción general de herramientas ----------

// customTools construye CoreTools para cada fila de herramienta definida por el usuario
// (system=false). Las herramientas de kind shell son solo avisos del entorno: aparecen en la
// descripción de la herramienta Bash mediante ToolResolve y aquí NO crean entradas que se puedan
// llamar.
func (s *Server) customTools() ([]actool.CoreTool, error) {
	rows, err := s.m.pg.ListCustomTools()
	if err != nil {
		return nil, err
	}
	out := make([]actool.CoreTool, 0, len(rows))
	for _, t := range rows {
		if t.Kind == "shell" {
			continue // ToolResolve se encarga de los avisos de shell → descripción de Bash
		}
		out = append(out, s.buildCustomTool(t))
	}
	return out, nil
}

// buildCustomTool convierte una fila de herramienta personalizada en un CoreTool. Esquema vacío → un
// {args:string} mínimo (herramienta envoltorio), para que las plantillas command/http puedan usar
// {args}.
func (s *Server) buildCustomTool(t *db.Tool) actool.CoreTool {
	schema := ensureSchema(t.Schema)
	key, kind, execRaw := t.Key, t.Kind, t.Exec
	run := func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
		var params map[string]any
		if len(in) > 0 {
			_ = json.Unmarshal(in, &params)
		}
		if params == nil {
			params = map[string]any{}
		}
		switch kind {
		case "command":
			return s.runCommandTool(ctx, execRaw, params, tc)
		case "script":
			return s.runScriptTool(ctx, key, execRaw, params, tc)
		case "http":
			return s.runHTTPTool(ctx, execRaw, params, tc)
		default:
			return actool.Errorf("Tipo de herramienta personalizada desconocido: " + kind), nil
		}
	}
	return actool.Build(actool.Spec{
		Name: key, Description: t.Description, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: run,
	})
}

// hasSchemaProps informa si raw es un objeto JSON-Schema con ≥1 propiedad. Las herramientas http
// requieren un esquema explícito (el envoltorio automático {args} no puede nombrar los marcadores
// {param} de URL/encabezados/cuerpo), así que se rechaza un esquema vacío.
func hasSchemaProps(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	props, _ := m["properties"].(map[string]any)
	return len(props) > 0
}

// ensureSchema devuelve el esquema de la herramienta, o un {args:string} mínimo si no se dio ninguno.
func ensureSchema(raw json.RawMessage) map[string]any {
	var m map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	props, _ := m["properties"].(map[string]any)
	if len(props) > 0 {
		return m
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"args": map[string]any{"type": "string", "description": "Comando/parámetros (texto libre)"},
		},
	}
}

// ---------- command: generar el comando → reutilizar el run de bajo nivel de Bash ----------

func (s *Server) runCommandTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec commandExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Command) == "" {
		return actool.Errorf("command está vacío"), nil
	}
	cmd := renderCommand(spec.Command, params)
	// Reutiliza el mismo run de bajo nivel que usa Bash (mediante Bash CoreTool.Call): hereda
	// automáticamente el piso de seguridad, el tiempo límite, el env de proxy y el desborde de la
	// salida. La herramienta está al mismo nivel que Bash y comparte la capa inferior; no pasa por hacer
	// que el modelo llame a la herramienta Bash.
	bashIn, _ := json.Marshal(map[string]any{"command": cmd})
	if spec.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeoutOr(spec.TimeoutMs, 120000))
		defer cancel()
	}
	return actool.NewBash().Call(ctx, bashIn, tc)
}

// ---------- script (solo Python): archivo temporal + JSON por stdin + env ----------

func (s *Server) runScriptTool(ctx context.Context, key string, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec scriptExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Code) == "" {
		return actool.Errorf("script code está vacío"), nil
	}
	interp := s.pythonInterpreter()
	if interp == "" {
		return actool.Errorf("No hay un intérprete de python configurado ni detectado (configúralo en la configuración del sistema)"), nil
	}
	workDir := s.m.dir
	var sessionEnv []string
	if tc != nil {
		if tc.WorkingDir != "" {
			workDir = tc.WorkingDir
		}
		sessionEnv = tc.Env
	}
	body, err := execPython(ctx, interp, key, spec.Code, params, workDir, sessionEnv, timeoutOr(spec.TimeoutMs, 120000))
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(actool.Capture(tc, body)), nil
}

// execPython escribe el código en un .py temporal dentro de workDir/.tools, lo ejecuta con interp
// pasando el JSON de parámetros por stdin y los parámetros escalares copiados al env TOOL_<NAME>, y
// devuelve stdout+stderr combinados (con una nota de tiempo límite/código de salida). Independiente
// y fácil de probar.
func execPython(ctx context.Context, interp, key, code string, params map[string]any, workDir string, sessionEnv []string, timeout time.Duration) (string, error) {
	toolsDir := filepath.Join(workDir, ".tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(toolsDir, key+"-*.py")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(code); err != nil {
		f.Close()
		return "", err
	}
	f.Close()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(runCtx, interp, tmp)
	c.Dir = workDir
	c.Env = append(os.Environ(), sessionEnv...) // env del proxy de la sesión
	for k, v := range params {                  // los parámetros escalares se copian como TOOL_<NAME>
		if sv, ok := scalarStr(v); ok {
			c.Env = append(c.Env, "TOOL_"+strings.ToUpper(k)+"="+sv)
		}
	}
	pj, _ := json.Marshal(params)
	c.Stdin = bytes.NewReader(pj) // el JSON de parámetros va por stdin
	out, err := c.CombinedOutput()
	body := string(out)
	if runCtx.Err() == context.DeadlineExceeded {
		body += "\n... [terminado por límite de tiempo] ..."
	} else if err != nil {
		body += "\n[exit: " + err.Error() + "]"
	}
	return body, nil
}

// ---------- http: solicitud nativa + proxy ----------

func (s *Server) runHTTPTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec httpExec
	_ = json.Unmarshal(execRaw, &spec)
	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = "GET"
	}
	rawURL := renderTemplate(spec.URL, params, identity)
	if strings.TrimSpace(rawURL) == "" {
		return actool.Errorf("http url está vacío"), nil
	}
	var bodyReader io.Reader
	if spec.Body != "" {
		bodyReader = strings.NewReader(renderTemplate(spec.Body, params, identity))
	}
	runCtx, cancel := context.WithTimeout(ctx, timeoutOr(spec.TimeoutMs, 30000))
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, method, rawURL, bodyReader)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	for k, v := range spec.Headers {
		req.Header.Set(k, renderTemplate(v, params, identity))
	}
	client := &http.Client{Timeout: timeoutOr(spec.TimeoutMs, 30000)}
	if tr := s.httpProxyTransport(spec); tr != nil {
		client.Transport = tr
	}
	resp, err := client.Do(req)
	if err != nil {
		return actool.Errorf("Falló la solicitud: " + err.Error()), nil
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	out := map[string]any{"status": resp.StatusCode, "body": string(respBody)}
	b, _ := json.Marshal(out)
	return actool.Text(actool.Capture(tc, string(b))), nil
}

// httpProxyTransport construye un Transport para la configuración de proxy de la herramienta http, o
// nil (directo). use_recording_proxy enruta por el proxy de grabación y confía en su CA.
func (s *Server) httpProxyTransport(spec httpExec) *http.Transport {
	proxyStr := strings.TrimSpace(spec.Proxy)
	var caFile string
	if spec.UseRecordingProxy {
		if addr := s.m.ProxyAddr(); addr != "" {
			proxyStr = "http://" + addr
			caFile = s.m.ProxyCACert()
		}
	}
	if proxyStr == "" {
		return nil
	}
	pu, err := url.Parse(proxyStr)
	if err != nil {
		return nil
	}
	tr := &http.Transport{Proxy: http.ProxyURL(pu)}
	if caFile != "" {
		if pem, err := os.ReadFile(caFile); err == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(pem) {
				tr.TLSClientConfig = &tls.Config{RootCAs: pool}
			}
		}
	}
	return tr
}

// ---------- funciones auxiliares ----------

func identity(s string) string { return s }

// shellQuote pone un valor entre comillas simples para interpolarlo en la shell de forma segura.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// renderTemplate reemplaza los marcadores {name} con el valor generado de cada parámetro.
// Es una sola pasada: un valor que a su vez contiene "{other}" nunca se vuelve a expandir, lo que
// dejaría el segundo valor dentro de las comillas del primero.
func renderTemplate(tmpl string, params map[string]any, quote func(string) string) string {
	pairs := make([]string, 0, 2*len(params))
	for k, v := range params {
		pairs = append(pairs, "{"+k+"}", quote(valToStr(v)))
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// renderCommand genera una plantilla de comando de shell sin permitir nunca que un valor se
// interprete como código de shell. Los valores viajan como variables asignadas al inicio (entre
// comillas) y cada {name} se convierte en una referencia a su variable, adaptada a las comillas que
// el autor de la plantilla puso alrededor: '{a}', "x/{a}" y "$(cmd {a})" son todos seguros, mientras
// que pegar ahí un valor entre comillas cerraría las comillas del autor.
func renderCommand(tmpl string, params map[string]any) string {
	if runtime.GOOS == "windows" { // PowerShell: sin asignaciones POSIX
		return renderTemplate(tmpl, params, shellQuote)
	}
	const (
		bare = iota
		single
		double
		ansi // $'...'
	)
	state := bare
	var parens []int // estados a los que se vuelve cuando se cierra un ( … ) o $( … )
	vars := map[string]string{}
	var assigns, out strings.Builder
	for i := 0; i < len(tmpl); {
		c := tmpl[i]
		start := i
		if c == '$' && i+1 < len(tmpl) && tmpl[i+1] == '{' {
			start++ // ${name} se acepta como otra forma de escribir {name}
		}
		if tmpl[start] == '{' {
			if end := strings.IndexByte(tmpl[start:], '}'); end > 0 {
				name := tmpl[start+1 : start+end]
				if v, ok := params[name]; ok {
					ref, seen := vars[name]
					if !seen {
						id := fmt.Sprintf("ARTEX_ARG_%d", len(vars))
						ref = "${" + id + "}"
						vars[name] = ref
						fmt.Fprintf(&assigns, "%s=%s; ", id, shellQuote(valToStr(v)))
					}
					switch state {
					case bare:
						out.WriteString(`"` + ref + `"`)
					case double:
						out.WriteString(ref)
					case single:
						out.WriteString(`'"` + ref + `"'`)
					case ansi:
						out.WriteString(`'"` + ref + `"$'`)
					}
					i = start + end + 1
					continue
				}
			}
		}
		switch {
		case c == '\\' && state != single && i+1 < len(tmpl):
			out.WriteByte(c)
			i++
			c = tmpl[i]
		case c == '\'' && state == bare:
			state = single
			if i > 0 && tmpl[i-1] == '$' {
				state = ansi
			}
		case c == '\'' && (state == single || state == ansi):
			state = bare
		case c == '"' && state == bare:
			state = double
		case c == '"' && state == double:
			state = bare
		case c == '(' && (state == bare || state == double && i > 0 && tmpl[i-1] == '$'):
			parens = append(parens, state)
			state = bare
		case c == ')' && state == bare && len(parens) > 0:
			state = parens[len(parens)-1]
			parens = parens[:len(parens)-1]
		}
		out.WriteByte(c)
		i++
	}
	return assigns.String() + out.String()
}

// valToStr genera el valor de un parámetro: los escalares tal cual, los arreglos/objetos como JSON compacto.
func valToStr(v any) string {
	if sv, ok := scalarStr(v); ok {
		return sv
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// scalarStr devuelve (string, true) para valores escalares y ("", false) para arreglos/objetos.
func scalarStr(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return fmt.Sprintf("%t", x), true
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x)), true
		}
		return fmt.Sprintf("%g", x), true
	case nil:
		return "", true
	default:
		return "", false
	}
}
