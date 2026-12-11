// Package llmpool implementa la conmutación por error de LLM («rotación»): un decorador de
// Provider que recorre una cadena ordenada de perfiles LLM y pasa al siguiente cuando el
// actual no puede atender la petición: sin crédito, clave revocada, límite de velocidad que
// persiste tras los reintentos del propio SDK, o caído.
//
// La cadena la construye el servidor a partir de llm_profiles (primero el perfil activo,
// luego por prioridad), así que todo el proceso comparte UNA cadena y UN registro de
// cortacircuitos: cuando una tarea descubre que un perfil se quedó sin crédito, todas las
// demás lo omiten de inmediato.
package llmpool

import (
	"sync"
	"time"
)

// backoff es la escalera de enfriamiento, indexada por la cantidad de disparos: el 1.º enfría
// durante un minuto, el 2.º durante cinco, y todos los posteriores durante media hora. Un
// perfil que solo llegó a su límite de velocidad se recupera rápido; uno que sigue fallando
// deja de sondearse en cada ronda.
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// State es el estado del cortacircuitos de un perfil.
type State struct {
	Fails     int       // fallos consecutivos; un éxito lo pone en cero
	Trips     int       // total de disparos, indexa la escalera backoff
	OpenUntil time.Time // cero / pasado = cerrado (utilizable)
	LastError string
	LastAt    time.Time
}

// Open indica si el cortacircuitos está abierto en este momento (el perfil se debe omitir).
func (s State) Open() bool { return time.Now().Before(s.OpenUntil) }

// softTripAfter es el número POR DEFECTO de fallos TRANSITORIOS consecutivos (429 / 5xx /
// red) que disparan el cortacircuitos. Los fallos deterministas (sin crédito, clave
// inválida) lo disparan a la primera en cualquier caso. Se puede cambiar con
// Registry.SetPolicy.
const softTripAfter = 3

// Registry guarda el estado del cortacircuitos de cada perfil, indexado por id de perfil.
// Es único para todo el proceso y sobrevive a cualquier instancia de Pool, así que
// reconstruir el pool (al guardar un perfil no relacionado o cambiar un ajuste) nunca borra
// lo que aprendimos sobre qué backends están fallando.
type Registry struct {
	mu sync.Mutex
	m  map[int64]*State

	// persist / forget replican el estado en la base de datos para que una ventana de
	// enfriamiento sobreviva a un reinicio. Ambos pueden ser nil (sin base de datos); ambos se
	// llaman fuera de la ruta crítica.
	persist func(id int64, st State)
	forget  func(id int64)

	// softTrip / cooldown son los valores definidos por el operador (0 = usar el valor por
	// defecto / la escalera integrados). Viven aquí, en lugar de leerse en cada fallo, porque
	// Trip se ejecuta en la ruta de fallo de cada petición.
	softTrip int
	cooldown time.Duration
}

// SetPolicy reemplaza los dos parámetros del cortacircuitos. softTrip: cuántos fallos
// transitorios consecutivos lo disparan (0 = softTripAfter por defecto; negativo = los fallos
// transitorios nunca lo disparan y solo quedan los deterministas). cooldown: una ventana de
// enfriamiento fija (0 = la escalera 1min/5min/30min). Se puede llamar en cualquier momento.
func (r *Registry) SetPolicy(softTrip int, cooldown time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.softTrip, r.cooldown = softTrip, cooldown
}

// tripAfter es el umbral efectivo de fallos transitorios consecutivos. Quienes llaman tienen
// r.mu. Un valor negativo da 0, que Trip interpreta como «nunca disparar por fallos
// transitorios».
func (r *Registry) tripAfter() int {
	if r.softTrip == 0 {
		return softTripAfter
	}
	return max(r.softTrip, 0)
}

// coolFor es la ventana de enfriamiento del disparo número trips (contando desde 1): el valor
// fijo si está definido; si no, la escalera (el último peldaño se repite). Quienes llaman
// tienen r.mu.
func (r *Registry) coolFor(trips int) time.Duration {
	if r.cooldown > 0 {
		return r.cooldown
	}
	if trips-1 < len(backoff) {
		return backoff[trips-1]
	}
	return backoff[len(backoff)-1]
}

// NewRegistry construye un registro vacío. persist/forget pueden ser nil.
func NewRegistry(persist func(id int64, st State), forget func(id int64)) *Registry {
	return &Registry{m: map[int64]*State{}, persist: persist, forget: forget}
}

// Restore siembra el estado cargado de la base de datos al arrancar (omite la persistencia).
func (r *Registry) Restore(id int64, st State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := st
	r.m[id] = &cp
}

// Get devuelve una copia del estado de un perfil.
func (r *Registry) Get(id int64) State {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.m[id]; st != nil {
		return *st
	}
	return State{}
}

// IsOpen indica si un perfil está en su ventana de enfriamiento.
func (r *Registry) IsOpen(id int64) bool { return r.Get(id).Open() }

// Pass registra una llamada correcta: pone en cero los contadores de fallos para que un
// perfil que se recupera vuelva a ser de plena confianza (y elimina la fila persistida).
func (r *Registry) Pass(id int64) {
	r.mu.Lock()
	st := r.m[id]
	if st == nil || (st.Fails == 0 && st.Trips == 0 && st.OpenUntil.IsZero()) {
		r.mu.Unlock()
		return // ya está limpio: nada que escribir
	}
	delete(r.m, id)
	forget := r.forget
	r.mu.Unlock()
	if forget != nil {
		forget(id)
	}
}

// Trip registra una llamada fallida. hard=true marca un fallo determinista (sin crédito,
// clave inválida, modelo inexistente), que abre el cortacircuitos de inmediato; hard=false es
// uno transitorio (429 / 5xx / red), que necesita softTripAfter seguidos. Devuelve true
// cuando esta llamada es la que abrió el cortacircuitos, para que quien llama lo registre en
// el log una sola vez.
func (r *Registry) Trip(id int64, errMsg string, hard bool) (tripped bool) {
	r.mu.Lock()
	st := r.m[id]
	if st == nil {
		st = &State{}
		r.m[id] = st
	}
	st.Fails++
	st.LastError = errMsg
	st.LastAt = time.Now()
	softTrip := r.tripAfter()
	if hard || (softTrip > 0 && st.Fails >= softTrip) {
		st.Trips++
		st.OpenUntil = time.Now().Add(r.coolFor(st.Trips))
		st.Fails = 0 // ya contado en este disparo; empezar de cero para el sondeo semiabierto
		tripped = true
	}
	snap := *st
	persist := r.persist
	r.mu.Unlock()
	if persist != nil {
		persist(id, snap)
	}
	return tripped
}

// Reset borra el estado de un perfil: es la acción «Restablecer ahora» de la interfaz.
func (r *Registry) Reset(id int64) {
	r.mu.Lock()
	delete(r.m, id)
	forget := r.forget
	r.mu.Unlock()
	if forget != nil {
		forget(id)
	}
}

// Snapshot devuelve una copia de todo el estado registrado, para la API de estado.
func (r *Registry) Snapshot() map[int64]State {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]State, len(r.m))
	for id, st := range r.m {
		out[id] = *st
	}
	return out
}
