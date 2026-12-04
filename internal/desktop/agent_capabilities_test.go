package desktop

import (
	"context"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestCustomACPSettingsReceiveRegisteredCapabilities(t *testing.T) {
	const provider agent.Provider = "fixture-gemini"
	store, err := config.OpenCustomAgents(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := &engine{customAgents: store, scanAgents: func(context.Context) []agent.ProviderInfo { return nil }}
	t.Cleanup(func() { agent.UnregisterProviderInfo(provider) })
	t.Cleanup(e.closeLazyACP)
	bin := writeFakeAgentBinary(t, t.TempDir(), "fixture", "fixture 1")
	list, err := e.saveCustomAgent(context.Background(), config.CustomAgent{
		ID: provider, Binary: bin, Protocol: agent.ProtocolACP, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]agent.ProviderInfo{list, e.discoveredAgents()} {
		if len(items) != 1 || items[0].ID != provider {
			t.Fatalf("settings agents = %+v", items)
		}
		caps := items[0].Caps
		if !caps.SupportsChildAgent || !caps.QueuesWhileBusy || caps.RulesFile != ".gemini/GEMINI.md" || caps != agent.CapabilitiesFor(provider) {
			t.Fatalf("custom ACP settings capabilities = %+v", caps)
		}
	}
}
