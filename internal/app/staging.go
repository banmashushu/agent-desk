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

// HunkStaging is an optional Core capability that stages or unstages a
// single unified diff hunk patch in a session's repository index.
type HunkStaging interface {
	StagePatch(sessionID, patch string) error
	UnstagePatch(sessionID, patch string) error
}

// stager is the Worktrees that can stage.
type stager interface {
	Stage(ctx context.Context, dir string, paths []string) error
	Unstage(ctx context.Context, dir string, paths []string) error
}

// patchStager is the Worktrees that can stage or unstage individual patches.
type patchStager interface {
	StagePatch(ctx context.Context, dir, patch string) error
	UnstagePatch(ctx context.Context, dir, patch string) error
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

// StagePatch applies patch to sessionID's repository index.
func (d *Desk) StagePatch(sessionID, patch string) error {
	return d.onPatchIndex(sessionID, patch, patchStager.StagePatch)
}

// UnstagePatch reverse-applies patch out of sessionID's repository index.
func (d *Desk) UnstagePatch(sessionID, patch string) error {
	return d.onPatchIndex(sessionID, patch, patchStager.UnstagePatch)
}

func (d *Desk) onPatchIndex(sessionID, patch string, op func(patchStager, context.Context, string, string) error) error {
	st, ok := d.worktrees.(patchStager)
	if d.worktrees == nil || !ok {
		return ErrNoGit
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := op(st, ctx, s.Cwd, patch); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

// StageFiles is a no-op for demo sessions.
func (d *Demo) StageFiles(sessionID string, _ []string) error { return d.known(sessionID) }

// UnstageFiles is a no-op for demo sessions.
func (d *Demo) UnstageFiles(sessionID string, _ []string) error { return d.known(sessionID) }

// StagePatch is a no-op for demo sessions.
func (d *Demo) StagePatch(sessionID, _ string) error { return d.known(sessionID) }

// UnstagePatch is a no-op for demo sessions.
func (d *Demo) UnstagePatch(sessionID, _ string) error { return d.known(sessionID) }

var (
	_ Staging     = (*Desk)(nil)
	_ Staging     = (*Demo)(nil)
	_ HunkStaging = (*Desk)(nil)
	_ HunkStaging = (*Demo)(nil)
)
