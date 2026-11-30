package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestTraySummaryAndFlyoutView(t *testing.T) {
	now := time.Now()
	core := &fakeCore{
		sessions: []agent.Snapshot{
			{
				ID:        "s1",
				Title:     "Fix auth",
				Provider:  agent.Claude,
				Status:    agent.StatusWaiting,
				Branch:    "feat/auth",
				UpdatedAt: now,
				Approvals: []agent.Approval{
					{
						ID:      "ap1",
						Kind:    agent.ApprovalCommand,
						Title:   "Run go test",
						Detail:  "go test ./...",
						Options: []agent.Decision{agent.Allow, agent.Deny},
					},
				},
			},
			{
				ID:        "s2",
				Title:     "Refactor UI",
				Provider:  agent.Codex,
				Status:    agent.StatusWorking,
				UpdatedAt: now.Add(-time.Minute),
			},
		},
		quotas: []quota.Snapshot{
			{
				Provider:   agent.Codex,
				Configured: true,
				Available:  true,
				Windows:    []quota.Window{{Kind: quota.FiveHour, UsedPercent: 42}},
			},
		},
	}
	m := NewModel(core)
	m.Refresh()

	working, waiting := m.TraySummary()
	if working != 1 || waiting != 1 {
		t.Fatalf("TraySummary() = (%d, %d), want (1, 1)", working, waiting)
	}

	var openedID string
	var openedWindow bool
	hooks := TrayFlyoutHooks{
		OpenWindow:  func() { openedWindow = true },
		OpenSession: func(id string) { openedID = id },
	}

	tt := ui.NewTester(func(c *ui.Context) {
		m.TrayFlyoutView(c, hooks)
	}, 348, 460)

	if !tt.HasText("Fix auth") || !tt.HasText("Run go test") || !tt.HasText("Refactor UI") {
		t.Fatalf("expected flyout to show approval and sessions")
	}
	if err := tt.Click(locales.ApprovalAllow()); err != nil {
		t.Fatalf("clicking approval Allow inside flyout failed: %v", err)
	}
	if len(core.ctl.responses) != 1 || core.ctl.responses[0].decision != agent.Allow {
		t.Fatalf("expected 1-click Allow from tray flyout, got %+v", core.ctl.responses)
	}
	if err := tt.Click("Refactor UI"); err != nil {
		t.Fatalf("clicking session row in flyout failed: %v", err)
	}
	if openedID != "s2" {
		t.Fatalf("OpenSession hook = %q, want s2", openedID)
	}
	if err := tt.Click(locales.TrayOpenWindow()); err != nil {
		t.Fatalf("clicking Open window failed: %v", err)
	}
	if !openedWindow {
		t.Fatalf("expected OpenWindow hook to fire")
	}
}

func TestCodePreviewModalLoadsSourceAndGuardsInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.go")
	const src = "package main\n\nfunc main() {\n\tprintln(\"hello phase 14\")\n}\n"
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(bigPath, make([]byte, maxCodePreviewBytes+16), 0o644); err != nil {
		t.Fatal(err)
	}

	core := &fakeCore{
		sessions: []agent.Snapshot{
			{ID: "s1", Provider: agent.Claude, Cwd: dir, Status: agent.StatusIdle},
		},
	}
	m := NewModel(core)
	m.Refresh()

	// 1. Valid Go file loads with syntax highlighting and renders inside modal.
	m.OpenCodePreview("s1", dir, "main.go")
	if !m.codePreview.open || m.codePreview.problem != "" || m.codePreview.ed == nil {
		t.Fatalf("expected valid Go file to open in code preview, got %+v", m.codePreview)
	}
	tt := newTester(t, m)
	if !tt.HasText("main.go") || !tt.HasText(locales.CodePreviewWrap()) {
		t.Fatalf("expected code preview modal header and wrap toggle")
	}

	// 2. Binary file is safely rejected.
	m.OpenCodePreview("s1", dir, "blob.bin")
	if m.codePreview.problem != locales.CodePreviewBinary() {
		t.Fatalf("binary problem = %q, want %q", m.codePreview.problem, locales.CodePreviewBinary())
	}

	// 3. Oversized file is safely rejected.
	m.OpenCodePreview("s1", dir, "huge.txt")
	if m.codePreview.problem != locales.CodePreviewTooLarge() {
		t.Fatalf("oversize problem = %q, want %q", m.codePreview.problem, locales.CodePreviewTooLarge())
	}

	// 4. Path traversal outside workspace is rejected.
	m.OpenCodePreview("s1", dir, "../etc/passwd")
	if m.codePreview.problem != locales.CodePreviewFailed() {
		t.Fatalf("traversal problem = %q, want %q", m.codePreview.problem, locales.CodePreviewFailed())
	}
}

func TestTrimTerminalScreen(t *testing.T) {
	raw := "line 1\r\nline 2\r\nerror: build failed\r\n\r\n   \r\n"
	got := trimTerminalScreen(raw)
	if !strings.Contains(got, "error: build failed") || strings.HasSuffix(got, "\n") {
		t.Fatalf("unexpected trimmed terminal screen: %q", got)
	}
}

func TestSetOnSelectNotifiesOnSwitch(t *testing.T) {
	core := &fakeCore{
		sessions: []agent.Snapshot{
			{ID: "s1", Provider: agent.Claude, Cwd: "/tmp/a"},
			{ID: "s2", Provider: agent.Codex, Cwd: "/tmp/b"},
		},
	}
	m := NewModel(core)
	var seen []string
	m.SetOnSelect(func(s agent.Snapshot, ok bool) {
		if ok {
			seen = append(seen, s.ID+":"+s.Cwd)
		}
	})
	m.Select("s2")
	if len(seen) < 2 || seen[len(seen)-1] != "s2:/tmp/b" {
		t.Fatalf("expected SetOnSelect to report s2:/tmp/b, got %v", seen)
	}
}
