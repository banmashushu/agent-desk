//go:build live

package desktop

import (
	"context"
	"os"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/proc"
)

// TestLiveClaudeTakesEachPermission starts Claude Code in plan mode and
// switches it to auto-edit and back to asking, without a turn: the real
// CLI must take the flag and the control requests agent-desk sends.
func TestLiveClaudeTakesEachPermission(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("claude", envValue(env, "PATH"))
	if err != nil {
		t.Skip("claude is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	drv := &claude.Driver{Path: path, Env: env, Logger: quiet}
	sess, err := drv.Start(ctx, agent.StartOptions{Cwd: t.TempDir(), Permission: agent.PermissionPlan, OnEvent: func(agent.Event) {}})
	if err != nil {
		t.Fatalf("start in plan mode: %v", err)
	}
	defer sess.Close()
	setter, ok := sess.(agent.PermissionSetter)
	if !ok {
		t.Fatal("a Claude session cannot switch permission")
	}
	for _, p := range []agent.Permission{agent.PermissionEdit, agent.PermissionAuto, agent.PermissionAsk, agent.PermissionPlan} {
		if err := setter.SetPermission(ctx, p); err != nil {
			t.Fatalf("switch to %s: %v", p, err)
		}
		t.Logf("switched to %s", p)
	}
}

// TestLiveCodexTakesEachPermission starts Codex threads with each
// permission, the auto reviewer too, without a turn: the real app server
// must take the parameters agent-desk sends.
func TestLiveCodexTakesEachPermission(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("codex", envValue(env, "PATH"))
	if err != nil {
		t.Skip("codex is not installed")
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: path, Env: env, Dir: home, Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	drv := codex.NewDriver(func(context.Context) (*codex.Client, error) { return srv.Client(), nil })
	for _, p := range agent.Permissions(agent.Codex) {
		sess, err := drv.Start(ctx, agent.StartOptions{Cwd: t.TempDir(), Permission: p, OnEvent: func(agent.Event) {}})
		if err != nil {
			t.Fatalf("start with %s: %v", p, err)
		}
		sess.Close()
		t.Logf("started with %s", p)
	}
}

// TestLiveClaudeTakesEachEffort starts Claude Code at one effort and
// switches it while it runs, without a turn, and lists the efforts of its
// models.
func TestLiveClaudeTakesEachEffort(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("claude", envValue(env, "PATH"))
	if err != nil {
		t.Skip("claude is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	drv := &claude.Driver{Path: path, Env: env, Logger: quiet}
	models, err := drv.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	withEfforts := 0
	for _, m := range models {
		if len(m.Efforts) > 0 {
			withEfforts++
		}
		t.Logf("model %s (%s) efforts %v default %v", m.ID, m.Runs, m.Efforts, m.IsDefault)
	}
	if withEfforts == 0 {
		t.Fatal("no model offers an effort")
	}
	sess, err := drv.Start(ctx, agent.StartOptions{Cwd: t.TempDir(), Effort: "max", OnEvent: func(agent.Event) {}})
	if err != nil {
		t.Fatalf("start at max: %v", err)
	}
	defer sess.Close()
	sw := sess.(agent.ModelSwitcher)
	for _, e := range []string{"low", "xhigh", ""} {
		if err := sw.SetModel(ctx, "", e); err != nil {
			t.Fatalf("switch to %q: %v", e, err)
		}
		t.Logf("switched to %q", e)
	}
}
