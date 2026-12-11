package server

import (
	"context"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
)

// LogLine es una entrada capturada del log del backend, expuesta por los endpoints /api/logs.
type LogLine struct {
	Seq   int64  `json:"seq"`
	DBID  int64  `json:"db_id,omitempty"` // server_logs.id; 0 para entradas anteriores a la persistencia
	TS    string `json:"ts"`
	Level string `json:"level"` // info | warn | error
	Tag   string `json:"tag"`   // la [tag] inicial (pg / planner / activity / …), si la hay
	Text  string `json:"text"`
}

// dbWriteReq lleva una línea de log al escritor asíncrono de la BD.
type dbWriteReq struct {
	seq int64
	ll  LogLine
}

// logSinkT duplica la salida del logger estándar hacia un búfer circular en memoria y reparte las líneas
// nuevas a los suscriptores SSE, para que la interfaz pueda mostrar un stream en vivo del log del backend.
// Además sigue pasando todo a stderr (la terminal continúa funcionando).
type logSinkT struct {
	mu   sync.Mutex
	ring []LogLine
	cap  int
	seq  int64
	subs map[chan LogLine]struct{}
	out  io.Writer // paso directo (stderr)

	dbOnce sync.Once
	dbCh   chan dbWriteReq // canal asíncrono con búfer; nil hasta que se llama a SetDB
}

var logSink = &logSinkT{cap: 3000, subs: map[chan LogLine]struct{}{}, out: os.Stderr}

// StartLogCapture redirige el paquete log estándar por el receptor en memoria (sin dejar de escribir en
// stderr). Llámala una sola vez al arrancar, lo antes posible.
func StartLogCapture() { log.SetOutput(logSink) }

// SetDB conecta una BD postgres al receptor una sola vez (idempotente). Hace lo siguiente:
//  1. Restaura de la BD al búfer circular las últimas 100 filas de log, para que la página /logs muestre el
//     historial inmediatamente después de un reinicio.
//  2. Inicia una goroutine asíncrona que guarda en la BD cada línea de log posterior.
func (s *logSinkT) SetDB(ctx context.Context, pg *db.DB) {
	if pg == nil {
		return
	}
	s.dbOnce.Do(func() {
		ch := make(chan dbWriteReq, 2000)
		s.mu.Lock()
		s.dbCh = ch
		s.mu.Unlock()

		// Restaura las últimas 100 filas de la BD → las antepone en el búfer circular como contexto histórico.
		if logs, err := pg.RecentLogs(100); err == nil && len(logs) > 0 {
			s.mu.Lock()
			restored := make([]LogLine, 0, len(logs))
			for _, l := range logs {
				s.seq++
				restored = append(restored, LogLine{
					Seq:   s.seq,
					DBID:  l.ID,
					TS:    l.CreatedAt.Format(time.RFC3339),
					Level: l.Level,
					Tag:   l.Tag,
					Text:  l.Text,
				})
			}
			// Antepone el historial a los logs de arranque en memoria que ya estén en el búfer circular.
			s.ring = append(restored, s.ring...)
			if len(s.ring) > s.cap {
				s.ring = s.ring[len(s.ring)-s.cap:]
			}
			s.mu.Unlock()
		}

		// Escritor asíncrono: toma del canal e inserta en server_logs.
		// Usa os.Stderr directamente para informar errores y evita llamadas recursivas a log.
		go func() {
			for {
				select {
				case req, ok := <-ch:
					if !ok {
						return
					}
					id, err := pg.InsertLog(req.ll.Level, req.ll.Tag, req.ll.Text)
					if err != nil {
						_, _ = os.Stderr.Write([]byte("[logsink] db write: " + err.Error() + "\n"))
						continue
					}
					// Graba el DBID en la entrada del búfer circular para que funcione la paginación del historial.
					s.mu.Lock()
					for i := range s.ring {
						if s.ring[i].Seq == req.seq {
							s.ring[i].DBID = id
							break
						}
					}
					s.mu.Unlock()
				case <-ctx.Done():
					return
				}
			}
		}()
	})
}

// Write implementa io.Writer para el paquete log: una llamada por cada línea de log.Printf.
func (s *logSinkT) Write(p []byte) (int, error) {
	_, _ = s.out.Write(p) // conserva la salida en la terminal
	line := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(line) != "" {
		s.add(parseLog(line))
	}
	return len(p), nil
}

func (s *logSinkT) add(l LogLine) {
	s.mu.Lock()
	s.seq++
	l.Seq = s.seq
	s.ring = append(s.ring, l)
	if len(s.ring) > s.cap {
		s.ring = s.ring[len(s.ring)-s.cap:]
	}
	ch := s.dbCh
	// Entrega mientras se tiene el lock: la cancelación de la suscripción cierra el canal bajo el mismo lock, así
	// que un envío nunca puede toparse con un canal cerrado (ese panic, lanzado dentro de log.Printf, tumbaría
	// todo el proceso). Los envíos nunca se bloquean.
	for sub := range s.subs {
		select {
		case sub <- l:
		default:
		}
	}
	s.mu.Unlock()

	// Escritura asíncrona en la BD (no bloqueante; descarta si el canal está lleno bajo carga extrema).
	if ch != nil {
		select {
		case ch <- dbWriteReq{seq: l.Seq, ll: l}:
		default:
		}
	}
}

// recent devuelve las líneas del búfer circular con Seq > since (hasta limit) y el seq más reciente.
func (s *logSinkT) recent(since int64, limit int) (lines []LogLine, cursor int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cursor = s.seq
	if limit <= 0 || limit > s.cap {
		limit = s.cap
	}
	for _, l := range s.ring {
		if l.Seq > since {
			lines = append(lines, l)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines, cursor
}

func (s *logSinkT) subscribe() (<-chan LogLine, func()) {
	ch := make(chan LogLine, 256)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, ch)
			close(ch)
			s.mu.Unlock()
		})
	}
}

// parseLog extrae un nivel + [tag] de una línea del logger estándar; la marca de tiempo es la hora de captura
// (RFC3339).
func parseLog(line string) LogLine {
	msg := line
	// quita el prefijo LstdFlags "2006/01/02 15:04:05" si está presente
	if len(msg) >= 20 && msg[4] == '/' && msg[7] == '/' && msg[10] == ' ' {
		msg = strings.TrimSpace(msg[19:])
	}
	tag := ""
	if strings.HasPrefix(msg, "[") {
		if i := strings.IndexByte(msg, ']'); i > 1 {
			tag = msg[1:i]
		}
	}
	return LogLine{TS: time.Now().Format(time.RFC3339), Level: levelOf(msg), Tag: tag, Text: msg}
}

func levelOf(msg string) string {
	low := strings.ToLower(msg)
	for _, k := range []string{"fatal", "panic", "error", "err:", "falló", "fallo", "fallaron", "no se pudo", "descart", "rechaz", "inaccesible", "失败", "丢弃", "拒绝", "✕", "不可达"} {
		if strings.Contains(low, k) {
			return "error"
		}
	}
	for _, k := range []string{"warn", "disabled", "deshabilit", "desactiv", "禁用", "skip", "stopped", "⚠", "reint", "重试"} {
		if strings.Contains(low, k) {
			return "warn"
		}
	}
	return "info"
}
