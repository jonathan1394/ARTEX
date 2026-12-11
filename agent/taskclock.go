package agent

import (
	"context"
	"time"
)

// TaskClock lleva el deadline absoluto de una tarea a una ejecución de worker/planner para que esta pueda
// ajustar su propio presupuesto de tiempo real al tiempo restante de la tarea y elegir el texto de cierre
// correcto (por ejecución o por tiempo límite de la tarea). El motor lo adjunta al ctx de la ejecución.
// Valor cero = sin tiempo límite a nivel de tarea (se comporta exactamente como antes).
type TaskClock struct {
	DeadlineUnix int64 // deadline absoluto (segundos unix); 0 = la tarea no tiene tiempo límite
	Final        bool  // ronda FINAL del planner dirigida por el coordinador (la tarea termina ahora)
}

type taskClockKey struct{}

// WithTaskClock adjunta un TaskClock al ctx de la ejecución.
func WithTaskClock(ctx context.Context, tc TaskClock) context.Context {
	return context.WithValue(ctx, taskClockKey{}, tc)
}

// taskClockFrom lee el TaskClock (valor cero si no hay ninguno adjunto).
func taskClockFrom(ctx context.Context) TaskClock {
	if v, ok := ctx.Value(taskClockKey{}).(TaskClock); ok {
		return v
	}
	return TaskClock{}
}

// clampMaxDuration incorpora el deadline de la tarea al presupuesto de tiempo real de una ejecución.
//   - ownBudget = el run_seconds propio del agente (0 = ilimitado).
//   - Devuelve eff = el MaxDuration que se debe usar (mínimo 1s, para no pasar nunca ≤0, que
//     harness interpreta como «ilimitado») y clamped = si el deadline de la TAREA es la
//     restricción que manda (remaining ≤ ownBudget, u ownBudget ilimitado). Cuando no hay
//     deadline, devuelve (ownBudget, false) sin cambios.
func clampMaxDuration(deadlineUnix int64, ownBudget time.Duration) (eff time.Duration, clamped bool) {
	if deadlineUnix <= 0 {
		return ownBudget, false
	}
	remaining := time.Until(time.Unix(deadlineUnix, 0))
	if remaining < time.Second {
		remaining = time.Second // max(1, …): nunca pasar ≤0 (harness trata 0 como ilimitado)
	}
	// clamped cuando el deadline de la tarea limita el tiempo de esta ejecución: remaining ≤ presupuesto
	// propio, o el agente no tiene presupuesto de tiempo propio (entonces remaining siempre limita).
	clamped = ownBudget <= 0 || remaining <= ownBudget
	eff = remaining
	if ownBudget > 0 && ownBudget < remaining {
		eff = ownBudget
	}
	return eff, clamped
}
