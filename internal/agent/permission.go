package agent

import (
	"context"
	"errors"
	"slices"
)

// Permission is how freely an agent works: what it does on its own, and
// what it asks the user first. No permission skips the questions: under
// PermissionAuto, which only the user chooses, the agent's own reviewer
// answers them in the user's place, and tells the agent what it refused.
type Permission string

const (
	// PermissionPlan reads and plans, and changes nothing.
	PermissionPlan Permission = "plan"
	// PermissionAsk asks before every change and every command.
	PermissionAsk Permission = "ask"
	// PermissionEdit edits files in the session's folder on its own, and
	// asks before anything else.
	PermissionEdit Permission = "edit"
	// PermissionAuto has the agent's own reviewer answer its questions in
	// the user's place: Claude's safety classifier, or Codex's reviewing
	// subagent, which approves or refuses them.
	PermissionAuto Permission = "auto"
)

// rank orders permissions from the most careful.
var rank = map[Permission]int{PermissionPlan: 0, PermissionAsk: 1, PermissionEdit: 2, PermissionAuto: 3}

// Permissions are the permissions an agent offers, most careful first.
func Permissions(p Provider) []Permission {
	return []Permission{PermissionPlan, PermissionAsk, PermissionEdit, PermissionAuto}
}

// ExecutionPermissions are the approval/execution permissions orthogonal to
// PlanMode (ask, edit, auto).
func ExecutionPermissions(p Provider) []Permission {
	return []Permission{PermissionAsk, PermissionEdit, PermissionAuto}
}

// DefaultPermission is how an agent works unless told otherwise, derived from
// its registered capabilities (Codex edits in its sandbox; Claude, Antigravity,
// and discovered ACP/CLI agents ask first).
func DefaultPermission(p Provider) Permission {
	if def := CapabilitiesFor(p).DefaultPermission; def.Valid() {
		return def
	}
	return PermissionAsk
}

// Valid reports whether p is a permission at all.
func (p Permission) Valid() bool { _, ok := rank[p]; return ok }

// Freedom is how much an agent with permission perm does without asking,
// comparable across agents: plan changes nothing (0); asking asks before every
// change (1); file-only auto-edit edits files but asks before commands (2);
// Codex's sandboxed auto-edit also runs commands in its sandbox unasked (3);
// and a reviewer answering in the user's place (4).
func Freedom(p Provider, perm Permission) int {
	switch FitPermission(p, perm) {
	case PermissionPlan:
		return 0
	case PermissionAsk:
		return 1
	case PermissionAuto:
		return 4
	}
	if lvl := CapabilitiesFor(p).EditFreedomLevel; lvl > 0 {
		return lvl
	}
	return 2
}

// Within is the freest permission with freedom no greater than limit.
// If none fits, it returns the most careful permission.
func Within(p Provider, limit int) Permission {
	offered := Permissions(p)
	if perm, ok := within(p, limit, offered); ok {
		return perm
	}
	return offered[0]
}

// SupportedWithin returns the freest mode the target can enforce within the limit.
func SupportedWithin(p Provider, limit int) (Permission, bool) {
	return within(p, limit, SupportedPermissions(p))
}

func within(p Provider, limit int, offered []Permission) (Permission, bool) {
	for _, perm := range slices.Backward(offered) {
		if Freedom(p, perm) <= limit {
			return perm, true
		}
	}
	return "", false
}

// Stricter returns the more careful of p and q.
func (p Permission) Stricter(q Permission) Permission {
	if rank[q] < rank[p] {
		return q
	}
	return p
}

// FitPermission is the permission an agent runs for want: want itself
// when the agent offers it, the default for none, and otherwise the
// agent's most careful one, as Codex has no plan mode.
func FitPermission(p Provider, want Permission) Permission {
	if want == "" {
		return DefaultPermission(p)
	}
	if slices.Contains(Permissions(p), want) {
		return want
	}
	return Permissions(p)[0]
}

// PermissionSetter is a session whose permission changes while it runs,
// from its next step or turn on. ErrPermissionNextTurn says the running
// turn keeps the old one.
type PermissionSetter interface {
	SetPermission(ctx context.Context, p Permission) error
}

// PlanModeSetter is a session whose read-only planning mode can be toggled
// independently of its approval permission (ask / edit / auto).
type PlanModeSetter interface {
	SetPlanMode(ctx context.Context, on bool) error
}

// ErrPermissionUnsupported is returned by a driver asked to start an agent
// in a permission or plan mode it cannot hold the agent to: it refuses to
// start rather than run the agent more freely than the user chose.
var ErrPermissionUnsupported = errors.New("agent: this agent cannot work in that mode")

// ErrPermissionNextTurn is returned when a permission holds from the next
// turn on, as the running turn keeps the old one.
var ErrPermissionNextTurn = errors.New("agent: the permission holds from the next turn")
