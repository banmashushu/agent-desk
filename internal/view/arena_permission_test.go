package view

import (
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// TestArenaIgnoresACancelledDialogsPermission runs each contestant with the
// settings' default: the arena has no permission picker, so a freer choice
// left in the cancelled new-session dialog must not reach it.
func TestArenaIgnoresACancelledDialogsPermission(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.ClaudePermission = agent.PermissionPlan
	if err := r.store.Save(next); err != nil {
		t.Fatal(err)
	}
	r.core.providers = []agent.Provider{agent.Claude, agent.Codex}
	r.m.home = t.TempDir()
	r.m.background = func(f func()) { f() }
	r.m.post = func(f func()) { f() }

	r.m.openNewSession()
	r.m.newSession.permission, r.m.newSession.permissionOf = string(agent.PermissionAuto), agent.Claude
	r.m.newSession.open = false

	r.m.OpenArena()
	r.m.arena.picked = map[agent.Provider]bool{agent.Claude: true, agent.Codex: true}
	r.m.arena.prompt = "Fix the flaky test"
	r.m.startArenaRace()
	for _, req := range r.core.requests {
		if req.Provider == agent.Claude && req.Permission != agent.PermissionPlan {
			t.Fatalf("the arena's Claude run got %q, want the default %q", req.Permission, agent.PermissionPlan)
		}
	}
	if len(r.core.requests) != 2 {
		t.Fatalf("requests = %+v", r.core.requests)
	}
}

// TestWorkflowAgentWithoutAPermissionIgnoresACancelledDialog keeps a
// workflow's agent node with no permission of its own at the configured
// provider default, independent of the cancelled new-session dialog.
func TestWorkflowAgentWithoutAPermissionIgnoresACancelledDialog(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.ClaudePermission = agent.PermissionPlan
	if err := r.store.Save(next); err != nil {
		t.Fatal(err)
	}
	r.core.providers = []agent.Provider{agent.Claude}
	r.m.home = t.TempDir()
	r.m.openNewSession()
	r.m.newSession.permission, r.m.newSession.permissionOf = string(agent.PermissionAuto), agent.Claude
	r.m.newSession.open = false

	// Verify permission resolution for a workflow agent node uses the saved setting,
	// not the transient new-session modal draft.
	n := config.WorkflowNode{ID: "exec", Kind: config.NodeAgent, Title: "Build", Provider: string(agent.Claude), Prompt: "{{task}}"}
	got := n.AgentPermission(agent.Claude, r.store.Get().Permission)
	if want := agent.PermissionPlan; got != want {
		t.Fatalf("node permission = %q, want %q", got, want)
	}
}
