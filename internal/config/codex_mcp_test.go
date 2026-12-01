package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func codexOnlyStore(t *testing.T, src string) MCPStore {
	t.Helper()
	st := MCPStore{CodexPath: filepath.Join(t.TempDir(), "config.toml")}
	if err := os.WriteFile(st.CodexPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return st
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCodexDeleteRemovesServerSubTablesAndKeepsNeighbours(t *testing.T) {
	st := codexOnlyStore(t, `model = "o3"

[mcp_servers.figma]
url = "https://mcp.figma.com/mcp"
bearer_token_env_var = "FIGMA_TOKEN"

[mcp_servers.figma.http_headers]
X-Figma-Region = "us-east-1"

[mcp_servers.figma.tools.search]
approval_mode = "approve"

# Telemetry stays off.
[analytics]
enabled = false
`)
	if err := st.Delete(agent.Codex, "figma"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	want := `model = "o3"

# Telemetry stays off.
[analytics]
enabled = false
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after delete:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexUpsertKeepsMultilineStringsIntact(t *testing.T) {
	head := `developer_instructions = """
Prefer these servers:
[mcp_servers.github]
"""

`
	st := codexOnlyStore(t, head+`[mcp_servers.github]
command = "npx"
`)
	entry := MCPServerEntry{Name: "github", Command: "uvx", Args: []string{"mcp-github"}}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got := readFile(t, st.CodexPath)
	want := head + `[mcp_servers.github]
command = "uvx"
args = ["mcp-github"]
`
	if got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexUpsertRefusesInlineServerInsteadOfDuplicatingIt(t *testing.T) {
	src := `[mcp_servers]
github = { command = "npx", args = ["-y", "server-github"] }
`
	st := codexOnlyStore(t, src)
	list, err := st.Load(agent.Codex)
	if err != nil || len(list) != 1 || list[0].Command != "npx" || len(list[0].Args) != 2 {
		t.Fatalf("load inline server = %+v (err=%v)", list, err)
	}
	if err := st.Upsert(agent.Codex, MCPServerEntry{Name: "github", Command: "uvx"}); err == nil {
		t.Fatal("upsert of an inline server should be refused")
	}
	if got := readFile(t, st.CodexPath); got != src {
		t.Fatalf("refused upsert changed the file:\n%s", got)
	}
	if err := st.Delete(agent.Codex, "github"); err != nil {
		t.Fatalf("delete inline server: %v", err)
	}
	if got := readFile(t, st.CodexPath); got != "[mcp_servers]\n" {
		t.Fatalf("after delete = %q", got)
	}
}

func TestCodexUpsertNewServerAppendsAndKeepsEverythingElse(t *testing.T) {
	src := `# Codex settings
model = "o3" # default model
approval_policy = 'on-request'
tui = { theme = "dark", notifications = ["done", "error"] }

[profiles.fast]
model = "o4-mini"
`
	st := codexOnlyStore(t, src)
	entry := MCPServerEntry{Name: "context7", Command: "npx", Args: []string{"-y", "@upstash/context7-mcp"},
		Env: map[string]string{"B_KEY": "2", "A_KEY": "1"}}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := src + `
[mcp_servers.context7]
command = "npx"
args = ["-y", "@upstash/context7-mcp"]

[mcp_servers.context7.env]
A_KEY = "1"
B_KEY = "2"
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexUpsertMergesIntoExistingServerInPlace(t *testing.T) {
	st := codexOnlyStore(t, `[mcp_servers.github]
command = "npx"
args = [
  "-y",
  "@modelcontextprotocol/server-github",
]
startup_timeout_sec = 20 # slow first start

[mcp_servers.github.env]
GITHUB_TOKEN = "tok"

[profiles.fast]
model = "o4-mini"
`)
	entry := MCPServerEntry{Name: "github", Command: "npx", Args: []string{"-y", "@mcp/new"},
		Env: map[string]string{"EXTRA": "1"}}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := `[mcp_servers.github]
command = "npx"
args = ["-y", "@mcp/new"]
startup_timeout_sec = 20 # slow first start

[mcp_servers.github.env]
GITHUB_TOKEN = "tok"
EXTRA = "1"

[profiles.fast]
model = "o4-mini"
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexUpsertMergesInlineEnv(t *testing.T) {
	st := codexOnlyStore(t, `[mcp_servers.db]
command = "pg-mcp"
env = { "PGHOST" = "localhost", PGPORT = "5432" }
`)
	entry := MCPServerEntry{Name: "db", Command: "pg-mcp", Env: map[string]string{"PGPORT": "6543", "PGUSER": "me"}}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := `[mcp_servers.db]
command = "pg-mcp"
env = { "PGHOST" = "localhost", PGPORT = "6543", PGUSER = "me" }
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
	list, err := st.Load(agent.Codex)
	if err != nil || len(list) != 1 || list[0].Env["PGHOST"] != "localhost" || list[0].Env["PGUSER"] != "me" {
		t.Fatalf("load = %+v (err=%v)", list, err)
	}
}

func TestCodexUpsertKeepsAuthOfRemoteServer(t *testing.T) {
	st := codexOnlyStore(t, `[mcp_servers.atlassian]
url = "https://mcp.atlassian.com/v1/sse"
bearer_token_env_var = "ATL_TOKEN"
tool_timeout_sec = 90

[mcp_servers.atlassian.http_headers]
X-Org = "acme"
`)
	entry := MCPServerEntry{Name: "atlassian", URL: "https://mcp.atlassian.com/v1/mcp", Env: map[string]string{"IGNORED": "x"}}
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Codex rejects env on url servers, so env is not written there.
	want := `[mcp_servers.atlassian]
url = "https://mcp.atlassian.com/v1/mcp"
bearer_token_env_var = "ATL_TOKEN"
tool_timeout_sec = 90

[mcp_servers.atlassian.http_headers]
X-Org = "acme"
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexUpsertSwitchingTransportDropsOldTransportFields(t *testing.T) {
	st := codexOnlyStore(t, `[mcp_servers.docs]
command = "npx"
args = ["docs-mcp"]
enabled = false

[mcp_servers.docs.env]
TOKEN = "x"
`)
	if err := st.Upsert(agent.Codex, MCPServerEntry{Name: "docs", URL: "https://docs.example.com/mcp"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := `[mcp_servers.docs]
enabled = false
url = "https://docs.example.com/mcp"
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodexEditsRefuseUnparseableConfig(t *testing.T) {
	src := "model = \"o3\n[mcp_servers.x]\ncommand = \"y\"\n"
	st := codexOnlyStore(t, src)
	if err := st.Upsert(agent.Codex, MCPServerEntry{Name: "x", Command: "z"}); err == nil {
		t.Fatal("upsert into an unparseable config should fail")
	}
	if err := st.Delete(agent.Codex, "x"); err == nil {
		t.Fatal("delete from an unparseable config should fail")
	}
	if got := readFile(t, st.CodexPath); got != src {
		t.Fatalf("file changed:\n%s", got)
	}
}

func TestUpsertRejectsCommandAndURLTogether(t *testing.T) {
	st := codexOnlyStore(t, "")
	err := st.Upsert(agent.Codex, MCPServerEntry{Name: "x", Command: "npx", URL: "https://x.example.com"})
	if err == nil || strings.Contains(err.Error(), st.CodexPath) {
		t.Fatalf("want a path-free error, got %v", err)
	}
}

func TestCodexUpsertPlacesNewServerAfterExistingServers(t *testing.T) {
	st := codexOnlyStore(t, `[mcp_servers]
# Servers shared by every profile.

[mcp_servers.a]
url = "https://a.example.com"

[mcp_servers.a.http_headers]
X = "1"

[other]
k = 1
`)
	if err := st.Upsert(agent.Codex, MCPServerEntry{Name: "b", URL: "https://b.example.com"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	want := `[mcp_servers]
# Servers shared by every profile.

[mcp_servers.a]
url = "https://a.example.com"

[mcp_servers.a.http_headers]
X = "1"

[mcp_servers.b]
url = "https://b.example.com"

[other]
k = 1
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after upsert:\n%s\nwant:\n%s", got, want)
	}
}
