package session

import (
	"errors"
	"fmt"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

var (
	// ErrBusy is returned when a session, or one it started, is at work.
	ErrBusy = errors.New("session: the session, or one it started, is at work")
	// ErrNotRoot is returned for a session an agent started: it goes with
	// the session the user started.
	ErrNotRoot = errors.New("session: only a session the user started is archived or brought back")
	// ErrNotArchived is returned when there is no such archived session.
	ErrNotArchived = errors.New("session: no such archived session")
	// ErrBlankTitle is returned for a title with nothing in it.
	ErrBlankTitle = errors.New("session: the title is blank")
	// ErrStillStopping is returned when sessions being archived have not
	// stopped yet.
	ErrStillStopping = errors.New("session: archived sessions are still stopping")
)

// Archive puts away a session the user started, and every session under
// it: they leave the list and their agents stop. Their transcripts stay,
// and Unarchive brings them back. A tree at work, or with work queued for
// it, is not archived.
func (m *Manager) Archive(id string) error {
	m.archiving.Lock()
	defer m.archiving.Unlock()
	ids, err := m.putAway(id)
	if err != nil {
		return err
	}
	if m.opts.OnArchive != nil {
		m.opts.OnArchive(ids)
	}
	m.changes.Notify()
	return nil
}

func (m *Manager) putAway(id string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, agent.ErrClosed
	}
	root, ok := m.actors[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, id)
	}
	// One whose parent is gone stands for itself, as the list shows it.
	if p := root.published.Load().ParentID; p != "" && m.actors[p] != nil {
		return nil, ErrNotRoot
	}
	tree := m.treeLocked(id)
	for _, a := range tree {
		if a.published.Load().Status.Busy() || a.inbox.holds(startsWork) {
			return nil, ErrBusy
		}
	}
	ids := make([]string, 0, len(tree))
	for _, a := range tree {
		delete(m.actors, a.id)
		delete(m.permits, a.id)
		m.leaving[a.id] = a
		a.archiving.Store(true)
		a.inbox.push(cmdArchive{})
		ids = append(ids, a.id)
		go m.gone(a)
	}
	return ids, nil
}

// startsWork reports whether a queued message would start a turn.
func startsWork(msg any) bool {
	switch m := msg.(type) {
	case cmdSend:
		return true
	case cmdDeliver:
		return m.text != ""
	}
	return false
}

// treeLocked is the actor of id and those of every session under it.
func (m *Manager) treeLocked(id string) []*actor {
	kids := map[string][]*actor{}
	for _, a := range m.actors {
		if p := a.published.Load().ParentID; p != "" {
			kids[p] = append(kids[p], a)
		}
	}
	out := []*actor{m.actors[id]}
	for i := 0; i < len(out); i++ {
		out = append(out, kids[out[i].id]...)
	}
	return out
}

// gone forgets an archived session's actor once it stopped.
func (m *Manager) gone(a *actor) {
	<-a.done
	m.mu.Lock()
	if m.leaving[a.id] != a {
		m.mu.Unlock()
		return
	}
	delete(m.leaving, a.id)
	m.mu.Unlock()
	m.changes.Notify()
}

// Archived returns sessions whose archive is complete, most recently updated
// first. The archive flag is saved before the agent finishes shutting down.
func (m *Manager) Archived() []agent.Snapshot {
	metas := m.opts.Store.List()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agent.Snapshot
	for _, meta := range metas {
		if meta.Archived && m.leaving[meta.ID] == nil {
			out = append(out, metaSnapshot(meta))
		}
	}
	return out
}

// Unarchive brings back an archived session the user started, with every
// session under it, as they were put away; their agents start again on
// their next message. A session whose parent is not archived comes back
// on its own. It returns the sessions brought back.
func (m *Manager) Unarchive(id string) ([]agent.Snapshot, error) {
	m.archiving.Lock()
	defer m.archiving.Unlock()
	if !m.waitLeaving() {
		return nil, ErrStillStopping
	}
	metas, err := m.archivedTree(id)
	if err != nil {
		return nil, err
	}
	if err := m.heldElsewhere(metas); err != nil {
		return nil, err
	}
	for i := range metas {
		metas[i].Archived = false
	}
	// The whole tree is written at once: it never comes back in part.
	if err := m.opts.Store.PutAll(metas); err != nil {
		return nil, fmt.Errorf("session: bring back %s: %w", id, err)
	}
	out := make([]agent.Snapshot, 0, len(metas))
	for _, meta := range metas {
		a := m.load(meta)
		if a == nil {
			return out, agent.ErrClosed
		}
		out = append(out, *a.published.Load())
	}
	m.changes.Notify()
	return out, nil
}

// heldElsewhere refuses to bring back sessions when an active session
// already holds the same external CLI session as one of them, as an import
// made while it was archived may: two would then resume the same one.
func (m *Manager) heldElsewhere(metas []store.SessionMeta) error {
	active := map[string]string{}
	for _, sm := range m.opts.Store.List() {
		if !sm.Archived && sm.ProviderID != "" {
			active[string(sm.Provider)+":"+sm.ProviderID] = sm.ID
		}
	}
	for _, meta := range metas {
		if meta.ProviderID == "" {
			continue
		}
		if other, ok := active[string(meta.Provider)+":"+meta.ProviderID]; ok {
			return fmt.Errorf("%w: %q holds what %q resumes", ErrAlreadyActive, other, meta.ID)
		}
	}
	return nil
}

// waitLeaving waits, for a while, for archived sessions' actors to stop
// and write themselves down; it reports whether they all did.
func (m *Manager) waitLeaving() bool {
	m.mu.Lock()
	leaving := make([]*actor, 0, len(m.leaving))
	for _, a := range m.leaving {
		leaving = append(leaving, a)
	}
	m.mu.Unlock()
	deadline := time.After(closeWait)
	for _, a := range leaving {
		select {
		case <-a.done:
		case <-deadline:
			m.opts.Logger.Warn("session: an archived session did not stop in time", "session", a.id)
			return false
		}
	}
	return true
}

// archivedTree is the stored, archived session id, whose parent is not
// archived, with the archived sessions under it, parents first.
func (m *Manager) archivedTree(id string) ([]store.SessionMeta, error) {
	all := m.opts.Store.List()
	archived := map[string]bool{}
	for _, meta := range all {
		archived[meta.ID] = meta.Archived
	}
	kids := map[string][]store.SessionMeta{}
	var root *store.SessionMeta
	for _, meta := range all {
		switch {
		case !meta.Archived:
		case meta.ID == id && !archived[meta.ParentID]:
			root = &meta
		case meta.ParentID != "":
			kids[meta.ParentID] = append(kids[meta.ParentID], meta)
		}
	}
	if root == nil {
		return nil, fmt.Errorf("%w: %q", ErrNotArchived, id)
	}
	out := []store.SessionMeta{*root}
	for i := 0; i < len(out); i++ {
		out = append(out, kids[out[i].ID]...)
	}
	return out, nil
}

// DeleteArchived permanently removes an archived root session and the
// archived sessions under it, deleting their transcripts from disk.
func (m *Manager) DeleteArchived(sessionID string) error {
	m.archiving.Lock()
	defer m.archiving.Unlock()
	tree, err := m.archivedTree(sessionID)
	if err != nil {
		return err
	}
	ids := make([]string, len(tree))
	for i, meta := range tree {
		ids[i] = meta.ID
	}
	if err := m.opts.Store.Delete(ids); err != nil {
		return err
	}
	m.changes.Notify()
	return nil
}

// Rename gives a session a title of the user's choosing: its first line,
// cut to a list's width. A blank title is refused.
func (m *Manager) Rename(sessionID, title string) error {
	title = titleFrom(title)
	if title == "" {
		return ErrBlankTitle
	}
	return m.queue(sessionID, cmdRename{title: title})
}

// SetPinned pins or unpins a session at the top of its project group.
func (m *Manager) SetPinned(sessionID string, pinned bool) error {
	return m.queue(sessionID, cmdSetPinned{pinned: pinned})
}

// SetBranch records the branch a session's worktree is on, as when it comes
// back from the archive on a branch other than the one it was cut on.
func (m *Manager) SetBranch(sessionID, branch string) error {
	if branch == "" {
		return nil
	}
	return m.queue(sessionID, cmdSetBranch{branch: branch})
}

// metaSnapshot is a stored session as a snapshot without its transcript.
func metaSnapshot(meta store.SessionMeta) agent.Snapshot {
	return agent.Snapshot{
		ID: meta.ID, Title: meta.Title, Provider: meta.Provider, Model: meta.Model, Status: meta.Status,
		Cwd: meta.Cwd, ParentID: meta.ParentID, UpdatedAt: meta.UpdatedAt,
		ModelChoice: meta.ModelChoice, Effort: meta.Effort, Permission: agent.FitPermission(meta.Provider, meta.Permission),
		Worktree: meta.Worktree, Branch: meta.Branch, Base: meta.Base, Repo: meta.Repo, Usage: meta.Usage,
	}
}
