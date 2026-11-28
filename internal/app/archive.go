package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

func (d *Desk) Archive(sessionID string) error { return d.sessions.Archive(sessionID) }

func (d *Desk) ArchivedSessions() []agent.Snapshot { return d.sessions.Archived() }

// Unarchive makes the cleaned worktrees of the archived tree again before
// the sessions come back, so none starts in a folder that is gone. The
// sessions come back even when a worktree does not.
func (d *Desk) Unarchive(sessionID string) error {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	tree := archivedTree(d.sessions.Archived(), sessionID)
	if len(tree) == 0 {
		return fmt.Errorf("%w: %q", session.ErrNotArchived, sessionID)
	}
	var errs []error
	for _, s := range tree {
		if err := d.restoreWorktree(s); err != nil {
			slog.Warn("app: a worktree was not made again", "session", s.ID, "worktree", s.Worktree, "error", err)
			errs = append(errs, err)
		}
	}
	if _, err := d.sessions.Unarchive(sessionID); err != nil {
		return err
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrWorktreeNotRestored, errors.Join(errs...))
	}
	return nil
}

// restoreWorktree makes a session's worktree again when it was cleaned.
func (d *Desk) restoreWorktree(s agent.Snapshot) error {
	if s.Worktree == "" {
		return nil
	}
	if _, err := os.Lstat(s.Worktree); err == nil {
		return nil
	}
	if d.worktrees == nil {
		return errors.New("app: git is not available for worktrees")
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.Restore(ctx, gitx.Worktree{Repo: s.Repo, Path: s.Worktree, Branch: s.Branch, Base: s.Base})
}

// archivedTree is the archived session id and those under it.
func archivedTree(archived []agent.Snapshot, id string) []agent.Snapshot {
	kids := map[string][]agent.Snapshot{}
	var out []agent.Snapshot
	for _, s := range archived {
		if s.ID == id {
			out = append(out, s)
		} else if s.ParentID != "" {
			kids[s.ParentID] = append(kids[s.ParentID], s)
		}
	}
	for i := 0; i < len(out); i++ {
		out = append(out, kids[out[i].ID]...)
	}
	return out
}
