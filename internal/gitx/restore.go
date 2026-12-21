package gitx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Restore makes a removed worktree under Root again, at its old path, on
// its branch; ErrBranchGone when the branch is no longer there, as its
// commits would not be. A worktree on no branch comes back at its base
// commit.
func (w Worktrees) Restore(ctx context.Context, wt Worktree) error {
	if wt.Repo == "" || !filepath.IsAbs(wt.Path) || !samePath(filepath.Dir(wt.Path), w.Root) {
		return fmt.Errorf("gitx: %q is not a worktree agent-desk made", wt.Path)
	}
	unlock := lockRepo(wt.Repo)
	defer unlock()
	if _, err := os.Lstat(wt.Path); err == nil {
		return fmt.Errorf("gitx: %s is already there", wt.Path)
	}
	if wt.Branch != "" && !w.Git.hasBranch(ctx, wt.Repo, wt.Branch) {
		return fmt.Errorf("%w: %s", ErrBranchGone, wt.Branch)
	}
	if err := os.MkdirAll(w.Root, 0o700); err != nil {
		return fmt.Errorf("gitx: worktree folder: %w", err)
	}
	if err := os.Chmod(w.Root, 0o700); err != nil {
		return fmt.Errorf("gitx: worktree folder: %w", err)
	}
	// git may still list the worktree, as when its folder was deleted by
	// hand. Forgetting it there deletes nothing, as its folder is gone, and
	// touches no other worktree; when git does not list it, this fails,
	// which does not matter.
	_, _ = w.Git.run(ctx, wt.Repo, "worktree", "remove", "--force", wt.Path)
	if wt.Branch == "" {
		return w.Git.addDetached(ctx, wt.Repo, wt.Path, wt.Base)
	}
	return w.Git.CheckoutWorktree(ctx, wt.Repo, wt.Path, wt.Branch)
}

// CheckoutWorktree checks an existing branch out at path.
func (g Git) CheckoutWorktree(ctx context.Context, repoDir, path, branch string) error {
	if !validBranch(branch) || !filepath.IsAbs(path) {
		return fmt.Errorf("gitx: bad worktree %q on %q", path, branch)
	}
	s, err := g.sealed(ctx, repoDir)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, repoDir, "worktree", "add", "-q", path, branch)
	return err
}

func (g Git) addDetached(ctx context.Context, repoDir, path, base string) error {
	if !revRE.MatchString(base) || !filepath.IsAbs(path) {
		return fmt.Errorf("gitx: bad worktree %q at %q", path, base)
	}
	s, err := g.sealed(ctx, repoDir)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, repoDir, "worktree", "add", "-q", "--detach", path, base)
	return err
}

func (g Git) hasBranch(ctx context.Context, repoDir, branch string) bool {
	if !validBranch(branch) {
		return false
	}
	_, err := g.run(ctx, repoDir, "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	return err == nil
}

func validBranch(branch string) bool {
	return branchRE.MatchString(branch) && !strings.Contains(branch, "..")
}
