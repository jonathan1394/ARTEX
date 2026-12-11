// Package intercept implementa la capa configurable por el usuario que intercepta llamadas a
// herramientas. Las reglas se cargan de la base de datos, se guardan en caché en memoria y se
// evalúan por orden de prioridad (primero la más alta) en cada evento PreToolUse. Se admiten
// tres acciones:
//
//   - allow: permite la llamada de inmediato y omite las reglas de menor prioridad.
//   - deny:  bloquea la llamada y devuelve un mensaje al modelo.
//   - ask:   bloquea la llamada, crea un registro intercept_pending, escribe una
//     actividad en la conversación activa y luego espera a que el usuario apruebe o
//     rechace mediante el endpoint /api/intercept/pending/{id}/decide.
//
// El comportamiento del tiempo límite se puede configurar en ejecución con SetTimeoutConfig.
package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
)

// ctxKey es el tipo no exportado de la clave de contexto, para evitar colisiones.
type ctxKey int

// ConvIDKey guarda el ID de la conversación activa en un context.Context para que el
// interceptor pueda asociar los registros pendientes "ask" con la conversación correcta.
const ConvIDKey ctxKey = 0

// WithConvID devuelve un contexto hijo que lleva convID.
func WithConvID(ctx context.Context, convID int64) context.Context {
	return context.WithValue(ctx, ConvIDKey, convID)
}

// ConvIDFromContext extrae el ID de la conversación (0 si no está).
func ConvIDFromContext(ctx context.Context) int64 {
	v, _ := ctx.Value(ConvIDKey).(int64)
	return v
}

// taskCtxKey es un tipo de clave no exportado aparte, para los valores de contexto de tareas.
type taskCtxKey int

const (
	taskInfoCtxKey taskCtxKey = 1
	taskEmitCtxKey taskCtxKey = 2
)

type taskCtxInfo struct{ taskID, agentName string }

// WithTaskContext inyecta en ctx los metadatos de la tarea y una función emit, para que
// HandleAsk pueda etiquetar los registros pendientes y escribir actividades
// intercept_request en el stream de exploración de la tarea (así aparecen en línea en las
// transcripciones de la sesión).
func WithTaskContext(ctx context.Context, taskID, agentName string, emit func(db.Activity)) context.Context {
	ctx = context.WithValue(ctx, taskInfoCtxKey, taskCtxInfo{taskID, agentName})
	if emit != nil {
		ctx = context.WithValue(ctx, taskEmitCtxKey, emit)
	}
	return ctx
}

func taskInfoFromCtx(ctx context.Context) (taskID, agentName string) {
	if v, ok := ctx.Value(taskInfoCtxKey).(taskCtxInfo); ok {
		return v.taskID, v.agentName
	}
	return "", ""
}

func taskEmitFromCtx(ctx context.Context) func(db.Activity) {
	f, _ := ctx.Value(taskEmitCtxKey).(func(db.Activity))
	return f
}

// compiledRule es una InterceptRule con la regex ya compilada (nil en reglas de tipo string).
type compiledRule struct {
	db.InterceptRule
	re *regexp.Regexp
}

// pendingManager sigue las solicitudes "ask" en curso mediante un canal por solicitud.
type pendingManager struct {
	mu sync.Mutex
	ch map[int64]chan bool
}

func newPendingManager() *pendingManager { return &pendingManager{ch: map[int64]chan bool{}} }

func (p *pendingManager) add(id int64) chan bool {
	ch := make(chan bool, 1)
	p.mu.Lock()
	p.ch[id] = ch
	p.mu.Unlock()
	return ch
}

func (p *pendingManager) resolve(id int64, allowed bool) {
	p.mu.Lock()
	ch, ok := p.ch[id]
	delete(p.ch, id)
	p.mu.Unlock()
	if ok {
		ch <- allowed
	}
}

func (p *pendingManager) remove(id int64) {
	p.mu.Lock()
	delete(p.ch, id)
	p.mu.Unlock()
}

// Reviewer ejecuta el juez LLM de respaldo para una llamada a herramienta y devuelve su
// veredicto como una Decision (Action ∈ allow|ask|deny; un Action vacío significa que no se
// pudo analizar la respuesta). Lo inyecta la capa server para que el paquete intercept no
// tenga ninguna dependencia de llm. profileID == 0 significa «usar el perfil activo/por
// defecto».
type Reviewer func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error)

// Interceptor carga las reglas de intercepción de la base de datos y las evalúa en las
// llamadas a herramientas. Es seguro para uso concurrente.
type Interceptor struct {
	db           *db.DB
	mu           sync.RWMutex
	cached       []compiledRule  // ordenadas por priority DESC; nil significa que aún no se cargaron
	enabledTools map[string]bool // nil significa que aún no se cargó
	pending      *pendingManager
	reviewer     Reviewer // nil = juez LLM de respaldo no conectado
}

// SetReviewer instala el callback del juez LLM de respaldo. Pasar nil lo desactiva.
func (i *Interceptor) SetReviewer(r Reviewer) {
	i.mu.Lock()
	i.reviewer = r
	i.mu.Unlock()
}

// defaultEnabledTools es el conjunto fijo en el código de herramientas que entran en el
// sistema de reglas de intercepción cuando no se ha guardado el ajuste
// intercept_enabled_tools.
var defaultEnabledTools = []string{
	"Bash", "WebFetch", "web_search",
	"shell_open", "shell_send",
	"Write", "Edit", "MultiEdit",
}

// New crea un Interceptor respaldado por d. La caché de reglas se carga de forma diferida en
// el primer uso.
func New(d *db.DB) *Interceptor {
	return &Interceptor{db: d, pending: newPendingManager()}
}

// Invalidate borra la caché de reglas en memoria y la caché de herramientas habilitadas.
// La siguiente llamada a Match o IsToolEnabled recargará desde la base de datos.
// Llama a esto después de cualquier operación CRUD sobre reglas o configuración de
// herramientas.
func (i *Interceptor) Invalidate() {
	i.mu.Lock()
	i.cached = nil
	i.enabledTools = nil
	i.mu.Unlock()
}

func (i *Interceptor) loadLocked() error {
	rules, err := i.db.ListInterceptRules()
	if err != nil {
		return err
	}
	var out []compiledRule
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr := compiledRule{InterceptRule: r}
		if r.MatchType == "regex" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				continue // omitir reglas con una regex incorrecta en lugar de fallar
			}
			cr.re = re
		}
		out = append(out, cr)
	}
	i.cached = out

	// Cargar de los ajustes el conjunto de herramientas habilitadas; si no existe, usar los
	// valores por defecto fijos en el código.
	val, ok, _ := i.db.GetSetting("intercept_enabled_tools")
	if !ok {
		m := make(map[string]bool, len(defaultEnabledTools))
		for _, n := range defaultEnabledTools {
			m[n] = true
		}
		i.enabledTools = m
	} else {
		var names []string
		if json.Unmarshal([]byte(val), &names) != nil {
			i.enabledTools = map[string]bool{}
		} else {
			m := make(map[string]bool, len(names))
			for _, n := range names {
				m[n] = true
			}
			i.enabledTools = m
		}
	}
	return nil
}

func (i *Interceptor) rules() ([]compiledRule, error) {
	i.mu.RLock()
	if i.cached != nil {
		out := i.cached
		i.mu.RUnlock()
		return out, nil
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cached != nil {
		return i.cached, nil
	}
	if err := i.loadLocked(); err != nil {
		return nil, err
	}
	return i.cached, nil
}

// IsToolEnabled devuelve true si la herramienta indicada está en el conjunto habilitado para
// intercepción (es decir, si debe entrar en la vía de comparación con reglas). Usa el mismo
// patrón de lock con doble comprobación que rules().
func (i *Interceptor) IsToolEnabled(name string) bool {
	i.mu.RLock()
	if i.enabledTools != nil {
		v := i.enabledTools[name]
		i.mu.RUnlock()
		return v
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.enabledTools == nil {
		_ = i.loadLocked()
	}
	return i.enabledTools[name]
}

// GetEnabledTools devuelve la lista ordenada de nombres de herramientas configuradas en este
// momento para entrar en el sistema de reglas de intercepción. Cuando el ajuste nunca se ha
// guardado, se devuelve la lista por defecto fija en el código.
func (i *Interceptor) GetEnabledTools() ([]string, error) {
	val, ok, err := i.db.GetSetting("intercept_enabled_tools")
	if err != nil {
		return nil, err
	}
	if !ok {
		out := make([]string, len(defaultEnabledTools))
		copy(out, defaultEnabledTools)
		return out, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(val), &names); err != nil {
		return []string{}, nil
	}
	return names, nil
}

// SetEnabledTools persiste la lista de nombres de herramientas que deben entrar en el sistema
// de reglas de intercepción y luego invalida la caché para que la siguiente llamada tome la
// lista nueva.
func (i *Interceptor) SetEnabledTools(tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if err := i.db.SetSetting("intercept_enabled_tools", string(b)); err != nil {
		return err
	}
	i.Invalidate()
	return nil
}

// Decision es el resultado de una coincidencia correcta con una regla.
type Decision struct {
	ModelInput       json.RawMessage
	ModelInputDigest string
	ModelFallback    bool
	RuleName         string
	ConfigDigest     string
	ProfileID        int64
	Action           string // "allow" | "deny" | "ask"
	Message          string
	RuleID           int64
	TimeoutEnabled   bool
	TimeoutSeconds   int
	TimeoutAction    string // "deny" | "allow"
}

// --- Juez LLM de respaldo ---

// Claves de ajustes del juez (guardadas en la tabla clave-valor settings). Ver docs §3.
const (
	settingJudgeEnabled          = "llm_judge_enabled"
	settingJudgeProfileID        = "llm_judge_profile_id"
	settingJudgePrompt           = "llm_judge_prompt"
	settingJudgeTimeoutSecs      = "llm_judge_timeout_seconds"
	settingJudgeFailAction       = "llm_judge_fail_action"
	settingJudgeAskTimeoutSecs   = "llm_judge_ask_timeout_seconds"
	settingJudgeAskTimeoutAction = "llm_judge_ask_timeout_action"
)

// Valores por defecto del juez.
const (
	defaultJudgeTimeoutSecs      = 15
	defaultJudgeFailAction       = "allow"
	defaultJudgeAskTimeoutSecs   = 300
	defaultJudgeAskTimeoutAction = "deny"
)

// JudgeConfig es la configuración resuelta del juez LLM de respaldo. Prompt nunca está vacío
// (si falta, se usa DefaultJudgePrompt).
type JudgeConfig struct {
	Enabled           bool   `json:"enabled"`
	ProfileID         int64  `json:"profile_id"` // 0 = seguir el activo/por defecto
	Prompt            string `json:"prompt"`
	TimeoutSeconds    int    `json:"timeout_seconds"`
	FailAction        string `json:"fail_action"` // allow|ask|deny
	AskTimeoutSeconds int    `json:"ask_timeout_seconds"`
	AskTimeoutAction  string `json:"ask_timeout_action"` // allow|deny
}

// judgeConfig lee la configuración del juez desde los ajustes y aplica los valores por defecto
// a las claves faltantes o no válidas. Se lee de nuevo en cada juicio de respaldo: la llamada
// al LLM que sigue cuesta muchísimo más que unas pocas lecturas clave-valor, y leer siempre lo
// actual evita una vía de invalidación de caché.
func (i *Interceptor) judgeConfig() JudgeConfig {
	c := JudgeConfig{
		Enabled:           i.db.GetBool(settingJudgeEnabled, false),
		ProfileID:         int64(i.getSettingInt(settingJudgeProfileID, 0)),
		TimeoutSeconds:    i.getSettingInt(settingJudgeTimeoutSecs, defaultJudgeTimeoutSecs),
		FailAction:        i.getSettingChoice(settingJudgeFailAction, defaultJudgeFailAction, "allow", "ask", "deny"),
		AskTimeoutSeconds: i.getSettingInt(settingJudgeAskTimeoutSecs, defaultJudgeAskTimeoutSecs),
		AskTimeoutAction:  i.getSettingChoice(settingJudgeAskTimeoutAction, defaultJudgeAskTimeoutAction, "allow", "deny"),
	}
	// Prompt: el valor guardado si no está vacío; si no, la plantilla integrada.
	if v, ok, _ := i.db.GetSetting(settingJudgePrompt); ok && strings.TrimSpace(v) != "" {
		c.Prompt = v
	} else {
		c.Prompt = DefaultJudgePrompt
	}
	if c.TimeoutSeconds <= 0 {
		c.TimeoutSeconds = defaultJudgeTimeoutSecs
	}
	if c.AskTimeoutSeconds <= 0 {
		c.AskTimeoutSeconds = defaultJudgeAskTimeoutSecs
	}
	return c
}

func (i *Interceptor) getSettingInt(key string, def int) int {
	v, ok, err := i.db.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func (i *Interceptor) getSettingChoice(key, def string, allowed ...string) string {
	v, ok, err := i.db.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return def
}

// GetJudgeConfig devuelve la configuración resuelta del juez para la API/interfaz. Prompt es
// el prompt efectivo (la plantilla integrada cuando no está definido), para que la interfaz
// pueda prellenarlo.
func (i *Interceptor) GetJudgeConfig() JudgeConfig { return i.judgeConfig() }

// SetJudgeConfig persiste la configuración del juez. Un Prompt vacío borra el valor
// personalizado (se vuelve a usar la plantilla integrada).
func (i *Interceptor) SetJudgeConfig(c JudgeConfig) error {
	if err := i.db.SetBool(settingJudgeEnabled, c.Enabled); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeProfileID, strconv.FormatInt(c.ProfileID, 10)); err != nil {
		return err
	}
	// Guardar el prompt solo cuando difiere de la plantilla integrada, para que las
	// actualizaciones de DefaultJudgePrompt entre versiones lleguen a los usuarios que nunca lo
	// personalizaron.
	promptToStore := ""
	if strings.TrimSpace(c.Prompt) != "" && strings.TrimSpace(c.Prompt) != strings.TrimSpace(DefaultJudgePrompt) {
		promptToStore = c.Prompt
	}
	if err := i.db.SetSetting(settingJudgePrompt, promptToStore); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeTimeoutSecs, strconv.Itoa(c.TimeoutSeconds)); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeFailAction, c.FailAction); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeAskTimeoutSecs, strconv.Itoa(c.AskTimeoutSeconds)); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeAskTimeoutAction, c.AskTimeoutAction); err != nil {
		return err
	}
	return nil
}

// Judge ejecuta el juez LLM de respaldo para una llamada a herramienta que no coincidió con
// ninguna regla. Devuelve (Decision, true) cuando el juez produjo un veredicto terminal, o
// (Decision{}, false) cuando el respaldo está desactivado o no está conectado (quien llama
// mantiene entonces el comportamiento actual: permitir). Ante un error del modelo o una
// respuesta que no se puede analizar, recurre al FailAction configurado. Los veredictos ask
// llevan el tiempo límite de aprobación humana, para que el HandleAsk existente los consuma
// sin cambios.
func (i *Interceptor) Judge(ctx context.Context, tool string, arguments json.RawMessage) (Decision, bool) {
	cfg := i.judgeConfig()
	i.mu.RLock()
	rv := i.reviewer
	i.mu.RUnlock()
	if !cfg.Enabled || rv == nil {
		return Decision{}, false
	}

	cctx := ctx
	if cfg.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	input, contextErr := BuildReviewInput(cctx, tool, arguments)
	cfg.Prompt = EffectiveJudgePrompt(cfg.Prompt)
	var out Decision
	var err error
	var modelInput []byte
	if contextErr != nil {
		// Unos argumentos actuales no válidos no se pueden revisar con fidelidad, sin importar la
		// estrategia configurada ante fallos del modelo. Una persona debe resolver la entrada.
		out = Decision{Action: "ask", ModelFallback: true, Message: "El contexto de la revisión está incompleto y requiere confirmación humana: " + contextErr.Error()}
	} else {
		modelInput, _ = json.Marshal(input)
		out, err = rv(cctx, cfg.ProfileID, cfg.Prompt, input)
	}
	if err != nil {
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "Falló la aprobación por modelo; se aplica la política de fallos: " + err.Error()}
	}
	switch out.Action {
	case "allow", "ask", "deny":
		// veredicto válido
	default:
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "No se pudo interpretar la respuesta del modelo; se aplica la política de fallos"}
	}
	// Un veredicto del modelo nunca lleva una regla; mantener RuleID en 0 (→ NULL) para el
	// historial.
	out.RuleID = 0
	if len(modelInput) > 0 {
		out.ModelInput = modelInput
		out.ModelInputDigest = digestInput(modelInput)
	}
	if out.ProfileID != 0 {
		cfg.ProfileID = out.ProfileID
	}
	out.ProfileID = cfg.ProfileID
	configJSON, _ := json.Marshal(cfg)
	out.ConfigDigest = digestInput(configJSON)
	if out.Message == "" {
		out.Message = "[Modelo] " + judgeActionLabel(out.Action)
	} else if !strings.HasPrefix(out.Message, "[Modelo]") {
		out.Message = "[Modelo] " + out.Message
	}
	if out.Action == "ask" {
		out.TimeoutEnabled = true
		out.TimeoutSeconds = cfg.AskTimeoutSeconds
		out.TimeoutAction = cfg.AskTimeoutAction
	}
	return out, true
}

func judgeActionLabel(action string) string {
	switch action {
	case "allow":
		return "Permitir"
	case "deny":
		return "Bloquear"
	case "ask":
		return "Pasar a aprobación humana"
	default:
		return action
	}
}

// Match evalúa la lista de reglas (priority DESC) frente a una llamada a herramienta.
// Devuelve (Decision, true) con la primera regla habilitada que coincida, o
// (Decision{}, false) si ninguna coincide.
func (i *Interceptor) Match(toolName string, input []byte) (Decision, bool) {
	rules, err := i.rules()
	if err != nil || len(rules) == 0 {
		return Decision{}, false
	}
	for _, r := range rules {
		if ruleMatches(r, toolName, input) {
			msg := r.Message
			if msg == "" {
				msg = defaultMessage(r.Action, r.Name)
			}
			configJSON, _ := json.Marshal(r.InterceptRule)
			return Decision{
				RuleName: r.Name, ConfigDigest: digestInput(configJSON),
				Action:         r.Action,
				Message:        msg,
				RuleID:         r.ID,
				TimeoutEnabled: r.TimeoutEnabled,
				TimeoutSeconds: r.TimeoutSeconds,
				TimeoutAction:  r.TimeoutAction,
			}, true
		}
	}
	return Decision{}, false
}

func ruleMatches(r compiledRule, toolName string, input []byte) bool {
	var subject string
	switch r.MatchTarget {
	case "tool_name":
		subject = toolName
	case "tool_input":
		subject = string(input)
	default:
		return false
	}
	if r.MatchType == "regex" {
		return r.re != nil && r.re.MatchString(subject)
	}
	return strings.Contains(subject, r.Pattern)
}

func defaultMessage(action, name string) string {
	switch action {
	case "deny":
		return "La regla de intercepción [" + name + "] prohíbe ejecutar esta herramienta"
	case "ask":
		return "La regla de intercepción [" + name + "] requiere la aprobación del usuario; espera"
	default:
		return ""
	}
}

// Log registra en intercept_pending una decisión allow/deny de una regla o del modelo como una
// fila YA decidida (status = "allowed" | "denied"), para observabilidad. A diferencia de
// HandleAsk, NO bloquea ni necesita acción del usuario: hace visibles las decisiones de
// revisión explícitas en la página de historial (GET /api/intercept/history) y en la lista de
// intercepciones de la tarea. No garantiza el registro: un error de base de datos se ignora
// para que el registro nunca cambie el resultado de la llamada a la herramienta. La lista de
// pendientes (status='pending') no se ve afectada, así que sigue mostrando solo los ask que
// esperan una decisión.
func (i *Interceptor) Log(ctx context.Context, convID int64, dec Decision, toolName string, input []byte, status string) {
	taskID, agentName := taskInfoFromCtx(ctx)
	audit := auditFor(ctx, dec, input, status)
	id, err := i.db.CreateDecidedIntercept(dec.RuleID, convID, taskID, agentName, toolName, input, status, dec.Message, audit)
	if err == nil {
		i.bindResult(ctx, id, audit)
	}
}

// HandleAsk crea un registro de aprobación pendiente y bloquea hasta que el usuario decida
// (mediante /api/intercept/pending/{id}/decide) o venza el tiempo límite de la regla.
// Devuelve true si el usuario aprobó.
//
// convID == 0 significa que no hay conversación activa (tarea de pentest en segundo plano). El
// registro pendiente se crea de todos modos (conversation_id = NULL) para que la página de
// aprobaciones lo muestre y se encienda la insignia de la barra lateral. El hilo del worker
// se bloquea igual que en una sesión de chat: el usuario debe entrar a la página de
// aprobaciones para desbloquearlo.
func (i *Interceptor) HandleAsk(ctx context.Context, convID int64, dec Decision, toolName string, input []byte) bool {
	ruleID := dec.RuleID
	taskID, agentName := taskInfoFromCtx(ctx)
	taskEmit := taskEmitFromCtx(ctx)

	audit := auditFor(ctx, dec, input, "pending")
	pendingID, err := i.db.CreateInterceptPending(ruleID, convID, taskID, agentName, toolName, input, dec.Message, audit)
	if err != nil {
		return false
	}

	i.bindResult(ctx, pendingID, audit)
	ch := i.pending.add(pendingID)
	defer i.pending.remove(pendingID)
	// Los clientes que hacen polling pueden decidir después del commit del INSERT pero antes de
	// que se registre el canal. Volver a leer después del registro para que esa decisión no se
	// pierda; las decisiones posteriores llegarán por ch.
	if saved, err := i.db.GetInterceptDetail(pendingID); err == nil && saved != nil && saved.Status != "pending" {
		return saved.Status == "allowed" || (saved.Audit != nil && saved.Audit.EffectiveAction == "allow")
	}

	detail, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"tool":       toolName,
		"input":      json.RawMessage(input),
	})
	activity := db.Activity{
		Kind:    "intercept_request",
		Summary: fmt.Sprintf("La herramienta %s solicita aprobación (#%d)", toolName, pendingID),
		Detail:  string(detail),
	}

	if convID != 0 {
		// Sesión de chat: escribir una tarjeta en línea en el stream de la conversación.
		_, _ = i.db.AppendConvActivity(convID, activity)
	} else if taskEmit != nil {
		// Worker de tarea: emitir al stream de actividad de exploración para que aparezca en línea en
		// la transcripción de la sesión (la función emit agrega NodeID + Worker).
		taskEmit(activity)
	}

	if !dec.TimeoutEnabled {
		// Sin tiempo límite: esperar indefinidamente hasta que el usuario decida o el worker se
		// detenga.
		select {
		case allowed := <-ch:
			return allowed
		case <-ctx.Done():
			_, _ = i.db.ResolveIntercept(pendingID, "denied", "deny", "El trabajo se canceló")
			_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "El trabajo se canceló antes de ejecutarse", false)
			return false
		}
	}

	secs := dec.TimeoutSeconds
	if secs <= 0 {
		secs = 60
	}
	timer := time.NewTimer(time.Duration(secs) * time.Second)
	defer timer.Stop()
	select {
	case allowed := <-ch:
		return allowed
	case <-timer.C:
		allowed := dec.TimeoutAction == "allow"
		action := "deny"
		if allowed {
			action = "allow"
		}
		resolved, err := i.db.ResolveIntercept(pendingID, "timeout", action, "La aprobación agotó su tiempo; se aplica la política correspondiente")
		if err != nil {
			return false
		}
		if !resolved {
			detail, err := i.db.GetInterceptDetail(pendingID)
			return err == nil && detail != nil && (detail.Status == "allowed" || (detail.Audit != nil && detail.Audit.EffectiveAction == "allow"))
		}
		return allowed
	case <-ctx.Done():
		_, _ = i.db.ResolveIntercept(pendingID, "denied", "deny", "El trabajo se canceló")
		_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "El trabajo se canceló antes de ejecutarse", false)
		return false
	}
}

var ErrAlreadyDecided = errors.New("La aprobación ya se procesó o no existe; actualiza los registros")

// Decide resuelve una solicitud pendiente. La llama el endpoint HTTP decide.
func (i *Interceptor) Decide(pendingID int64, allowed bool) error {
	status := "denied"
	if allowed {
		status = "allowed"
	}
	action, reason := "deny", "Ejecución rechazada manualmente"
	if allowed {
		action, reason = "allow", "Ejecución permitida manualmente"
	}
	resolved, err := i.db.ResolveIntercept(pendingID, status, action, reason)
	if err != nil {
		return err
	}
	if !resolved {
		return ErrAlreadyDecided
	}
	i.pending.resolve(pendingID, allowed)
	return nil
}
