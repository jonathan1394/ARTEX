package server

import (
	"log"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmpool"
	"github.com/Autumn-27/norma/llm"
)

// Conexión del lado del servidor para la rotación de LLM (conmutación por error). Diseño:
//   - solo rota el camino de la configuración activa global (agente sin vincular y tarea sin pin);
//   - los caminos vinculados o con pin usan esa configuración en exclusiva de forma predeterminada: si falla,
//     falla (llm_pool_bind_fallback permite activar el respaldo);
//   - orden de la cadena = configuración activa → las demás por priority DESC, sin las que tienen pool_exclude;
//   - el estado del cortacircuitos se comparte en todo el proceso (s.llmHealth); reconstruir el pool no lo borra.

// newLLMHealthRegistry construye el registro del cortacircuitos para todo el proceso y refleja el estado en
// PG para que una ventana de enfriamiento sobreviva a un reinicio. Las escrituras son asíncronas y de mejor
// esfuerzo: la copia en memoria es la que manda.
func newLLMHealthRegistry(pg *db.DB) *llmpool.Registry {
	if pg == nil {
		return llmpool.NewRegistry(nil, nil)
	}
	persist := func(id int64, st llmpool.State) {
		h := db.LLMHealth{ProfileID: id, Fails: st.Fails, Trips: st.Trips, LastError: st.LastError}
		if !st.OpenUntil.IsZero() {
			t := st.OpenUntil
			h.OpenUntil = &t
		}
		go func() {
			if err := pg.SaveLLMHealth(h); err != nil {
				log.Printf("[llmpool] falló al guardar el estado del corte de circuito: %v", err)
			}
		}()
	}
	forget := func(id int64) {
		go func() { _ = pg.ClearLLMHealth(id) }()
	}
	reg := llmpool.NewRegistry(persist, forget)
	// Restaura solo las ventanas que no vencieron (LoadLLMHealth las filtra), de modo que un perfil que terminó
	// de enfriarse mientras el servidor estaba caído vuelve como sano.
	if rows, err := pg.LoadLLMHealth(); err == nil {
		for _, h := range rows {
			st := llmpool.State{Fails: h.Fails, Trips: h.Trips, LastError: h.LastError, LastAt: h.LastAt}
			if h.OpenUntil != nil {
				st.OpenUntil = *h.OpenUntil
			}
			reg.Restore(h.ProfileID, st)
			log.Printf("[llmpool] se restaura el corte de circuito: configuración #%d en espera hasta %s", h.ProfileID, st.OpenUntil.Format(time.RFC3339))
		}
	}
	return reg
}

// poolMember construye un miembro de la cadena a partir de un perfil y reutiliza la caché de proveedores por
// perfil, para que todos los agentes que apuntan al mismo perfil compartan un solo proveedor (y, por tanto,
// un solo limitador de velocidad). Devuelve nil cuando no se puede construir el perfil.
func (s *Server) poolMember(p *db.LLMProfile, rank int) *llmpool.Member {
	prov, cfg, ok := s.providerForProfile(p.ID)
	if !ok {
		return nil
	}
	return &llmpool.Member{
		ID: p.ID, Name: p.Name, Model: p.Model, Format: p.Format,
		Priority: p.Priority, Active: p.IsDefault, Rank: rank,
		WindowTokens: cfg.CompactionWindow(), Prov: prov,
	}
}

// poolChain lee de la BD la cadena de conmutación por error. headID/headProv/headCfg describen al miembro
// que debe encabezar la cadena: el perfil activo global en el camino normal, o uno vinculado explícitamente
// cuando está activado el respaldo para perfiles vinculados. La cabeza se recibe como argumento (en lugar
// de resolverse por la caché) para reutilizar el proveedor que applyLLM ya construyó en vez de duplicarlo.
//
// Devuelve nil cuando la conmutación por error está desactivada o la cadena tiene menos de dos miembros
// utilizables; en ese caso, quien llama usa el proveedor a secas, que es byte por byte el comportamiento anterior.
func (s *Server) poolChain(headID int64, headProv llm.Provider, headCfg agent.Config) *llmpool.Pool {
	if s.m == nil || s.m.pg == nil || !s.m.LLMPoolEnabled() {
		return nil
	}
	profs, err := s.m.pg.PoolProfiles()
	if err != nil {
		log.Printf("[llmpool] falló la lectura de la cadena de rotación: %v", err)
		return nil
	}
	var head *db.LLMProfile
	for _, p := range profs {
		if p.ID == headID {
			head = p
			break
		}
	}
	if head == nil { // cabeza excluida de la cadena (vinculada + pool_exclude): igual va primero
		if p, err := s.m.pg.ProfileByID(headID); err == nil && p != nil {
			head = p
		} else {
			return nil
		}
	}
	members := []*llmpool.Member{{
		ID: head.ID, Name: head.Name, Model: head.Model, Format: head.Format,
		Priority: head.Priority, Active: head.IsDefault, Rank: llmpool.RankActive,
		WindowTokens: headCfg.CompactionWindow(), Prov: headProv,
	}}
	for _, p := range profs {
		if p.ID == headID {
			continue
		}
		// El perfil activo global tiene prioridad sobre los demás cuando no es la cabeza (cadenas de respaldo de
		// perfiles vinculados), así que sigue siendo el primer respaldo que se prueba.
		rank := p.Priority
		if p.IsDefault {
			rank = llmpool.RankActive - 1
		}
		if m := s.poolMember(p, rank); m != nil {
			members = append(members, m)
		}
	}
	if len(members) < 2 {
		return nil // no hay a qué conmutar
	}
	return llmpool.New(members, s.llmHealth)
}

// poolForActive envuelve el proveedor activo global en la cadena de conmutación por error. Devuelve prov sin
// cambios cuando la conmutación está desactivada o no hay a qué recurrir como respaldo.
func (s *Server) poolForActive(activeID int64, prov llm.Provider, cfg agent.Config) llm.Provider {
	pool := s.poolChain(activeID, prov, cfg)
	if pool == nil {
		return prov
	}
	names := make([]string, 0, len(pool.Members()))
	for _, m := range pool.Members() {
		names = append(names, m.Name+"/"+m.Model)
	}
	log.Printf("[llmpool] rotación de LLM habilitada, cadena (%d): %v", len(names), names)
	return pool
}

// poolForBinding envuelve el proveedor de un perfil VINCULADO para que recurra a la cadena como respaldo.
// Solo actúa cuando están encendidos tanto el interruptor general de conmutación por error como el de
// respaldo para perfiles vinculados; de lo contrario, un perfil vinculado sigue siendo exclusivo (falla sin
// más), que es el comportamiento predeterminado y la precedencia documentada.
func (s *Server) poolForBinding(id int64, prov llm.Provider, cfg agent.Config) llm.Provider {
	if s.m == nil || !s.m.LLMPoolEnabled() || !s.m.LLMPoolBindFallback() {
		return prov
	}
	if pool := s.poolChain(id, prov, cfg); pool != nil {
		return pool
	}
	return prov
}

// LLMPoolMemberStatus es una entrada de la cadena tal como se muestra en la interfaz.
type LLMPoolMemberStatus struct {
	ProfileID string `json:"profile_id"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	Format    string `json:"format"`
	Priority  int    `json:"priority"`
	Active    bool   `json:"active"`   // es el perfil activado globalmente
	Excluded  bool   `json:"excluded"` // pool_exclude: no es destino de conmutación por error
	// Salud: state es "ok" | "degraded" (falla, pero el cortacircuitos no se disparó) | "tripped".
	State        string `json:"state"`
	Fails        int    `json:"fails"`
	Trips        int    `json:"trips"`
	CooldownSecs int    `json:"cooldown_secs"` // segundos de enfriamiento restantes; 0 = ninguno
	LastError    string `json:"last_error,omitempty"`
	LastAt       string `json:"last_at,omitempty"`
}

// llmPoolStatus informa el panorama completo para la página de LLM: si la conmutación por error está
// activada, el orden resuelto de la cadena y el estado del cortacircuitos de cada perfil. Los perfiles
// excluidos también se listan (marcados), para que el usuario vea por qué alguno no está en la fila.
func (s *Server) llmPoolStatus() map[string]any {
	out := map[string]any{
		"enabled":       false,
		"bind_fallback": false,
		"chain":         []LLMPoolMemberStatus{},
	}
	if s.m == nil || s.m.pg == nil {
		return out
	}
	out["enabled"] = s.m.LLMPoolEnabled()
	out["bind_fallback"] = s.m.LLMPoolBindFallback()

	all, err := s.m.pg.ListProfiles()
	if err != nil {
		return out
	}
	health := s.llmHealth.Snapshot()
	now := time.Now()
	// Orden de la cadena: primero el activo y luego priority DESC / id ASC, el mismo orden que aplica
	// PoolProfiles; se recalcula aquí para poder mostrar los excluidos en su lugar.
	chain := make([]LLMPoolMemberStatus, 0, len(all))
	for _, p := range all {
		st := health[p.ID]
		m := LLMPoolMemberStatus{
			ProfileID: i64s(p.ID), Name: p.Name, Model: p.Model, Format: p.Format,
			Priority: p.Priority, Active: p.IsDefault, Excluded: p.PoolExclude,
			State: "ok", Fails: st.Fails, Trips: st.Trips,
			LastError: st.LastError,
		}
		if st.Open() {
			m.State = "tripped"
			m.CooldownSecs = int(st.OpenUntil.Sub(now).Seconds()) + 1
		} else if st.Fails > 0 {
			m.State = "degraded"
		}
		if !st.LastAt.IsZero() {
			m.LastAt = st.LastAt.Format(time.RFC3339)
		}
		chain = append(chain, m)
	}
	sortPoolStatus(chain)
	out["chain"] = chain
	return out
}

// sortPoolStatus ordena las filas de estado exactamente como la cadena en vivo: primero el activo, luego
// priority DESC y después id ASC (el slice de entrada ya viene ordenado por id, así que basta con una
// ordenación por inserción estable sobre las dos primeras claves).
func sortPoolStatus(in []LLMPoolMemberStatus) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && poolLess(in[j], in[j-1]); j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

func poolLess(a, b LLMPoolMemberStatus) bool {
	if a.Active != b.Active {
		return a.Active
	}
	return a.Priority > b.Priority
}
