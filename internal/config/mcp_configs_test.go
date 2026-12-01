package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestMCPStoreReadWriteSyncAndPreserveUnrelatedConfig(t *testing.T) {
	dir := t.TempDir()
	st := MCPStore{
		ClaudePath:      filepath.Join(dir, ".claude.json"),
		CodexPath:       filepath.Join(dir, "codex.toml"),
		AntigravityPath: filepath.Join(dir, "mcp_config.json"),
	}

	// Pre-populate unrelated settings in Claude JSON and Codex TOML to ensure they are preserved.
	if err := os.WriteFile(st.ClaudePath, []byte(`{"theme":"dark","mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.CodexPath, []byte("model = \"o3\"\n\n[analytics]\nenabled = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	claudeList, err := st.Load(agent.Claude)
	if err != nil || len(claudeList) != 1 || claudeList[0].Name != "github" {
		t.Fatalf("claude load = %+v (err=%v)", claudeList, err)
	}

	// Sync "github" from Claude to Codex & Antigravity.
	entry := claudeList[0]
	entry.Env = map[string]string{"GITHUB_TOKEN": "tok_123"}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("codex upsert: %v", err)
	}
	if err := st.Upsert(agent.Antigravity, entry); err != nil {
		t.Fatalf("antigravity upsert: %v", err)
	}

	codexList, err := st.Load(agent.Codex)
	if err != nil || len(codexList) != 1 || codexList[0].Command != "npx" || codexList[0].Env["GITHUB_TOKEN"] != "tok_123" {
		t.Fatalf("codex load = %+v (err=%v)", codexList, err)
	}
	codexRaw, _ := os.ReadFile(st.CodexPath)
	if !strings.Contains(string(codexRaw), `model = "o3"`) || !strings.Contains(string(codexRaw), `[analytics]`) {
		t.Fatalf("codex unrelated settings lost:\n%s", string(codexRaw))
	}

	agyList, err := st.Load(agent.Antigravity)
	if err != nil || len(agyList) != 1 || agyList[0].Name != "github" {
		t.Fatalf("antigravity load = %+v (err=%v)", agyList, err)
	}

	// Delete from Codex and confirm unrelated keys remain intact.
	if err := st.Delete(agent.Codex, "github"); err != nil {
		t.Fatalf("codex delete: %v", err)
	}
	codexAfter, err := st.Load(agent.Codex)
	if err != nil || len(codexAfter) != 0 {
		t.Fatalf("codex after delete = %+v (err=%v)", codexAfter, err)
	}
	codexRaw, _ = os.ReadFile(st.CodexPath)
	if !strings.Contains(string(codexRaw), `model = "o3"`) {
		t.Fatalf("codex unrelated settings lost after delete:\n%s", string(codexRaw))
	}
}

func TestMCPStoreRemoteTransportAndOAuthTemplates(t *testing.T) {
	dir := t.TempDir()
	st := MCPStore{ClaudePath: filepath.Join(dir, ".claude.json")}

	if err := st.Upsert(agent.Claude, MCPServerEntry{Name: "github", URL: "https://api.githubcopilot.com/mcp/"}); err != nil {
		t.Fatalf("upsert http: %v", err)
	}
	if err := st.Upsert(agent.Claude, MCPServerEntry{Name: "legacy", URL: "https://mcp.example.com/v1/sse"}); err != nil {
		t.Fatalf("upsert sse: %v", err)
	}
	raw, err := os.ReadFile(st.ClaudePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"type": "http"`) {
		t.Fatalf("expected http transport for github:\n%s", text)
	}
	if !strings.Contains(text, `"type": "sse"`) {
		t.Fatalf("expected sse transport for /sse endpoint:\n%s", text)
	}

	templates := PopularConnectorTemplates()
	var gh *ConnectorTemplate
	for i := range templates {
		if templates[i].ID == "github" {
			gh = &templates[i]
			break
		}
	}
	if gh == nil {
		t.Fatal("github template missing")
	}
	if gh.AuthMode != ConnectorAuthOAuth || !strings.HasPrefix(gh.Entry.URL, "https://") {
		t.Fatalf("github template should use remote OAuth, got %+v", gh)
	}
}
