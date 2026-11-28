package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestARemovedWorktreeComesBackOnItsBranch(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	worked, _ := w.Create(ctxT(t), repo, "worked")
	write(t, filepath.Join(worked.Path, "c.txt"), "work\n")
	gitIn(t, worked.Path, "add", "c.txt")
	gitIn(t, worked.Path, "commit", "-q", "-m", "work")
	if kept, err := w.Discard(ctxT(t), worked, false); err != nil || !kept {
		t.Fatalf("discard: kept %v, %v", kept, err)
	}
	if err := w.Restore(ctxT(t), worked); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(worked.Path, "c.txt")); err != nil || string(data) != "work\n" {
		t.Fatalf("the branch's work is not back: %q, %v", data, err)
	}
	if err := w.Restore(ctxT(t), worked); err == nil {
		t.Fatal("restored over a worktree that is there")
	}
}

func TestAWorktreeWhoseBranchWentIsNotMadeUp(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	idle, _ := w.Create(ctxT(t), repo, "idle")
	if kept, err := w.Discard(ctxT(t), idle, false); err != nil || kept {
		t.Fatalf("discard: kept %v, %v", kept, err)
	}
	if err := w.Restore(ctxT(t), idle); !errors.Is(err, ErrBranchGone) {
		t.Fatalf("Restore = %v", err)
	}
	if _, err := os.Stat(idle.Path); !os.IsNotExist(err) {
		t.Fatal("a worktree was made without its branch")
	}
}

func TestAWorktreeDeletedByHandComesBack(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	other, _ := w.Create(ctxT(t), repo, "other")
	wt, _ := w.Create(ctxT(t), repo, "gone")
	os.RemoveAll(wt.Path)
	os.RemoveAll(other.Path)
	if err := w.Restore(ctxT(t), wt); err != nil {
		t.Fatal(err)
	}
	out, _ := g.run(ctxT(t), repo, "worktree", "list", "--porcelain")
	if !strings.Contains(out, filepath.Base(other.Path)) {
		t.Fatal("another worktree git still listed was forgotten too")
	}
}

func TestADetachedWorktreeComesBackAtItsBase(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "x")
	w.Discard(ctxT(t), wt, false)
	wt.Branch = ""
	if err := w.Restore(ctxT(t), wt); err != nil {
		t.Fatal(err)
	}
	got, err := w.List(ctxT(t))
	if err != nil || len(got) != 1 || got[0].Branch != "" {
		t.Fatalf("list = %+v, %v", got, err)
	}
	if head, _ := g.Head(ctxT(t), wt.Path); head != wt.Base {
		t.Fatalf("HEAD = %s, want the base %s", head, wt.Base)
	}
}

func TestRestoreStaysUnderRoot(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	cases := []Worktree{
		{Repo: repo, Path: filepath.Join(t.TempDir(), "elsewhere"), Branch: "agent-desk/x"},
		{Repo: "", Path: filepath.Join(w.Root, "x"), Branch: "agent-desk/x"},
		{Repo: repo, Path: "relative/x", Branch: "agent-desk/x"},
	}
	for _, wt := range cases {
		if err := w.Restore(ctxT(t), wt); err == nil {
			t.Errorf("restored %+v", wt)
		}
	}
	if err := (Git{}).CheckoutWorktree(ctxT(t), repo, "/abs", "bad..branch"); err == nil {
		t.Error("checked out a bad branch name")
	}
	if err := g.addDetached(ctxT(t), repo, "/abs", "not-a-rev"); err == nil {
		t.Error("added at a bad revision")
	}
}
