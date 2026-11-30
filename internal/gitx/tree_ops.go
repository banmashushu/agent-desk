package gitx

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// StashEntry describes one entry in `git stash list`.
type StashEntry struct {
	Ref     string // e.g. "stash@{0}"
	Message string
	RelDate string
}

// ResetMode selects soft, mixed, or hard git reset.
type ResetMode string

const (
	ResetSoft  ResetMode = "soft"
	ResetMixed ResetMode = "mixed"
	ResetHard  ResetMode = "hard"
)

var (
	// ErrBadStashRef is returned when a stash reference is malformed.
	ErrBadStashRef = errors.New("gitx: invalid stash ref")
	stashRefRE     = regexp.MustCompile(`^stash@\{[0-9]{1,4}\}$`)
)

func (g Git) listStashes(ctx context.Context, root string) []StashEntry {
	raw, err := g.run(ctx, root, "stash", "list", "--format=%gd\x1f%gs\x1f%cr")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []StashEntry
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 3)
		if len(parts) < 3 || !stashRefRE.MatchString(parts[0]) {
			continue
		}
		out = append(out, StashEntry{
			Ref:     parts[0],
			Message: parts[1],
			RelDate: parts[2],
		})
	}
	return out
}

// Fetch runs `git fetch --all --prune`.
func (g Git) Fetch(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "fetch", "--all", "--prune")
	return err
}

// Pull runs `git pull --ff-only` on the checked-out branch.
func (g Git) Pull(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "pull", "--ff-only")
	return err
}

// Push pushes the current branch, setting upstream if needed.
func (g Git) Push(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	if _, err := s.run(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		_, err = s.run(ctx, root, "push")
		return err
	}
	branch, _, _, err := s.CurrentBranch(ctx, root)
	if err != nil || !validBranchName(branch) {
		return ErrBadBranchName
	}
	_, err = s.run(ctx, root, "push", "-u", "origin", branch)
	return err
}

// CreateBranchAt creates and checks out a new branch starting at startPoint
// (either a local branch name or a commit SHA).
func (g Git) CreateBranchAt(ctx context.Context, dir, branch, startPoint string) error {
	if !validBranchName(branch) {
		return ErrBadBranchName
	}
	if startPoint != "" && !validBranchName(startPoint) && !revRE.MatchString(startPoint) {
		return fmt.Errorf("gitx: invalid start point %q", startPoint)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	args := []string{"checkout", "-b", branch}
	if startPoint != "" {
		args = append(args, startPoint)
	}
	_, err = s.run(ctx, root, args...)
	return err
}

// ForceDeleteBranch force-deletes a local branch (`git branch -D`).
func (g Git) ForceDeleteBranch(ctx context.Context, dir, branch string) error {
	if !validBranchName(branch) {
		return ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "branch", "-D", "--", branch)
	return err
}

// RebaseBranch rebases the current branch onto target branch.
func (g Git) RebaseBranch(ctx context.Context, dir, onto string) error {
	if !validBranchName(onto) {
		return ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "rebase", onto)
	if err != nil && s.hasInProgress(ctx, root, "REBASE_HEAD") {
		return ErrMergeConflict
	}
	return err
}

// CherryPick applies a single commit onto the current branch.
func (g Git) CherryPick(ctx context.Context, dir, hash string) error {
	if !revRE.MatchString(hash) {
		return fmt.Errorf("gitx: invalid commit hash %q", hash)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "cherry-pick", hash)
	if err != nil && s.hasInProgress(ctx, root, "CHERRY_PICK_HEAD") {
		return ErrMergeConflict
	}
	return err
}

// RevertCommit creates a new commit reverting hash without opening an editor.
func (g Git) RevertCommit(ctx context.Context, dir, hash string) error {
	if !revRE.MatchString(hash) {
		return fmt.Errorf("gitx: invalid commit hash %q", hash)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "revert", "--no-edit", hash)
	if err != nil && s.hasInProgress(ctx, root, "REVERT_HEAD") {
		return ErrMergeConflict
	}
	return err
}

// ResetToCommit resets the current branch to hash using soft, mixed, or hard mode.
func (g Git) ResetToCommit(ctx context.Context, dir, hash string, mode ResetMode) error {
	if !revRE.MatchString(hash) {
		return fmt.Errorf("gitx: invalid commit hash %q", hash)
	}
	flag := ""
	switch mode {
	case ResetSoft:
		flag = "--soft"
	case ResetMixed:
		flag = "--mixed"
	case ResetHard:
		flag = "--hard"
	default:
		return fmt.Errorf("gitx: invalid reset mode %q", mode)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "reset", flag, hash)
	return err
}

// AbortGitOp aborts whichever merge, rebase, cherry-pick, or revert is currently
// in progress in dir's repository.
func (g Git) AbortGitOp(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	switch {
	case s.hasInProgress(ctx, root, "MERGE_HEAD"):
		_, err = s.run(ctx, root, "merge", "--abort")
	case s.hasInProgress(ctx, root, "REBASE_HEAD"):
		_, err = s.run(ctx, root, "rebase", "--abort")
	case s.hasInProgress(ctx, root, "CHERRY_PICK_HEAD"):
		_, err = s.run(ctx, root, "cherry-pick", "--abort")
	case s.hasInProgress(ctx, root, "REVERT_HEAD"):
		_, err = s.run(ctx, root, "revert", "--abort")
	default:
		_, err = s.run(ctx, root, "merge", "--abort")
	}
	return err
}

func (g Git) hasInProgress(ctx context.Context, root, ref string) bool {
	_, err := g.run(ctx, root, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// StashApply applies a stash entry without dropping it.
func (g Git) StashApply(ctx context.Context, dir, ref string) error {
	if !stashRefRE.MatchString(ref) {
		return ErrBadStashRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "stash", "apply", ref)
	return err
}

// StashPop applies and removes a stash entry.
func (g Git) StashPop(ctx context.Context, dir, ref string) error {
	if !stashRefRE.MatchString(ref) {
		return ErrBadStashRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "stash", "pop", ref)
	return err
}

// StashDrop permanently drops a stash entry.
func (g Git) StashDrop(ctx context.Context, dir, ref string) error {
	if !stashRefRE.MatchString(ref) {
		return ErrBadStashRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "stash", "drop", ref)
	return err
}

func (w *Worktrees) Fetch(ctx context.Context, dir string) error { return w.Git.Fetch(ctx, dir) }
func (w *Worktrees) Pull(ctx context.Context, dir string) error  { return w.Git.Pull(ctx, dir) }
func (w *Worktrees) Push(ctx context.Context, dir string) error  { return w.Git.Push(ctx, dir) }
func (w *Worktrees) CreateBranchAt(ctx context.Context, dir, branch, startPoint string) error {
	return w.Git.CreateBranchAt(ctx, dir, branch, startPoint)
}
func (w *Worktrees) ForceDeleteBranch(ctx context.Context, dir, branch string) error {
	return w.Git.ForceDeleteBranch(ctx, dir, branch)
}
func (w *Worktrees) RebaseBranch(ctx context.Context, dir, onto string) error {
	return w.Git.RebaseBranch(ctx, dir, onto)
}
func (w *Worktrees) CherryPick(ctx context.Context, dir, hash string) error {
	return w.Git.CherryPick(ctx, dir, hash)
}
func (w *Worktrees) RevertCommit(ctx context.Context, dir, hash string) error {
	return w.Git.RevertCommit(ctx, dir, hash)
}
func (w *Worktrees) ResetToCommit(ctx context.Context, dir, hash string, mode ResetMode) error {
	return w.Git.ResetToCommit(ctx, dir, hash, mode)
}
func (w *Worktrees) StashApply(ctx context.Context, dir, ref string) error {
	return w.Git.StashApply(ctx, dir, ref)
}
func (w *Worktrees) StashPop(ctx context.Context, dir, ref string) error {
	return w.Git.StashPop(ctx, dir, ref)
}
func (w *Worktrees) StashDrop(ctx context.Context, dir, ref string) error {
	return w.Git.StashDrop(ctx, dir, ref)
}
