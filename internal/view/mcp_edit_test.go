package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

// TestMCPEditFormRemovesWhatTheUserDeleted saves an edit as the form shows
// it: a secret deleted from the env and args cleared for a new command must
// leave every engine's file, while the headers the form never showed stay.
func TestMCPEditFormRemovesWhatTheUserDeleted(t *testing.T) {
	dir := t.TempDir()
	st := config.MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "config.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}
	files := map[string]string{
		st.ClaudePath: `{"mcpServers":{"pg":{"type":"stdio","command":"npx","args":["-y","srv"],` +
			`"env":{"TOKEN":"secret","B":"1"},"timeout":30000}}}`,
		st.CodexPath: "[mcp_servers.pg]\ncommand = \"npx\"\nargs = [\"-y\", \"srv\"]\n\n" +
			"[mcp_servers.pg.env]\nTOKEN = \"secret\"\nB = \"1\"\n",
		st.AntigravityPath: `{"mcpServers":{"pg":{"command":"npx","args":["-y","srv"],"env":{"TOKEN":"secret","B":"1"}}}}`,
	}
	for path, src := range files {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	m := NewModel(newFakeCore())
	m.mcpMgr.store = st
	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabLocal
	m.reloadMCPConfigs()
	tt := newTester(t, m)
	tt.Frame()
	if err := tt.Click("edit pg"); err != nil {
		t.Fatalf("edit pg: %v", err)
	}
	tt.Frame()
	m.mcpMgr.command, m.mcpMgr.argsText, m.mcpMgr.envText = "uvx", "", "B=1"
	tt.Frame()
	if err := tt.Click(locales.McpAddButton()); err != nil {
		t.Fatalf("save pg: %v", err)
	}
	if m.mcpMgr.problem != "" {
		t.Fatalf("save failed: %s", m.mcpMgr.problem)
	}

	for _, path := range []string{st.ClaudePath, st.AntigravityPath} {
		srv := jsonServer(t, path, "pg")
		env, _ := srv["env"].(map[string]any)
		if _, ok := srv["args"]; ok || env["TOKEN"] != nil || env["B"] != "1" || srv["command"] != "uvx" {
			t.Fatalf("%s: edited server = %+v", filepath.Base(path), srv)
		}
	}
	if srv := jsonServer(t, st.ClaudePath, "pg"); srv["timeout"] == nil {
		t.Fatalf("a key the form does not show was dropped: %+v", srv)
	}
	raw, err := os.ReadFile(st.CodexPath)
	if err != nil || strings.Contains(string(raw), "TOKEN") || strings.Contains(string(raw), "args") {
		t.Fatalf("codex kept what was removed:\n%s (err=%v)", raw, err)
	}
}
