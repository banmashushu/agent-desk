package gitx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Worktrees makes worktrees for sessions under Root, a directory only the
// user can read.
type Worktrees struct {
	Git  Git
	Root string
}

// Worktree is a session's own checkout.
type Worktree struct {
	// Repo is the top of the checkout it was cut from.
	Repo string
	// Path is the worktree; Cwd is the session's folder in it, matching
	// where in the repository the session was asked to work.
	Path, Cwd string
	Branch    string
	// Base is the commit it was cut from: what the session's changes are
	// measured against.
	Base string
	// SourceDirty is set when the checkout it was cut from had changes of
	// its own, which the worktree does not have.
	SourceDirty bool
	// CarriedDirty is set when the source checkout's uncommitted changes were
	// snapshotted into Base so the child starts with them while diffs and
	// merges stay strictly incremental.
	CarriedDirty bool
}

// Create cuts a worktree, on a new branch named after title, from the
// commit dir's checkout is on. It returns ErrNotRepo when dir is in no
// repository, and ErrNoCommits when the repository has no commit to cut
// from.
func (w Worktrees) Create(ctx context.Context, dir, title string) (Worktree, error) {
	root, err := w.Git.Root(ctx, dir)
	if err != nil {
		return Worktree{}, err
	}
	head, err := w.Git.Head(ctx, dir)
	if err != nil {
		return Worktree{}, err
	}
	dirty, err := w.Git.Dirty(ctx, dir)
	if err != nil {
		return Worktree{}, err
	}
	if err := os.MkdirAll(w.Root, 0o700); err != nil {
		return Worktree{}, fmt.Errorf("gitx: worktree folder: %w", err)
	}
	if err := os.Chmod(w.Root, 0o700); err != nil {
		return Worktree{}, fmt.Errorf("gitx: worktree folder: %w", err)
	}
	tag := randomTag()
	path := filepath.Join(w.Root, filepath.Base(root)+"-"+tag)
	branch := BranchName(title, tag)
	if err := w.Git.AddWorktree(ctx, root, path, branch, head); err != nil {
		return Worktree{}, err
	}
	return Worktree{Repo: root, Path: path, Cwd: filepath.Join(path, within(root, dir)), Branch: branch, Base: head, SourceDirty: dirty}, nil
}

// CarryDirty snapshots uncommitted tracked and untracked changes from fromDir
// into wt as a base commit, advancing wt.Base so the child sees the parent's
// working state immediately while its own diff and subsequent Merge stay
// strictly incremental against that snapshot.
func (w Worktrees) CarryDirty(ctx context.Context, wt Worktree, fromDir string) (Worktree, error) {
	if wt.Path == "" || wt.Base == "" || fromDir == "" {
		return wt, nil
	}
	patch, err := w.Git.Patch(ctx, fromDir, wt.Base)
	if err != nil || len(patch) == 0 {
		return wt, err
	}
	if err := w.Git.apply(ctx, wt.Path, patch); err != nil {
		return wt, err
	}
	s, err := w.Git.sealed(ctx, wt.Path)
	if err != nil {
		return wt, err
	}
	if _, err := s.run(ctx, wt.Path, "add", "-A"); err != nil {
		return wt, err
	}
	if _, err := s.run(ctx, wt.Path,
		"-c", "user.name=agent-desk",
		"-c", "user.email=agent-desk@local",
		"commit", "--no-verify", "-m", "agent-desk: snapshot uncommitted parent changes",
	); err != nil {
		return wt, err
	}
	head, err := w.Git.Head(ctx, wt.Path)
	if err != nil {
		return wt, err
	}
	wt.Base = head
	wt.CarriedDirty = true
	wt.SourceDirty = false
	return wt, nil
}

// Remove takes back a worktree nothing was done in, as when the session it
// was cut for could not start: git refuses to remove one with changes, or
// to delete a branch with commits of its own, and nothing here forces it.
func (w Worktrees) Remove(ctx context.Context, wt Worktree) error {
	if wt.Repo == "" || wt.Path == "" {
		return fmt.Errorf("gitx: no worktree to remove")
	}
	if err := w.Git.RemoveWorktree(ctx, wt.Repo, wt.Path); err != nil {
		return err
	}
	if wt.CarriedDirty {
		return w.Git.ForceDeleteBranch(ctx, wt.Repo, wt.Branch)
	}
	return w.Git.DeleteBranch(ctx, wt.Repo, wt.Branch)
}

// within is dir's place inside the repository root, "." at the top.
func within(root, dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "."
	}
	return rel
}

func randomTag() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b[:])
}
