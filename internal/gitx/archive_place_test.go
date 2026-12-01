package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A session switched its worktree to another branch and committed there:
// archived, cleaned and made again, the worktree is back on that branch.
func TestAnArchivedWorktreeComesBackOnTheBranchItWasOn(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "moved")
	gitIn(t, wt.Path, "switch", "-q", "-c", "feature")
	write(t, filepath.Join(wt.Path, "f.txt"), "feature work\n")
	gitIn(t, wt.Path, "add", "f.txt")
	gitIn(t, wt.Path, "commit", "-q", "-m", "feature work")
	head, err := g.Head(ctxT(t), wt.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.MarkArchived(ctxT(t), wt, "s-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Discard(ctxT(t), onBranch(wt, "feature"), true); err != nil {
		t.Fatal(err)
	}
	place, ok, err := w.ArchivedPlace(ctxT(t), repo, "s-1")
	if err != nil || !ok || place.Branch != "feature" || place.Head != head {
		t.Fatalf("place = %+v, %v, %v (head %s)", place, ok, err, head)
	}
	if err := w.Restore(ctxT(t), Worktree{Repo: repo, Path: wt.Path, Branch: place.Branch, Base: wt.Base}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(wt.Path, "f.txt")); err != nil || string(data) != "feature work\n" {
		t.Fatalf("the feature work is not back: %q, %v", data, err)
	}
	if out, _ := g.run(ctxT(t), wt.Path, "symbolic-ref", "--short", "HEAD"); strings.TrimSpace(out) != "feature" {
		t.Fatalf("restored on %q", out)
	}
	if err := w.ForgetArchived(ctxT(t), repo, "s-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.ArchivedPlace(ctxT(t), repo, "s-1"); ok || err != nil {
		t.Fatalf("still kept: %v, %v", ok, err)
	}
	if out, _ := g.run(ctxT(t), repo, "rev-parse", "--verify", "-q", "refs/heads/feature"); strings.TrimSpace(out) != head {
		t.Fatal("forgetting the place touched the branch")
	}
}

// A worktree on no branch keeps its commit, which comes back.
func TestAnArchivedDetachedWorktreeKeepsItsCommit(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "detached")
	write(t, filepath.Join(wt.Path, "d.txt"), "d\n")
	gitIn(t, wt.Path, "add", "d.txt")
	gitIn(t, wt.Path, "commit", "-q", "-m", "d")
	gitIn(t, wt.Path, "switch", "-q", "--detach")
	head, _ := g.Head(ctxT(t), wt.Path)
	if err := w.MarkArchived(ctxT(t), wt, "s-2"); err != nil {
		t.Fatal(err)
	}
	// Marked again, as after a change, it keeps only the latest place.
	if err := w.MarkArchived(ctxT(t), wt, "s-2"); err != nil {
		t.Fatal(err)
	}
	place, ok, err := w.ArchivedPlace(ctxT(t), repo, "s-2")
	if err != nil || !ok || place.Branch != "" || place.Head != head {
		t.Fatalf("place = %+v, %v, %v", place, ok, err)
	}
	out, _ := g.run(ctxT(t), repo, "for-each-ref", "--format=%(refname)", archivedRefs)
	if n := len(strings.Fields(out)); n != 1 {
		t.Fatalf("refs kept: %q", out)
	}
}

func TestArchivedPlacesRefuseBadKeys(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "keys")
	for _, key := range []string{"", "../x", "a/b", "-x", "a..b"} {
		if err := w.MarkArchived(ctxT(t), wt, key); err == nil {
			t.Fatalf("key %q was taken", key)
		}
		if _, _, err := w.ArchivedPlace(ctxT(t), repo, key); err == nil {
			t.Fatalf("key %q was read", key)
		}
	}
}

func onBranch(wt Worktree, branch string) Worktree {
	wt.Branch = branch
	return wt
}
