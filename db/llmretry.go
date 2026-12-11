package db

import (
	"encoding/json"
	"time"
)

// Política de reintentos de LLM: configuración global de «cantidad + intervalo» de los cinco
// niveles de reintento.
// Se guarda como un valor JSON en la tabla settings: es un parámetro de ejecución único para toda
// la instalación y no amerita una tabla propia; la lectura recurre a los valores predeterminados
// integrados, así que, cuando la clave no existe (base nueva/nunca configurada), el comportamiento
// es idéntico al de la época de las constantes fijas.

const settingLLMRetryPolicy = "llm_retry_policy"

// RetryRule es el par de ajustes de un nivel. El valor cero significa "sin configurar":
//
//	Attempts   0 = usa la cantidad predeterminada integrada; -1 = desactiva el reintento de ese nivel; >0 = usa ese valor
//	IntervalMS 0 = usa la estrategia de intervalo original de ese nivel (normalmente espera exponencial); >0 = usa un intervalo fijo en milisegundos
//
// -1 significa «desactivado explícitamente» y no «0 veces», porque 0 ya está ocupado por «sin
// configurar».
type RetryRule struct {
	Attempts   int `json:"attempts"`
	IntervalMS int `json:"interval_ms"`
}

// Interval devuelve el intervalo fijo configurado, o 0 cuando no está configurado (quien llama
// conserva sus propios escalones predeterminados).
func (r RetryRule) Interval() time.Duration {
	if r.IntervalMS <= 0 {
		return 0
	}
	return time.Duration(r.IntervalMS) * time.Millisecond
}

// Or devuelve la regla con cada campo sin configurar completado desde fallback. Se usa para
// superponer campo por campo lo que redefine un perfil sobre la política global, de modo que un
// perfil que solo fija el intervalo siga heredando la cantidad global.
func (r RetryRule) Or(fallback RetryRule) RetryRule {
	if r.Attempts == 0 {
		r.Attempts = fallback.Attempts
	}
	if r.IntervalMS == 0 {
		r.IntervalMS = fallback.IntervalMS
	}
	return r
}

// Límites de los ajustes de reintento. Una cantidad por encima del tope convierte un tropiezo en
// una hoguera de tokens; un intervalo de más de una hora dura más que cualquier fallo transitorio
// que valga la pena esperar.
const (
	maxRetryAttempts   = 20
	maxRetryIntervalMS = 3600_000 // 1h
)

// Clamped devuelve la regla con los valores fuera de rango llevados de vuelta a la banda razonable
// (Attempts en [-1, 20], intervalo en [0, 1h]).
func (r RetryRule) Clamped() RetryRule {
	if r.Attempts < -1 {
		r.Attempts = -1
	}
	if r.Attempts > maxRetryAttempts {
		r.Attempts = maxRetryAttempts
	}
	if r.IntervalMS < 0 {
		r.IntervalMS = 0
	}
	if r.IntervalMS > maxRetryIntervalMS {
		r.IntervalMS = maxRetryIntervalMS
	}
	return r
}

// Clamped acota los valores que redefine un perfil igual que se acota la política global, para que
// un payload de API hecho a mano no pueda introducir un valor que la restricción CHECK rechace.
func (o RetryOverride) Clamped() RetryOverride {
	o.Connect, o.Empty, o.Stream = o.Connect.Clamped(), o.Empty.Clamped(), o.Stream.Clamped()
	return o
}

// LLMRetryPolicy contiene la configuración de los cinco niveles de reintento. Connect/Empty/Stream
// son los niveles por solicitud (un perfil puede redefinirlos, ver LLMProfile.Retry); Breaker e
// Intent son por naturaleza globales al proceso y solo viven aquí.
type LLMRetryPolicy struct {
	// Connect: reintento de conexión del SDK (conexión restablecida/tiempo límite/429/5xx, antes de que
	// empiece el stream). Por defecto 3 veces, con espera exponencial.
	Connect RetryRule `json:"connect"`
	// Empty: reintento del SDK ante respuesta vacía (completada pero sin content block, solo formato
	// openai). Por defecto 2 veces, con espera exponencial.
	Empty RetryRule `json:"empty"`
	// Stream: reintento en la ventana segura del mismo provider (repetición por corte del stream antes
	// de entregar salida). Por defecto 2 veces, exponencial desde 0.5s (tope de 4s).
	Stream RetryRule `json:"stream"`
	// Breaker: cortacircuitos de la rotación. Attempts = cantidad de fallos transitorios consecutivos
	// que lo disparan (3 por defecto; -1 = los fallos transitorios no lo disparan, aunque los fallos
	// definitivos, como saldo insuficiente/clave inválida, sí lo disparan de inmediato); IntervalMS =
	// duración fija del enfriamiento (0 = escalones predeterminados de 1/5/30min).
	Breaker RetryRule `json:"breaker"`
	// Intent: nueva ejecución de toda la intención después de que el worker termina con model_error.
	// Por defecto 2 veces, con 3s fijos.
	Intent RetryRule `json:"intent"`
}

// Clamped devuelve la política con todas sus reglas acotadas.
func (p LLMRetryPolicy) Clamped() LLMRetryPolicy {
	p.Connect, p.Empty, p.Stream = p.Connect.Clamped(), p.Empty.Clamped(), p.Stream.Clamped()
	p.Breaker, p.Intent = p.Breaker.Clamped(), p.Intent.Clamped()
	return p
}

// LLMRetryPolicy lee la política global de reintentos. Un valor ausente o imposible de interpretar
// produce la política cero, es decir, cada nivel con su valor predeterminado integrado.
func (d *DB) LLMRetryPolicy() LLMRetryPolicy {
	var p LLMRetryPolicy
	if d == nil {
		return p
	}
	raw, ok, err := d.GetSetting(settingLLMRetryPolicy)
	if err != nil || !ok || raw == "" {
		return p
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return LLMRetryPolicy{}
	}
	return p.Clamped()
}

// SetLLMRetryPolicy persiste la política global de reintentos (los valores se acotan primero).
func (d *DB) SetLLMRetryPolicy(p LLMRetryPolicy) error {
	raw, err := json.Marshal(p.Clamped())
	if err != nil {
		return err
	}
	return d.SetSetting(settingLLMRetryPolicy, string(raw))
}
