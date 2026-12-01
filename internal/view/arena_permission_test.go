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
// workflow's agent node with no permission of its own at the strictest
// one, never what the cancelled new-session dialog was left at.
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

	g := gateRunGraph()
	g.Nodes = g.Nodes[:1:1]
	g.Nodes = append(g.Nodes, config.WorkflowNode{ID: "exec", Kind: config.NodeAgent, Title: "Build", Provider: string(agent.Claude), Prompt: "{{task}}", X: 280})
	g.Edges = []config.WorkflowEdge{{ID: "e1", From: "start", To: "exec"}}
	r.m.OpenWorkflowCanvas()
	r.m.loadWorkflowGraph(g)
	r.m.wfCanvas.task = "Build it"
	r.m.startWorkflowCanvas()
	want := agent.FitPermission(agent.Claude, "")
	if len(r.core.requests) != 1 || r.core.requests[0].Permission != want {
		t.Fatalf("requests = %+v", r.core.requests)
	}
}
