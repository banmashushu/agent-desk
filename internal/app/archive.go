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

// Archive puts away a session the user started, with those under it. While
// it does, the sessions are neither listed nor yet archived: they are held
// as being archived, so a cleaning meanwhile does not take their worktrees.
// Where each worktree stands, its branch and commit, is kept, so it is made
// again there, even on a branch other than the one it was cut on.
func (d *Desk) Archive(sessionID string) error {
	tree := activeTree(d.sessions.Sessions(), sessionID)
	token := d.archiving.add(tree)
	marked := d.markPlaces(tree)
	if err := d.sessions.Archive(sessionID); err != nil {
		d.archiving.remove(token)
		d.forgetPlaces(marked)
		return err
	}
	return nil
}

// activeTree is the listed session id and every session under it.
func activeTree(sessions []agent.Snapshot, id string) []agent.Snapshot {
	kids := map[string][]agent.Snapshot{}
	var out []agent.Snapshot
	for _, s := range sessions {
		if s.ID == id {
			out = append(out, s)
		}
		if s.ParentID != "" {
			kids[s.ParentID] = append(kids[s.ParentID], s)
		}
	}
	for i := 0; i < len(out); i++ {
		out = append(out, kids[out[i].ID]...)
	}
	return out
}

// markPlaces keeps where each session's worktree stands; it returns the
// sessions whose place is kept.
func (d *Desk) markPlaces(tree []agent.Snapshot) []agent.Snapshot {
	if d.worktrees == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	var marked []agent.Snapshot
	for _, s := range tree {
		if s.Worktree == "" || s.Repo == "" {
			continue
		}
		if _, err := os.Lstat(s.Worktree); err != nil {
			continue
		}
		wt := gitx.Worktree{Repo: s.Repo, Path: s.Worktree, Branch: s.Branch, Base: s.Base}
		if err := d.worktrees.MarkArchived(ctx, wt, s.ID); err != nil {
			slog.Warn("app: where a worktree stands was not kept", "session", s.ID, "worktree", s.Worktree, "error", err)
			continue
		}
		marked = append(marked, s)
	}
	return marked
}

// forgetPlaces drops the places kept for the sessions' worktrees.
func (d *Desk) forgetPlaces(tree []agent.Snapshot) {
	if d.worktrees == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	for _, s := range tree {
		if s.Worktree == "" || s.Repo == "" {
			continue
		}
		if err := d.worktrees.ForgetArchived(ctx, s.Repo, s.ID); err != nil {
			slog.Warn("app: a worktree's kept place was not dropped", "session", s.ID, "error", err)
		}
	}
}

func (d *Desk) ArchivedSessions() []agent.Snapshot { return d.sessions.Archived() }

// ArchivedSnapshot loads a single archived session together with its transcript
// items for read-only preview without unarchiving or touching git worktrees.
func (d *Desk) ArchivedSnapshot(sessionID string) (agent.Snapshot, bool) {
	type reader interface {
		ArchivedSnapshot(id string) (agent.Snapshot, bool)
	}
	if r, ok := d.sessions.(reader); ok {
		return r.ArchivedSnapshot(sessionID)
	}
	for _, s := range d.sessions.Archived() {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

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
	var back []agent.Snapshot
	moved := map[string]string{}
	for _, s := range tree {
		branch, err := d.restoreWorktree(s)
		if err != nil {
			slog.Warn("app: a worktree was not made again", "session", s.ID, "worktree", s.Worktree, "error", err)
			errs = append(errs, err)
			continue
		}
		back = append(back, s)
		if branch != "" && branch != s.Branch {
			moved[s.ID] = branch
		}
	}
	if _, err := d.sessions.Unarchive(sessionID); err != nil {
		return err
	}
	// The session follows its worktree onto the branch it stood on, so what
	// is shown and what is merged is that branch, not the one it was cut on.
	for id, branch := range moved {
		if err := d.sessions.SetBranch(id, branch); err != nil {
			slog.Warn("app: a session's branch was not updated", "session", id, "branch", branch, "error", err)
		}
	}
	// A worktree not made again keeps its place, and so its commit.
	d.forgetPlaces(back)
	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrWorktreeNotRestored, errors.Join(errs...))
	}
	return nil
}

// restoreWorktree makes a session's worktree again when it was cleaned. It
// returns the branch the worktree was archived on, when one was kept, so the
// session can follow it; "" when none was kept or it stood detached.
func (d *Desk) restoreWorktree(s agent.Snapshot) (string, error) {
	if s.Worktree == "" {
		return "", nil
	}
	if d.worktrees == nil {
		if _, err := os.Lstat(s.Worktree); err == nil {
			return "", nil
		}
		return "", errors.New("app: git is not available for worktrees")
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	wt := gitx.Worktree{Repo: s.Repo, Path: s.Worktree, Branch: s.Branch, Base: s.Base}
	if s.Repo != "" {
		// Where it stood when archived, rather than where it was cut.
		place, ok, err := d.worktrees.ArchivedPlace(ctx, s.Repo, s.ID)
		switch {
		case err != nil:
			slog.Warn("app: where a worktree stood could not be read", "session", s.ID, "error", err)
		case ok:
			wt.Branch = place.Branch
			if place.Branch == "" {
				wt.Base = place.Head
			}
		}
	}
	if _, err := os.Lstat(s.Worktree); err == nil {
		// Never cleaned: it is still where it stood.
		return wt.Branch, nil
	}
	return wt.Branch, d.worktrees.Restore(ctx, wt)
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
