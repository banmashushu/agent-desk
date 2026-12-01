package view

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func writeMCPFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, src := range files {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func readMCPFiles(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out[p] = string(raw)
	}
	return out
}

// TestMCPEditDefaultsToEnginesWithTheSameServer: a server of one name that
// differs per engine is edited only where it matches the form, and saving
// without a change writes nothing.
func TestMCPEditDefaultsToEnginesWithTheSameServer(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	writeMCPFiles(t, map[string]string{
		st.ClaudePath: `{"mcpServers":{"pg":{"type":"stdio","command":"npx","args":["-y","srv with space",""],` +
			`"env":{"MULTI":"line1\nline2","PLAIN":"v"}}}}`,
		st.CodexPath: "[mcp_servers.pg]\nurl = \"https://proxy.example/pg/mcp\"\n" +
			"bearer_token_env_var = \"PG_TOKEN\"\n",
		st.AntigravityPath: `{"mcpServers":{"pg":{"command":"npx","args":["-y","srv with space",""],` +
			`"env":{"MULTI":"line1\nline2","PLAIN":"v"}}}}`,
	})
	before := readMCPFiles(t, st.ClaudePath, st.CodexPath, st.AntigravityPath)

	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabLocal
	tt.Frame()
	mustClick(t, tt, "edit pg")
	if !m.mcpMgr.targets[agent.Claude] || m.mcpMgr.targets[agent.Codex] || !m.mcpMgr.targets[agent.Antigravity] {
		t.Fatalf("targets = %v, want Claude and Antigravity only", m.mcpMgr.targets)
	}

	// An unchanged save is a no-op.
	mustClick(t, tt, locales.McpAddButton())
	if m.mcpMgr.problem != "" {
		t.Fatalf("save failed: %s", m.mcpMgr.problem)
	}
	if after := readMCPFiles(t, st.ClaudePath, st.CodexPath, st.AntigravityPath); !mapsEqual(before, after) {
		t.Fatalf("an unchanged save rewrote config:\nbefore %q\nafter  %q", before, after)
	}

	// A real change keeps every arg and env value as it was.
	mustClick(t, tt, "edit pg")
	m.mcpMgr.command = "uvx"
	tt.Frame()
	mustClick(t, tt, locales.McpAddButton())
	if m.mcpMgr.problem != "" {
		t.Fatalf("save failed: %s", m.mcpMgr.problem)
	}
	for _, p := range []agent.Provider{agent.Claude, agent.Antigravity} {
		list, err := st.Load(p)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %+v (err=%v)", p, list, err)
		}
		e := list[0]
		if e.Command != "uvx" || !slices.Equal(e.Args, []string{"-y", "srv with space", ""}) ||
			e.Env["MULTI"] != "line1\nline2" || e.Env["PLAIN"] != "v" {
			t.Fatalf("%s: edited server = %#v", p, e)
		}
	}
	if got := readMCPFiles(t, st.CodexPath)[st.CodexPath]; got != before[st.CodexPath] {
		t.Fatalf("codex was rewritten:\n%s", got)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestMCPFormArgsAndEnvRoundTrip(t *testing.T) {
	args := []string{"-y", "srv with space", "", "  padded ", `"quoted"`, "a\nb"}
	if got := parseMCPArgs(formatMCPArgs(args)); !slices.Equal(got, args) {
		t.Fatalf("args round trip = %q, want %q", got, args)
	}
	if got := parseMCPArgs("-y\n@upstash/context7-mcp\n"); !slices.Equal(got, []string{"-y", "@upstash/context7-mcp"}) {
		t.Fatalf("typed args = %q", got)
	}
	env := map[string]string{"MULTI": "l1\nl2", "EMPTY": "", "SP": " x ", "EQ": "a=b", "Q": `"x"`}
	if got := parseMCPEnv(formatMCPEnv(env)); !mapsEqual(got, env) {
		t.Fatalf("env round trip = %q, want %q", got, env)
	}
	// A catalog hint left blank is not set.
	if got := parseMCPEnv("API_KEY=\nB=1"); len(got) != 1 || got["B"] != "1" {
		t.Fatalf("hint env = %q", got)
	}
}

// TestCatalogOAuthLoginOnInstalledConnectorKeepsItsURL: signing in to a
// connector that is already set up uses its configured URL and writes nothing.
func TestCatalogOAuthLoginOnInstalledConnectorKeepsItsURL(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	custom := config.MCPServerEntry{Name: "linear", URL: "https://proxy.example/linear/mcp"}
	if err := st.Upsert(agent.Codex, custom); err != nil {
		t.Fatal(err)
	}
	before := readMCPFiles(t, st.ClaudePath, st.CodexPath, st.AntigravityPath)
	var calls []string
	m.SetMCPOAuthRunner(func(_ context.Context, p agent.Provider, name string) error {
		calls = append(calls, string(p)+":"+name)
		return nil
	})
	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabCatalog
	tt.Frame()

	mustClick(t, tt, locales.ConnectorsOAuthLogin()+" linear")

	if len(calls) != 1 || calls[0] != "codex:linear" {
		t.Fatalf("oauth calls = %v, want [codex:linear]", calls)
	}
	if after := readMCPFiles(t, st.ClaudePath, st.CodexPath, st.AntigravityPath); !mapsEqual(before, after) {
		t.Fatalf("oauth login rewrote config:\nbefore %q\nafter  %q", before, after)
	}
	if raw := readMCPFiles(t, st.CodexPath)[st.CodexPath]; !strings.Contains(raw, "proxy.example") {
		t.Fatalf("custom URL lost:\n%s", raw)
	}
}
