package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func writeJSONFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func serverObj(t *testing.T, path, name string) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &root); err != nil {
		t.Fatalf("parse %s: %v", filepath.Base(path), err)
	}
	servers, _ := root["mcpServers"].(map[string]any)
	obj, _ := servers[name].(map[string]any)
	return obj
}

func TestClaudeUpsertMergesAndKeepsAuth(t *testing.T) {
	st := MCPStore{ClaudePath: filepath.Join(t.TempDir(), ".claude.json")}
	writeJSONFile(t, st.ClaudePath, `{"numStartups": 12345678901234567890, "mcpServers": {
  "atlassian": {"type": "sse", "url": "https://mcp.atlassian.com/v1/sse",
    "headers": {"Authorization": "Bearer ${ATL_TOKEN}"}, "timeout": 30000}}}`)

	entry := MCPServerEntry{Name: "atlassian", URL: "https://mcp.atlassian.com/v1/sse"}
	if err := st.Upsert(agent.Claude, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, st.ClaudePath, "atlassian")
	if obj["type"] != "sse" {
		t.Fatalf("type changed to %v", obj["type"])
	}
	headers, _ := obj["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer ${ATL_TOKEN}" || obj["timeout"] == nil {
		t.Fatalf("auth or unknown keys lost: %+v", obj)
	}
	// Large integers must survive the round trip unchanged.
	if raw := readFile(t, st.ClaudePath); !strings.Contains(raw, "12345678901234567890") {
		t.Fatalf("number precision lost:\n%s", raw)
	}
}

func TestClaudeUpsertMergesEnvAndKeepsArgsWhenUnset(t *testing.T) {
	st := MCPStore{ClaudePath: filepath.Join(t.TempDir(), ".claude.json")}
	writeJSONFile(t, st.ClaudePath, `{"mcpServers": {"github": {"type": "stdio", "command": "npx",
  "args": ["-y", "@modelcontextprotocol/server-github"], "env": {"GITHUB_TOKEN": "tok"}}}}`)

	entry := MCPServerEntry{Name: "github", Command: "npx", Env: map[string]string{"EXTRA": "1"}}
	if err := st.Upsert(agent.Claude, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, st.ClaudePath, "github")
	env, _ := obj["env"].(map[string]any)
	args, _ := obj["args"].([]any)
	if env["GITHUB_TOKEN"] != "tok" || env["EXTRA"] != "1" || len(args) != 2 || obj["type"] != "stdio" {
		t.Fatalf("merge lost fields: %+v", obj)
	}
}

func TestClaudeUpsertSwitchingTransportDropsOldTransport(t *testing.T) {
	st := MCPStore{ClaudePath: filepath.Join(t.TempDir(), ".claude.json")}
	writeJSONFile(t, st.ClaudePath, `{"mcpServers": {"docs": {"type": "http", "url": "https://x.example.com",
  "headers": {"X": "1"}, "alwaysAllow": ["search"]}}}`)

	if err := st.Upsert(agent.Claude, MCPServerEntry{Name: "docs", Command: "docs-mcp"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, st.ClaudePath, "docs")
	if obj["command"] != "docs-mcp" || obj["url"] != nil || obj["headers"] != nil || obj["type"] != nil {
		t.Fatalf("old transport fields kept: %+v", obj)
	}
	if obj["alwaysAllow"] == nil {
		t.Fatalf("unrelated key lost: %+v", obj)
	}
}

func TestAntigravityUpsertMergesAndKeepsAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp_config.json")
	st := MCPStore{AntigravityPath: path}
	writeJSONFile(t, path, `{"mcpServers": {"sentry": {"url": "https://mcp.sentry.dev/mcp",
  "headers": {"Authorization": "Bearer x"}, "disabled": true}}}`)

	if err := st.Upsert(agent.Antigravity, MCPServerEntry{Name: "sentry", URL: "https://mcp.sentry.dev/v2"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, path, "sentry")
	if obj["url"] != "https://mcp.sentry.dev/v2" || obj["serverUrl"] != nil {
		t.Fatalf("url key not updated in place: %+v", obj)
	}
	if obj["headers"] == nil || obj["disabled"] != true {
		t.Fatalf("auth or flags lost: %+v", obj)
	}
}

func TestAntigravityUsesDocumentedConfigPathAndReadsLegacy(t *testing.T) {
	home := t.TempDir()
	st := DefaultMCPStore(home)
	documented := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	legacy := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	if st.AntigravityPath != documented {
		t.Fatalf("antigravity path = %s, want %s", st.AntigravityPath, documented)
	}
	writeJSONFile(t, documented, `{"mcpServers": {"docs": {"serverUrl": "https://docs.example.com/mcp"}}}`)
	writeJSONFile(t, legacy, `{"mcpServers": {"old": {"command": "old-mcp", "env": {"A": "b"}, "disabled": true},
  "docs": {"serverUrl": "https://stale.example.com"}}}`)

	list, err := st.Load(agent.Antigravity)
	if err != nil || len(list) != 2 || list[0].Name != "docs" || list[0].URL != "https://docs.example.com/mcp" || list[1].Name != "old" {
		t.Fatalf("load = %+v (err=%v)", list, err)
	}

	// Updating a legacy-only server writes it to the documented file and
	// keeps the fields it had there.
	if err := st.Upsert(agent.Antigravity, MCPServerEntry{Name: "old", Command: "new-mcp"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, documented, "old")
	if obj["command"] != "new-mcp" || obj["env"] == nil || obj["disabled"] != true {
		t.Fatalf("documented entry = %+v", obj)
	}
	if serverObj(t, documented, "docs") == nil || serverObj(t, legacy, "old") == nil {
		t.Fatal("upsert lost servers from one of the files")
	}

	// Delete removes the server from both files.
	if err := st.Delete(agent.Antigravity, "old"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if serverObj(t, documented, "old") != nil || serverObj(t, legacy, "old") != nil {
		t.Fatal("delete left the server behind")
	}
	if serverObj(t, legacy, "docs") == nil {
		t.Fatal("delete removed an unrelated legacy server")
	}
}
