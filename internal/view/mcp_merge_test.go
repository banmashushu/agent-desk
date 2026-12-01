package view

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

// Re-adding a server that already exists (the form targets all three
// engines by default) must keep its auth settings in every engine.
func TestMCPAddFormKeepsAuthOfExistingServer(t *testing.T) {
	dir := t.TempDir()
	st := config.MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "config.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}
	files := map[string]string{
		st.ClaudePath: `{"mcpServers":{"atlassian":{"type":"sse","url":"https://mcp.atlassian.com/v1/sse",` +
			`"headers":{"Authorization":"Bearer ${ATL_TOKEN}"}}}}`,
		st.CodexPath: "[mcp_servers.atlassian]\nurl = \"https://mcp.atlassian.com/v1/sse\"\n" +
			"bearer_token_env_var = \"ATL_TOKEN\"\n",
		st.AntigravityPath: `{"mcpServers":{"atlassian":{"serverUrl":"https://mcp.atlassian.com/v1/sse",` +
			`"headers":{"Authorization":"Bearer x"}}}}`,
	}
	for path, src := range files {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	m := NewModel(newFakeCore())
	m.mcpMgr.store = st
	m.OpenMCPManager()
	tt := newTester(t, m)
	if err := tt.Click(locales.ConnectorsTabCatalog()); err != nil {
		t.Fatalf("switch to catalog tab: %v", err)
	}
	tt.Frame()
	// Customize opens the add form filled from the catalog, without the
	// one-click OAuth sign-in; the user re-adds the server at its URL.
	if err := tt.Click(locales.ConnectorsCustomize() + " atlassian"); err != nil {
		t.Fatalf("customize atlassian: %v", err)
	}
	tt.Frame()
	m.mcpMgr.url = "https://mcp.atlassian.com/v1/sse"
	tt.Frame()
	if err := tt.Click(locales.McpAddButton()); err != nil {
		t.Fatalf("save atlassian: %v", err)
	}
	if m.mcpMgr.problem != "" {
		t.Fatalf("save failed: %s", m.mcpMgr.problem)
	}

	claude := jsonServer(t, st.ClaudePath, "atlassian")
	if claude["type"] != "sse" || claude["headers"] == nil {
		t.Fatalf("claude entry lost auth: %+v", claude)
	}
	if agy := jsonServer(t, st.AntigravityPath, "atlassian"); agy["headers"] == nil {
		t.Fatalf("antigravity entry lost auth: %+v", agy)
	}
	raw, err := os.ReadFile(st.CodexPath)
	if err != nil || !strings.Contains(string(raw), `bearer_token_env_var = "ATL_TOKEN"`) {
		t.Fatalf("codex entry lost auth:\n%s (err=%v)", raw, err)
	}
}

func jsonServer(t *testing.T, path, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	return root.MCPServers[name]
}
