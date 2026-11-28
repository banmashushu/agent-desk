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
