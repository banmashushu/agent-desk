package codex

import (
	"context"

	"agent-desk/internal/agent"
)

// asksForEverything reports whether a thread with permission p asks
// before every change: Codex has no plan mode, so plan asks too.
func asksForEverything(p agent.Permission) bool {
	return p == agent.PermissionAsk || p == agent.PermissionPlan
}

// turnPolicy is the approval policy and sandbox a turn asks for, holding
// for the turns after it. Neither ever lifts the sandbox or the questions.
func turnPolicy(p agent.Permission) (approval string, sandbox map[string]any) {
	if asksForEverything(p) {
		return restrictedPolicy, map[string]any{"type": "workspaceWrite"}
	}
	return approvalPolicy, map[string]any{"type": "workspaceWrite"}
}

// SetPermission changes how freely the thread works, from its next turn:
// a running turn, and what the user adds to it, keep the old permission,
// which ErrPermissionNextTurn says.
func (t *thread) SetPermission(_ context.Context, p agent.Permission) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return agent.ErrClosed
	}
	t.permission = p
	if t.turnID != "" {
		return agent.ErrPermissionNextTurn
	}
	return nil
}

var _ agent.PermissionSetter = (*thread)(nil)
