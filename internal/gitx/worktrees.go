package gitx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
	unlock := lockRepo(dir)
	defer unlock()
	return w.createUnlocked(ctx, dir, title)
}

func (w Worktrees) createUnlocked(ctx context.Context, dir, title string) (Worktree, error) {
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
	copyWorktreeIncludes(root, path)
	return Worktree{Repo: root, Path: path, Cwd: filepath.Join(path, within(root, dir)), Branch: branch, Base: head, SourceDirty: dirty}, nil
}

// snapshotSubject and snapshotEmail mark a commit that holds a parent
// checkout's uncommitted changes. Such a commit is private working state: it
// is a child branch's base, never something to publish; see publishable.
const (
	snapshotSubject = "agent-desk: snapshot uncommitted parent changes"
	snapshotEmail   = "agent-desk@local"
)

// CreateAt cuts a worktree, as Create does, from commit, a commit of dir's
// repository such as one ReviewSnapshot made, instead of what dir's
// checkout is on. CarriedDirty is set when commit is not dir's HEAD.
func (w Worktrees) CreateAt(ctx context.Context, dir, title, commit string) (Worktree, error) {
	if !revRE.MatchString(commit) || commit == "HEAD" {
		return Worktree{}, fmt.Errorf("gitx: bad commit %q", commit)
	}
	unlock := lockRepo(dir)
	defer unlock()
	if _, err := w.Git.run(ctx, dir, "rev-parse", "--verify", "-q", commit+"^{commit}"); err != nil {
		return Worktree{}, fmt.Errorf("gitx: no commit %q: %w", commit, err)
	}
	wt, err := w.createUnlocked(ctx, dir, title)
	if err != nil {
		return Worktree{}, err
	}
	if commit == wt.Base {
		return wt, nil
	}
	s, err := w.Git.sealed(ctx, wt.Path)
	if err == nil {
		_, err = s.run(ctx, wt.Path, "reset", "--hard", "-q", commit)
	}
	if err != nil {
		return Worktree{}, errors.Join(err, w.Git.resetClean(ctx, wt.Path, wt.Base), w.removeUnlocked(ctx, wt))
	}
	wt.Base, wt.CarriedDirty, wt.SourceDirty = commit, true, false
	return wt, nil
}

// CarryDirty snapshots fromDir's working state, tracked edits, deletions,
// untracked files and files staged though ignored, into a commit on top of
// wt.Base, and moves wt onto it, so the child starts with the parent's
// working state while its own diff and later Merge stay strictly incremental
// against that snapshot. The snapshot is built in a temporary index and
// written with commit-tree, so neither its size nor commit signing nor hooks
// can leave it half made. On any error wt's checkout is put back on its
// original base, clean, and the error is returned: the caller must not start
// the child on a working state that is not the parent's.
func (w Worktrees) CarryDirty(ctx context.Context, wt Worktree, fromDir string) (Worktree, error) {
	if wt.Path == "" || wt.Base == "" || fromDir == "" {
		return wt, nil
	}
	unlock := lockRepos(wt.Repo, wt.Path, fromDir)
	defer unlock()
	commit, err := w.Git.snapshotCommit(ctx, fromDir, wt.Base)
	if err != nil || commit == "" {
		return wt, err
	}
	s, err := w.Git.sealed(ctx, wt.Path)
	if err != nil {
		return wt, err
	}
	if _, err := s.run(ctx, wt.Path, "reset", "--hard", "-q", commit); err != nil {
		return wt, errors.Join(err, w.Git.resetClean(ctx, wt.Path, wt.Base))
	}
	wt.Base = commit
	wt.CarriedDirty = true
	wt.SourceDirty = false
	return wt, nil
}

// snapshotCommit writes dir's working state as a commit whose parent is
// base, without touching dir's index, HEAD or files. It returns "" when the
// working state's tree is base's own.
func (g Git) snapshotCommit(ctx context.Context, dir, base string) (string, error) {
	if !revRE.MatchString(base) {
		return "", fmt.Errorf("gitx: bad base %q", base)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return "", err
	}
	tmpIdx, cleanup, err := tempIndexPath()
	if err != nil {
		return "", err
	}
	defer cleanup()
	// Starting from a copy of the real index keeps what git tracks though
	// ignored, as `git add -f` leaves it, and its stat data spares hashing
	// every file again; add -A then records the working tree over it.
	if err := s.copyIndex(ctx, root, tmpIdx); err != nil {
		return "", err
	}
	idx := s.withEnv(
		"GIT_INDEX_FILE="+tmpIdx,
		"GIT_AUTHOR_NAME=agent-desk", "GIT_AUTHOR_EMAIL="+snapshotEmail,
		"GIT_COMMITTER_NAME=agent-desk", "GIT_COMMITTER_EMAIL="+snapshotEmail,
	)
	if _, err := idx.run(ctx, root, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := idx.run(ctx, root, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	baseTree, err := s.run(ctx, root, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(baseTree) == tree {
		return "", nil
	}
	commit, err := idx.run(ctx, root, "commit-tree", "--no-gpg-sign", tree, "-p", base, "-m", snapshotSubject)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(commit), nil
}

// copyIndex copies root's index to path; an absent index leaves path absent,
// which git reads as an empty index.
func (g Git) copyIndex(ctx context.Context, root, path string) error {
	out, err := g.run(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(strings.TrimSpace(out))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("gitx: read the index: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("gitx: copy the index: %w", err)
	}
	return nil
}

// resetClean puts the checkout at dir back on commit, with nothing else in
// it: only for a worktree agent-desk just cut, which holds nothing of the
// user's.
func (g Git) resetClean(ctx context.Context, dir, commit string) error {
	s, err := g.sealed(ctx, dir)
	if err != nil {
		return err
	}
	if _, err := s.run(ctx, dir, "reset", "--hard", "-q", commit); err != nil {
		return err
	}
	_, err = s.run(ctx, dir, "clean", "-fdxq")
	return err
}

// Remove takes back a worktree nothing was done in, as when the session it
// was cut for could not start: git refuses to remove one with changes, or
// to delete a branch with commits of its own, and nothing here forces it.
// Changes reads the uncommitted changes in dir relative to base (or HEAD when empty).
func (w Worktrees) Changes(ctx context.Context, dir, base string) (Changes, error) {
	return w.Git.Changes(ctx, dir, base)
}

func (w Worktrees) Remove(ctx context.Context, wt Worktree) error {
	if wt.Repo == "" || wt.Path == "" {
		return fmt.Errorf("gitx: no worktree to remove")
	}
	unlock := lockRepos(wt.Repo, wt.Path)
	defer unlock()
	return w.removeUnlocked(ctx, wt)
}

func (w Worktrees) removeUnlocked(ctx context.Context, wt Worktree) error {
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

// ForceRemove removes an Agent Desk-managed worktree under Root even when it
// contains modified or untracked files, along with its branch when safe.
func (w Worktrees) ForceRemove(ctx context.Context, wt Worktree) error {
	if wt.Repo == "" || wt.Path == "" {
		return fmt.Errorf("gitx: no worktree to remove")
	}
	if !samePath(filepath.Dir(wt.Path), w.Root) {
		return fmt.Errorf("gitx: %q is not a worktree agent-desk made", wt.Path)
	}
	unlock := lockRepos(wt.Repo, wt.Path)
	defer unlock()
	if err := w.Git.ForceRemoveWorktree(ctx, wt.Repo, wt.Path); err != nil {
		return err
	}
	if wt.Branch == "" {
		return nil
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
