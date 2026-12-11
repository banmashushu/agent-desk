package desktop

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/config"
	"agent-desk/internal/orchestrator"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
	"agent-desk/internal/session"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestRoutingBudgetsIncludeAnArchivedChild(t *testing.T) {
	rig := newBoundaryRig(t)
	e := &engine{sessions: rig.m, settings: testSettings(t)}
	settings := e.settings.Get()
	settings.Routing.DailyBudgetUSD = 3
	if err := e.settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rootID := rig.newSession(t, dir)
	id, err := rig.m.Create(session.Spec{ParentID: rootID, Provider: agent.Claude, Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	orch := orchestrator.New(orchestrator.Options{Sessions: rig.m, TreeMaxCostUSD: func() float64 { return 3 }})
	if err := rig.m.Send(id, "review"); err != nil {
		t.Fatal(err)
	}
	side := rig.start(t)
	rig.log.waitFor(t, "send:review")
	side.emit(agent.UsageReported{Usage: agent.Usage{Input: 1_000_000}})
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	rig.session(t, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && s.Usage.Input == 1_000_000 })

	checkBudget := func(phase string) {
		t.Helper()
		if _, err := e.routeProvider(agent.Claude, true, true, nil); !errors.Is(err, router.ErrDailyBudgetExceeded) {
			t.Fatalf("%s: background route = %v, want daily budget reached", phase, err)
		}
		if _, err := orch.CreateAgent(rootID, orchestrator.CreateRequest{Agent: "claude", Prompt: "review again"}); !errors.Is(err, orchestrator.ErrBudgetExceeded) {
			t.Fatalf("%s: creating another child = %v, want tree budget reached", phase, err)
		}
	}
	checkBudget("active")
	if err := rig.m.Archive(id); err != nil {
		t.Fatal(err)
	}
	checkBudget("archiving")
	deadline := time.Now().Add(5 * time.Second)
	for len(rig.m.Archived()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the child did not finish archiving")
		}
		time.Sleep(time.Millisecond)
	}
	checkBudget("archived")
	if _, err := rig.m.Unarchive(id); err != nil {
		t.Fatal(err)
	}
	checkBudget("restored")

	settings.Routing.DailyBudgetUSD = 4
	if err := e.settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := e.routeProvider(agent.Claude, true, true, nil); err != nil {
		t.Fatalf("restored session should count its $3 only once: %v", err)
	}
}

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

	svc := quota.NewService(quota.Options{Codex: newLazyCodex(), Ledger: l, Logger: quiet})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	svc.Refresh(ctx)
	if err := svc.Redeem(ctx, "c1"); !errors.Is(err, quota.ErrNoLedger) {
		t.Fatalf("redeem err = %v", err)
	}
}

func TestLazyCodexBeforeTheServerRuns(t *testing.T) {
	l := newLazyCodex()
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

	e, err := newEngine(quiet, testSettings(t))
	if err != nil {
		t.Fatal(err)
	}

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
	if got := e.desk.Providers(); len(got) != 0 {
		t.Fatalf("providers without codex = %v", got)
	}
	if info, err := os.Stat(filepath.Join(home, ".agent-desk", "sessions")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("session store: %v", err)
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

func TestLazyCodexClientWaitsForTheServer(t *testing.T) {
	l := newLazyCodex()
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := l.Client(short); !errors.Is(err, errCodexStarting) {
		t.Fatalf("no server yet = %v", err)
	}

	got := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := l.Client(ctx)
		if err == nil && c == nil {
			err = errors.New("nil client")
		}
		got <- err
	}()
	pr, _ := io.Pipe()
	c := codex.NewClient(struct {
		io.Reader
		io.Writer
		io.Closer
	}{pr, io.Discard, pr}, codex.Options{})
	defer c.Close()
	l.set(c)
	if err := <-got; err != nil {
		t.Fatalf("waiting caller = %v", err)
	}
	l.set(nil)
	l.giveUp()
	if _, err := l.Client(context.Background()); !errors.Is(err, errCodexStarting) {
		t.Fatalf("after giving up = %v", err)
	}
	l.giveUp() // twice is fine
}

func TestEngineOffersClaudeWhenItIsInstalled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(home, "fake-shell")
	script := "#!/bin/sh\nPATH=" + bin + "\nexport PATH\neval \"$2\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)

	e, err := newEngine(quiet, testSettings(t))
	if err != nil {
		t.Fatal(err)
	}
	defer e.shutdown()
	if got := e.desk.Providers(); len(got) != 1 || got[0] != agent.Claude {
		t.Fatalf("providers = %v", got)
	}
}

func TestEngineWiresOrchestration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shell := filepath.Join(home, "fake-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nPATH="+home+"\nexport PATH\neval \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	e, err := newEngine(quiet, testSettings(t))
	if err != nil {
		t.Fatal(err)
	}
	access, revoke := e.agents.issue("some-session")
	if access == nil || !strings.HasPrefix(access.URL, "http://127.0.0.1:") {
		t.Fatalf("access = %+v", access)
	}
	revoke()
	if _, err := e.agents.CreateAgent("nobody", orchestrator.CreateRequest{Agent: "codex", Prompt: "x"}); err == nil {
		t.Fatal("the orchestrator should refuse an unknown caller")
	}
	e.shutdown()
}

// testSettings are default settings kept in the test's own folder.
func testSettings(t *testing.T) *config.Store {
	t.Helper()
	s, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEngineRunsTheProgramsTheSettingsChose(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shell := filepath.Join(home, "fake-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nPATH="+home+"\nexport PATH\neval \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	elsewhere := filepath.Join(t.TempDir(), "my-claude")
	if err := os.WriteFile(elsewhere, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := testSettings(t)
	next := settings.Get()
	next.Tools.Claude = elsewhere
	if err := settings.Save(next); err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(quiet, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer e.shutdown()
	if e.tools.Claude != elsewhere || e.tools.Codex != "" {
		t.Fatalf("tools in use = %+v", e.tools)
	}
	if got := e.desk.Providers(); len(got) != 1 || got[0] != agent.Claude {
		t.Fatalf("providers = %v", got)
	}
	drv, ok := e.builtInDrivers[agent.Claude].(*claude.Driver)
	if !ok || drv.Chrome == nil {
		t.Fatalf("expected built-in claude.Driver with Chrome callback")
	}
	if !drv.Chrome() {
		t.Fatalf("expected Chrome() true by default for interactive engine")
	}
	e.headless.Store(true)
	if drv.Chrome() {
		t.Fatalf("expected Chrome() false for headless CLI/daemon engine")
	}
	e.headless.Store(false)
	next.ClaudeChrome = false
	if err := settings.Save(next); err != nil {
		t.Fatal(err)
	}
	if drv.Chrome() {
		t.Fatalf("expected Chrome() false when ClaudeChrome setting is disabled")
	}
}

func TestFindToolFallsBackToPATH(t *testing.T) {
	bin := t.TempDir()
	onPath := filepath.Join(bin, "git")
	if err := os.WriteFile(onPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + bin}
	got, err := findTool("git", filepath.Join(bin, "gone"), env, quiet)
	if err != nil || got != onPath {
		t.Fatalf("a chosen path that went away = %q, %v", got, err)
	}
	if _, err := findTool("nothing", "", env, quiet); err == nil {
		t.Fatal("found a program that is nowhere")
	}
}
