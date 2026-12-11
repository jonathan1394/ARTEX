package server

import (
	"sync"

	"github.com/Autumn-27/artex/db"
)

// Broadcaster es un pub/sub por tarea, dentro del proceso, para eventos de actividad en vivo. El
// motor publica cada actividad agregada en su único punto de emisión; los manejadores SSE se
// suscriben por tarea. El almacenamiento (tabla activity) y el stream en vivo salen de la misma
// llamada a Publish, por lo que nunca divergen.
type Broadcaster struct {
	mu   sync.Mutex
	subs map[string]map[chan db.Activity]struct{} // id de tarea -> conjunto de canales de suscriptores
}

func NewBroadcaster() *Broadcaster {
	return &Broadcaster{subs: map[string]map[chan db.Activity]struct{}{}}
}

// Subscribe devuelve un canal con búfer de actividades de una tarea, más una función
// unsubscribe que quien llama debe invocar (defer) para liberarlo.
func (b *Broadcaster) Subscribe(task string) (<-chan db.Activity, func()) {
	ch := make(chan db.Activity, 256)
	b.mu.Lock()
	if b.subs[task] == nil {
		b.subs[task] = map[chan db.Activity]struct{}{}
	}
	b.subs[task][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if m := b.subs[task]; m != nil {
				delete(m, ch)
				if len(m) == 0 {
					delete(b.subs, task)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
}

// Publish distribuye una actividad a todos los suscriptores de una tarea. No bloquea: si el
// búfer de un suscriptor está lleno, el evento se descarta; el cliente se reconecta con su último
// cursor seq y recupera lo faltante desde la BD, así que el tiempo real nunca detiene al motor.
func (b *Broadcaster) Publish(task string, a db.Activity) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[task] {
		select {
		case ch <- a:
		default:
		}
	}
}
