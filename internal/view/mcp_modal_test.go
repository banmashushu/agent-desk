package view

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func setupMCPModalTest(t *testing.T) (*Model, *ui.Tester, config.MCPStore) {
	t.Helper()
	dir := t.TempDir()
	st := config.MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "codex.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}
	core := newFakeCore()
	m := NewModel(core)
	m.mcpMgr.store = st
	tt := newTester(t, m)
	return m, tt, st
}

func mustClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q failed: %v (texts=%q)", label, err, tt.Texts())
	}
	tt.Frame()
}

func TestMCPAddFormCanBeClosedByCancelCloseIconTabSwitchAndReopen(t *testing.T) {
	m, tt, _ := setupMCPModalTest(t)
	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabCatalog
	tt.Frame()

	// Open form via Customize icon on github template.
	mustClick(t, tt, locales.ConnectorsCustomize()+" github")
	if !m.mcpMgr.adding {
		t.Fatal("expected customize button to open MCP form")
	}

	// 1. Cancel button inside form closes it cleanly.
	mustClick(t, tt, locales.ConfirmCancel())
	if m.mcpMgr.adding {
		t.Fatal("expected Cancel button to close MCP form")
	}

	// 2. Top-right × icon / collapse button closes it cleanly.
	mustClick(t, tt, locales.McpAddTitle())
	if !m.mcpMgr.adding {
		t.Fatal("expected Add MCP button to open form")
	}
	mustClick(t, tt, locales.McpFormCollapse())
	if m.mcpMgr.adding {
		t.Fatal("expected close form button to collapse form")
	}

	// 3. Switching tabs collapses an open form.
	mustClick(t, tt, locales.McpAddTitle())
	if !m.mcpMgr.adding {
		t.Fatal("expected form open before tab switch")
	}
	mustClick(t, tt, locales.ConnectorsTabLocal())
	if m.mcpMgr.adding {
		t.Fatal("expected switching tabs to collapse MCP form")
	}

	// 4. Reopening modal resets any open form state.
	m.mcpMgr.adding = true
	m.OpenMCPManager()
	if m.mcpMgr.adding {
		t.Fatal("expected OpenMCPManager to reset adding=false")
	}
}

func TestCatalogOAuthConnectorInstallsRemoteURLAndLaunchesOAuth(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	var calledProvider agent.Provider
	var calledServer string
	m.SetMCPOAuthRunner(func(_ context.Context, p agent.Provider, name string) error {
		calledProvider = p
		calledServer = name
		return nil
	})

	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabCatalog
	tt.Frame()

	mustClick(t, tt, locales.ConnectorsConnectOAuth()+" github")

	if m.mcpMgr.adding {
		t.Fatal("OAuth connector should not dump the manual token form")
	}
	if calledServer != "github" || calledProvider != agent.Claude {
		t.Fatalf("oauth runner called with (%q, %q), want (claude, github)", calledProvider, calledServer)
	}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		list, err := st.Load(p)
		if err != nil || len(list) != 1 || list[0].Name != "github" || list[0].URL != "https://api.githubcopilot.com/mcp/" {
			t.Fatalf("provider %s MCP config = %+v (err=%v)", p, list, err)
		}
	}
}

func TestCatalogZeroConfigConnectorInstallsDirectlyWithoutForm(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabCatalog
	tt.Frame()

	mustClick(t, tt, locales.ConnectorsQuickInstall()+" context7")

	if m.mcpMgr.adding {
		t.Fatal("zero-config connector should install directly without opening form")
	}
	list, err := st.Load(agent.Claude)
	if err != nil || len(list) != 1 || list[0].Name != "context7" {
		t.Fatalf("claude MCP config = %+v (err=%v)", list, err)
	}
}

func TestLocalRemoteMCPCardTriggersPerEngineOAuth(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	entry := config.MCPServerEntry{Name: "linear", URL: "https://mcp.linear.app/mcp"}
	_ = st.Upsert(agent.Claude, entry)
	_ = st.Upsert(agent.Codex, entry)

	var calls []string
	m.SetMCPOAuthRunner(func(_ context.Context, p agent.Provider, name string) error {
		calls = append(calls, string(p)+":"+name)
		return nil
	})

	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabLocal
	tt.Frame()

	mustClick(t, tt, "oauth linear codex")
	if len(calls) != 1 || calls[0] != "codex:linear" {
		t.Fatalf("oauth calls = %v, want [codex:linear]", calls)
	}
}

func TestCloudConnectorsVirtualizedFilterAndSearchWithHundredsOfApps(t *testing.T) {
	m, tt, _ := setupMCPModalTest(t)
	many := make([]agent.Connector, 0, 250)
	for i := range 250 {
		many = append(many, agent.Connector{
			ID:          fmt.Sprintf("app-%03d", i),
			Name:        fmt.Sprintf("Connector %03d", i),
			Description: "Marketplace connector",
			Provider:    agent.Codex,
			Connected:   i < 3,
			Enabled:     i < 2,
			InstallURL:  "https://chatgpt.com/apps/example",
		})
	}
	m.SetConnectorLoader(func(context.Context) ([]agent.Connector, error) { return many, nil })

	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabCloud
	tt.Frame()

	// Default filter shows only the 3 connected connectors, not all 250.
	if !tt.HasText("Connector 000") || tt.HasText("Connector 200") {
		t.Fatalf("expected connected filter to show Connector 000 and hide Connector 200")
	}

	// Switch to All (250) and search for Connector 249.
	mustClick(t, tt, locales.ConnectorsFilterAll("250"))
	m.mcpMgr.cloudQuery = "249"
	tt.Frame()
	if !tt.HasText("Connector 249") || tt.HasText("Connector 000") {
		t.Fatalf("expected search query '249' to show only Connector 249")
	}
}

func TestLocalRemoteMCPCardDisplaysOAuthStatusAndURLBanner(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	entry := config.MCPServerEntry{Name: "atlassian", URL: "https://mcp.atlassian.com/v1/mcp"}
	_ = st.Upsert(agent.Claude, entry)
	_ = st.Upsert(agent.Codex, entry)

	m.SetMCPAuthStatusLoader(func(_ context.Context, p agent.Provider) (map[string]MCPAuthInfo, error) {
		switch p {
		case agent.Claude:
			return map[string]MCPAuthInfo{"atlassian": {Status: MCPAuthConnected}}, nil
		case agent.Codex:
			return map[string]MCPAuthInfo{"atlassian": {Status: MCPAuthNeedsAuth}}, nil
		default:
			return nil, nil
		}
	})
	m.SetMCPOAuthRunner(func(ctx context.Context, _ agent.Provider, _ string) error {
		NotifyMCPOAuthURL(ctx, "https://mcp.atlassian.com/v1/authorize?client_id=test")
		return nil
	})

	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabLocal
	tt.Frame()

	wantClaudeTag := "Claude · " + locales.ConnectorsOAuthConnected()
	wantCodexTag := "Codex · " + locales.ConnectorsOAuthNeedsAuth()
	if !tt.HasText(wantClaudeTag) {
		t.Fatalf("expected connected OAuth tag %q; texts=%q", wantClaudeTag, tt.Texts())
	}
	if !tt.HasText(wantCodexTag) {
		t.Fatalf("expected needs-auth OAuth tag %q; texts=%q", wantCodexTag, tt.Texts())
	}
	if !tt.HasText(locales.ConnectorsOAuthReauthFor("Claude")) {
		t.Fatalf("expected re-auth button label for already-connected Claude; texts=%q", tt.Texts())
	}

	// Simulate an active OAuth flow with a live authorization URL and verify Open/Copy buttons appear.
	m.mcpMgr.oauthActive = true
	m.mcpMgr.oauthServer = "atlassian"
	m.mcpMgr.oauthProvider = agent.Codex
	m.mcpMgr.oauthURL = "https://mcp.atlassian.com/v1/authorize?client_id=test"
	tt.Frame()
	if !tt.HasText(locales.ConnectorsOAuthOpenBrowser()) || !tt.HasText(locales.ConnectorsOAuthCopyURL()) {
		t.Fatalf("expected Open browser & Copy link buttons in OAuth banner; texts=%q", tt.Texts())
	}
}
