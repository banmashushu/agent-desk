package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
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
	// Fresh is set for a worktree made moments ago, which a session may be
	// about to take.
	Fresh bool
}

// Unused reports whether removing the worktree loses nothing: no session
// works in it, nobody is about to, and it has no changes or commits of its
// own on no branch.
func (w WorktreeInfo) Unused() bool {
	return w.SessionID == "" && !w.Fresh && !w.Dirty && !w.Stray
}

func (d *Desk) Worktrees(ctx context.Context) ([]WorktreeInfo, error) {
	if d.worktrees == nil {
		return nil, nil
	}
	entries, err := d.worktrees.List(ctx)
	if err != nil {
		return nil, err
	}
	sessions := d.sessions.Sessions()
	out := make([]WorktreeInfo, 0, len(entries))
	for _, e := range entries {
		info := WorktreeInfo{Entry: e, Fresh: time.Since(e.Modified) < freshWorktree}
		if s, ok := workingIn(sessions, e.Path); ok {
			info.SessionID, info.Session = s.ID, s.Title
		}
		out = append(out, info)
	}
	return out, nil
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
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// RemoveUnusedWorktrees lists the worktrees again, so what goes is what is
// unused now, and removes those. A branch with commits of its own stays.
func (d *Desk) RemoveUnusedWorktrees(ctx context.Context) (int, error) {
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
		if _, err := d.worktrees.Discard(ctx, w.Worktree); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.Path, err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
