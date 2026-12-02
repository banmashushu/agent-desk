package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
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
