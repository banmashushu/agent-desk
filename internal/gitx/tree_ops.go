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
	Ref     string // e.g. "stash@{0}"; for display only, it renumbers as stashes come and go
	SHA     string // the stash commit's object ID, which names this entry for good
	Message string
	RelDate string
}

// ID names the entry for StashApply, StashPop and StashDrop: its commit SHA,
// which, unlike Ref, still names the same entry after other stashes are
// pushed or dropped.
func (e StashEntry) ID() string { return e.SHA }

// ResetMode selects soft, mixed, or hard git reset.
type ResetMode string

const (
	ResetSoft  ResetMode = "soft"
	ResetMixed ResetMode = "mixed"
	ResetHard  ResetMode = "hard"
)

var (
	// ErrBadStashRef is returned when a stash ID is not a full commit SHA.
	ErrBadStashRef = errors.New("gitx: invalid stash ref")
	// ErrStashGone is returned when the stash named by an ID is no longer in
	// the stash list (dropped or popped elsewhere since it was listed).
	ErrStashGone = errors.New("gitx: that stash is no longer in the stash list; refresh and try again")
	// ErrStashMoved is returned when the stash list kept changing, or was
	// changed by another git client, while a stash was being dropped.
	ErrStashMoved = errors.New("gitx: the stash list changed while dropping; refresh and try again")
	// ErrStashAppliedNotDropped is returned when a pop applied the stash
	// but could not then drop it: the changes are in the working tree and
	// the stash is still listed, so it must be dropped, not popped again.
	ErrStashAppliedNotDropped = errors.New("gitx: the stash was applied but is still in the stash list; drop it rather than pop it again")
	stashRefRE                = regexp.MustCompile(`^stash@\{[0-9]{1,4}\}$`)
	shaRE                     = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func (g Git) listStashes(ctx context.Context, root string) []StashEntry {
	raw, err := g.run(ctx, root, "stash", "list", "--format=%gd\x1f%H\x1f%gs\x1f%cr")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []StashEntry
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 4)
		if len(parts) < 4 || !stashRefRE.MatchString(parts[0]) || !shaRE.MatchString(parts[1]) {
			continue
		}
		out = append(out, StashEntry{
			Ref:     parts[0],
			SHA:     parts[1],
			Message: parts[2],
			RelDate: parts[3],
		})
	}
	return out
}

// resolveStash finds where the stash whose commit is sha now sits in the
// stash list, and returns its current stash@{N} ref. It returns ErrStashGone
// when the stash has been dropped or popped since it was listed.
func (g Git) resolveStash(ctx context.Context, root, sha string) (string, error) {
	raw, err := g.run(ctx, root, "stash", "list", "--format=%gd\x1f%H")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		ref, h, ok := strings.Cut(line, "\x1f")
		if ok && h == sha && stashRefRE.MatchString(ref) {
			return ref, nil
		}
	}
	return "", ErrStashGone
}

// stashOp checks id, opens dir's repository, and checks id is still in the
// stash list before running verb ("apply", "pop" or "drop") on it. Apply
// names the stash by its SHA, so it cannot pick up another entry; drop
// (and pop's drop) goes through dropStash, which removes that entry only.
func (g Git) stashOp(ctx context.Context, dir, id, verb string) error {
	if !shaRE.MatchString(id) {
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
	if _, err := s.resolveStash(ctx, root, id); err != nil {
		return err
	}
	if verb == "apply" || verb == "pop" {
		// On a conflict git keeps the stash, and so does pop here.
		if _, err := s.run(ctx, root, "stash", "apply", id); err != nil {
			return err
		}
	}
	switch verb {
	case "drop":
		return s.dropStash(ctx, root, id)
	case "pop":
		if err := s.dropStash(ctx, root, id); err != nil {
			return fmt.Errorf("%w: %w", ErrStashAppliedNotDropped, err)
		}
	}
	return nil
}

// Fetch updates every configured remote's remote-tracking branches and
// prunes the ones gone from the remote, and nothing else: no tag is
// fetched, followed or pruned, whatever fetch.pruneTags,
// remote.<name>.pruneTags, remote.<name>.tagOpt or a tag refspec in
// remote.<name>.fetch say. A local tag not yet pushed therefore survives
// a background fetch, and a tag deleted locally but still on the remote
// is not brought back by one; remote tags are listed with RemoteTags and
// fetched one at a time with FetchTag. Remotes marked skipFetchAll are
// left out, as `git fetch --all` leaves them.
func (g Git) Fetch(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	remotes, err := s.remotes(ctx, root)
	if err != nil {
		return err
	}
	var errs []error
	for _, remote := range remotes {
		if skip, _ := s.run(ctx, root, "config", "--type=bool", "--get", "remote."+remote+".skipFetchAll"); strings.TrimSpace(skip) == "true" {
			continue
		}
		specs := s.trackingRefspecs(ctx, root, remote)
		if len(specs) == 0 {
			continue
		}
		args := append([]string{"fetch", "--no-tags", "--prune", "--no-prune-tags", "--", remote}, specs...)
		if _, err := s.run(ctx, root, args...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// trackingRefspecs is remote's configured fetch refspecs that update
// remote-tracking refs (refs/remotes/...), with its negative refspecs: the
// ones a fetch that leaves tags alone may follow and prune.
func (g Git) trackingRefspecs(ctx context.Context, root, remote string) []string {
	out, err := g.run(ctx, root, "config", "--get-all", "remote."+remote+".fetch")
	if err != nil {
		return nil
	}
	var specs, negative []string
	for _, line := range strings.Split(out, "\n") {
		spec := strings.TrimSpace(line)
		if strings.HasPrefix(spec, "^") {
			negative = append(negative, spec)
			continue
		}
		_, dst, ok := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if ok && strings.HasPrefix(dst, "refs/remotes/") {
			specs = append(specs, spec)
		}
	}
	if len(specs) == 0 {
		return nil
	}
	return append(specs, negative...)
}

// Push pushes the current branch where a plain `git push` would, setting
// its upstream on origin when it has neither upstream nor a push
// destination of its own. A private snapshot the branch was started on
// never goes; see pushPublishable. PushPreview shows the same plan, and
// PushConfirmed sends a previewed plan only while it is still the plan.
func (g Git) Push(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	// The branch and its commit are read once, when planning: what is
	// checked and sent is this commit, whatever is committed while the
	// push runs.
	plan, err := s.planBranchPush(ctx, root)
	if err != nil {
		return err
	}
	return s.sendPush(ctx, plan)
}

// Pull brings the upstream's new commits into the checked-out branch as a
// fast-forward. A branch started on a private snapshot is compared with
// its upstream as it was published, so pulling right after publishing it
// finds nothing new rather than two histories.
func (g Git) Pull(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	if branch, _, _, err := s.CurrentBranch(ctx, root); err == nil && validBranchName(branch) {
		if done, err := s.pullPublished(ctx, root, branch); done || err != nil {
			return err
		}
	}
	_, err = s.run(ctx, root, "pull", "--ff-only")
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

// StashApply applies the stash whose commit is id (StashEntry.ID) without
// dropping it, refusing with ErrStashGone if it is no longer listed.
func (g Git) StashApply(ctx context.Context, dir, id string) error {
	return g.stashOp(ctx, dir, id, "apply")
}

// StashPop applies and removes the stash whose commit is id (StashEntry.ID),
// refusing with ErrStashGone if it is no longer listed.
func (g Git) StashPop(ctx context.Context, dir, id string) error {
	return g.stashOp(ctx, dir, id, "pop")
}

// StashDrop permanently drops the stash whose commit is id (StashEntry.ID),
// refusing with ErrStashGone if it is no longer listed, so a stash pushed
// since the list was read is never dropped in its place.
func (g Git) StashDrop(ctx context.Context, dir, id string) error {
	return g.stashOp(ctx, dir, id, "drop")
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
