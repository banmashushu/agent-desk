package config

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

// TestClaudeUpsertToANewURLTakesItsTransport keeps a server's auth when its
// URL moves, but not its old transport: an endpoint that moved off /sse
// speaks Streamable HTTP, and keeping "sse" would point Claude at it the
// wrong way.
func TestClaudeUpsertToANewURLTakesItsTransport(t *testing.T) {
	st := MCPStore{ClaudePath: filepath.Join(t.TempDir(), ".claude.json")}
	writeJSONFile(t, st.ClaudePath, `{"mcpServers": {
  "atlassian": {"type": "sse", "url": "https://mcp.atlassian.com/v1/sse",
    "headers": {"Authorization": "Bearer ${ATL_TOKEN}"}}}}`)

	entry := MCPServerEntry{Name: "atlassian", URL: "https://mcp.atlassian.com/v1/mcp"}
	if err := st.Upsert(agent.Claude, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	obj := serverObj(t, st.ClaudePath, "atlassian")
	if obj["type"] != "http" || obj["url"] != entry.URL {
		t.Fatalf("moved server = %+v, want http at the new URL", obj)
	}
	if headers, _ := obj["headers"].(map[string]any); headers["Authorization"] != "Bearer ${ATL_TOKEN}" {
		t.Fatalf("auth lost: %+v", obj)
	}
}
