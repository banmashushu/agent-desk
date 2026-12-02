package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func commitAll(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, name), text)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "files")
}

func TestCheckMergeNamesEachConflictingPathExactly(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	paths := []string{"a/config.ini", "b/config.ini", "odd:name.txt", "with space.txt", "引号\"tab\t.txt"}
	files := map[string]string{"config.ini": "original\n"}
	for _, p := range paths {
		files[p] = "original\n"
	}
	commitAll(t, repo, files)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "paths")
	for _, p := range paths {
		write(t, filepath.Join(wt.Path, p), "child\n")
		write(t, filepath.Join(repo, p), "parent\n")
	}
	write(t, filepath.Join(wt.Path, "config.ini"), "clean child-only change\n")
	got, err := w.CheckMerge(ctxT(t), wt, repo)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(paths)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("conflicts = %q, want %q", got, want)
	}
	if _, err := w.Merge(ctxT(t), wt, repo); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("Merge = %v", err)
	}
}

func TestCheckMergeNamesConflictsWhateverGitsLanguage(t *testing.T) {
	const localized = "/opt/homebrew/bin/git"
	if _, err := os.Stat(localized); err != nil {
		t.Skip("no git with translations at " + localized)
	}
	g, repo := testGit(t), newRepo(t)
	commitAll(t, repo, map[string]string{"first.txt": "original\n", "second.txt": "original\n"})
	g.Path = localized
	g.Env = append(g.Env, "LC_ALL=zh_CN.UTF-8", "LANG=zh_CN.UTF-8")
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "zh")
	for _, p := range []string{"first.txt", "second.txt"} {
		write(t, filepath.Join(wt.Path, p), "child text\n")
		write(t, filepath.Join(repo, p), "parent text\n")
	}
	got, err := w.CheckMerge(ctxT(t), wt, repo)
	if err != nil || !slices.Equal(got, []string{"first.txt", "second.txt"}) {
		t.Fatalf("conflicts = %q, %v", got, err)
	}
}

func TestCheckMergeReportsAnUncheckablePatchAsAnError(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt := mustCreate(t, w, repo, "large")
	write(t, filepath.Join(wt.Path, "large.txt"), strings.Repeat("generated output line\n", 865000))
	got, err := w.CheckMerge(ctxT(t), wt, repo)
	if !errors.Is(err, ErrPatchTooLarge) || got != nil {
		t.Fatalf("CheckMerge = %q, %v; want ErrPatchTooLarge", got, err)
	}
}

func TestHeaderPath(t *testing.T) {
	for line, want := range map[string]string{
		"diff --git a/x.txt b/x.txt":                           "x.txt",
		"diff --git a/a b/c.txt a/a b/c.txt":                   "a b/c.txt",
		"diff --git a/odd:name.txt b/odd:name.txt":             "odd:name.txt",
		`diff --git "a/q\"t\t.txt" "b/q\"t\t.txt"`:             "q\"t\t.txt",
		`diff --git "a/\344\270\255.txt" "b/\344\270\255.txt"`: "中.txt",
	} {
		if got := headerPath(line); got != want {
			t.Errorf("headerPath(%q) = %q, want %q", line, got, want)
		}
	}
}
