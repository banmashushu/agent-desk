package gitx

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// archivedRefs is where the repository keeps where an archived session's
// worktree stood: refs/agent-desk/archived/<key>/on/<branch>, or
// .../<key>/detached on no branch, each at the worktree's commit. The ref
// keeps that commit, so a worktree cleaned meanwhile can be made again
// where it was, even on a branch other than the one it was cut on.
const archivedRefs = "refs/agent-desk/archived/"

var archiveKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,100}$`)

// Place is where a worktree stands: its branch, "" on none, and its commit.
type Place struct {
	Branch, Head string
}

// MarkArchived keeps, under key, where the worktree wt stands now, in
// place of anything kept under key before.
func (w Worktrees) MarkArchived(ctx context.Context, wt Worktree, key string) error {
	if !archiveKeyRE.MatchString(key) || wt.Repo == "" || !filepath.IsAbs(wt.Path) {
		return fmt.Errorf("gitx: cannot keep the place of %q as %q", wt.Path, key)
	}
	unlock := lockRepos(wt.Repo, wt.Path)
	defer unlock()
	head, err := w.Git.Head(ctx, wt.Path)
	if err != nil {
		return err
	}
	ref := archivedRefs + key + "/detached"
	out, err := w.Git.run(ctx, wt.Path, "symbolic-ref", "--quiet", "HEAD")
	switch {
	case err == nil:
		branch, ok := strings.CutPrefix(strings.TrimSpace(out), "refs/heads/")
		if !ok || !validBranch(branch) {
			return fmt.Errorf("gitx: %s is on %q", wt.Path, out)
		}
		ref = archivedRefs + key + "/on/" + branch
	case !quietNo(err):
		return err
	}
	if err := w.forgetArchivedUnlocked(ctx, wt.Repo, key); err != nil {
		return err
	}
	_, err = w.Git.run(ctx, wt.Repo, "update-ref", ref, head)
	return err
}

// ArchivedPlace is where the worktree kept under key stood; false when
// nothing is kept under key.
func (w Worktrees) ArchivedPlace(ctx context.Context, repo, key string) (Place, bool, error) {
	refs, err := w.archivedRefsOf(ctx, repo, key)
	if err != nil || len(refs) == 0 {
		return Place{}, false, err
	}
	name, head, _ := strings.Cut(refs[0], " ")
	rest := strings.TrimPrefix(name, archivedRefs+key+"/")
	if branch, ok := strings.CutPrefix(rest, "on/"); ok {
		return Place{Branch: branch, Head: head}, true, nil
	}
	return Place{Head: head}, true, nil
}

// ForgetArchived drops what is kept under key; branches are not touched.
func (w Worktrees) ForgetArchived(ctx context.Context, repo, key string) error {
	if !archiveKeyRE.MatchString(key) || repo == "" {
		return fmt.Errorf("gitx: no place is kept as %q", key)
	}
	unlock := lockRepo(repo)
	defer unlock()
	return w.forgetArchivedUnlocked(ctx, repo, key)
}

func (w Worktrees) forgetArchivedUnlocked(ctx context.Context, repo, key string) error {
	refs, err := w.archivedRefsOf(ctx, repo, key)
	if err != nil {
		return err
	}
	for _, line := range refs {
		name, _, _ := strings.Cut(line, " ")
		if _, err := w.Git.run(ctx, repo, "update-ref", "-d", "--no-deref", name); err != nil {
			return err
		}
	}
	return nil
}

// archivedRefsOf lists the refs kept under key, as "name commit" lines.
func (w Worktrees) archivedRefsOf(ctx context.Context, repo, key string) ([]string, error) {
	if !archiveKeyRE.MatchString(key) || repo == "" {
		return nil, fmt.Errorf("gitx: no place is kept as %q", key)
	}
	out, err := w.Git.run(ctx, repo, "for-each-ref", "--format=%(refname) %(objectname)", archivedRefs+key+"/")
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			refs = append(refs, line)
		}
	}
	return refs, nil
}
