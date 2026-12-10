package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

// freshWorktree is how long a new worktree is left alone: a session may
// be about to start in it.
const freshWorktree = 10 * time.Minute

// WorktreeInfo is one of the sessions' git worktrees, and the session that
// works in it, if any.
type WorktreeInfo struct {
	gitx.Entry
	SessionID string
	// Session is the title of the session working in it.
	Session string
	// Archived is set when that session is archived: unarchiving it makes
	// the worktree again, so removing it loses nothing.
	Archived bool
	// Fresh is set for a worktree made moments ago, which a session may be
	// about to take.
	Fresh bool
}

// Unused reports whether the worktree can go: no session works in it, or
// only an archived one, which gets it back; nobody is about to; and it has
// no changes, and no commits on no branch. Files git ignores go with it.
func (w WorktreeInfo) Unused() bool {
	return (w.SessionID == "" || w.Archived) && !w.Fresh && !w.Dirty && !w.Stray
}

func (d *Desk) Worktrees(ctx context.Context) ([]WorktreeInfo, error) {
	if d.worktrees == nil {
		return nil, nil
	}
	entries, err := d.worktrees.List(ctx)
	if err != nil {
		return nil, err
	}
	// Read in this order: a session being archived leaves the list after
	// it is held as archiving, and is let go only once it shows archived.
	sessions := d.sessions.Sessions()
	pending := d.archiving.list()
	archived := d.sessions.Archived()
	out := make([]WorktreeInfo, 0, len(entries))
	for _, e := range entries {
		info := WorktreeInfo{Entry: e, Fresh: time.Since(e.Modified) < freshWorktree}
		if s, ok := workingIn(sessions, e.Path); ok {
			info.SessionID, info.Session = s.ID, s.Title
		} else if s, ok := workingIn(archived, e.Path); ok {
			// Without its repository it could not be made again: it stays.
			info.SessionID, info.Session = s.ID, s.Title
			info.Archived = s.Repo != "" && filepath.Clean(s.Worktree) == filepath.Clean(e.Path)
		} else if s, ok := workingIn(snapshots(pending), e.Path); ok {
			// Being archived: in use until it shows archived.
			info.SessionID, info.Session = s.ID, s.Title
		}
		out = append(out, info)
	}
	d.archiving.settle(pending, archived)
	return out, nil
}

// archivingSet holds the sessions being archived: no longer listed, and
// maybe not yet archived, as their agents stop and write themselves down.
type archivingSet struct {
	mu   sync.Mutex
	next uint64
	held map[string]archivingEntry
}

// archivingEntry is a session being archived, by the archive that holds it.
type archivingEntry struct {
	snap  agent.Snapshot
	token uint64
}

func newArchivingSet() *archivingSet {
	return &archivingSet{held: map[string]archivingEntry{}}
}

// add holds the sessions; the token lets that archive alone go of them.
func (a *archivingSet) add(tree []agent.Snapshot) uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.next++
	for _, s := range tree {
		a.held[s.ID] = archivingEntry{snap: s, token: a.next}
	}
	return a.next
}

// remove lets go of the sessions an archive that failed held.
func (a *archivingSet) remove(token uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, e := range a.held {
		if e.token == token {
			delete(a.held, id)
		}
	}
}

func (a *archivingSet) list() []archivingEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]archivingEntry, 0, len(a.held))
	for _, e := range a.held {
		out = append(out, e)
	}
	return out
}

func (a *archivingSet) len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.held)
}

// settle lets go of the sessions read as held that show archived now,
// unless an archive since holds them again.
func (a *archivingSet) settle(read []archivingEntry, archived []agent.Snapshot) {
	if len(read) == 0 {
		return
	}
	done := make(map[string]bool, len(archived))
	for _, s := range archived {
		done[s.ID] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range read {
		if cur, ok := a.held[e.snap.ID]; ok && cur.token == e.token && done[e.snap.ID] {
			delete(a.held, e.snap.ID)
		}
	}
}

func snapshots(entries []archivingEntry) []agent.Snapshot {
	out := make([]agent.Snapshot, len(entries))
	for i, e := range entries {
		out[i] = e.snap
	}
	return out
}

// workingIn finds a session working in the worktree at path: its own, or
// one whose folder is inside it, as a session started there by hand.
func workingIn(sessions []agent.Snapshot, path string) (agent.Snapshot, bool) {
	for _, s := range sessions {
		if inside(s.Worktree, path) || inside(s.Cwd, path) {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

// inside reports whether p is dir or a path under it.
func inside(p, dir string) bool {
	if p == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil {
		return false
	}
	slash := filepath.ToSlash(rel)
	return slash != ".." && !strings.HasPrefix(slash, "../")
}

// RemoveUnusedWorktrees lists the worktrees again, so what goes is what is
// unused now, and removes those. A branch with commits of its own stays.
func (d *Desk) RemoveUnusedWorktrees(ctx context.Context) (int, error) {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	list, err := d.Worktrees(ctx)
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, w := range list {
		if !w.Unused() {
			continue
		}
		// An archived session's branch stays, to make its worktree again.
		if _, err := d.worktrees.Discard(ctx, w.Worktree, w.Archived); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.Path, err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
