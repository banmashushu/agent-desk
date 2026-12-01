package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

// ErrNoWorktree is returned for merging an agent that works in no worktree
// of its own, or has no parent to merge into.
var ErrNoWorktree = errors.New("app: the agent has no worktree of its own to merge from")

func (d *Desk) MergeChild(childID string) (int, error) {
	if d.worktrees == nil {
		return 0, errors.New("app: git is not available for worktrees")
	}
	d.cleaning.Lock() // the worktree stays while its changes are read
	defer d.cleaning.Unlock()
	sessions := d.sessions.Sessions()
	var child, parent agent.Snapshot
	for _, s := range sessions {
		if s.ID == childID {
			child = s
		}
	}
	for _, s := range sessions {
		if child.ParentID != "" && s.ID == child.ParentID {
			parent = s
		}
	}
	switch {
	case child.ID == "":
		return 0, fmt.Errorf("%w: %q", agent.ErrUnknownSession, childID)
	case child.Worktree == "" || child.Base == "" || parent.ID == "":
		return 0, ErrNoWorktree
	case child.AtWork() || parent.AtWork():
		// Neither may be writing the files meanwhile.
		return 0, ErrBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	n, err := d.worktrees.Merge(ctx, gitx.Worktree{Repo: child.Repo, Path: child.Worktree, Branch: child.Branch, Base: child.Base}, parent.Cwd)
	if err != nil {
		return 0, err
	}
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteMerged, Title: child.Title, Text: strconv.Itoa(n), Ref: child.ID}
	if err := d.sessions.Record(parent.ID, []agent.Item{note}); err != nil {
		slog.Warn("app: a merge went in but was not noted", "session", parent.ID, "error", err)
	}
	return n, nil
}

type mergeChecker interface {
	CheckMerge(ctx context.Context, from gitx.Worktree, intoDir string) ([]string, error)
}

func (d *Desk) CheckMergeChild(childID string) ([]string, error) {
	if d.worktrees == nil {
		return nil, errors.New("app: git is not available for worktrees")
	}
	checker, ok := d.worktrees.(mergeChecker)
	if !ok {
		return nil, nil
	}
	sessions := d.sessions.Sessions()
	var child, parent agent.Snapshot
	for _, s := range sessions {
		if s.ID == childID {
			child = s
		}
	}
	for _, s := range sessions {
		if child.ParentID != "" && s.ID == child.ParentID {
			parent = s
		}
	}
	switch {
	case child.ID == "":
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, childID)
	case child.Worktree == "" || child.Base == "" || parent.ID == "":
		return nil, ErrNoWorktree
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return checker.CheckMerge(ctx, gitx.Worktree{Repo: child.Repo, Path: child.Worktree, Branch: child.Branch, Base: child.Base}, parent.Cwd)
}

type childPatcher interface {
	ChildPatch(ctx context.Context, from gitx.Worktree) ([]byte, error)
}

// ChildPatchFile writes exactly the changes MergeChild would bring from
// childID's worktree, the ones its merge preview lists, to a new read-only
// file, and returns the file and the paths it changes: what an agent asked
// to resolve a conflicting merge works from, so it brings in nothing the
// branch has besides, such as the parent's uncommitted changes the child
// started on.
func (d *Desk) ChildPatchFile(childID string) (string, []string, error) {
	if d.worktrees == nil {
		return "", nil, errors.New("app: git is not available for worktrees")
	}
	patcher, ok := d.worktrees.(childPatcher)
	if !ok {
		return "", nil, errors.New("app: the worktrees cannot give a child's changes")
	}
	child, parent := d.childAndParent(childID)
	switch {
	case child.ID == "":
		return "", nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, childID)
	case child.Worktree == "" || child.Base == "" || parent.ID == "":
		return "", nil, ErrNoWorktree
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	patch, err := patcher.ChildPatch(ctx, gitx.Worktree{Repo: child.Repo, Path: child.Worktree, Branch: child.Branch, Base: child.Base})
	if err != nil {
		return "", nil, err
	}
	if len(patch) == 0 {
		return "", nil, ErrNothingToMerge
	}
	path, err := writeReadOnly("agent-desk-merge-", "changes.patch", patch)
	if err != nil {
		return "", nil, err
	}
	return path, gitx.PatchFiles(patch), nil
}

func (d *Desk) childAndParent(childID string) (child, parent agent.Snapshot) {
	sessions := d.sessions.Sessions()
	for _, s := range sessions {
		if s.ID == childID {
			child = s
		}
	}
	for _, s := range sessions {
		if child.ParentID != "" && s.ID == child.ParentID {
			parent = s
		}
	}
	return child, parent
}

// writeReadOnly writes data to name in a new folder only the user can open,
// and leaves the file read-only.
func writeReadOnly(prefix, name string, data []byte) (string, error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", fmt.Errorf("app: write %s: %w", name, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o400); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("app: write %s: %w", name, err)
	}
	return path, nil
}

func (d *Desk) SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit {
	return d.sessions.SearchSessions(query, includeArchived, limit)
}
