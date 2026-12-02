package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

// ErrNoWorktree is returned for merging an agent that works in no worktree
// of its own, or has no parent to merge into.
var ErrNoWorktree = errors.New("app: the agent has no worktree of its own to merge from")

func (d *Desk) MergeChild(childID string) (int, error) {
	return d.mergeChild(childID, nil)
}

// MergeChildPreview merges childID's worktree into its parent only when the
// worktree's current changes still match the preview the user confirmed.
func (d *Desk) MergeChildPreview(childID string, preview gitx.Changes) (int, error) {
	return d.mergeChild(childID, &preview)
}

func (d *Desk) mergeChild(childID string, preview *gitx.Changes) (int, error) {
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
	wt := gitx.Worktree{Repo: child.Repo, Path: child.Worktree, Branch: child.Branch, Base: child.Base}
	var (
		n   int
		err error
	)
	if preview != nil {
		if checked, ok := d.worktrees.(interface {
			MergeChecked(context.Context, gitx.Worktree, string, gitx.Changes) (int, error)
		}); ok {
			n, err = checked.MergeChecked(ctx, wt, parent.Cwd, *preview)
		} else {
			n, err = d.worktrees.Merge(ctx, wt, parent.Cwd)
		}
	} else {
		n, err = d.worktrees.Merge(ctx, wt, parent.Cwd)
	}
	if err != nil {
		return 0, err
	}
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteMerged, Title: child.Title, Text: strconv.Itoa(n), Ref: child.ID}
	if err := d.sessions.Record(parent.ID, []agent.Item{note}); err != nil {
		slog.Warn("app: a merge went in but was not noted", "session", parent.ID, "error", err)
	}
	return n, nil
}
