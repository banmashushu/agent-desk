package view

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestPhase12ProjectScriptsAutoDetectAndTerminalFixWithAgent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"build":"vite build","lint":"eslint ."}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	parsed := config.ParseScriptsText("Unit: go test -race ./...\n# comment\ngolangci-lint run\n")
	if len(parsed) != 2 || parsed[0].Name != "Unit" || parsed[0].Command != "go test -race ./..." || parsed[1].Command != "golangci-lint run" {
		t.Fatalf("ParseScriptsText = %+v", parsed)
	}
	if got := config.FormatScriptsText(parsed); !strings.Contains(got, "Unit: go test -race ./...") {
		t.Fatalf("FormatScriptsText = %q", got)
	}

	detected := detectProjectScripts(dir)
	foundGoTest, foundPnpmBuild := false, false
	for _, sc := range detected {
		if sc.Command == "go test ./..." {
			foundGoTest = true
		}
		if sc.Command == "pnpm build" {
			foundPnpmBuild = true
		}
	}
	if !foundGoTest || !foundPnpmBuild {
		t.Fatalf("detected scripts = %+v", detected)
	}

	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)

	m := NewModel(core)
	m.runShell = func(_ context.Context, _ string, cmd string, _ []string, onLine func(string)) int {
		onLine("FAIL: TestPayment (0.01s)")
		return 1
	}
	tt := newTester(t, m)

	// Open terminal drawer -> quick script chips render -> run "Go Test" -> fails -> click "Ask Agent to fix".
	m.ToggleTerminal()
	tt.Frame()
	tt.Advance(time.Second) // the drawer slides up
	if err := tt.Click("Go Test"); err != nil {
		t.Fatalf("click quick script chip: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click(locales.TerminalFixWithAgent()); err != nil {
		t.Fatalf("click Ask Agent to fix: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "go test ./...") || !strings.Contains(sent[0].text, "FAIL: TestPayment") {
		t.Fatalf("fix prompt sent = %+v", sent)
	}
}

func TestPhase12MidThreadHandoffWithQuotaRecommendation(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	core.quotas = []quota.Snapshot{
		{Provider: agent.Claude, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 95}}},
		{Provider: agent.Codex, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 60}}},
		{Provider: agent.Antigravity, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 5}}},
	}
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/shop"
	sessions[0].Steps = []agent.Step{
		{Title: "Design API", Status: agent.StepDone},
		{Title: "Write tests", Status: agent.StepInProgress},
	}
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "api.go", Status: "modified", Added: 15, Deleted: 2}},
			},
		},
	}

	m := NewModel(core)
	tt := newTester(t, m)

	// Open Handoff from session More menu -> auto-recommends Antigravity (95% headroom).
	clickSessionMenu(t, tt, locales.HandoffAction())
	tt.Frame()
	if !m.handoff.open || m.handoff.target != agent.Antigravity {
		t.Fatalf("handoff target = %q, want antigravity (open=%v)", m.handoff.target, m.handoff.open)
	}
	if !tt.HasText(locales.HandoffRecommended()) || !tt.HasText(locales.HandoffQuotaLeft("95")) {
		t.Fatalf("quota recommendation missing: %q", tt.Texts())
	}

	m.handoff.note = "Finish integration tests"
	tt.Frame()
	if err := tt.Click(locales.HandoffConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.handoff.open {
		t.Fatal("handoff modal should close after confirm")
	}
	if len(core.requests) != 1 || core.requests[0].Provider != agent.Antigravity || core.requests[0].Cwd != "/src/shop" {
		t.Fatalf("new session requests = %+v", core.requests)
	}
	sent := core.sentMessages()
	if len(sent) != 1 ||
		!strings.Contains(sent[0].text, "Finish integration tests") ||
		!strings.Contains(sent[0].text, "api.go") ||
		!strings.Contains(sent[0].text, "Write tests") {
		t.Fatalf("handoff prompt = %+v", sent)
	}
}
