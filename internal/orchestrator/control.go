package orchestrator

import (
	"errors"

	"agent-desk/internal/agent"
)

var (
	// ErrNotYours is returned for a session the caller did not start,
	// directly or through its children, and for one that does not exist.
	ErrNotYours = errors.New("orchestrator: no such agent session among those this session started")
	// ErrNotDirect is returned when an agent writes to a session one of its
	// children started: only that child may.
	ErrNotDirect = errors.New("orchestrator: only the session that started an agent session may write to it")
	// ErrHeld is returned for a session the user stopped, or that was
	// stopped when agent-desk quit: only the user may start it again.
	ErrHeld = errors.New("orchestrator: that agent session was stopped; only the user can start it again")
	// ErrCallerStopped is returned when a session that was stopped asks for
	// more work, as a call made just before the stop does.
	ErrCallerStopped = errors.New("orchestrator: this session was stopped; it may hand on work once the user writes to it")
)

// SendPrompt gives one of the caller's own children another task. Its
// result comes back to the caller, as the first one did.
func (o *Orchestrator) SendPrompt(callerID, id, prompt string) error {
	if err := checkPrompt(prompt); err != nil {
		return err
	}
	tree := index(o.s.Sessions())
	caller, ok := tree[callerID]
	if !ok || !isDescendant(tree, callerID, id) {
		return ErrNotYours
	}
	if tree[id].ParentID != callerID {
		return ErrNotDirect
	}
	owed, err := o.assign(tree, callerID, id)
	if err != nil {
		return err
	}
	if !owed {
		if err := o.s.Assigned(id); err != nil {
			o.unassign(id)
			return err
		}
	}
	task := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: prompt}
	if err := o.s.Deliver(id, []agent.Item{task}, followUpMessage(caller, prompt, newNonce())); err != nil {
		if !owed {
			o.unassign(id)
			o.markReported([]report{{id: id}})
		}
		return err
	}
	return nil
}

// assign marks a child as owing its parent a result again, and reports
// whether it owed one already.
func (o *Orchestrator) assign(tree map[string]agent.Snapshot, callerID, id string) (bool, error) {
	rootID := root(tree, callerID)
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.muted[callerID]:
		return false, ErrCallerStopped
	case o.held[id]:
		return false, ErrHeld
	case o.budgets[rootID].expired:
		return false, ErrOutOfTime
	}
	owed := o.awaiting[id]
	// A child about to report reports now, so its result is not lost to the
	// new task's turn. The report it was about to make waits until the
	// session shows the new task.
	if s := tree[id]; owed && o.settling[id] && !s.AtWork() && !o.outstandingLocked(id) {
		o.reportLocked(s)
		owed = false
	}
	o.tasks[id] = max(o.tasks[id], countTasks(tree[id])) + 1
	delete(o.waits, id)
	o.awaiting[id], o.parentOf[id] = true, callerID
	delete(o.muted, id) // results reach it again
	o.startClockLocked(rootID)
	return owed, nil
}

func (o *Orchestrator) unassign(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.awaiting, id)
	delete(o.parentOf, id)
	o.tasks[id] = max(o.tasks[id]-1, 0)
}

// CancelAgent stops a session the caller started, directly or through its
// children, and every session under it. The caller asked for the stop, so
// no result comes back to it. It returns how many sessions were working.
func (o *Orchestrator) CancelAgent(callerID, id string) (int, error) {
	tree := index(o.s.Sessions())
	if !isDescendant(tree, callerID, id) {
		return 0, ErrNotYours
	}
	subtree := append([]string{id}, descendants(tree, id)...)
	o.mu.Lock()
	owed := o.awaiting[id]
	delete(o.awaiting, id)
	delete(o.parentOf, id)
	o.muteLocked(subtree)
	stop := o.claimBusyLocked(tree, subtree)
	// A parent that waited only on this one reports what it has.
	if parent := tree[id].ParentID; parent != callerID {
		o.settleLaterLocked(parent, tree[parent].ParentID)
	}
	o.mu.Unlock()
	if owed {
		o.markReported([]report{{id: id}})
	}
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteCancelled}
	if err := o.s.Record(id, []agent.Item{note}); err != nil {
		o.log.Debug("orchestrator: noting a cancel failed", "session", id, "error", err)
	}
	o.interruptAll(stop)
	return len(stop), nil
}

// Interrupted notes that a session was stopped: results no longer wake it
// or any session under it, and those that work stop too. When the user
// stopped it, rather than agent-desk, it is held: no agent may start it
// again.
func (o *Orchestrator) Interrupted(sessionID string) {
	tree := index(o.s.Sessions())
	subtree := descendants(tree, sessionID)
	o.mu.Lock()
	o.muteLocked(append([]string{sessionID}, subtree...))
	if !o.stopping[sessionID] {
		o.held[sessionID] = true
	}
	stop := o.claimBusyLocked(tree, subtree)
	o.mu.Unlock()
	o.interruptAll(stop)
}

func (o *Orchestrator) muteLocked(ids []string) {
	for _, id := range ids {
		o.muted[id] = true
	}
}

// UserSent notes that the user wrote to a session: results wake its agent
// again, and its tree gets its whole budget back.
func (o *Orchestrator) UserSent(sessionID string) {
	tree := index(o.s.Sessions())
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.muted, sessionID)
	delete(o.held, sessionID)
	o.renewLocked(root(tree, sessionID), tree)
}

// claimBusyLocked picks the sessions among ids that work and are not
// being stopped already, and marks them as being stopped by agent-desk.
func (o *Orchestrator) claimBusyLocked(tree map[string]agent.Snapshot, ids []string) []string {
	var out []string
	for _, id := range ids {
		if tree[id].AtWork() && !o.stopping[id] {
			o.stopping[id] = true
			out = append(out, id)
		}
	}
	return out
}

// interruptAll stops sessions claimed by claimBusyLocked. Each stop comes
// back through Interrupted, which then stops what works under it.
func (o *Orchestrator) interruptAll(ids []string) {
	for _, id := range ids {
		if err := o.s.Interrupt(id); err != nil {
			o.log.Warn("orchestrator: stopping a session failed", "session", id, "error", err)
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, id := range ids {
		delete(o.stopping, id)
	}
}

// Forget drops what the orchestrator kept of sessions that were put away
// together, as when the user archives a session or tree: none of them owes
// or awaits a result any more, and their tree's clock stops. Who the user
// stopped is kept, so no agent starts those again once they come back.
func (o *Orchestrator) Forget(ids []string) {
	dropped := make(map[string]bool, len(ids))
	for _, id := range ids {
		dropped[id] = true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var liveParents []string
	for _, id := range ids {
		if p := o.parentOf[id]; p != "" && !dropped[p] {
			liveParents = append(liveParents, p)
		}
		delete(o.awaiting, id)
		delete(o.parentOf, id)
		delete(o.settling, id)
		delete(o.unseen, id)
		delete(o.pending, id)
		delete(o.delivered, id)
		delete(o.tasks, id)
		delete(o.waits, id)
		delete(o.stopping, id)
		delete(o.muted, id)
		delete(o.handed, id)
		if b, ok := o.budgets[id]; ok {
			// A new generation leaves the old clock's timer nothing to do.
			o.budgets[id] = budget{gen: b.gen + 1}
		}
	}
	// A mid-level child that waited only on an archived child can settle now.
	for _, p := range liveParents {
		if o.awaiting[p] {
			o.settleLaterLocked(p, o.parentOf[p])
		}
	}
}
