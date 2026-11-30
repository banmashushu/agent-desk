package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitTreeBranchesSwitchCreateMergeAndCommitDetail(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("a.txt", "base\n")
	if _, err := g.CommitAll(ctx, repo, "base commit"); err != nil {
		t.Fatal(err)
	}
	baseBranch, _, _, err := g.CurrentBranch(ctx, repo)
	if err != nil || baseBranch == "" {
		t.Fatalf("CurrentBranch = %q, %v", baseBranch, err)
	}

	// Create and switch to a feature branch, make a commit.
	if err := g.CreateBranch(ctx, repo, "feat/tree-ui"); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	write("feat.go", "package feat\n")
	sha, err := g.CommitAll(ctx, repo, "add git tree")
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}

	tree, err := g.LoadTree(ctx, repo, 50)
	if err != nil {
		t.Fatalf("LoadTree: %v", err)
	}
	if tree.Branch != "feat/tree-ui" || len(tree.Branches) != 2 || len(tree.Worktrees) != 1 {
		t.Fatalf("tree = %+v", tree)
	}
	if !slices.ContainsFunc(tree.Graph, func(r GraphRow) bool { return r.Hash == sha && r.Subject == "add git tree" }) {
		t.Fatalf("graph missing commit %q: %+v", sha, tree.Graph)
	}

	detail, err := g.CommitDetail(ctx, repo, sha)
	if err != nil {
		t.Fatalf("CommitDetail: %v", err)
	}
	if detail.Subject != "add git tree" || !strings.Contains(detail.Patch, "+package feat") {
		t.Fatalf("detail = %+v", detail)
	}

	// Switch back to baseBranch, merge feat/tree-ui, then delete feat/tree-ui.
	if err := g.SwitchBranch(ctx, repo, baseBranch); err != nil {
		t.Fatalf("SwitchBranch: %v", err)
	}
	if err := g.MergeBranch(ctx, repo, "feat/tree-ui"); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	if err := g.DeleteBranch(ctx, repo, "feat/tree-ui"); err != nil {
		t.Fatalf("DeleteBranch: %v", err)
	}

	tree2, err := g.LoadTree(ctx, repo, 50)
	if err != nil {
		t.Fatal(err)
	}
	if tree2.Branch != baseBranch || len(tree2.Branches) != 1 {
		t.Fatalf("after cleanup tree = %+v", tree2)
	}

	// Reject unsafe branch names and commit hashes.
	for _, bad := range []string{"", "-flag", "a..b", "foo.lock", "a//b"} {
		if err := g.SwitchBranch(ctx, repo, bad); err == nil {
			t.Fatalf("expected error for bad branch %q", bad)
		}
	}
	if _, err := g.CommitDetail(ctx, repo, "--exec=evil"); err == nil {
		t.Fatal("expected error for bad commit hash")
	}
}

func TestSmartSwitchBranchAndMergeConflictAbort(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("shared.txt", "line1\n")
	if _, err := g.CommitAll(ctx, repo, "base"); err != nil {
		t.Fatal(err)
	}
	baseBranch, _, _, _ := g.CurrentBranch(ctx, repo)

	if err := g.CreateBranch(ctx, repo, "feat/conflict"); err != nil {
		t.Fatal(err)
	}
	write("shared.txt", "feat-version\n")
	if _, err := g.CommitAll(ctx, repo, "feat edit"); err != nil {
		t.Fatal(err)
	}

	if err := g.SwitchBranch(ctx, repo, baseBranch); err != nil {
		t.Fatal(err)
	}
	// Make a dirty local edit to shared.txt on baseBranch.
	write("shared.txt", "dirty-local-wip\n")

	// Plain SwitchBranch should return ErrDirtyCheckout.
	if err := g.SwitchBranch(ctx, repo, "feat/conflict"); !errors.Is(err, ErrDirtyCheckout) {
		t.Fatalf("expected ErrDirtyCheckout, got %v", err)
	}

	// SmartSwitchBranch with restoreStash=false stashes WIP and lands cleanly on feat/conflict.
	res, err := g.SmartSwitchBranch(ctx, repo, "feat/conflict", false)
	if err != nil || !res.Stashed || res.PopConflict {
		t.Fatalf("SmartSwitchBranch(stash only) = %+v, %v", res, err)
	}
	cur, _, _, _ := g.CurrentBranch(ctx, repo)
	if cur != "feat/conflict" {
		t.Fatalf("branch = %q, want feat/conflict", cur)
	}
	got, _ := os.ReadFile(filepath.Join(repo, "shared.txt"))
	if string(got) != "feat-version\n" {
		t.Fatalf("shared.txt = %q", string(got))
	}

	// Test SmartSwitchBranch with restoreStash=true hitting pop conflict.
	write("shared.txt", "another-wip\n")
	res2, err := g.SmartSwitchBranch(ctx, repo, baseBranch, true)
	if err != nil || !res2.Stashed || !res2.PopConflict {
		t.Fatalf("SmartSwitchBranch(pop conflict) = %+v, %v", res2, err)
	}
	// Clean working tree before testing MergeBranch conflict + AbortMerge.
	_, _ = g.run(ctx, repo, "checkout", "--force", "HEAD", "--", "shared.txt")
	write("shared.txt", "base-diverged\n")
	if _, err := g.CommitAll(ctx, repo, "base diverged"); err != nil {
		t.Fatal(err)
	}
	if err := g.MergeBranch(ctx, repo, "feat/conflict"); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict, got %v", err)
	}
	if err := g.AbortMerge(ctx, repo); err != nil {
		t.Fatalf("AbortMerge: %v", err)
	}
	gotAfterAbort, _ := os.ReadFile(filepath.Join(repo, "shared.txt"))
	if string(gotAfterAbort) != "base-diverged\n" {
		t.Fatalf("after abort shared.txt = %q", string(gotAfterAbort))
	}
}
