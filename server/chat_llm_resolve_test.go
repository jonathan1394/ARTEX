package server

import (
	"context"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// TestChatUnavailableReasonDistinguishesStates ata el mensaje que ve el operador
// al estado real de la configuración: «nada configurado» y «configurado pero sin
// activar» deben leerse distinto para que el usuario sepa qué hacer.
func TestChatUnavailableReasonDistinguishesStates(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()
	td := t.TempDir()
	s := New(context.Background(), m, td, td, td)

	// Se parte de una tabla de perfiles limpia; otras pruebas en la base de datos compartida pudieron dejar filas.
	existing, _ := m.pg.ListProfiles()
	for _, p := range existing {
		if p.IsDefault {
			// El perfil activo no se puede eliminar directamente; primero se quita la marca.
			_, _ = m.pg.Exec(`UPDATE llm_profiles SET is_default=false WHERE id=$1`, p.ID)
		}
		_ = m.pg.DeleteProfile(p.ID)
	}

	if reason := s.chatUnavailableReason(); !strings.Contains(reason, "Todavía no hay un LLM") {
		t.Fatalf("sin perfiles: reason=%q, se esperaba «Todavía no hay un LLM»", reason)
	}

	id, err := m.pg.SaveProfile(&db.LLMProfile{Name: "p1", Format: "anthropic", Model: "claude-x", APIKey: "sk-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`UPDATE llm_profiles SET is_default=false WHERE id=$1`, id)
		_ = m.pg.DeleteProfile(id)
	})

	// El perfil existe, pero no está activado.
	if reason := s.chatUnavailableReason(); !strings.Contains(reason, "No hay una configuración de LLM activa") {
		t.Fatalf("perfil inactivo: reason=%q, se esperaba «No hay una configuración de LLM activa»", reason)
	}

	// Una vez activado, el motivo deja de afirmar que la configuración falta o está inactiva.
	if err := m.pg.SetActiveProfile(id); err != nil {
		t.Fatal(err)
	}
	if reason := s.chatUnavailableReason(); strings.Contains(reason, "Todavía no hay un LLM") || strings.Contains(reason, "No hay una configuración de LLM activa") {
		t.Fatalf("active reason=%q should not report missing/inactive", reason)
	}
}

// TestResolveChatAgentHonoursConversationProfile es la protección contra la regresión del
// error reportado: una conversación que eligió un perfil válido debe resolver un agente de
// chat aunque NINGÚN perfil global esté activo, para que la comprobación previa al envío deje de
// rechazarla con «LLM sin configurar».
func TestResolveChatAgentHonoursConversationProfile(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()
	td := t.TempDir()
	s := New(context.Background(), m, td, td, td)

	// Se fuerza el respaldo global a nil para que un resultado distinto de nil SOLO pueda venir del
	// perfil propio de la conversación. Es exactamente la situación del usuario
	// (sin configuración global utilizable) y aísla la corrección del entorno de la máquina de pruebas.
	s.cfgMu.Lock()
	s.chatAgent = nil
	s.cfgMu.Unlock()

	id, err := m.pg.SaveProfile(&db.LLMProfile{Name: "conv-pick", Format: "anthropic", Model: "claude-x", APIKey: "sk-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.pg.DeleteProfile(id) })

	// Una conversación que fijó este perfil resuelve un agente de chat pese al respaldo
	// global nil; sin la corrección, la comprobación previa al envío la rechazaba de plano.
	conv := &db.Conversation{AgentKey: "mainagent", LLMProfileID: &id}
	if s.resolveChatAgent(conv) == nil {
		t.Fatalf("resolveChatAgent(conversation with valid profile) = nil; global fallback wrongly gates the pick")
	}

	// Sin una elección ni un respaldo global, realmente no hay nada que ejecutar.
	if s.resolveChatAgent(&db.Conversation{AgentKey: "mainagent"}) != nil {
		t.Fatalf("resolveChatAgent with neither pick nor global config should be nil")
	}
}
