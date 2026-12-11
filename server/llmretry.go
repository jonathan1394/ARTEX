package server

import (
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// Resolución de la política de reintentos del lado del servidor. De las cinco capas:
//   - conexión / respuesta vacía / ventana segura con el mismo provider «van con el endpoint»: cada
//     configuración de LLM puede sobrescribir el valor global (si un campo del profile queda vacío, hereda el
//     global; si tampoco hay global, se usa el valor integrado);
//   - cortacircuitos / reejecución de intenciones son de todo el proceso: hay una única copia global.
//
// La política global lee una fila de settings de la BD por consulta; todos los puntos de llamada están en
// caminos de baja frecuencia (construir el provider, cierre de un work, guardar la configuración), así que no
// vale la pena agregar otra caché. Los parámetros del cortacircuitos son la excepción: se leen cada vez en el
// camino de fallo, por eso applyRetryPolicy los entrega a Registry para que los guarde.

// retryPolicy lee la política global; una BD nil da la política cero (todas las capas con sus valores
// predeterminados integrados).
func (s *Server) retryPolicy() db.LLMRetryPolicy {
	if s.m == nil || s.m.pg == nil {
		return db.LLMRetryPolicy{}
	}
	return s.m.pg.LLMRetryPolicy()
}

// resolveRetry superpone la configuración propia de un perfil a la política global y convierte el resultado
// a la forma que lleva agent.Config. Las reglas se combinan campo por campo, así que un perfil que solo fija
// un intervalo sigue heredando la cantidad global.
func resolveRetry(o db.RetryOverride, pol db.LLMRetryPolicy) agent.RetryConfig {
	connect := o.Connect.Or(pol.Connect)
	empty := o.Empty.Or(pol.Empty)
	stream := o.Stream.Or(pol.Stream)
	return agent.RetryConfig{
		// Aquí la cantidad conserva la semántica original «0 = valor predeterminado / negativo = desactivado»: los
		// MaxRetries / EmptyResponseRetries del SDK son totalmente isomorfos a ella, así que basta con que él los resuelva.
		ConnectAttempts: connect.Attempts, ConnectInterval: connect.Interval(),
		EmptyAttempts: empty.Attempts, EmptyInterval: empty.Interval(),
		StreamAttempts: stream.Attempts, StreamInterval: stream.Interval(),
	}
}

// applyProfileRetry llena cfg.Retry para un perfil leído de la BD.
func (s *Server) applyProfileRetry(cfg *agent.Config, p *db.LLMProfile) {
	if p == nil {
		return
	}
	cfg.Retry = resolveRetry(p.Retry, s.retryPolicy())
}

// Valores predeterminados del cortacircuitos (enfriamiento de la rotación), iguales a los integrados en
// llmpool; aquí solo se sobrescriben cuando «el usuario configuró un valor».
// Los valores predeterminados de la reejecución de intenciones están en modelErrorRetries /
// modelErrorRetryBackoff de engine.go.

// applyRetryPolicy entrega las capas de la política que son de todo el proceso a los objetos que las consumen
// en un camino crítico: el registro del cortacircuitos. Se llama al arrancar y cada vez que se guarda la política.
func (s *Server) applyRetryPolicy() {
	pol := s.retryPolicy()
	if s.llmHealth != nil {
		s.llmHealth.SetPolicy(pol.Breaker.Attempts, pol.Breaker.Interval())
	}
}

// modelErrorRetryPolicy resuelve los ajustes de repetición a nivel de intención (capa ⑤): cuántas veces se
// reejecuta un work con model_error y cuánto se espera entre ejecuciones.
func (e *Engine) modelErrorRetryPolicy() (retries int, backoff time.Duration) {
	retries, backoff = modelErrorRetries, modelErrorRetryBackoff
	if e == nil || e.m == nil || e.m.pg == nil {
		return retries, backoff
	}
	rule := e.m.pg.LLMRetryPolicy().Intent
	if rule.Attempts != 0 {
		retries = max(rule.Attempts, 0)
	}
	if d := rule.Interval(); d > 0 {
		backoff = d
	}
	return retries, backoff
}

// emptyTurnNudgeLimit resuelve cuántas continuaciones por turno vacío puede inyectar un work (ver
// steerHooks.Stop). Reutiliza a propósito el ajuste de la capa ②, «cantidad de reintentos por respuesta
// vacía»: son dos medios para lo mismo. La capa del SDK se ocupa de «no hay ni un bloque de contenido» y su
// medio es reenviar tal cual la misma solicitud; aquí nos ocupamos de «solo hay razonamiento, sin texto ni
// herramientas» y el medio es agregar una instrucción para que el modelo siga con el razonamiento que ya
// tiene (reenviar tal cual no sirve para este giro en vacío, que depende de la forma del contexto). El
// criterio de vacío es distinto porque el SDK se basa en «si alguna vez emitió (yield) un evento», y el propio
// incremento de razonamiento ya es un evento; pero cuando el usuario configura «cuántas veces reintentar una
// respuesta vacía», lo que quiere decir es «si el modelo no produjo contenido sustancial, inténtalo otra
// vez», y solo compartiendo una misma cantidad entre las dos capas se respeta esa idea.
//
// Lee la política global y no la configuración propia de algún profile: una run puede cambiar de profile a
// mitad de camino por la conmutación por error, y esto es el tope total de toda la intención, que no debe
// variar al cambiar de endpoint. La semántica es isomorfa a emptyRetries() del SDK:
// 0 = valor predeterminado defaultEmptyTurnNudges; -1 (negativo) = desactiva la continuación tras giros en
// vacío; >0 = usa ese valor.
func (e *Engine) emptyTurnNudgeLimit() int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return defaultEmptyTurnNudges
	}
	switch n := e.m.pg.LLMRetryPolicy().Empty.Attempts; {
	case n == 0:
		return defaultEmptyTurnNudges
	case n < 0:
		return 0
	default:
		return n
	}
}
