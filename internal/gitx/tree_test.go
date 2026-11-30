package gitx

import (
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
