package view

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestHandoffPreservesSourcePlanBeforeSending(t *testing.T) {
	const cli, planCLI agent.Provider = "handoff-auto-only", "handoff-plan-or-auto"
	agent.RegisterProviderInfo(agent.ProviderInfo{ID: cli, Protocol: agent.ProtocolCLI, Enabled: true})
	t.Cleanup(func() { agent.UnregisterProviderInfo(cli) })
	agent.RegisterProviderInfo(agent.ProviderInfo{ID: planCLI, Protocol: agent.ProtocolCLI, Enabled: true,
		PermissionArgs: map[agent.Permission][]string{agent.PermissionPlan: {"--read-only"}, agent.PermissionAuto: {}},
	})
	t.Cleanup(func() { agent.UnregisterProviderInfo(planCLI) })

	for _, tt := range []struct {
		name           string
		source, target agent.Provider
		permission     agent.Permission
		wantPerm       agent.Permission
		plan           bool
		wantPlan       bool
		reject         bool
	}{
		{"independent plan", agent.Codex, agent.Antigravity, agent.PermissionAuto, agent.PermissionAuto, true, true, false},
		{"legacy plan", agent.Codex, agent.Claude, agent.PermissionPlan, agent.PermissionPlan, false, true, false},
		{"file edits to sandbox", agent.Antigravity, agent.Codex, agent.PermissionEdit, agent.PermissionAsk, false, false, false},
		{"sandbox to file edits", agent.Codex, agent.Antigravity, agent.PermissionEdit, agent.PermissionEdit, false, false, false},
		{"execution mode", agent.Codex, cli, agent.PermissionAuto, agent.PermissionAuto, false, false, false},
		{"stricter supported CLI mode", agent.Codex, planCLI, agent.PermissionAsk, agent.PermissionPlan, false, true, false},
		{"no read-only mode", agent.Codex, cli, agent.PermissionAuto, "", true, true, true},
		{"no ask mode", agent.Codex, cli, agent.PermissionAsk, "", false, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := agent.Snapshot{ID: "source", Cwd: t.TempDir(), Provider: tt.source, Permission: tt.permission, PlanMode: tt.plan}
			core := &fakeCore{sessions: []agent.Snapshot{src}, providers: []agent.Provider{src.Provider, tt.target}}
			m := NewModel(core)
			m.Select(src.ID)
			m.openHandoffDialog(src)
			m.executeHandoff(src)
			sent := core.sentMessages()
			selected, ok := m.Selected()
			if tt.reject {
				if len(core.requests) != 0 || len(sent) != 0 || !ok || selected.ID != src.ID || !m.handoff.open || m.handoff.problem == "" {
					t.Fatalf("unsupported handoff: requests=%v sent=%v selection=%s dialog=%+v", core.requests, sent, selected.ID, m.handoff)
				}
				return
			}
			if len(core.requests) != 1 {
				t.Fatalf("new session requests = %+v", core.requests)
			}
			req := core.requests[0]
			if req.Provider != tt.target || req.PlanMode != tt.wantPlan || req.Permission != tt.wantPerm {
				t.Fatalf("handoff request = %+v", req)
			}
			if !ok || selected.ID == src.ID || len(sent) != 1 || sent[0].sessionID != selected.ID {
				t.Fatalf("selected=%s sent=%+v", selected.ID, sent)
			}
		})
	}
}
