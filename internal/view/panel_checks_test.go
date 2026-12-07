package view

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/changes"
)

func setupGoProjectDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPanelChecksRunExpandAndFixWithAgent(t *testing.T) {
	dir := setupGoProjectDir(t)
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		"s-claude": {State: changes.Ready},
	}

	failTest := true
	m := NewModel(core)
	m.runShell = func(ctx context.Context, cwd, cmd string, extraEnv []string, onLine func(string)) int {
		if cwd != dir {
			t.Errorf("runShell cwd = %q, want %q", cwd, dir)
		}
		switch cmd {
		case "go vet ./...":
			onLine("vet ok")
			return 0
		case "go test ./...":
			if failTest {
				onLine("--- FAIL: TestCheckout (0.01s)")
				onLine("checkout_test.go:19: expected total 42, got 0")
				return 1
			}
			onLine("ok  \texample.com/demo\t0.02s")
			return 0
		default:
			t.Errorf("unexpected check command %q", cmd)
			return 1
		}
	}

	tt := newTester(t, m)

	// Card renders even with zero uncommitted changes.
	for _, want := range []string{"Project Checks", "Run All", "Go Vet", "Go Test"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in panel: %q", want, tt.Texts())
		}
	}

	// Click Run All: Go Vet passes, Go Test fails.
	if err := tt.Click("Run All"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("1 failed") {
		t.Fatalf("expected '1 failed' badge, got: %q", tt.Texts())
	}
	if !tt.HasText("Fix with Agent") {
		t.Fatalf("expected 'Fix with Agent' button on failure, got: %q", tt.Texts())
	}
	// Log output starts collapsed.
	if tt.HasText("checkout_test.go:19: expected total 42, got 0") {
		t.Fatal("check log output should start collapsed")
	}

	// Expand Go Test log output.
	if err := tt.Click("Show log Go Test"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("checkout_test.go:19: expected total 42, got 0") {
		t.Fatalf("expanded check log output missing: %q", tt.Texts())
	}

	// Collapse Go Test log output and confirm it hides.
	if err := tt.Click("Hide log Go Test"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("checkout_test.go:19: expected total 42, got 0") {
		t.Fatal("collapsed check log output should be hidden")
	}

	// Click Fix with Agent -> core.Send receives failure report.
	if err := tt.Click("Fix with Agent"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	sent := core.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent count = %d, want 1", len(sent))
	}
	if sent[0].sessionID != "s-claude" {
		t.Errorf("sent sessionID = %q, want s-claude", sent[0].sessionID)
	}
	for _, want := range []string{"Go Test", "go test ./...", "exit code 1", "checkout_test.go:19: expected total 42, got 0"} {
		if !strings.Contains(sent[0].text, want) {
			t.Errorf("sent prompt missing %q:\n%s", want, sent[0].text)
		}
	}

	// Re-run Go Test individually after fix -> both pass.
	failTest = false
	if err := tt.Click("Run Go Test"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("2/2 passed") {
		t.Fatalf("expected '2/2 passed' badge after passing re-run, got: %q", tt.Texts())
	}
	if tt.HasText("Fix with Agent") {
		t.Fatal("Fix with Agent should disappear once all checks pass")
	}
}

func TestPanelChecksFixFallbackToDraftWhenSendFails(t *testing.T) {
	dir := setupGoProjectDir(t)
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)
	core.err = errors.New("session busy")

	m := NewModel(core)
	m.runShell = func(ctx context.Context, cwd, cmd string, extraEnv []string, onLine func(string)) int {
		onLine("compile error: missing return")
		return 1
	}

	tt := newTester(t, m)
	if err := tt.Click("Run Go Vet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click("Fix with Agent"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	draft := *m.draft("s-claude")
	if !strings.Contains(draft, "Go Vet") || !strings.Contains(draft, "compile error: missing return") {
		t.Fatalf("expected failure prompt inserted into draft, got %q", draft)
	}
}

func TestPanelChecksCollapseAndAsyncStop(t *testing.T) {
	dir := setupGoProjectDir(t)
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)

	m := NewModel(core)
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	var mu sync.Mutex
	var queued []func()
	m.post = func(fn func()) {
		mu.Lock()
		queued = append(queued, fn)
		mu.Unlock()
	}
	drain := func() {
		for {
			mu.Lock()
			if len(queued) == 0 {
				mu.Unlock()
				return
			}
			batch := queued
			queued = nil
			mu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}

	m.runShell = func(ctx context.Context, cwd, cmd string, extraEnv []string, onLine func(string)) int {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceled <- struct{}{}:
		default:
		}
		return 1
	}

	tt := newTester(t, m)

	// Collapse and expand the card.
	if err := tt.Click("Toggle Project Checks"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Go Vet") {
		t.Fatal("collapsed Project Checks card should hide check rows")
	}
	if err := tt.Click("Toggle Project Checks"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Go Vet") {
		t.Fatal("expanded Project Checks card should show check rows")
	}

	// Start Run All asynchronously -> shows Running... and Stop.
	if err := tt.Click("Run All"); err != nil {
		t.Fatal(err)
	}
	<-started
	drain()
	tt.Frame()

	if !tt.HasText("Running...") || !tt.HasText("Stop") {
		t.Fatalf("expected Running... and Stop button while running, got: %q", tt.Texts())
	}

	// Click Stop -> cancels running check and restores Run All.
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	<-canceled
	drain()
	tt.Frame()

	if !tt.HasText("Run All") {
		t.Fatalf("expected Run All after stopping, got: %q", tt.Texts())
	}
}
