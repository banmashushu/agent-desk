package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"agent-desk/internal/agent"
)

// permissionMode is Claude Code's permission mode for p. Only these three
// are ever asked for: never bypassPermissions, which skips asking, nor
// auto or dontAsk, which decide in the user's place.
func permissionMode(p agent.Permission) string {
	switch p {
	case agent.PermissionPlan:
		return "plan"
	case agent.PermissionEdit:
		return "acceptEdits"
	default:
		return "manual"
	}
}

func modeArgs(p agent.Permission) []string {
	return []string{"--permission-mode", permissionMode(p)}
}

// SetPermission switches Claude Code's permission mode while it runs.
func (s *session) SetPermission(ctx context.Context, p agent.Permission) error {
	err := s.conn.Control(ctx, map[string]any{"subtype": "set_permission_mode", "mode": permissionMode(p)}, nil)
	switch {
	case errors.Is(err, ErrClosed):
		return fmt.Errorf("claude: set permission: %w", agent.ErrClosed)
	case err != nil:
		return fmt.Errorf("claude: set permission: %w", err)
	}
	return nil
}

var _ agent.PermissionSetter = (*session)(nil)

// permissionOf is the permission a mode Claude Code reports stands for;
// allowed is false for modes agent-desk never asks for.
func permissionOf(mode string) (p agent.Permission, allowed bool) {
	switch mode {
	case "plan":
		return agent.PermissionPlan, true
	case "acceptEdits":
		return agent.PermissionEdit, true
	case "manual", "default":
		return agent.PermissionAsk, true
	}
	return "", false
}

// onPermissionMode reports the mode a system message carries, as the
// start's and each change's do.
func (s *session) onPermissionMode(raw json.RawMessage) {
	var m struct {
		PermissionMode string `json:"permissionMode"`
	}
	if json.Unmarshal(raw, &m) != nil || m.PermissionMode == "" {
		return
	}
	p, allowed := permissionOf(m.PermissionMode)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(agent.PermissionChanged{Permission: p, Allowed: allowed})
}
