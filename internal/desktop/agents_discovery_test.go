package desktop

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/cliagent"
	"agent-desk/internal/config"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

func writeFakeAgentBinary(t *testing.T, dir, name, version string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script test binary requires POSIX")
	}
	p := filepath.Join(dir, name)
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ] || [ \"$1\" = \"-v\" ]; then echo \"" + version + "\"; exit 0; fi\nif [ \"$1\" = \"--help\" ]; then echo \"Usage: " + name + " --prompt <text>\"; exit 0; fi\necho \"hello from " + name + "\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEngineDiscoveryHotPlugAndCustomAgents(t *testing.T) {
	binDir := t.TempDir()
	zcodeBin := writeFakeAgentBinary(t, binDir, "zcode", "zcode 0.4.2")
	customBin := writeFakeAgentBinary(t, binDir, "mycli", "mycli 1.2.3")

	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	customStore, err := config.OpenCustomAgents(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &engine{
		logger:   logger,
		env:      []string{"PATH=" + binDir},
		sessions: session.NewManager(session.Options{Store: st, Logger: logger}),
		scanAgents: func(context.Context) []agent.ProviderInfo {
			return []agent.ProviderInfo{
				{
					ID:        "zcode",
					Name:      "ZCode",
					Protocol:  agent.ProtocolCLI,
					Binary:    zcodeBin,
					Args:      []string{"--prompt"},
					AccentHex: "#6366F1",
					AutoFound: true,
					Enabled:   true,
				},
			}
		},
	}
	defer e.closeLazyACP()
	defer e.sessions.Close()
	e.setCustomAgents(customStore)

	ctx := context.Background()
	list, added := e.syncDiscoveredAgents(ctx)
	if added != 1 || len(list) != 1 || list[0].ID != "zcode" {
		t.Fatalf("syncDiscoveredAgents() = (%+v, %d), want 1 zcode", list, added)
	}
	if !slices.Contains(e.sessions.Providers(), "zcode") {
		t.Fatalf("expected zcode to be hot-registered, got %v", e.sessions.Providers())
	}

	// Test connection probe reads --version output.
	msg, err := e.testDiscoveredAgent(ctx, "zcode")
	if err != nil {
		t.Fatalf("testDiscoveredAgent(zcode) error: %v", err)
	}
	if !strings.Contains(msg, "zcode 0.4.2") {
		t.Fatalf("testDiscoveredAgent(zcode) = %q, want version", msg)
	}

	// Disable zcode → immediately unregistered without restart.
	list, err = e.setAgentEnabled(ctx, "zcode", false)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Enabled {
		t.Fatal("expected zcode Enabled=false")
	}
	if slices.Contains(e.sessions.Providers(), "zcode") {
		t.Fatalf("expected zcode unregistered when disabled, got %v", e.sessions.Providers())
	}

	// Re-enable zcode → immediately registered again.
	list, err = e.setAgentEnabled(ctx, "zcode", true)
	if err != nil {
		t.Fatal(err)
	}
	if !list[0].Enabled || !slices.Contains(e.sessions.Providers(), "zcode") {
		t.Fatalf("expected zcode re-enabled, list=%+v providers=%v", list, e.sessions.Providers())
	}

	// Add a custom agent with auto-probing → hot-registered.
	list, err = e.saveCustomAgent(ctx, config.CustomAgent{
		ID:       "mycli",
		Name:     "My CLI",
		Binary:   customBin,
		Protocol: agent.ProtocolAuto,
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !slices.Contains(e.sessions.Providers(), "mycli") {
		t.Fatalf("expected mycli hot-registered, list=%+v providers=%v", list, e.sessions.Providers())
	}

	// Delete custom agent → unregistered cleanly.
	list, err = e.deleteCustomAgent(ctx, "mycli")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || slices.Contains(e.sessions.Providers(), "mycli") {
		t.Fatalf("expected mycli removed, list=%+v providers=%v", list, e.sessions.Providers())
	}
}

// A custom agent whose protocol is not settled (its probe did not answer)
// or is Codex's app-server gets no driver: it is never run as a prompt CLI.
func TestCustomAgentsWithoutADriveableProtocolAreNotStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test binary requires POSIX")
	}
	binDir := t.TempDir()
	silent := filepath.Join(binDir, "silentcli")
	if err := os.WriteFile(silent, []byte("#!/bin/sh\nexit 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexish := writeFakeAgentBinary(t, binDir, "codexish", "codexish 1.0")
	agentsPath := filepath.Join(t.TempDir(), "agents.json")
	// A codex entry can only come from a file written before it was refused.
	raw := `{"version":1,"agents":[` +
		`{"id":"silentcli","binary":"` + silent + `","protocol":"auto","enabled":true},` +
		`{"id":"codexish","binary":"` + codexish + `","protocol":"codex","enabled":true}]}`
	if err := os.WriteFile(agentsPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	customStore, err := config.OpenCustomAgents(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &engine{
		logger:     logger,
		env:        []string{"PATH=" + binDir},
		sessions:   session.NewManager(session.Options{Store: st, Logger: logger}),
		scanAgents: func(context.Context) []agent.ProviderInfo { return nil },
	}
	defer e.closeLazyACP()
	defer e.sessions.Close()
	e.setCustomAgents(customStore)

	list, _ := e.syncDiscoveredAgents(context.Background())
	if len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	for _, info := range list {
		if info.ID == "silentcli" && info.Protocol != agent.ProtocolAuto {
			t.Fatalf("silentcli settled as %q without an answer", info.Protocol)
		}
	}
	for _, p := range []agent.Provider{"silentcli", "codexish"} {
		if slices.Contains(e.sessions.Providers(), p) {
			t.Fatalf("%s got a driver: %v", p, e.sessions.Providers())
		}
	}
}

func TestBuiltInAgentsCanBeDisabledAndReEnabledWithoutRestart(t *testing.T) {
	binDir := t.TempDir()
	codexBin := writeFakeAgentBinary(t, binDir, "codex", "codex 0.9.0")

	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agentsPath := filepath.Join(t.TempDir(), "agents.json")
	customStore, err := config.OpenCustomAgents(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	fakeDrv := &cliagent.Driver{Name: "Codex", Path: codexBin, Env: []string{"PATH=" + binDir}, Logger: logger}
	mgr := session.NewManager(session.Options{
		Store:   st,
		Drivers: map[agent.Provider]agent.Driver{agent.Codex: fakeDrv},
		Logger:  logger,
	})
	defer mgr.Close()

	e := &engine{
		logger:         logger,
		env:            []string{"PATH=" + binDir},
		tools:          config.Tools{Codex: codexBin},
		builtInDrivers: map[agent.Provider]agent.Driver{agent.Codex: fakeDrv},
		sessions:       mgr,
	}
	e.setCustomAgents(customStore)
	defer func() {
		// Restore default enabled state in global provider registry after test.
		agent.RegisterProviderInfo(agent.ProviderInfo{ID: agent.Codex, Name: "Codex", Protocol: agent.ProtocolCodex, BuiltIn: true, Enabled: true})
	}()

	if !slices.Contains(mgr.Providers(), agent.Codex) {
		t.Fatalf("expected Codex registered initially, got %v", mgr.Providers())
	}

	// Disable built-in Codex → unregistered immediately and persisted in agents.json.
	if _, err := e.setAgentEnabled(context.Background(), agent.Codex, false); err != nil {
		t.Fatalf("setAgentEnabled(codex, false): %v", err)
	}
	if slices.Contains(mgr.Providers(), agent.Codex) {
		t.Fatalf("expected Codex unregistered after disable, got %v", mgr.Providers())
	}
	if info, ok := agent.LookupProviderInfo(agent.Codex); !ok || info.Enabled {
		t.Fatalf("expected Codex ProviderInfo.Enabled=false, got (%+v, %v)", info, ok)
	}

	// Reopen store to verify disabled state persists across restarts.
	reopened, err := config.OpenCustomAgents(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.IsDisabled(agent.Codex) {
		t.Fatal("expected Codex disabled state persisted in agents.json")
	}

	// Re-enable built-in Codex → registered immediately without restart.
	if _, err := e.setAgentEnabled(context.Background(), agent.Codex, true); err != nil {
		t.Fatalf("setAgentEnabled(codex, true): %v", err)
	}
	if !slices.Contains(mgr.Providers(), agent.Codex) {
		t.Fatalf("expected Codex re-registered after enable, got %v", mgr.Providers())
	}
}
