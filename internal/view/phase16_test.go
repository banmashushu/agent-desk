package view

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestQuickAskViewLaunchesSession(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.PrepareQuickAsk()

	var openedID string
	hooks := QuickAskHooks{
		OpenSession: func(id string) { openedID = id },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		m.QuickAskView(c, hooks)
	}, 640, 330)

	m.quickAsk.prompt = "Add rate limiter middleware"
	tt.Frame()
	if err := tt.Click(locales.QuickAskSend()); err != nil {
		t.Fatalf("click Quick Ask Launch: %v", err)
	}
	if openedID == "" || len(core.requests) != 1 {
		t.Fatalf("expected session launched, openedID=%q reqs=%+v", openedID, core.requests)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].text != "Add rate limiter middleware" {
		t.Fatalf("sent = %+v", sent)
	}
}

func TestMCPManagerSyncsAcrossAllThreeEngines(t *testing.T) {
	dir := t.TempDir()
	st := config.MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "config.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}
	if err := st.Upsert(agent.Claude, config.MCPServerEntry{
		Name:    "context7",
		Command: "npx",
		Args:    []string{"-y", "@upstash/context7-mcp"},
	}); err != nil {
		t.Fatal(err)
	}

	m := NewModel(newFakeCore())
	m.mcpMgr.store = st
	m.mcpMgr.tab = connectorsTabLocal
	m.OpenMCPManager()
	tt := newTester(t, m)

	if !tt.HasText("context7") {
		t.Fatalf("expected context7 in MCP manager modal: %q", tt.Texts())
	}
	if err := tt.Click(locales.McpSyncAll() + " context7"); err != nil {
		t.Fatalf("click Sync to all: %v", err)
	}
	tt.Frame()
	if list, _ := st.Load(agent.Codex); len(list) != 1 || list[0].Name != "context7" {
		t.Fatalf("expected context7 synced to Codex, got %+v", list)
	}
	if list, _ := st.Load(agent.Antigravity); len(list) != 1 || list[0].Name != "context7" {
		t.Fatalf("expected context7 synced to Antigravity, got %+v", list)
	}
}

func TestConnectorsHubCloudToggleAndCatalogInstall(t *testing.T) {
	dir := t.TempDir()
	st := config.MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "config.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Claude
	sessions[0].MCPServers = []agent.MCPStatus{
		{Name: "claude_ai_Atlassian", Status: "connected", Source: "claudeai"},
	}
	core.replace(sessions)

	m := NewModel(core)
	m.mcpMgr.store = st
	m.SetConnectorLoader(func(_ context.Context) ([]agent.Connector, error) {
		return []agent.Connector{
			{
				ID:          "linear",
				Name:        "Linear",
				Description: "Track issues and cycles",
				Provider:    agent.Codex,
				Connected:   true,
				Enabled:     true,
				InstallURL:  "https://chatgpt.com/apps/linear",
			},
		}, nil
	})
	m.OpenMCPManager()
	tt := newTester(t, m)

	// 1. Cloud tab displays both Codex app/list connector & Claude claude.ai connector.
	if !tt.HasText("Linear") || !tt.HasText("claude_ai_Atlassian") {
		t.Fatalf("expected Linear and claude_ai_Atlassian in Cloud Connectors tab: %q", tt.Texts())
	}

	// 2. Toggle Codex Linear connector off -> writes [apps.linear] enabled = false into config.toml!
	if err := tt.Click(locales.ConnectorsDisable() + " linear"); err != nil {
		t.Fatalf("click disable linear: %v", err)
	}
	raw, err := os.ReadFile(st.CodexPath)
	if err != nil || !strings.Contains(string(raw), "[apps.linear]") || !strings.Contains(string(raw), "enabled = false") {
		t.Fatalf("codex config.toml after toggle = %q (err=%v)", string(raw), err)
	}

	// 3. Switch to Popular Catalog tab, click 1-click Install on Context7 -> writes to all 3 engines immediately!
	if err := tt.Click(locales.ConnectorsTabCatalog()); err != nil {
		t.Fatalf("switch to catalog tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.ConnectorsQuickInstall() + " context7"); err != nil {
		t.Fatalf("click install context7: %v", err)
	}
	tt.Frame()
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		list, err := st.Load(p)
		if err != nil || len(list) != 1 || list[0].Name != "context7" {
			t.Fatalf("provider %s after catalog install = %+v (err=%v)", p, list, err)
		}
	}
}

func TestFileDropAttachesFilesAndCodeSearchJumpsToLine(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "server.go")
	if err := os.WriteFile(src, []byte("package main\n\nfunc StartServer() {\n\tprintln(\"needle-token-42\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	// 1. Native FileDrop attaches valid files and skips directories.
	added := m.AttachDroppedFiles([]string{src, dir})
	if added != 1 || len(m.attached[sessions[0].ID]) != 1 || m.attached[sessions[0].ID][0] != src {
		t.Fatalf("AttachDroppedFiles = %d, attached=%+v", added, m.attached[sessions[0].ID])
	}

	// 2. Global Code Search finds match on line 4 and clicking jumps to line 4 in Code Previewer!
	m.OpenCodeSearch()
	m.codeSearch.query = "needle-token-42"
	tt := newTester(t, m)
	if m.codeSearch.totalHits != 1 || len(m.codeSearch.groups) != 1 {
		t.Fatalf("expected 1 search hit, got hits=%d groups=%+v", m.codeSearch.totalHits, m.codeSearch.groups)
	}
	if err := tt.Click("server.go:4"); err != nil {
		t.Fatalf("click search result row: %v", err)
	}
	tt.Frame()
	if !m.codePreview.open || m.codePreview.relPath != "server.go" || m.codePreview.ed == nil {
		t.Fatalf("expected server.go opened in code preview, got %+v", m.codePreview)
	}
	if sel := m.codePreview.ed.SelectedText(); !strings.Contains(sel, "needle-token-42") {
		t.Fatalf("expected line 4 selected in editor, got %q", sel)
	}
}

func TestIsStepsMetaToolHidesRedundantToolRows(t *testing.T) {
	if !isStepsMetaTool(agent.Item{Kind: agent.ItemTool, Title: "TodoWrite"}) {
		t.Fatal("expected TodoWrite recognized as steps meta tool")
	}
	if !isStepsMetaTool(agent.Item{Kind: agent.ItemTool, Title: "update_steps"}) {
		t.Fatal("expected update_steps recognized as steps meta tool")
	}
	if !isStepsMetaTool(agent.Item{Kind: agent.ItemTool, Title: "mcp__ccd_turn__update_plan"}) {
		t.Fatal("expected mcp__ccd_turn__update_plan recognized as steps meta tool")
	}
	if isStepsMetaTool(agent.Item{Kind: agent.ItemTool, Title: "go test ./..."}) {
		t.Fatal("normal command must not be hidden")
	}
}
