package codex

import (
	"context"

	"agent-desk/internal/agent"
)

// asksForEverything reports whether a thread with permission p asks before
// every command and change.
func asksForEverything(p agent.Permission) bool {
	return p == agent.PermissionAsk || p == agent.PermissionPlan
}

// turnPolicy is the approval policy and sandbox a turn asks for, holding
// for the turns after it. Neither ever lifts the sandbox or the questions.
func turnPolicy(p agent.Permission) (approval string, sandbox map[string]any) {
	switch p {
	case agent.PermissionPlan:
		return restrictedPolicy, map[string]any{"type": "readOnly"}
	case agent.PermissionAsk:
		return restrictedPolicy, map[string]any{"type": "workspaceWrite"}
	default:
		return approvalPolicy, map[string]any{"type": "workspaceWrite"}
	}
}

// collaborationModeParam builds a Codex app-server v2 CollaborationMode
// object ("plan" or "default") preserving the active model and effort while
// letting Codex apply its built-in instructions for the selected mode.
func collaborationModeParam(mode, model, effort string) map[string]any {
	settings := map[string]any{
		"model":                  model,
		"developer_instructions": nil,
	}
	if effort != "" {
		settings["reasoning_effort"] = effort
	}
	return map[string]any{
		"mode":     mode,
		"settings": settings,
	}
}

// reviewer is who answers the thread's questions: the user, unless the
// user chose auto, where Codex's reviewing subagent answers in their place.
func reviewer(p agent.Permission) string {
	if p == agent.PermissionAuto {
		return autoReviewer
	}
	return approvalsReviewer
}

// autoReviewer is Codex's reviewing subagent.
const autoReviewer = "auto_review"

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
	if asksForEverything(p) {
		clear(t.allowedTools)
	}
	if t.turnID != "" {
		return agent.ErrPermissionNextTurn
	}
	t.activePermission = p
	return nil
}

// SetPlanMode toggles Codex's native Plan collaboration mode + readOnly
// sandbox independently of t.permission (so auto_review can stay active
// during read-only planning).
func (t *thread) SetPlanMode(_ context.Context, on bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return agent.ErrClosed
	}
	t.planMode = on
	t.planModeTouched = true
	if t.turnID != "" {
		return agent.ErrPermissionNextTurn
	}
	return nil
}

var (
	_ agent.PermissionSetter = (*thread)(nil)
	_ agent.PlanModeSetter   = (*thread)(nil)
)
