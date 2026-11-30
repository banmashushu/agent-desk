package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAWorktreesChangesMergeIntoTheCheckout(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	head, _ := g.Head(ctxT(t), repo)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "work")
	write(t, filepath.Join(wt.Path, "a.txt"), "one\ntwo\nthree\n")
	gitIn(t, wt.Path, "commit", "-q", "-am", "committed")
	write(t, filepath.Join(wt.Path, "b.txt"), "changed\n")                     // not committed
	write(t, filepath.Join(wt.Path, "c.txt"), "new\n")                         // new file
	os.WriteFile(filepath.Join(wt.Path, "d.bin"), []byte{0, 1, 2, 255}, 0o644) // binary
	n, err := w.Merge(ctxT(t), wt, filepath.Join(repo))
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("files = %d", n)
	}
	for file, want := range map[string]string{"a.txt": "one\ntwo\nthree\n", "b.txt": "changed\n", "c.txt": "new\n", "d.bin": "\x00\x01\x02\xff"} {
		if got, _ := os.ReadFile(filepath.Join(repo, file)); string(got) != want {
			t.Errorf("%s = %q", file, got)
		}
	}
	if now, _ := g.Head(ctxT(t), repo); now != head {
		t.Fatal("the merge committed in the checkout")
	}
	if dirty, _ := g.Dirty(ctxT(t), repo); !dirty {
		t.Fatal("the merged changes are not left for the user to commit")
	}
}

func TestAClashingMergeChangesNothing(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "work")
	write(t, filepath.Join(wt.Path, "a.txt"), "one\nTWO from the agent\n")
	write(t, filepath.Join(wt.Path, "c.txt"), "new\n")
	write(t, filepath.Join(repo, "a.txt"), "one\ntwo from the user\n")
	if _, err := w.Merge(ctxT(t), wt, repo); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("Merge = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(got) != "one\ntwo from the user\n" {
		t.Fatalf("the user's change was touched: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "c.txt")); !os.IsNotExist(err) {
		t.Fatal("part of a clashing merge went in")
	}
}

func TestMergeRefusesWhatItMustNot(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	wt, _ := w.Create(ctxT(t), repo, "idle")
	if _, err := w.Merge(ctxT(t), wt, repo); !errors.Is(err, ErrNothingToMerge) {
		t.Fatalf("nothing to merge = %v", err)
	}
	outside := wt
	outside.Path = repo
	if _, err := w.Merge(ctxT(t), outside, repo); err == nil {
		t.Fatal("merged from a checkout outside the worktree root")
	}
	bad := wt
	bad.Base = "--output=/tmp/x"
	if _, err := w.Merge(ctxT(t), bad, repo); err == nil {
		t.Fatal("took a base that reads as a flag")
	}
	if _, err := g.Patch(ctxT(t), repo, "not a rev"); err == nil {
		t.Fatal("Patch took a bad base")
	}
}

// TestAMergeIgnoresTheUsersDiffSettings arms an external diff program, a
// text conversion and other settings that change what git diff writes:
// the merge must carry the files as they are, into the files they are.
func TestAMergeIgnoresTheUsersDiffSettings(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "worktrees")}
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "tool.sh")
	write(t, script, "#!/bin/sh\ntouch "+marker+"\necho INJECTED\n")
	os.Chmod(script, 0o755)
	for _, kv := range [][2]string{{"diff.external", script}, {"diff.conv.textconv", script}, {"diff.noprefix", "true"}, {"color.ui", "always"}, {"diff.mnemonicPrefix", "true"}} {
		gitIn(t, repo, "config", kv[0], kv[1])
	}
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt diff=conv\n")
	gitIn(t, repo, "add", ".gitattributes")
	gitIn(t, repo, "commit", "-q", "-m", "attributes")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	write(t, filepath.Join(repo, "src", "foo.txt"), "old\n")
	gitIn(t, repo, "add", "src/foo.txt")
	gitIn(t, repo, "commit", "-q", "-m", "src")
	wt, err := w.Create(ctxT(t), repo, "work")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(wt.Path, "src", "foo.txt"), "new\n")
	write(t, filepath.Join(wt.Path, "src", "added.txt"), "added\n")
	os.MkdirAll(filepath.Join(wt.Path, "nested"), 0o755)
	gitIn(t, filepath.Join(wt.Path, "nested"), "init", "-q") // a repository inside: left out
	if _, err := w.Merge(ctxT(t), wt, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an external diff program or text conversion ran")
	}
	for file, want := range map[string]string{"src/foo.txt": "new\n", "src/added.txt": "added\n"} {
		if got, _ := os.ReadFile(filepath.Join(repo, file)); string(got) != want {
			t.Errorf("%s = %q", file, got)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "foo.txt")); err == nil {
		t.Fatal("a change landed on the wrong file")
	}
}
