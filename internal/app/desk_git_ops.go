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

// FetchTag fetches the one remote tag tag names into sessionID's repository.
func (d *Desk) FetchTag(sessionID string, tag gitx.TagRef) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.FetchTag(ctx, dir, tag)
	})
}

// PushGit sends plan, a push preview of sessionID's repository the user
// confirmed, only while it is still what a push from there would send.
func (d *Desk) PushGit(sessionID string, plan gitx.PushPlan) error {
	return d.runGitOp(sessionID, true, func(ctx context.Context, dir string) error {
		return d.worktrees.PushConfirmed(ctx, dir, plan)
	})
}

func (d *Desk) PushPreview(sessionID string) (gitx.PushPreview, error) {
	if d.worktrees == nil {
		return gitx.PushPreview{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.PushPreview{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.PushPreview(ctx, s.Cwd)
}

func (d *Desk) RemoteTags(sessionID string) (gitx.RemoteTagList, error) {
	if d.worktrees == nil {
		return gitx.RemoteTagList{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.RemoteTagList{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.RemoteTags(ctx, s.Cwd)
}

func (d *Desk) CreateTag(sessionID, name, target, message string) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, cwd string) error {
		return d.worktrees.CreateTag(ctx, cwd, name, target, message)
	})
}

func (d *Desk) PushTag(sessionID string, tag gitx.TagRef) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, cwd string) error {
		return d.worktrees.PushTag(ctx, cwd, tag)
	})
}

func (d *Desk) PushTags(sessionID string, tags []gitx.TagRef) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, cwd string) error {
		return d.worktrees.PushTags(ctx, cwd, tags)
	})
}

func (d *Desk) DeleteTag(sessionID string, tag gitx.TagRef, deleteRemote bool) error {
	return d.runGitOp(sessionID, false, func(ctx context.Context, cwd string) error {
		return d.worktrees.DeleteTag(ctx, cwd, tag, deleteRemote)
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

func (d *Desk) ListGitHubIssues(sessionID string) ([]gitx.GitHubIssue, error) {
	if d.worktrees == nil {
		return nil, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.ListIssues(ctx, s.Cwd, 30)
}

func (d *Desk) CurrentPRReview(sessionID string) (gitx.PRContext, error) {
	if d.worktrees == nil {
		return gitx.PRContext{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.PRContext{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.CurrentPRReview(ctx, s.Cwd)
}

func (d *Desk) ListCIRuns(sessionID string) ([]gitx.CIRun, error) {
	if d.worktrees == nil {
		return nil, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.ListCIRuns(ctx, s.Cwd, "", 20)
}

func (d *Desk) FailedCILogs(sessionID string, runID int64) (string, error) {
	if d.worktrees == nil {
		return "", errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.FailedCILogs(ctx, s.Cwd, runID)
}

func (d *Desk) AutoDraftPR(sessionID string) (string, string, error) {
	if d.worktrees == nil {
		return "", "", errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return "", "", fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.AutoDraftPR(ctx, s.Cwd)
}
