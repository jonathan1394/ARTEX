package llmpool

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/Autumn-27/norma/llm"
)

// Member es un perfil LLM de la cadena, ya construido como proveedor (quien llama lo envuelve
// con el recorder, para que un intento fallido también quede grabado bajo su propio nombre de
// perfil).
type Member struct {
	ID       int64  // llm_profiles.id
	Name     string // nombre del perfil, para logs / interfaz
	Model    string
	Format   string // "anthropic" | "openai"
	Priority int    // la prioridad configurada del perfil (solo para mostrar)
	Active   bool   // is_default (solo para mostrar)
	// Rank es la clave de orden que asignó quien llama: el mayor va primero, y los miembros que
	// comparten un Rank se turnan para encabezar (reparte la carga entre claves duplicadas).
	// Quien llama codifica «el perfil activo encabeza la cadena» como un Rank superior a
	// cualquier prioridad que el usuario pueda definir, así que este tipo no necesita una
	// política propia.
	Rank int
	// WindowTokens es la ventana de contexto del perfil, en tokens. Un miembro en cuya ventana no
	// cabe la petición se omite, en lugar de hacerlo fallar con ella.
	WindowTokens int
	Prov         llm.Provider
}

// RankActive es el Rank que quien llama da a la cabeza de la cadena (el perfil activo, o uno
// vinculado explícitamente) para que siempre supere cualquier prioridad configurada.
const RankActive = int(^uint(0)>>1) - 1

// ErrExhausted se devuelve cuando fallaron todos los miembros de la cadena.
var ErrExhausted = errors.New("Rotación de LLM: ninguna configuración está disponible")

// Pool es un llm.Provider que conmuta por error a lo largo de una cadena ordenada de
// miembros. Es seguro para uso concurrente: los miembros son inmutables después de la
// construcción y todo el estado mutable vive en el Registry compartido.
type Pool struct {
	members []*Member // en el orden de la cadena (primero el activo, luego priority DESC)
	health  *Registry
	rr      atomic.Uint64 // rota el punto de inicio dentro de un grupo de igual prioridad
}

// New construye un Pool sobre members (ya en el orden de la cadena). Devuelve nil cuando la
// cadena está vacía. Una cadena de un solo miembro sigue siendo un Pool válido: simplemente se
// comporta igual que el proveedor sin envolver.
func New(members []*Member, health *Registry) *Pool {
	if len(members) == 0 {
		return nil
	}
	if health == nil {
		health = NewRegistry(nil, nil)
	}
	return &Pool{members: members, health: health}
}

// Members devuelve la cadena en orden (solo lectura).
func (p *Pool) Members() []*Member { return p.members }

// Head devuelve el primer miembro de la cadena.
func (p *Pool) Head() *Member { return p.members[0] }

// Stream implementa llm.Provider con conmutación por error.
//
// La única regla estricta: un miembro solo se puede abandonar ANTES de que haya entregado
// algún evento. Una vez que texto o un tool_use llegó a quien llama, reenviar la misma
// petición a otro modelo duplicaría la salida y corrompería el historial de la conversación;
// por eso, un fallo a mitad del stream se muestra tal cual y se deja a la lógica de
// reanudación del harness del agente. Por suerte, los fallos para los que existe esto (402
// sin crédito, 401 clave inválida, 429, 5xx) aparecen todos al establecer la petición, antes
// de leer el cuerpo, así que siempre caen en la ventana segura.
func (p *Pool) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	order := p.order(req)
	return func(yield func(llm.StreamEvent, error) bool) {
		var lastErr error
		for i, m := range order {
			emitted := false
			var failed error
			for ev, err := range m.Prov.Stream(ctx, req) {
				if err != nil && !emitted && shouldFailover(ctx, err) {
					failed = err
					break // ventana segura: todavía no llegó nada a quien llama
				}
				emitted = true
				if !yield(ev, err) {
					return // quien llama dejó de consumir (cancelación / salida anticipada)
				}
				if err != nil {
					return // el error terminal ya se entregó a quien llama
				}
			}
			if failed == nil {
				p.health.Pass(m.ID) // completado (o falló de una forma que no admite conmutación)
				return
			}
			lastErr = failed
			hard := isHardFailure(failed)
			if p.health.Trip(m.ID, trimErr(failed), hard) {
				log.Printf("[llmpool] configuración %q(%s) con corte de circuito: %s", m.Name, m.Model, trimErr(failed))
			}
			if i+1 < len(order) {
				n := order[i+1]
				log.Printf("[llmpool] cambio de LLM por fallo: %q(%s) → %q(%s), motivo: %s",
					m.Name, m.Model, n.Name, n.Model, trimErr(failed))
			}
		}
		if lastErr == nil {
			lastErr = ErrExhausted
		}
		log.Printf("[llmpool] se agotó la cadena de rotación (fallaron las %d configuraciones), último error: %s", len(order), trimErr(lastErr))
		yield(llm.StreamEvent{}, fmt.Errorf("%w: %v", ErrExhausted, lastErr))
	}
}

// Complete implementa llm.Provider con conmutación por error para llamadas sin streaming. Una
// petición sin streaming es atómica (nunca entrega salida parcial), así que todo fallo que
// admite conmutación cae en la ventana segura y se puede probar el siguiente miembro sin
// riesgo de duplicar la salida. Replica el comportamiento de Stream en los disparos de salud
// y el agotamiento de la cadena.
func (p *Pool) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	order := p.order(req)
	var lastErr error
	for i, m := range order {
		msg, sr, usage, err := m.Prov.Complete(ctx, req)
		if err == nil {
			p.health.Pass(m.ID)
			return msg, sr, usage, nil
		}
		if !shouldFailover(ctx, err) {
			// Error que no admite conmutación (p. ej. cancelación de ctx, 4xx determinista): mostrarlo tal
			// cual sin disparar la salud, igual que la vía sin conmutación de Stream.
			p.health.Pass(m.ID)
			return llm.Message{}, "", llm.Usage{}, err
		}
		lastErr = err
		hard := isHardFailure(err)
		if p.health.Trip(m.ID, trimErr(err), hard) {
			log.Printf("[llmpool] configuración %q(%s) con corte de circuito: %s", m.Name, m.Model, trimErr(err))
		}
		if i+1 < len(order) {
			n := order[i+1]
			log.Printf("[llmpool] cambio de LLM por fallo: %q(%s) → %q(%s), motivo: %s",
				m.Name, m.Model, n.Name, n.Model, trimErr(err))
		}
	}
	if lastErr == nil {
		lastErr = ErrExhausted
	}
	log.Printf("[llmpool] se agotó la cadena de rotación (fallaron las %d configuraciones), último error: %s", len(order), trimErr(lastErr))
	return llm.Message{}, "", llm.Usage{}, fmt.Errorf("%w: %v", ErrExhausted, lastErr)
}

// order elige los miembros que se van a probar, en orden: omite los que están en una ventana
// de enfriamiento y aquellos en cuya ventana de contexto no cabe esta petición, y luego rota
// dentro de cada grupo de igual prioridad para que los perfiles con la misma prioridad
// compartan la carga. Nunca devuelve un slice vacío: si todo queda filtrado, se prueba de
// todos modos la cabeza de la cadena, porque detener el motor es peor que una petición
// fallida más.
func (p *Pool) order(req llm.CompletionRequest) []*Member {
	est := estimateTokens(req)
	var open []*Member
	for _, m := range p.members {
		if p.health.IsOpen(m.ID) {
			continue
		}
		if m.WindowTokens > 0 && est > m.WindowTokens {
			continue // daría 400 por longitud: no sirve como destino de conmutación
		}
		open = append(open, m)
	}
	if len(open) == 0 {
		return p.members[:1] // último recurso: sondear la cabeza en lugar de detenerse
	}
	return rotateGroups(open, p.rr.Add(1)-1)
}

// rotateGroups rota n posiciones cada tramo de miembros con igual Rank, para que los perfiles
// que comparten prioridad se turnen para ir primero (reparto de carga gratuito entre claves
// duplicadas). La cabeza de la cadena tiene su propio Rank y siempre queda al frente.
func rotateGroups(in []*Member, n uint64) []*Member {
	out := make([]*Member, 0, len(in))
	for i := 0; i < len(in); {
		j := i + 1
		for j < len(in) && in[j].Rank == in[i].Rank {
			j++
		}
		g := in[i:j]
		if len(g) > 1 {
			off := int(n % uint64(len(g)))
			for k := range g {
				out = append(out, g[(k+off)%len(g)])
			}
		} else {
			out = append(out, g...)
		}
		i = j
	}
	return out
}

// statusRe extrae el estado HTTP del texto de error del SDK, que tiene el formato
// "<prefix>: status <code>: <body>" (norma/llm/retry.go). El SDK no expone un error con
// tipo, así que la cadena es lo que tenemos.
var statusRe = regexp.MustCompile(`status (\d{3})`)

// statusOf devuelve el estado HTTP que lleva err, o 0 si no es uno de ellos.
func statusOf(err error) int {
	m := statusRe.FindStringSubmatch(err.Error())
	if m == nil {
		return 0
	}
	code, _ := strconv.Atoi(m[1])
	return code
}

// shouldFailover indica si err justifica probar el siguiente perfil.
//
// Nunca conmuta por la cancelación del contexto: eso es el usuario deteniendo una tarea o un
// tiempo límite a nivel de tarea, y gastar en ello una clave de respaldo desperdiciaría
// crédito y además contaminaría el diagnóstico de terminación de la ejecución. Tampoco
// conmuta nunca con 400: una petición mal formada o demasiado larga falla igual en todos
// lados.
func shouldFailover(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch code := statusOf(err); {
	case code == 0:
		return true // sin estado → fallo a nivel de transporte (reset / DNS / tiempo límite)
	case code == 400:
		return false // petición incorrecta o demasiado larga: igual en todos lados
	case code == 401, code == 402, code == 403, code == 404, code == 408, code == 429:
		return true
	case code >= 500:
		return true
	}
	return false
}

// isHardFailure indica si el fallo es determinista (el perfil seguirá fallando hasta que una
// persona lo arregle) y no transitorio. Los fallos deterministas abren el cortacircuitos en
// la primera aparición.
func isHardFailure(err error) bool {
	switch statusOf(err) {
	case 401, 402, 403, 404:
		return true
	}
	return false
}

// trimErr acorta un error para los logs y la interfaz: los cuerpos de los proveedores pueden
// ser largos.
func trimErr(err error) string {
	s := strings.TrimSpace(strings.ReplaceAll(err.Error(), "\n", " "))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// estimateTokens estima a grandes rasgos el tamaño de una petición para omitir los miembros en
// cuya ventana de contexto claramente no cabe. Es burda a propósito (~3.5 caracteres/token) y
// tiende a sobrestimar un poco; solo necesita distinguir «cabe» de «ni de cerca».
func estimateTokens(req llm.CompletionRequest) int {
	n := 0
	for _, s := range req.System {
		n += len(s)
	}
	for _, m := range req.Messages {
		n += blocksLen(m.Content)
	}
	for _, t := range req.Tools {
		// InputSchema es un map decodificado, así que su tamaño serializado no se obtiene de forma
		// barata: en su lugar se cobra un valor fijo de ~120 caracteres por propiedad de primer
		// nivel.
		n += len(t.Name) + len(t.Description) + len(t.InputSchema)*120
	}
	return n * 2 / 7 // ≈ len/3.5
}

func blocksLen(bs []llm.ContentBlock) int {
	n := 0
	for _, b := range bs {
		n += len(b.Text) + len(b.Thinking) + len(b.Input) + len(b.Name)
		if len(b.Content) > 0 {
			n += blocksLen(b.Content)
		}
	}
	return n
}
