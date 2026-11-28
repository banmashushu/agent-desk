package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestListFindsTheWorktreesUnderRoot(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	w := Worktrees{Git: g, Root: root}
	if got, err := w.List(ctxT(t)); err != nil || len(got) != 0 {
		t.Fatalf("before any = %v, %v", got, err)
	}
	clean, err := w.Create(ctxT(t), repo, "clean one")
	if err != nil {
		t.Fatal(err)
	}
	dirty, err := w.Create(ctxT(t), repo, "dirty one")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dirty.Path, "new.txt"), "work\n")
	os.Mkdir(filepath.Join(root, "not-a-worktree"), 0o700)
	os.WriteFile(filepath.Join(root, "stray-file"), nil, 0o600)
	os.Symlink(repo, filepath.Join(root, "a-link"))

	got, err := w.List(ctxT(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("listed %+v", got)
	}
	byPath := map[string]Entry{}
	for _, e := range got {
		byPath[e.Path] = e
	}
	c, d := byPath[clean.Path], byPath[dirty.Path]
	if c.Branch != clean.Branch || c.Dirty || real(t, c.Repo) != real(t, repo) {
		t.Fatalf("clean = %+v", c)
	}
	if d.Branch != dirty.Branch || !d.Dirty {
		t.Fatalf("dirty = %+v", d)
	}
}

func TestDiscardKeepsBranchesWithWorkOfTheirOwn(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	idle, _ := w.Create(ctxT(t), repo, "idle")
	worked, _ := w.Create(ctxT(t), repo, "worked")
	write(t, filepath.Join(worked.Path, "c.txt"), "new\n")
	gitIn(t, worked.Path, "add", "c.txt")
	gitIn(t, worked.Path, "commit", "-q", "-m", "work")

	kept, err := w.Discard(ctxT(t), idle, false)
	if err != nil || kept {
		t.Fatalf("idle: kept %v, %v", kept, err)
	}
	kept, err = w.Discard(ctxT(t), worked, false)
	if err != nil || !kept {
		t.Fatalf("worked: kept %v, %v", kept, err)
	}
	for _, p := range []string{idle.Path, worked.Path} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still there: %v", p, err)
		}
	}
	if !branchExists(t, g, repo, worked.Branch) || branchExists(t, g, repo, idle.Branch) {
		t.Fatal("the branch with a commit of its own must stay, the idle one go")
	}
}

func TestDiscardRefusesWhatItMustNotTouch(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "busy")
	write(t, filepath.Join(wt.Path, "a.txt"), "changed\n")
	if _, err := w.Discard(ctxT(t), wt, false); err == nil {
		t.Fatal("removed a worktree with changes")
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "a.txt")); err != nil {
		t.Fatal("the changed file went away")
	}
	outside := wt
	outside.Path = repo
	if _, err := w.Discard(ctxT(t), outside, false); err == nil {
		t.Fatal("removed a checkout outside the worktree root")
	}
}

func branchExists(t *testing.T, g Git, repo, branch string) bool {
	t.Helper()
	_, err := g.run(ctxT(t), repo, "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	return err == nil
}

func TestCommitsOnNoBranchAreStray(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "detached")
	gitIn(t, wt.Path, "checkout", "-q", "--detach")
	write(t, filepath.Join(wt.Path, "c.txt"), "new\n")
	gitIn(t, wt.Path, "add", "c.txt")
	gitIn(t, wt.Path, "commit", "-q", "-m", "on no branch")
	got, err := w.List(ctxT(t))
	if err != nil || len(got) != 1 {
		t.Fatalf("list = %+v, %v", got, err)
	}
	if e := got[0]; !e.Stray || e.Dirty || e.Branch != "" || e.Modified.IsZero() {
		t.Fatalf("entry = %+v", e)
	}
}

func TestAPushedBranchIsNotDeletedWithItsWorktree(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, repo, "init", "-q", "--bare", remote)
	gitIn(t, repo, "remote", "add", "origin", remote)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "pushed")
	write(t, filepath.Join(wt.Path, "c.txt"), "work\n")
	gitIn(t, wt.Path, "add", "c.txt")
	gitIn(t, wt.Path, "commit", "-q", "-m", "work")
	gitIn(t, wt.Path, "push", "-q", "-u", "origin", wt.Branch)
	kept, err := w.Discard(ctxT(t), wt, false)
	if err != nil || !kept || !branchExists(t, g, repo, wt.Branch) {
		t.Fatalf("kept %v, %v: a branch only its upstream has was deleted", kept, err)
	}
	if err := g.DeleteBranch(ctxT(t), repo, wt.Branch); !errors.Is(err, ErrUnmerged) {
		t.Fatalf("DeleteBranch = %v", err)
	}
}

func TestDiscardCanKeepAMergedBranch(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "idle")
	if kept, err := w.Discard(ctxT(t), wt, true); err != nil || !kept || !branchExists(t, g, repo, wt.Branch) {
		t.Fatalf("kept %v, %v", kept, err)
	}
}
