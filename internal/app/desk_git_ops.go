package app

import (
	"context"
	"errors"
	"fmt"

	"agent-desk/internal/gitx"
)

func (d *Desk) runGitOp(sessionID string, refresh bool, fn func(ctx context.Context, dir string) error) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	err := fn(ctx, s.Cwd)
	if refresh {
		d.RefreshChanges(s)
	}
	return err
}

func (d *Desk) FetchGit(sessionID string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.Fetch(ctx, dir)
	})
}

func (d *Desk) PullGit(sessionID string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.Pull(ctx, dir)
	})
}

func (d *Desk) PushGit(sessionID string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.Push(ctx, dir)
	})
}

func (d *Desk) CreateBranchAt(sessionID, branch, startPoint string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.CreateBranchAt(ctx, dir, branch, startPoint)
	})
}

func (d *Desk) ForceDeleteBranch(sessionID, branch string) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, dir string) error {
		return d.worktrees.ForceDeleteBranch(ctx, dir, branch)
	})
}

func (d *Desk) RebaseBranch(sessionID, onto string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.RebaseBranch(ctx, dir, onto)
	})
}

func (d *Desk) CherryPick(sessionID, hash string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.CherryPick(ctx, dir, hash)
	})
}

func (d *Desk) RevertCommit(sessionID, hash string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.RevertCommit(ctx, dir, hash)
	})
}

func (d *Desk) ResetToCommit(sessionID, hash string, mode gitx.ResetMode) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.ResetToCommit(ctx, dir, hash, mode)
	})
}

func (d *Desk) StashApply(sessionID, ref string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.StashApply(ctx, dir, ref)
	})
}

func (d *Desk) StashPop(sessionID, ref string) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.StashPop(ctx, dir, ref)
	})
}

func (d *Desk) StashDrop(sessionID, ref string) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, dir string) error {
		return d.worktrees.StashDrop(ctx, dir, ref)
	})
}
