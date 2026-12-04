package session

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"agent-desk/internal/agent"
)

var (
	// ErrNoSuchPermission is returned for a permission the session's agent
	// does not offer.
	ErrNoSuchPermission = errors.New("session: the agent does not offer that permission")
	// ErrFreerThanParent is returned for a permission freer than the
	// session's parent has.
	ErrFreerThanParent = errors.New("session: an agent's session may not work more freely than the session that started it")
)

// SetPermission changes how freely a session's agent works. A running
// agent switches from its next step or turn; one that cannot switch while
// it runs takes the permission when it starts again. A session never gets
// more freedom than its parent; the sessions under it follow it, up or
// down, as freely as each can work without passing its own parent.
func (m *Manager) SetPermission(sessionID string, p agent.Permission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	changes, err := m.permissionChanges(sessionID, p)
	if err != nil {
		return err
	}
	for _, c := range changes {
		m.permitSeq++
		if !m.actors[c.id].inbox.push(cmdSetPermission{permission: c.permission, seq: m.permitSeq}) {
			return agent.ErrClosed
		}
		m.permits[c.id] = permit{c.permission, m.permitSeq}
	}
	return nil
}

type permissionChange struct {
	id         string
	permission agent.Permission
}

// permit is a permission set for a session that its snapshot may not show
// yet, and the order it was set in.
type permit struct {
	permission agent.Permission
	seq        uint64
}

// permissionLocked is the permission a's session works with as of the
// last change, even one its actor has yet to take up: so a check right
// after a change sees it.
func (m *Manager) permissionLocked(a *actor) agent.Permission {
	if p, ok := m.permits[a.id]; ok {
		return p.permission
	}
	return a.published.Load().Permission
}

// donePermit forgets the permits up to seq of a session whose snapshot,
// just published, shows them, or what came after.
func (m *Manager) donePermit(id string, seq uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.permits[id]; ok && p.seq <= seq {
		delete(m.permits, id)
	}
}

// permissionChanges are the permissions to set: sessionID's, then those of
// the sessions under it whose permission follows it to another. Choosing
// the permission it has changes nothing. m.mu is held.
func (m *Manager) permissionChanges(sessionID string, p agent.Permission) ([]permissionChange, error) {
	a, ok := m.actors[sessionID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	s := a.published.Load()
	if !slices.Contains(agent.Permissions(s.Provider), p) {
		return nil, fmt.Errorf("%w: %q", ErrNoSuchPermission, p)
	}
	if p == agent.FitPermission(s.Provider, m.permissionLocked(a)) {
		return nil, nil
	}
	free := agent.Freedom(s.Provider, p)
	if parent, ok := m.actors[s.ParentID]; ok {
		most := m.mostLocked(parent, s.Provider)
		if free > agent.Freedom(s.Provider, most) {
			return nil, ErrFreerThanParent
		}
		free = min(free, m.freedomLocked(parent))
	}
	// The agents under it follow it, up as well as down: each works as
	// freely as it can without working more freely than any session above
	// it, as an agent with no plan mode asks under one that plans.
	limit := map[string]int{sessionID: free}
	out := []permissionChange{{sessionID, p}}
	for _, k := range m.treeLocked(sessionID)[1:] {
		ks := k.published.Load()
		perm := agent.Within(ks.Provider, limit[ks.ParentID])
		if perm != agent.FitPermission(ks.Provider, m.permissionLocked(k)) {
			out = append(out, permissionChange{k.id, perm})
		}
		limit[k.id] = min(limit[ks.ParentID], agent.Freedom(ks.Provider, perm))
	}
	return out, nil
}

// freedomLocked is how freely the sessions under a may work: no more
// freely than a, nor than any session above it. m.mu is held.
func (m *Manager) freedomLocked(a *actor) int {
	limit := math.MaxInt
	for seen := map[string]bool{}; a != nil && !seen[a.id]; {
		seen[a.id] = true
		s := a.published.Load()
		limit = min(limit, agent.Freedom(s.Provider, m.permissionLocked(a)))
		a = m.actors[s.ParentID]
	}
	return limit
}

// mostLocked is the freest permission a session of agent p may have under
// parent. m.mu is held.
func (m *Manager) mostLocked(parent *actor, p agent.Provider) agent.Permission {
	return agent.Within(p, m.freedomLocked(parent))
}

// SetPlanMode toggles read-only planning mode independently of the session's
// approval permission (ask / edit / auto). Plan mode is a limit on the whole
// tree under the session: the sessions under it plan too while it does, each
// keeping its own approval permission for when the plan ends. A session under
// one that plans cannot leave plan mode on its own.
func (m *Manager) SetPlanMode(sessionID string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actors[sessionID]
	if !ok {
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	if !on {
		if parent, ok := m.actors[a.published.Load().ParentID]; ok && m.inPlanLocked(parent) {
			return ErrFreerThanParent
		}
	}
	if !a.inbox.push(cmdSetPlanMode{on: on}) {
		return agent.ErrClosed
	}
	m.plans[sessionID] = on
	m.spreadPlanLocked(sessionID)
	return nil
}

// inPlanLocked reports whether a, or any session above it, plans as of the
// last change. m.mu is held.
func (m *Manager) inPlanLocked(a *actor) bool {
	for seen := map[string]bool{}; a != nil && !seen[a.id]; {
		seen[a.id] = true
		if m.plans[a.id] {
			return true
		}
		a = m.actors[a.published.Load().ParentID]
	}
	return false
}

// spreadPlanLocked tells each session under sessionID whether a session
// above it plans now. m.mu is held.
func (m *Manager) spreadPlanLocked(sessionID string) {
	for _, k := range m.treeLocked(sessionID)[1:] {
		parent := m.actors[k.published.Load().ParentID]
		k.inbox.push(cmdInheritPlan{on: m.inPlanLocked(parent)})
	}
}

// planLeft notes that a session's agent left plan mode on its own, as when
// the user approved its plan: the sessions under it no longer plan for it.
func (m *Manager) planLeft(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.actors[sessionID]; !ok || !m.plans[sessionID] {
		return
	}
	m.plans[sessionID] = false
	m.spreadPlanLocked(sessionID)
}

// permissionTimeout bounds asking a running agent to switch permission.
const permissionTimeout = 10 * time.Second

func (a *actor) effectivePlanMode() bool {
	return a.meta.PlanMode || a.inheritedPlan || a.meta.Permission == agent.PermissionPlan
}

func (a *actor) hasOrthogonalPlanMode() bool {
	if a.sess != nil {
		_, ok := a.sess.(agent.PlanModeSetter)
		return ok
	}
	return agent.CapabilitiesFor(a.meta.Provider).OrthogonalPlanMode
}

// wirePermission is the permission mode sent to the underlying driver.
// Drivers with orthogonal PlanModeSetter (Codex) receive the approval
// permission independently of PlanMode; single-mode drivers (Claude,
// Antigravity) run in PermissionPlan while PlanMode is active and restore
// a.meta.Permission when PlanMode turns off.
func (a *actor) wirePermission() agent.Permission {
	if a.effectivePlanMode() && !a.hasOrthogonalPlanMode() {
		return agent.PermissionPlan
	}
	return a.meta.Permission
}

func (a *actor) setPlanMode(ctx context.Context, on bool) {
	if on == a.meta.PlanMode && !(a.meta.Permission == agent.PermissionPlan && !on) {
		return
	}
	was := a.effectivePlanMode()
	a.meta.PlanMode = on
	if !on && a.meta.Permission == agent.PermissionPlan {
		a.meta.Permission = agent.DefaultPermission(a.meta.Provider)
	}
	if a.sess != nil && a.effectivePlanMode() != was {
		a.switchPlanMode(ctx)
	}
}

// inheritPlan follows whether a session above this one plans: while one
// does, this one plans too; its own plan mode and approval permission stay
// as the user left them, for when the plan above ends.
func (a *actor) inheritPlan(ctx context.Context, on bool) {
	if on == a.inheritedPlan {
		return
	}
	was := a.effectivePlanMode()
	a.inheritedPlan = on
	if a.sess != nil && a.effectivePlanMode() != was {
		a.switchPlanMode(ctx)
	}
}

func (a *actor) switchPlanMode(ctx context.Context) {
	if setter, ok := a.sess.(agent.PlanModeSetter); ok {
		sctx, cancel := context.WithTimeout(ctx, permissionTimeout)
		err := setter.SetPlanMode(sctx, a.effectivePlanMode())
		cancel()
		switch {
		case err == nil:
			a.staleStart = false
			a.startedPlanMode = a.effectivePlanMode()
			return
		case errors.Is(err, agent.ErrPermissionNextTurn):
			a.staleStart = false
			a.startedPlanMode = a.effectivePlanMode()
			a.nextTurnSettings = a.meta.Status.Busy()
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NotePermissionLater})
			return
		default:
			a.m.opts.Logger.Warn("session: the agent did not switch plan mode", "session", a.id, "error", err)
		}
	}
	a.switchPermission(ctx)
}

func (a *actor) setPermission(ctx context.Context, p agent.Permission) {
	if p == a.meta.Permission {
		return
	}
	prevWire := a.wirePermission()
	a.meta.Permission = p
	if a.sess != nil && (a.hasOrthogonalPlanMode() || a.wirePermission() != prevWire) {
		a.switchPermission(ctx)
	}
	// Starting, or not running: the start in flight is caught up when it
	// lands, and the next one takes it.
}

// switchPermission brings the running agent to the session's permission:
// at once where it can; from the next turn where only that can be; or by
// starting it again, before its next turn, where it cannot switch at all.
func (a *actor) switchPermission(ctx context.Context) {
	target := a.wirePermission()
	setter, ok := a.sess.(agent.PermissionSetter)
	var err error
	if ok {
		sctx, cancel := context.WithTimeout(ctx, permissionTimeout)
		err = setter.SetPermission(sctx, target)
		cancel()
	}
	switch {
	case ok && err == nil:
		a.staleStart = false
		return
	case errors.Is(err, agent.ErrPermissionNextTurn):
		a.staleStart = false
		a.nextTurnSettings = a.meta.Status.Busy()
		a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NotePermissionLater})
		return
	case err != nil:
		a.m.opts.Logger.Warn("session: the agent did not switch permission", "session", a.id, "error", err)
	}
	if !a.meta.Status.Busy() && a.backgroundRunning() == 0 && !a.reportDue {
		a.dropSession() // idle: it starts again with the new permission
		return
	}
	a.staleStart = true
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NotePermissionLater})
}

// onPermissionChanged follows the permission the agent says it has: one
// it moved to with the user's yes shows as it is; one agent-desk never
// allows, it is switched back out of.
func (a *actor) onPermissionChanged(e agent.PermissionChanged) {
	if e.Permission == agent.PermissionAuto && a.meta.Permission != agent.PermissionAuto && a.startedPermission != agent.PermissionAuto {
		// Only the user lets a reviewer answer for them.
		e.Allowed = false
	}
	switch {
	case !e.Allowed:
		a.m.opts.Logger.Warn("session: the agent reports a mode agent-desk never allows; switching it back", "session", a.id)
		if a.sess != nil {
			a.switchPermission(a.m.ctx)
		}
	case a.sess == nil || a.staleStart:
	case e.Permission == agent.PermissionPlan && a.meta.PlanMode:
		// Confirmation of wire plan mode: preserve the user's underlying
		// approval permission (e.g. PermissionAuto).
	case e.Permission == agent.PermissionPlan && a.inheritedPlan:
		// Confirmation of the plan a session above holds it to.
	case e.Permission != agent.PermissionPlan && a.inheritedPlan:
		// A session above plans: this one may not leave plan mode on its own.
		a.m.opts.Logger.Warn("session: the agent left the plan mode a session above holds it to; switching it back", "session", a.id)
		a.switchPlanMode(a.m.ctx)
	case e.Permission != agent.PermissionPlan && a.meta.PlanMode:
		// The agent left plan mode on its own (e.g. user approved ExitPlanMode).
		a.meta.PlanMode = false
		a.startedPlanMode = false
		a.m.planLeft(a.id)
		if a.meta.Permission != "" && a.meta.Permission != agent.PermissionPlan && a.meta.Permission != e.Permission {
			// Restore the user's preserved approval permission (e.g. auto).
			a.switchPermission(a.m.ctx)
		} else {
			a.meta.Permission = e.Permission
		}
	case e.Permission == a.meta.Permission:
	case e.Permission == a.startedPermission:
		// What the agent started with, reported late: the user's later
		// choice stands, and the switch to it is on its way.
	default:
		a.meta.Permission = e.Permission
	}
}
