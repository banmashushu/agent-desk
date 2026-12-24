package view

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agent-desk/internal/config"
)

func TestStartCLIUpgradeHasNoDeadlineAndSupportsCancel(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.settings.hooks = &Settings{
		InUse: config.Tools{Claude: "/usr/local/bin/claude"},
	}
	m.settings.toolVersions = map[string]string{"claude": "2.1.355 (Claude Code)"}
	m.settings.toolLatest = map[string]string{"claude": "2.1.357"}

	posted := make(chan func(), 4)
	m.post = func(fn func()) { posted <- fn }

	started := make(chan struct{})
	cancelled := make(chan struct{})
	var hadDeadline bool

	m.upgradeCLI = func(ctx context.Context, key, bin string) (string, error) {
		_, hadDeadline = ctx.Deadline()
		close(started)
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}
	m.probeCLI = func(_ context.Context, _ string) string { return "2.1.357 (Claude Code)" }

	m.startCLIUpgrade("claude", "Claude", "/usr/local/bin/claude")
	<-started
	if hadDeadline {
		t.Fatalf("expected CLI upgrade context to have no deadline")
	}
	if !m.settings.toolUpgrading["claude"] {
		t.Fatalf("expected claude to be marked upgrading")
	}

	// Cancelling stops the running command cleanly without showing an error toast.
	m.cancelCLIUpgrade("claude")
	<-cancelled
	(<-posted)()
	if m.settings.toolUpgrading["claude"] {
		t.Fatalf("expected claude upgrading state cleared after cancel")
	}
	if st := m.settings.toolStatus["claude"]; st.err != "" || st.ok != "" {
		t.Fatalf("expected clean toolStatus after cancel, got %+v", st)
	}
	if len(m.toasts) != 0 {
		t.Fatalf("expected no error toast on manual cancel, got %+v", m.toasts)
	}
}

func TestUpgradeCLIEnrichesPathAndUsesBrewForHomebrewCaskCodex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew cask test is Unix-only")
	}
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	caskBinDir := filepath.Join(tmp, "Caskroom", "codex", "0.179.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(caskBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBrew := filepath.Join(binDir, "brew")
	if err := os.WriteFile(fakeBrew, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realCodex := filepath.Join(caskBinDir, "codex")
	if err := os.WriteFile(realCodex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexLink := filepath.Join(binDir, "codex")
	if err := os.Symlink(realCodex, codexLink); err != nil {
		t.Fatal(err)
	}

	// Simulate macOS .app GUI minimal PATH missing Homebrew's bin directory.
	minimalEnv := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}

	type call struct {
		bin  string
		args []string
		path string
	}
	var calls []call
	boom := errors.New("brew network unreachable")
	_, err := upgradeCLIWithRunner(context.Background(), "codex", codexLink, minimalEnv,
		func(_ context.Context, env []string, bin string, args ...string) (string, error) {
			var p string
			for _, kv := range env {
				if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
					p = v
				}
			}
			calls = append(calls, call{bin: bin, args: args, path: p})
			return "", boom
		},
	)
	if !errors.Is(err, boom) {
		t.Fatalf("expected brew error %v to be preserved (not masked by codex update), got %v", boom, err)
	}
	if len(calls) != 1 {
		t.Fatalf("expected single brew call, got %d: %+v", len(calls), calls)
	}
	if calls[0].bin != fakeBrew {
		t.Fatalf("expected brew binary %q, got %q", fakeBrew, calls[0].bin)
	}
	if strings.Join(calls[0].args, " ") != "upgrade --cask codex" {
		t.Fatalf("unexpected brew args: %v", calls[0].args)
	}
	if !strings.Contains(calls[0].path, binDir) || !strings.Contains(calls[0].path, "/opt/homebrew/bin") {
		t.Fatalf("expected enriched PATH containing %q and /opt/homebrew/bin, got %q", binDir, calls[0].path)
	}
}
