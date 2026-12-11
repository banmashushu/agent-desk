package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"agent-desk/internal/agent"
)

// permissionMode is Claude Code's permission mode for p. Only these are
// ever asked for: never bypassPermissions, which skips the questions, nor
// dontAsk, which denies them unasked. auto, which only the user chooses,
// has Claude's safety classifier answer them, and the user what it is
// unsure of.
func permissionMode(p agent.Permission) string {
	switch p {
	case agent.PermissionPlan:
		return "plan"
	case agent.PermissionEdit:
		return "acceptEdits"
	case agent.PermissionAuto:
		return "auto"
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
	s.mu.Lock()
	s.perm = p
	if p == agent.PermissionAsk || p == agent.PermissionPlan {
		clear(s.sessionAllowed)
	}
	s.mu.Unlock()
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
	case "auto":
		return agent.PermissionAuto, true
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
	if allowed {
		s.perm = p
		if p == agent.PermissionAsk || p == agent.PermissionPlan {
			clear(s.sessionAllowed)
		}
	}
	s.emitLocked(agent.PermissionChanged{Permission: p, Allowed: allowed})
}
