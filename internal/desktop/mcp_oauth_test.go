package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/view"
)

func TestMCPOAuthCommandMapping(t *testing.T) {
	tools := config.Tools{Claude: "/usr/local/bin/claude", Codex: "/usr/local/bin/codex"}

	bin, args, err := mcpOAuthCommand(agent.Claude, tools, "github")
	if err != nil || bin != tools.Claude || strings.Join(args, " ") != "mcp login github" {
		t.Fatalf("claude = (%q, %v, %v)", bin, args, err)
	}

	bin, args, err = mcpOAuthCommand(agent.Codex, tools, "atlassian")
	if err != nil || bin != tools.Codex || strings.Join(args, " ") != "mcp login atlassian" {
		t.Fatalf("codex = (%q, %v, %v)", bin, args, err)
	}

	if _, _, err := mcpOAuthCommand(agent.Antigravity, tools, "github"); err == nil {
		t.Fatal("expected error for unsupported provider")
	}
}

func TestMCPOAuthRunnerExecutesAndSurfacesError(t *testing.T) {
	dir := t.TempDir()
	okBin := filepath.Join(dir, "fake-claude")
	okScript := "#!/bin/sh\nif [ \"$1\" = \"mcp\" ] && [ \"$2\" = \"login\" ] && [ \"$3\" = \"github\" ]; then exit 0; fi\necho 'Error: unexpected args' >&2\nexit 1\n"
	if err := os.WriteFile(okBin, []byte(okScript), 0o755); err != nil {
		t.Fatal(err)
	}
	failBin := filepath.Join(dir, "fake-codex")
	failScript := "#!/bin/sh\necho 'WARNING: proceeding, even though we could not create PATH aliases' >&2\necho '\x1b[31mError: GitHub MCP does not support OAuth.\x1b[0m' >&2\nexit 1\n"
	if err := os.WriteFile(failBin, []byte(failScript), 0o755); err != nil {
		t.Fatal(err)
	}

	runner := newMCPOAuthRunner(config.Tools{Claude: okBin, Codex: failBin}, os.Environ())

	if err := runner(context.Background(), agent.Claude, "github"); err != nil {
		t.Fatalf("expected success for claude github, got %v", err)
	}

	err := runner(context.Background(), agent.Codex, "github")
	if err == nil || !strings.Contains(err.Error(), "GitHub MCP does not support OAuth") {
		t.Fatalf("expected stripped error message, got %v", err)
	}
	if strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("expected ANSI codes stripped, got %q", err.Error())
	}
}

func TestMCPOAuthRunnerExtractsAndOpensAuthorizeURL(t *testing.T) {
	dir := t.TempDir()
	codexBin := filepath.Join(dir, "fake-codex-oauth")
	wantURL := "https://mcp.atlassian.com/v1/authorize?response_type=code&client_id=abc&redirect_uri=http%3A%2F%2F127.0.0.1%3A49618%2Fcallback"
	script := "#!/bin/sh\n" +
		"echo 'Listening on http://127.0.0.1:49618/callback'\n" +
		"echo 'Authorize `atlassian` by opening this URL in your browser:'\n" +
		"echo '" + wantURL + "'\n" +
		"exit 0\n"
	if err := os.WriteFile(codexBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var opened []string
	var notified []string
	runner := newMCPOAuthRunnerWithOpener(config.Tools{Codex: codexBin}, os.Environ(), func(u string) error {
		mu.Lock()
		opened = append(opened, u)
		mu.Unlock()
		return nil
	})

	ctx := view.WithMCPOAuthURLCallback(context.Background(), func(u string) {
		mu.Lock()
		notified = append(notified, u)
		mu.Unlock()
	})
	if err := runner(ctx, agent.Codex, "atlassian"); err != nil {
		t.Fatalf("runner error: %v", err)
	}
	if len(opened) != 1 || opened[0] != wantURL {
		t.Fatalf("opened URLs = %v, want [%s]", opened, wantURL)
	}
	if len(notified) != 1 || notified[0] != wantURL {
		t.Fatalf("notified URLs = %v, want [%s]", notified, wantURL)
	}
}

func TestParseCodexAndClaudeMCPAuthStatus(t *testing.T) {
	codexRaw := []byte("WARNING: noisy line\n[\n" +
		`{"name":"atlassian","auth_status":"not_logged_in"},` + "\n" +
		`{"name":"gendo","auth_status":"oauth"},` + "\n" +
		`{"name":"linear","auth_status":"bearer_token"},` + "\n" +
		`{"name":"chowbus","auth_status":"unsupported"}` + "\n]\n")
	codexMap := parseCodexMCPAuthJSON(codexRaw)
	if codexMap["atlassian"].Status != view.MCPAuthNeedsAuth {
		t.Fatalf("codex atlassian = %+v, want NeedsAuth", codexMap["atlassian"])
	}
	if codexMap["gendo"].Status != view.MCPAuthConnected {
		t.Fatalf("codex gendo = %+v, want Connected", codexMap["gendo"])
	}
	if codexMap["linear"].Status != view.MCPAuthConnected {
		t.Fatalf("codex linear = %+v, want Connected", codexMap["linear"])
	}
	if codexMap["chowbus"].Status != view.MCPAuthUnsupported {
		t.Fatalf("codex chowbus = %+v, want Unsupported", codexMap["chowbus"])
	}

	claudeRaw := strings.Join([]string{
		"Checking MCP server health…",
		"claude.ai Atlassian: https://mcp.atlassian.com/v2/mcp - ✔ Connected",
		"claude.ai Notion: https://mcp.notion.com/mcp - ! Needs authentication",
		"gendo: https://gendo.chowbus.com/mcp (HTTP) - ✔ Connected",
		"broken: https://broken.example/mcp (HTTP) - ✘ Failed to connect — ENOTFOUND",
		"chowbus: /bin/chowbus mcp - - Not checked (folder not trusted)",
	}, "\n")
	claudeMap := parseClaudeMCPList(claudeRaw)
	if claudeMap["gendo"].Status != view.MCPAuthConnected {
		t.Fatalf("claude gendo = %+v, want Connected", claudeMap["gendo"])
	}
	if claudeMap["claude.ai atlassian"].DisplayName != "claude.ai Atlassian" || !claudeMap["claude.ai atlassian"].IsCloud {
		t.Fatalf("claude.ai atlassian cloud metadata = %+v", claudeMap["claude.ai atlassian"])
	}
	if claudeMap["atlassian"].Status != view.MCPAuthConnected || claudeMap["atlassian"].IsCloud {
		t.Fatalf("claude atlassian alias = %+v, want Connected non-cloud alias", claudeMap["atlassian"])
	}
	if claudeMap["notion"].Status != view.MCPAuthNeedsAuth {
		t.Fatalf("claude notion alias = %+v, want NeedsAuth", claudeMap["notion"])
	}
	if claudeMap["broken"].Status != view.MCPAuthFailed {
		t.Fatalf("claude broken = %+v, want Failed", claudeMap["broken"])
	}
	if claudeMap["chowbus"].Status != view.MCPAuthUnknown {
		t.Fatalf("claude chowbus = %+v, want Unknown", claudeMap["chowbus"])
	}
}
