// Package agent conecta agentes planner y de trabajo reales dirigidos por LLM (sobre el
// SDK agent-core) con el grafo dual SQLite.
//
// La configuración del proveedor se lee del entorno para que el sistema funcione con
// cualquier endpoint de formato Anthropic u OpenAI. Si no hay ninguna key configurada,
// FromEnv devuelve ok=false y el motor de exploración queda inactivo (se requiere un LLM).
package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/transcript"
)

// Config describe el backend LLM resuelto a partir del entorno.
type Config struct {
	Format  llm.Format
	BaseURL string
	APIKey  string
	Model   string
	// Proxy envía todas las solicitudes al LLM por la URL de proxy indicada (http/https/socks5,
	// opcionalmente con credenciales user:pass@). Vacío significa conexión directa: NO
	// recurre a las variables de entorno estándar *_PROXY.
	Proxy string
	// RatePerSecond / RatePerMinute limitan la tasa de solicitudes compartida entre TODOS los
	// agentes que usan el proveedor (0 = esa ventana no tiene límite).
	RatePerSecond float64
	RatePerMinute float64
	// ContextWindowK es la ventana de contexto del modelo en K tokens (configurada por el
	// usuario), usada para dimensionar los umbrales de compactación. 0 = valor por defecto; ver
	// CompactionWindow.
	ContextWindowK int
	// ThinkingType controla por separado el campo «interruptor» del razonamiento (thinking.type):
	//   "" = no se envía (por defecto, compatible con modelos que no admiten el campo);
	//   "disabled" = desactivado de forma explícita; "enabled" = activado.
	// Es totalmente independiente de ReasoningEffort: algunas interfaces no tienen el campo
	// thinking y activan el razonamiento solo con el parámetro de intensidad, por eso cada uno se
	// puede configurar por su cuenta.
	ThinkingType string
	// ReasoningEffort controla por separado el campo «intensidad» del razonamiento:
	//   "" = no se envía (por defecto); "low"/"medium"/"high"/"xhigh"/"max" = intensidad correspondiente.
	//   En OpenAI se traduce a reasoning_effort de nivel superior; en Anthropic, a output_config.effort.
	ReasoningEffort string
	// Stream controla si este perfil usa la interfaz de streaming (SSE). true (por defecto) =
	// streaming; false = sin streaming de verdad (envía stream:false, recibe el JSON completo de una
	// vez y pasa por Provider.Complete). El modo sin streaming evita las malas implementaciones de SSE
	// de algunos gateways (frames vacíos, frames perdidos del campo de razonamiento), a costa de perder
	// el progreso en tiempo real y el conteo de tokens en vivo durante la ejecución. Se traduce a
	// agentcore.Options.NonStreaming = !Stream.
	Stream bool
	// MaxTokens es el tope de salida (en tokens) de una sola respuesta. 0 = no se envía el campo y lo
	// decide el valor por defecto del servidor (comportamiento histórico). Es distinto de
	// ContextWindowK: este último es la capacidad total del modelo, solo se usa localmente para
	// calcular los umbrales de compresión y no aparece en la solicitud; este valor se envía en cada
	// solicitud. Se traduce a agentcore.Options.MaxTokens.
	MaxTokens int
	// MaxTokensField elige qué nombre de campo de la solicitud lleva MaxTokens; solo aplica con
	// format=openai:
	//   "" = max_tokens (por defecto); "max_completion_tokens" = campo nuevo.
	// Los modelos de razonamiento de OpenAI (serie o/GPT-5) solo reconocen el segundo y, si reciben
	// max_tokens, devuelven directamente unsupported_parameter; en cambio, la mayoría de los gateways
	// compatibles solo reconoce el primero. Por eso no se infiere automáticamente: el usuario elige
	// según el endpoint.
	MaxTokensField string
	// SessionHeaderKey, cuando no está vacío, hace que cada solicitud al LLM lleve un encabezado HTTP
	// personalizado cuyo nombre es este valor y cuyo contenido es el [session id de la sesión actual]
	// (sesión de chat=conv-<id>, worker=exp<x>-worker-i<intent>, etc.; ver WorkerSessionID). Sirve para
	// ciertos gateways que hacen caché de prompts o enrutamiento persistente según el encabezado
	// session-id. Vacío = no se envía. transcript.WithSessionID pone el valor en el context de la
	// solicitud y el RoundTripper lo lee y lo completa, así que un mismo proveedor compartido también
	// puede enviar valores de encabezado distintos por sesión.
	SessionHeaderKey string
	// Retry contiene los parámetros de reintento ya resueltos de esta configuración (el perfil tiene
	// prioridad → política global → valor integrado; los resuelve el lado server). El significado de las
	// tres capas está en RetryConfig; valor cero = se usan por completo los valores integrados.
	Retry RetryConfig
}

// RetryConfig son los parámetros de reintento que acompañan a una configuración de LLM. La
// «cantidad» tiene la misma semántica en todas las capas: 0 = usa la cantidad integrada por
// defecto; negativo = desactiva los reintentos de esa capa; >0 = usa ese valor. El «intervalo» de
// cada capa: 0 = usa la espera progresiva exponencial original de la capa; >0 = usa en su lugar ese
// intervalo fijo.
type RetryConfig struct {
	// ConnectAttempts/ConnectInterval: reintentos de conexión del SDK (conexión reiniciada/tiempo
	// límite/429/5xx, antes de que empiece el stream); se traducen directamente a
	// llm.Config.MaxRetries / RetryInterval. Por defecto 3 veces, exponencial desde 0.5s (tope 8s).
	ConnectAttempts int
	ConnectInterval time.Duration
	// EmptyAttempts/EmptyInterval: reintentos del SDK ante respuesta vacía (terminó pero sin content
	// block, solo formato openai); se traducen a llm.Config.EmptyResponseRetries / EmptyResponseInterval.
	// Por defecto 2 veces, con la misma escala exponencial.
	EmptyAttempts int
	EmptyInterval time.Duration
	// StreamAttempts/StreamInterval: reintentos de ventana segura con el mismo proveedor, una capa que
	// este proyecto agrega sobre el SDK: solo repite ante stream cortado/sobrecarga/429 dentro del
	// stream cuando «todavía no se entregó ninguna salida a quien llama». El SDK no la ve; la consume
	// server/task_llm.go. Por defecto 2 veces, exponencial desde 0.5s (tope 4s).
	StreamAttempts int
	StreamInterval time.Duration
}

// límites para resolver la ventana de compactación (en K tokens). Por debajo del mínimo, el cálculo
// del umbral (ventana − reserva para el resumen − margen) dejaría de ser positivo y la compactación se
// dispararía en cada turno; por encima del tope no se dispararía nunca.
const (
	defaultWindowK = 200  // sin definir → supone una ventana de 200K (valor por defecto de Claude)
	minWindowK     = 32   // mínimo para que effectiveWindow quede holgadamente positivo
	maxWindowK     = 1000 // tope de 1M tokens (pedido del usuario)
)

// CompactionWindow devuelve la ventana de contexto del modelo en TOKENS para los umbrales de
// compactación, resuelta a partir del tamaño configurado por el usuario (ContextWindowK). 0/sin
// definir → 200K por defecto; en otro caso se ajusta a [32K, 1M] para que la compactación siga siendo
// efectiva.
func (c Config) CompactionWindow() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = defaultWindowK
	}
	if k < minWindowK {
		k = minWindowK
	}
	if k > maxWindowK {
		k = maxWindowK
	}
	return k * 1000
}

// compactionConfig construye la configuración de compactación de agent-core para una ventana de
// contexto en tokens. agentcore.NewSession conecta el generador de resúmenes (mismo proveedor) cuando
// esto se define en Options.Compaction.
func compactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = defaultWindowK * 1000
	}
	return &compaction.Config{ContextWindow: windowTokens}
}

// FromEnv resuelve la configuración del proveedor LLM:
//
//	ARTEX_LLM_PROVIDER = anthropic|openai (por defecto: se infiere de las keys)
//	ARTEX_LLM_MODEL    = id del modelo    (por defecto: según el proveedor)
//	ARTEX_LLM_BASE_URL = endpoint         (opcional)
//	ARTEX_LLM_PROXY    = URL del proxy    (opcional; http/https/socks5)
//	ANTHROPIC_API_KEY / OPENAI_API_KEY         = credenciales
func FromEnv() (Config, bool) {
	prov := os.Getenv("ARTEX_LLM_PROVIDER")
	anthKey := os.Getenv("ANTHROPIC_API_KEY")
	oaiKey := os.Getenv("OPENAI_API_KEY")

	if prov == "" {
		switch {
		case anthKey != "":
			prov = "anthropic"
		case oaiKey != "":
			prov = "openai"
		default:
			return Config{}, false
		}
	}

	c := Config{
		BaseURL: os.Getenv("ARTEX_LLM_BASE_URL"),
		Model:   os.Getenv("ARTEX_LLM_MODEL"),
		Proxy:   strings.TrimSpace(os.Getenv("ARTEX_LLM_PROXY")),
		// Streaming por defecto; ARTEX_LLM_STREAM=false/0/off lo desactiva de forma explícita y usa el modo
		// sin streaming.
		Stream: !isFalsy(os.Getenv("ARTEX_LLM_STREAM")),
	}
	switch prov {
	case "openai":
		c.Format = llm.FormatOpenAI
		c.APIKey = oaiKey
		if c.Model == "" {
			c.Model = "gpt-4o"
		}
	case "openai-responses":
		c.Format = llm.FormatOpenAIResponses
		c.APIKey = oaiKey
		if c.Model == "" {
			c.Model = "gpt-5"
		}
	default:
		c.Format = llm.FormatAnthropic
		c.APIKey = anthKey
		if c.Model == "" {
			c.Model = "claude-opus-4-8"
		}
	}
	if c.APIKey == "" {
		return Config{}, false
	}
	return c, true
}

// ConfigFrom construye un Config a partir de cadenas enviadas por la interfaz (el proveedor por defecto
// es anthropic; el modelo por defecto depende del proveedor). Se recortan los espacios de las entradas y
// la URL base se normaliza a la base de API que espera el proveedor (este agrega por su cuenta la ruta
// del endpoint), así que se tolera una URL de endpoint completa.
func ConfigFrom(provider, model, baseURL, apiKey, proxy string) Config {
	c := Config{
		Model:   strings.TrimSpace(model),
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:  strings.TrimSpace(apiKey),
		Proxy:   strings.TrimSpace(proxy),
		Stream:  true, // streaming por defecto; quien llama lo reemplaza según el perfil
	}
	switch strings.TrimSpace(provider) {
	case "openai":
		c.Format = llm.FormatOpenAI
		// el proveedor agrega "/chat/completions"; se tolera una URL de endpoint completa.
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/chat/completions"), "/")
		if c.Model == "" {
			c.Model = "gpt-4o"
		}
	case "openai-responses":
		c.Format = llm.FormatOpenAIResponses
		// el proveedor agrega "/responses"; se tolera una URL de endpoint completa.
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/responses"), "/")
		if c.Model == "" {
			c.Model = "gpt-5"
		}
	default:
		c.Format = llm.FormatAnthropic
		// el proveedor agrega "/v1/messages".
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/v1/messages"), "/")
		if c.Model == "" {
			c.Model = "claude-opus-4-8"
		}
	}
	return c
}

// isFalsy indica si el valor de una variable de entorno pide explícitamente «desactivado». Vacío o no
// reconocido → false (así, una variable sin definir conserva el streaming por defecto).
func isFalsy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// Provider devuelve el nombre corto del proveedor ("anthropic"/"openai").
func (c Config) Provider() string {
	switch c.Format {
	case llm.FormatOpenAI:
		return "openai"
	case llm.FormatOpenAIResponses:
		return "openai-responses"
	}
	return "anthropic"
}

// NewProvider construye un llm.Provider a partir de la configuración. Cuando se define una tasa, el
// limitador vive en la única instancia del proveedor, de modo que el planner + todos los workers +
// el agente principal (que comparten este proveedor) quedan sujetos a un solo límite de velocidad común.
func (c Config) NewProvider() (llm.Provider, error) {
	client, err := quotaAwareHTTPClient(c.Proxy, c.SessionHeaderKey)
	if err != nil {
		return nil, err
	}
	lc := llm.Config{
		Format:     c.Format,
		BaseURL:    c.BaseURL,
		APIKey:     c.APIKey,
		Model:      c.Model,
		HTTPClient: client,
	}
	// Los campos de interruptor y de intensidad del razonamiento se pasan tal cual, cada uno por su cuenta
	// (vacío = ese campo no se envía). Son independientes: se puede enviar solo thinking.type, solo effort,
	// ambos o ninguno.
	lc.ThinkingType = c.ThinkingType
	lc.ReasoningEffort = c.ReasoningEffort
	// Elección del nombre del campo para el tope de salida (vacío = usa max_tokens). El «valor» del tope no
	// está aquí: va en cada ronda con agentcore.Options.MaxTokens; el proveedor solo decide en qué clave
	// ponerlo.
	lc.MaxTokensField = c.MaxTokensField
	// Los parámetros de reintento tienen la misma semántica que en el SDK (cantidad 0=por
	// defecto/negativo=desactivado, intervalo 0=espera progresiva exponencial/>0=fijo); se pasan tal cual.
	lc.MaxRetries = c.Retry.ConnectAttempts
	lc.RetryInterval = c.Retry.ConnectInterval
	lc.EmptyResponseRetries = c.Retry.EmptyAttempts
	lc.EmptyResponseInterval = c.Retry.EmptyInterval
	if c.RatePerSecond > 0 || c.RatePerMinute > 0 {
		lc.RateLimit = &llm.RateLimit{PerSecond: c.RatePerSecond, PerMinute: c.RatePerMinute}
	}
	return llm.NewProvider(lc)
}

// IsQuotaExhaustedMessage reconoce a propósito solo señales explícitas de saldo, facturación, crédito o
// cuota agotados. Se excluyen los textos genéricos de 429/límite de velocidad, los fallos de
// autenticación, los errores de red y los fallos del servidor.
var nonFailoverHTTPStatus = regexp.MustCompile(`(?:status(?:\s+code)?|http(?:\s+status)?)\s*[=:]?\s*(?:401|403|5\d\d)\b`)
var transientQuotaLimit = regexp.MustCompile(`(?i)(?:\b(?:rpm|tpm|rpd|qps)\b|quota[_\s-]*metric|rate[_\s-]*limit|too many requests|(?:requests?|tokens?)\s+(?:per|/)\s*(?:second|minute)|(?:per|/)\s*(?:second|minute)\s+(?:requests?|tokens?)|generate[_\s-]*requests[_\s-]*per[_\s-]*(?:minute|second)|tokens?[_\s-]*per[_\s-]*(?:minute|second))`)

func IsQuotaExhaustedMessage(message string) bool {
	message = strings.ToLower(message)
	// Los fallos de autenticación/autorización y los 5xx del lado del proveedor nunca provocan rotación,
	// aunque un gateway incluya por casualidad en el cuerpo una frase que parezca de cuota.
	if nonFailoverHTTPStatus.MatchString(message) {
		return false
	}
	// Las API de los proveedores suelen describir un límite de velocidad común como "quota
	// exceeded", en especial las respuestas al estilo de Google que contienen una métrica de cuota.
	// Estos límites se recuperan con el tiempo y deben permanecer en el proveedor actual.
	if transientQuotaLimit.MatchString(message) {
		return false
	}
	markers := []string{
		"insufficient_quota", "quota_exceeded", "quota exceeded", "quota exhausted",
		"exceeded your current quota", "billing_hard_limit_reached",
		"billing hard limit", "billing_not_active", "credit balance", "insufficient credit",
		"insufficient balance", "balance is too low", "payment required", "status 402",
		"余额不足", "额度不足", "额度已用尽", "欠费",
	}
	for _, marker := range markers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	// gRPC RESOURCE_EXHAUSTED se usa tanto para la cuota de la cuenta como para el límite común de tasa de
	// solicitudes. Se conserva como señal explícita de agotamiento solo cuando el mismo error no identifica
	// un límite de velocidad transitorio.
	return strings.Contains(message, "resource_exhausted") &&
		!strings.Contains(message, "rate limit") &&
		!strings.Contains(message, "too many requests")
}

// quotaAwareTransport conserva el comportamiento normal de reintento de Norma, salvo para un 429 cuyo
// cuerpo dice explícitamente que se agotó la cuota/saldo de la cuenta. El bucle de reintentos de Norma
// trata todo 429 como transitorio; normalizar solo esa respuesta a 402 permite que el enrutador de una
// tarea haga failover de inmediato y conserve el cuerpo original de la respuesta para la clasificación
// específica del proveedor y los registros de auditoría.
type quotaAwareTransport struct {
	base http.RoundTripper
	// sessionHeaderKey, cuando no está vacío, es el nombre del encabezado HTTP que lleva cada solicitud; su
	// valor es el session id leído del context de la solicitud. Vacío lo desactiva. Ver
	// Config.SessionHeaderKey.
	sessionHeaderKey string
}

func (t quotaAwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Encabezado de session id personalizado: el nombre lo configura el usuario y el valor es el session id
	// de ESTA ejecución (norma lo guarda en el context con transcript.WithSessionID). Es estable entre los
	// turnos de una sesión y distinto entre sesiones: justo lo que necesita una caché de prompts indexada por
	// sesión. Se omite cuando no hay session id.
	if t.sessionHeaderKey != "" {
		if sid := transcript.SessionIDFrom(req.Context()); sid != "" {
			req.Header.Set(t.sessionHeaderKey, sid)
		}
	}
	// Cuando el registro del LLM está activado, el Recorder pone un Capture en el context para poder guardar
	// los cuerpos tal como viajan por la red. Esta es la única capa que todavía los ve: norma construye
	// internamente el cuerpo de la solicitud y decodifica la respuesta SSE antes de que cualquiera de los dos
	// llegue al grabador.
	capt := llmrec.CaptureFrom(req.Context())
	capt.SetRequest(requestBodySnapshot(req))

	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	// Duplica el flujo en lugar de leerlo: un 200 es un stream SSE que debe seguir transmitiendo. La rama 429
	// de abajo lee a través de este envoltorio, así que su cuerpo llega al capture antes de ser reemplazado.
	resp.Body = capt.TeeResponse(resp.StatusCode, resp.Body)

	if resp.StatusCode != http.StatusTooManyRequests {
		return resp, nil
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	if readErr != nil {
		return resp, nil
	}
	if IsQuotaExhaustedMessage(string(body)) {
		resp.StatusCode = http.StatusPaymentRequired
		resp.Status = "402 Payment Required"
	}
	return resp, nil
}

// requestBodySnapshot copia el cuerpo de una solicitud saliente sin consumirlo.
// norma construye cada solicitud al modelo a partir de un *bytes.Reader, así que net/http completa
// GetBody y la copia no afecta lo que se envía.
func requestBodySnapshot(req *http.Request) string {
	if req.GetBody == nil {
		return ""
	}
	rc, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return ""
	}
	return string(b)
}

func quotaAwareHTTPClient(proxy, sessionHeaderKey string) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		transport.Proxy = nil // vacío=conexión directa, sin recurrir a las variables de entorno HTTP_PROXY/HTTPS_PROXY
	} else {
		proxyURL, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("llm: invalid proxy %q: %w", proxy, err)
		}
		switch proxyURL.Scheme {
		case "http", "https", "socks5":
		case "":
			return nil, fmt.Errorf("llm: proxy %q missing scheme (use http://, https:// or socks5://)", proxy)
		default:
			return nil, fmt.Errorf("llm: unsupported proxy scheme %q (use http, https or socks5)", proxyURL.Scheme)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{Transport: quotaAwareTransport{base: transport, sessionHeaderKey: strings.TrimSpace(sessionHeaderKey)}}, nil
}

// logTestConnection imprime en el log del servidor los códigos de estado HTTP sin procesar y el cuerpo de
// la respuesta de una prueba de conexión, para que «hacer clic en probar» deje un rastro diagnosticable de
// exactamente lo que devolvió el gateway (cuerpos de 401, textos de cuota, frames vacíos), no solo el
// ok/err resumido que muestra la interfaz. Los cuerpos se recortan para que un stream SSE muy extenso no
// inunde el log.
func logTestConnection(c Config, capt *llmrec.Capture) {
	attempts := capt.Attempts()
	if len(attempts) == 0 {
		log.Printf("[llm-test] %s / %s @ %s — no se envió ninguna solicitud HTTP (falló al interpretar la configuración o al conectar)",
			c.Provider(), c.Model, c.BaseURL)
		return
	}
	for i, a := range attempts {
		log.Printf("[llm-test] %s / %s @ %s — intento %d/%d HTTP %d\nCuerpo de la respuesta: %s",
			c.Provider(), c.Model, c.BaseURL, i+1, len(attempts), a.Status, clipBody(a.Body))
	}
}

// clipBody recorta un cuerpo de red para el log. 4K alcanza de sobra para mostrar un JSON de error o el
// inicio de un stream SSE, y a la vez acota una respuesta descontrolada.
func clipBody(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(vacío)"
	}
	const max = 4096
	if len(s) > max {
		return s[:max] + fmt.Sprintf("… (truncado, %d bytes en total)", len(s))
	}
	return s
}

// TestConnection hace una completion real mínima para verificar que el proveedor/modelo/
// endpoint/key realmente funcionan. Devuelve la latencia de ida y vuelta y el texto de
// respuesta del modelo.
func TestConnection(ctx context.Context, c Config) (time.Duration, string, error) {
	prov, err := c.NewProvider()
	if err != nil {
		return 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Captura el mensaje de red sin procesar: en una prueba de conexión lo más importante es ver qué respondió
	// realmente el gateway (código de estado + cuerpo de la respuesta), y eso se pierde cuando norma decodifica
	// la respuesta en StreamEvent. quotaAwareTransport encuentra este Capture en el context y guarda en él el
	// código de estado y el body de cada intento HTTP.
	ctx, capt := llmrec.NewCapture(ctx)
	defer logTestConnection(c, capt)
	// La prueba de conexión es una ruta de un solo envío que no pasa por el bucle de sesión de agentcore, así
	// que nadie agrega un session id al context. Con endpoints que tienen SessionHeaderKey configurado (como
	// opencode zen, que exige el encabezado x-opencode-session y sin él responde 400 MissingSessionID), esto
	// causaría la diferencia de «la conversación funciona, pero al hacer clic en probar da 400». Aquí se agrega
	// un session id aleatorio de un solo uso para que la prueba siga la misma lógica de encabezados que una
	// conversación real; los endpoints sin SessionHeaderKey no lo leen, sin efectos secundarios.
	ctx = transcript.WithSessionID(ctx, "conntest-"+transcript.NewSessionID())
	start := time.Now()
	// MaxTokens debe ser suficiente: los modelos de razonamiento (como deepseek-v4-pro) producen un bloque
	// largo de razonamiento antes de dar la respuesta (medido: incluso con un simple "ping" pueden gastar ~2900
	// tokens). Si solo se dieran 32, el modelo se quedaría en la «fase de razonamiento» hasta chocar con el tope
	// de salida (finish=length) y quedaría truncado; la prueba de conexión contaría como aprobada (err=nil),
	// pero mostraría un revoltijo de «interrumpido/length/resume». Se da presupuesto suficiente para que emita
	// el OK completo y limpio (finish=stop). EscalateMaxTokens queda en false: no se sube el tope ni se
	// reintenta por truncamiento, para evitar un gasto inútil en un bucle de resume.
	reply, err := agentcore.Run(ctx, agentcore.Options{
		Provider:       prov,
		SystemPrompt:   []string{"Esto es una prueba de conexión. Responde únicamente con los dos caracteres OK, sin razonar, sin explicar y sin nada más."},
		PermissionMode: acperm.ModeBypass,
		MaxTurns:       1,
		MaxTokens:      8192,
		NonStreaming:   !c.Stream, // prueba la conexión con el modo real de envío y recepción de este perfil
	}, "ping")
	lat := time.Since(start)
	if err != nil {
		return lat, "", err
	}
	// err==nil no basta: de verdad ocurre que la solicitud funciona pero el modelo no emite ni una palabra (el
	// razonamiento consume todo el presupuesto, la política de seguridad se traga el texto, la capa de
	// compatibilidad pierde el content). En una sesión, esa configuración equivale a «no responde», pero la
	// prueba reportaría éxito: justo la diferencia que esto busca eliminar. Sin texto visible, siempre se
	// considera un fallo.
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return lat, "", fmt.Errorf("El modelo no devolvió contenido (la solicitud llegó, pero la respuesta no incluyó texto)")
	}
	return lat, reply, nil
}
