package app

import (
	"context"
	"errors"
	"fmt"
)

// Staging is a Core that stages changes apart from the rest, as git's
// index does: what is staged is what a commit takes.
type Staging interface {
	// StageFiles puts paths' changes in sessionID's repository's index;
	// UnstageFiles takes them out, keeping them in the working tree. Paths
	// are from the top of the repository.
	StageFiles(sessionID string, paths []string) error
	UnstageFiles(sessionID string, paths []string) error
}

// stager is the Worktrees that can stage.
type stager interface {
	Stage(ctx context.Context, dir string, paths []string) error
	Unstage(ctx context.Context, dir string, paths []string) error
}

// ErrNoGit is returned for git work when git is not available.
var ErrNoGit = errors.New("app: git is not available")

// StageFiles stages paths in sessionID's repository.
func (d *Desk) StageFiles(sessionID string, paths []string) error {
	return d.onIndex(sessionID, paths, stager.Stage)
}

// UnstageFiles unstages paths in sessionID's repository.
func (d *Desk) UnstageFiles(sessionID string, paths []string) error {
	return d.onIndex(sessionID, paths, stager.Unstage)
}

func (d *Desk) onIndex(sessionID string, paths []string, op func(stager, context.Context, string, []string) error) error {
	st, ok := d.worktrees.(stager)
	if d.worktrees == nil || !ok {
		return ErrNoGit
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := op(st, ctx, s.Cwd, paths); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

// StageFiles is a no-op for demo sessions.
func (d *Demo) StageFiles(sessionID string, _ []string) error { return d.known(sessionID) }

// UnstageFiles is a no-op for demo sessions.
func (d *Demo) UnstageFiles(sessionID string, _ []string) error { return d.known(sessionID) }

var (
	_ Staging = (*Desk)(nil)
	_ Staging = (*Demo)(nil)
)
