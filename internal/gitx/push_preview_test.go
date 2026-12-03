package gitx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPushPreviewListsOutgoingCommitsAndAggregatedFiles(t *testing.T) {
	ctx := context.Background()
	g := Git{Path: "git"}

	// Create bare origin + local clone with an upstream tracking branch.
	remote := t.TempDir()
	if _, err := g.run(ctx, remote, "init", "--bare", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if _, err := g.run(ctx, repo, "init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "initial"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "remote", "add", "origin", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "push", "-u", "origin", "main"); err != nil {
		t.Fatal(err)
	}

	// Up-to-date branch previews 0 commits and 0 files.
	p0, err := g.PushPreview(ctx, repo)
	if err != nil {
		t.Fatalf("PushPreview clean: %v", err)
	}
	if p0.Branch != "main" || p0.Target != "origin/main" || p0.NewBranch || len(p0.Commits) != 0 || len(p0.Files) != 0 {
		t.Fatalf("unexpected clean preview: %+v", p0)
	}

	// Add 2 local commits touching base.txt (modified) and new.go (added).
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("v1\nv2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-am", "update base"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "new.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "add new.go"); err != nil {
		t.Fatal(err)
	}

	p, err := g.PushPreview(ctx, repo)
	if err != nil {
		t.Fatalf("PushPreview outgoing: %v", err)
	}
	if len(p.Commits) != 2 {
		t.Fatalf("expected 2 outgoing commits, got %+v", p.Commits)
	}
	if len(p.Files) != 2 {
		t.Fatalf("expected 2 outgoing files, got %+v", p.Files)
	}
	found := map[string]string{}
	for _, f := range p.Files {
		found[f.Path] = f.Status
	}
	if found["base.txt"] != "modified" || found["new.go"] != "added" {
		t.Fatalf("unexpected file statuses: %+v", found)
	}
}
