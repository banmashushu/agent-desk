package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

// TestClaudeEditWritesTheFormsFieldsExactly drops what the user removed in
// the edit form, which shows a server's command, args and env in full: a
// deleted env secret must leave the file, and a new command must not run
// with the old one's args. What the form does not show stays.
func TestClaudeEditWritesTheFormsFieldsExactly(t *testing.T) {
	st := MCPStore{ClaudePath: filepath.Join(t.TempDir(), ".claude.json")}
	writeJSONFile(t, st.ClaudePath, `{"mcpServers": {"pg": {"type": "stdio", "command": "npx",
  "args": ["-y", "srv", "postgres://x"], "env": {"TOKEN": "secret", "B": "1"}, "timeout": 30000}}}`)

	edited := MCPServerEntry{Name: "pg", Command: "uvx", Env: map[string]string{"B": "1"}}
	if err := st.Edit(agent.Claude, edited); err != nil {
		t.Fatalf("edit: %v", err)
	}
	obj := serverObj(t, st.ClaudePath, "pg")
	if _, ok := obj["args"]; ok {
		t.Fatalf("the old command's args stayed: %+v", obj)
	}
	env, _ := obj["env"].(map[string]any)
	if _, ok := env["TOKEN"]; ok || env["B"] != "1" {
		t.Fatalf("env = %+v, want only B", env)
	}
	if obj["command"] != "uvx" || obj["timeout"] == nil {
		t.Fatalf("edited server = %+v", obj)
	}
}

func TestCodexEditWritesTheFormsFieldsExactly(t *testing.T) {
	st := MCPStore{CodexPath: filepath.Join(t.TempDir(), "config.toml")}
	src := "model = \"gpt-5\"\n\n[mcp_servers.pg]\ncommand = \"npx\"\nargs = [\"-y\", \"srv\", \"postgres://x\"]\n" +
		"startup_timeout_sec = 20\n\n[mcp_servers.pg.env]\nTOKEN = \"secret\"\nB = \"1\"\n"
	if err := os.WriteFile(st.CodexPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := MCPServerEntry{Name: "pg", Command: "uvx", Env: map[string]string{"B": "1"}}
	if err := st.Edit(agent.Codex, edited); err != nil {
		t.Fatalf("edit: %v", err)
	}
	raw, err := os.ReadFile(st.CodexPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if strings.Contains(out, "args") || strings.Contains(out, "TOKEN") {
		t.Fatalf("removed args or env stayed:\n%s", out)
	}
	for _, want := range []string{`command = "uvx"`, `B = "1"`, "startup_timeout_sec = 20", `model = "gpt-5"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("edited config lacks %q:\n%s", want, out)
		}
	}
	if _, err := scanTOML(out); err != nil {
		t.Fatalf("edited config does not parse: %v\n%s", err, out)
	}
}

// TestAntigravityDeleteIgnoresABrokenLegacyFile removes a server from the
// documented file though the legacy one does not parse: listing already
// skips that file, so deleting must not fail on it.
func TestAntigravityDeleteIgnoresABrokenLegacyFile(t *testing.T) {
	dir := t.TempDir()
	st := MCPStore{
		AntigravityPath:       filepath.Join(dir, "config", "mcp_config.json"),
		AntigravityLegacyPath: filepath.Join(dir, "antigravity", "mcp_config.json"),
	}
	writeJSONFile(t, st.AntigravityPath, `{"mcpServers": {"pg": {"command": "npx"}}}`)
	writeJSONFile(t, st.AntigravityLegacyPath, `{not json`)
	if err := st.Delete(agent.Antigravity, "pg"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if obj := serverObj(t, st.AntigravityPath, "pg"); obj != nil {
		t.Fatalf("server still there: %+v", obj)
	}
}
