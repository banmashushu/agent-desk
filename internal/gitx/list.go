package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Entry is a worktree found under Root.
type Entry struct {
	Worktree
	// Dirty is set when it has changes, untracked files too.
	Dirty bool
	// Stray is set when its checkout has commits no branch, tag or remote
	// has, as a detached HEAD can: removing it would lose them.
	Stray bool
	// Modified is when its folder last changed, as when it was made.
	Modified time.Time
}

// List returns the worktrees under Root that git can read. Anything else
// there, a folder git does not know or a link, is left out and alone.
func (w Worktrees) List(ctx context.Context) ([]Entry, error) {
	entries, err := os.ReadDir(w.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitx: read %s: %w", w.Root, err)
	}
	var out []Entry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		entry, err := w.inspect(ctx, filepath.Join(w.Root, e.Name()))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// inspect reads the worktree at path: its repository, branch and changes.
func (w Worktrees) inspect(ctx context.Context, path string) (Entry, error) {
	top, err := w.Git.Root(ctx, path)
	if err != nil {
		return Entry{}, err
	}
	if !samePath(top, path) {
		return Entry{}, fmt.Errorf("gitx: %s is not a worktree of its own", path)
	}
	common, err := w.Git.run(ctx, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return Entry{}, err
	}
	branch, err := w.Git.run(ctx, path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil && !quietNo(err) {
		return Entry{}, err
	}
	dirty, err := w.Git.Dirty(ctx, path)
	if err != nil {
		return Entry{}, err
	}
	stray, err := w.Git.run(ctx, path, "rev-list", "--max-count=1", "HEAD", "--not", "--branches", "--tags", "--remotes")
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return Entry{}, err
	}
	wt := Worktree{Repo: filepath.Dir(strings.TrimSpace(common)), Path: path, Cwd: path, Branch: strings.TrimSpace(branch)}
	return Entry{Worktree: wt, Dirty: dirty, Stray: strings.TrimSpace(stray) != "", Modified: info.ModTime()}, nil
}

// Discard removes a worktree under Root that has no changes. Its branch
// goes too, unless keepBranch is set, when the repository's checkout has
// its commits; otherwise it stays, and kept says so. Git refuses to remove
// a worktree with changes, and nothing here forces it.
func (w Worktrees) Discard(ctx context.Context, wt Worktree, keepBranch bool) (kept bool, err error) {
	if wt.Repo == "" || !samePath(filepath.Dir(wt.Path), w.Root) {
		return false, fmt.Errorf("gitx: %q is not a worktree agent-desk made", wt.Path)
	}
	unlock := lockRepos(wt.Repo, wt.Path)
	defer unlock()
	if err := w.Git.RemoveWorktree(ctx, wt.Repo, wt.Path); err != nil {
		return false, err
	}
	if wt.Branch == "" {
		return false, nil
	}
	if keepBranch {
		return true, nil
	}
	if err := w.Git.DeleteBranch(ctx, wt.Repo, wt.Branch); err != nil {
		return true, nil // its commits are on no other branch: it stays
	}
	return false, nil
}

// samePath reports whether a and b name the same place, links followed.
func samePath(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ia, err1 := os.Stat(ca); err1 == nil {
		if ib, err2 := os.Stat(cb); err2 == nil && os.SameFile(ia, ib) {
			return true
		}
	}
	return false
}
