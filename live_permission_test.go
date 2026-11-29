//go:build live

package main

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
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
	for _, p := range []agent.Permission{agent.PermissionEdit, agent.PermissionAsk, agent.PermissionPlan} {
		if err := setter.SetPermission(ctx, p); err != nil {
			t.Fatalf("switch to %s: %v", p, err)
		}
		t.Logf("switched to %s", p)
	}
}
