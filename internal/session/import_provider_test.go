package session

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// An ACP driver of a custom agent lists its sessions as Antigravity's (the
// ACP client's default): they are the custom agent's, whose driver alone can
// resume them, and they import as such.
func TestExternalSessionsBelongToTheAgentThatListedThem(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const custom agent.Provider = "my-acp"
	drv := &listingDriver{fakeDriver: newFakeDriver(), external: []agent.ExternalSession{{
		Provider: agent.Antigravity, ProviderID: "acp-1", Title: "chat", Cwd: "/repo", UpdatedAt: time.Now(),
	}}}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{custom: drv}})
	defer m.Close()

	listed, err := m.ListExternal(context.Background())
	if err != nil || len(listed) != 1 || listed[0].Provider != custom {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	id, err := m.Import(listed[0])
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	for _, s := range m.Sessions() {
		if s.ID == id && s.Provider != custom {
			t.Fatalf("imported as %q", s.Provider)
		}
	}
}
