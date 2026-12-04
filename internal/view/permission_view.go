package view

import (
	"errors"
	"log/slog"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

type permissionKey string

// permissionOptions are the permissions an agent offers, as a picker
// shows them: each with what it lets the agent do.
// One the agent cannot be held to shows greyed, saying so, and picking it
// is refused: it is never swapped for a freer one.
func permissionOptions(p agent.Provider) []pickOption {
	var out []pickOption
	for _, perm := range agent.Permissions(p) {
		out = append(out, permissionOption(p, perm))
	}
	return out
}

func approvalPermissionOptions(p agent.Provider) []pickOption {
	var out []pickOption
	for _, perm := range agent.ExecutionPermissions(p) {
		out = append(out, permissionOption(p, perm))
	}
	return out
}

func permissionOption(p agent.Provider, perm agent.Permission) pickOption {
	o := pickOption{Value: string(perm), Label: permissionName(perm), Detail: permissionDetail(p, perm)}
	if !agent.Supports(p, perm) {
		o.Detail, o.Disabled = locales.PermissionUnsupported(), true
	}
	return o
}

// refuseUnsupported says so and reports true when agent p cannot be held
// to perm: the choice is not taken.
func (m *Model) refuseUnsupported(p agent.Provider, perm agent.Permission) bool {
	if agent.Supports(p, perm) {
		return false
	}
	m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: locales.PermissionUnsupported(), Type: feedback.ToastWarning})
	return true
}

func effectiveApprovalPermission(s agent.Snapshot) agent.Permission {
	p := agent.FitPermission(s.Provider, s.Permission)
	if p == agent.PermissionPlan {
		return agent.DefaultPermission(s.Provider)
	}
	return p
}

func isPlanModeActive(s agent.Snapshot) bool {
	return s.PlanMode || s.Permission == agent.PermissionPlan
}

func permissionName(perm agent.Permission) string {
	switch perm {
	case agent.PermissionPlan:
		return locales.PermissionPlan()
	case agent.PermissionEdit:
		return locales.PermissionEdit()
	case agent.PermissionAuto:
		return locales.PermissionAuto()
	default:
		return locales.PermissionAsk()
	}
}

func permissionDetail(p agent.Provider, perm agent.Permission) string {
	caps := agent.CapabilitiesFor(p)
	switch {
	case perm == agent.PermissionPlan:
		return locales.PermissionPlanDetail()
	case perm == agent.PermissionEdit && p == agent.Claude:
		return locales.PermissionEditClaude()
	case perm == agent.PermissionEdit && caps.EditFreedomLevel >= 3:
		return locales.PermissionEditCodex()
	case perm == agent.PermissionEdit:
		return locales.PermissionEditAntigravity()
	case perm == agent.PermissionAuto && p == agent.Claude:
		return locales.PermissionAutoClaude()
	case perm == agent.PermissionAuto && caps.EditFreedomLevel >= 3:
		return locales.PermissionAutoCodex()
	case perm == agent.PermissionAuto:
		return locales.PermissionAutoAntigravity()
	default:
		return locales.PermissionAskDetail()
	}
}

// permissionPicker changes how freely the session's agent works, from its
// next step or turn.
func (m *Model) permissionPicker(c *ui.Context, s agent.Snapshot) {
	current := string(agent.FitPermission(s.Provider, s.Permission))
	chosen := current
	picker(c.Key(permissionKey(s.ID)), &chosen, permissionOptions(s.Provider), pickerProps{Small: true}).
		Label(locales.PermissionLabel())
	if chosen == current {
		return
	}
	m.setPermission(c, s, agent.Permission(chosen))
}

// setPermission changes how freely s's agent works, saying why when it
// may not.
func (m *Model) setPermission(c *ui.Context, s agent.Snapshot, p agent.Permission) {
	if m.refuseUnsupported(s.Provider, p) {
		return
	}
	if isDraftSession(s.ID) {
		m.newSession.permission = string(agent.FitPermission(s.Provider, p))
		m.newSession.permissionOf = s.Provider
		return
	}
	if err := m.core.SetPermission(s.ID, p); err != nil {
		slog.Warn("changing a session's permission failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

// permissionProblem says why a permission was not taken, where the user
// can do something about it.
func permissionProblem(err error) string {
	if errors.Is(err, app.ErrFreerThanParent) {
		return locales.PermissionFreerThanParent()
	}
	return ""
}
