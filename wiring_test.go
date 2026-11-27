package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/quota"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestUnreadableLedgerIsANilInterfaceAndNothingPanics(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".agent-desk")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reset-credits.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}

	l := openLedger(quiet)
	if l != nil {
		t.Fatalf("ledger = %#v, want a nil interface", l)
	}

	svc := quota.NewService(quota.Options{Codex: &lazyCodex{}, Ledger: l, Logger: quiet})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	svc.Refresh(ctx)
	if err := svc.Redeem(ctx, "c1"); !errors.Is(err, quota.ErrNoLedger) {
		t.Fatalf("redeem err = %v", err)
	}
}

func TestLazyCodexBeforeTheServerRuns(t *testing.T) {
	l := &lazyCodex{}
	ctx := context.Background()
	if _, err := l.RateLimits(ctx); !errors.Is(err, errCodexStarting) {
		t.Fatalf("RateLimits err = %v", err)
	}
	if _, err := l.ConsumeResetCredit(ctx, "c", "k"); !errors.Is(err, errCodexStarting) {
		t.Fatalf("ConsumeResetCredit err = %v", err)
	}
}

func TestEnvValue(t *testing.T) {
	env := []string{"HOME=/h", "PATH=/a:/b", "EMPTY="}
	if got := envValue(env, "PATH"); got != "/a:/b" {
		t.Fatalf("PATH = %q", got)
	}
	if got := envValue(env, "MISSING"); got != "" {
		t.Fatalf("MISSING = %q", got)
	}
}

func TestEngineWithoutCodexStartsAndStops(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shell := filepath.Join(home, "fake-shell")
	script := "#!/bin/sh\nPATH=" + home + "\nexport PATH\neval \"$2\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")

	e := newEngine(quiet)

	if envValue(e.env, "PATH") != home {
		t.Fatalf("PATH = %q, want the login shell's", envValue(e.env, "PATH"))
	}
	if envValue(e.env, "ANTHROPIC_API_KEY") != "" {
		t.Fatal("an API key reached the agents' environment")
	}
	if e.codexPath != "" || e.lazy != nil {
		t.Fatal("found a codex that is not on PATH")
	}
	if snaps := e.desk.Quotas(); len(snaps) == 0 || snaps[0].Configured {
		t.Fatalf("codex quota = %+v, want not configured", snaps)
	}
	done := make(chan struct{})
	go func() { e.start(); close(done) }()
	e.shutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("start did not return after shutdown")
	}
}
