package view

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func gitTreeCommitModel(d gitx.CommitDetail) *Model {
	c := newFakeCore()
	c.gitTree = gitx.GitTree{Root: "/tmp", Branch: "main", Branches: []gitx.BranchInfo{{Name: "main", Current: true, Commit: d.Hash, Subject: d.Subject}}, Graph: []gitx.GraphRow{{Hash: d.Hash, Graph: "*", Subject: d.Subject}}}
	c.commitInfo = map[string]gitx.CommitDetail{d.Hash: d}
	m := NewModel(c)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.OpenGitTree()
	return m
}

// findEither finds the first of texts the last frame drew.
func findEither(tt *ui.Tester, texts ...string) (ui.Rect, string, bool) {
	for _, s := range texts {
		if r, ok := tt.Find(s); ok {
			return r, s, true
		}
	}
	return ui.Rect{}, "", false
}

// TestGitTreeNarrowModalKeepsDiffReadable shrinks the Git Tree modal to its
// narrowest: the commit diff (side by side, or unified once too narrow for
// two sides) stays wide enough to read and inside the modal.
func TestGitTreeNarrowModalKeepsDiffReadable(t *testing.T) {
	const winW = 1440
	m := gitTreeCommitModel(gitx.CommitDetail{Hash: "aa12345", Subject: "test", Patch: "diff --git a/file.txt b/file.txt\n--- a/file.txt\n+++ b/file.txt\n@@ -1,1 +1,1 @@\n-before12345\n+after12345\n"})
	tt := ui.NewTester(m.Root, winW, 920)
	for _, w := range []float32{1400, 960, 800, 720, 680, 640} {
		m.gitTreeBox.customW = w
		tt.Frame()
		modalRight := (winW + w) / 2
		for _, side := range [][]string{{"before12345", "-before12345"}, {"after12345", "+after12345"}} {
			r, found, ok := findEither(tt, side...)
			if !ok {
				t.Fatalf("modal w=%.0f: diff line %q not drawn", w, side[0])
			}
			if r.W < 120 || r.H <= 0 {
				t.Errorf("modal w=%.0f: diff line %q is %.0fx%.0f, too small to read", w, found, r.W, r.H)
			}
			if r.X+r.W > modalRight+1 {
				t.Errorf("modal w=%.0f: diff line %q ends at %.0f, past the modal's right edge %.0f", w, found, r.X+r.W, modalRight)
			}
		}
	}
	m.gitTreeBox.customW = 1400
	tt.Frame()
	if _, ok := tt.Find(locales.DiffBefore()); !ok {
		t.Fatal("a wide modal should go back to the side-by-side diff")
	}
}

// TestGitTreeCappedPatchListsEveryFile commits a file whose diff alone
// passes the patch cap, and a small one after it: both are listed, the
// small one can be selected, and the cut-off diff says it was cut.
func TestGitTreeCappedPatchListsEveryFile(t *testing.T) {
	repo := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	run := func(args ...string) {
		c := exec.Command(git, args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	run("init", "--quiet")
	if err = os.WriteFile(filepath.Join(repo, "a.txt"), []byte(strings.Repeat("0123456789abcdef0123456789abcdef\n", 18000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, "z.txt"), []byte("small\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "commit.gpgsign=false", "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "--quiet", "-m", "large")
	d, err := (gitx.Git{Path: git}).CommitDetail(t.Context(), repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Truncated || len(d.Files) != 2 {
		t.Fatalf("CommitDetail: truncated=%t files=%+v, want truncated with 2 files", d.Truncated, d.Files)
	}
	if f := d.Files[1]; f.Path != "z.txt" || f.Status != "added" || f.Added != 1 {
		t.Fatalf("z.txt = %+v", f)
	}

	tt := ui.NewTester(gitTreeCommitModel(d).Root, 1280, 820)
	tt.Frame()
	if !tt.HasText(locales.PanelTabFiles() + " (2)") {
		t.Fatalf("want Files (2); texts: %q", tt.Texts())
	}
	if !tt.HasText(locales.ChangesTruncated()) {
		t.Fatal("the cut-off a.txt diff should say it was truncated")
	}
	if err := tt.Click("z.txt"); err != nil {
		t.Fatalf("z.txt not selectable: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.ChangesTruncated()) {
		t.Fatal("z.txt's diff is past the cap and should say so")
	}
}
