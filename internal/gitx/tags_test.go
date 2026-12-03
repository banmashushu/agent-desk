package gitx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTagsListFetchRemoteCreatePushAndDelete(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "origin.git")
	repoA := filepath.Join(tmp, "repoA")
	repoB := filepath.Join(tmp, "repoB")

	g := Git{Path: "git"}
	if _, err := g.run(ctx, tmp, "init", "--bare", bare); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, tmp, "clone", bare, repoA); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoA, "config", "user.name", "Tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoA, "config", "user.email", "tester@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoA, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoA, "add", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoA, "commit", "-m", "initial commit"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoA, "push", "-u", "origin", "HEAD"); err != nil {
		t.Fatal(err)
	}

	// Clone repoB before any tags exist.
	if _, err := g.run(ctx, tmp, "clone", bare, repoB); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoB, "config", "user.name", "Tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repoB, "config", "user.email", "tester@example.com"); err != nil {
		t.Fatal(err)
	}

	// Create and push an annotated tag from repoA.
	if err := g.CreateTag(ctx, repoA, "v1.0.0", "HEAD", "Release v1.0.0"); err != nil {
		t.Fatalf("CreateTag annotated failed: %v", err)
	}
	if err := g.PushTag(ctx, repoA, "v1.0.0"); err != nil {
		t.Fatalf("PushTag failed: %v", err)
	}

	// repoB sees v1.0.0 on remote via RemoteTags BEFORE fetching!
	remote, rtags, err := g.RemoteTags(ctx, repoB)
	if err != nil {
		t.Fatalf("RemoteTags failed: %v", err)
	}
	if remote != "origin" || rtags["v1.0.0"] == "" {
		t.Fatalf("expected origin to have v1.0.0, got remote=%q tags=%v", remote, rtags)
	}

	// repoB runs Fetch (--tags) -> LoadTree now lists v1.0.0 locally too!
	if err := g.Fetch(ctx, repoB); err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	treeB, err := g.LoadTree(ctx, repoB, 20)
	if err != nil {
		t.Fatalf("LoadTree failed: %v", err)
	}
	if len(treeB.Tags) != 1 || treeB.Tags[0].Name != "v1.0.0" || !treeB.Tags[0].Annotated {
		t.Fatalf("expected fetched annotated tag v1.0.0 in treeB.Tags, got %+v", treeB.Tags)
	}

	// Create two local tags in repoB and push all tags at once.
	if err := g.CreateTag(ctx, repoB, "v1.1.0", "", ""); err != nil {
		t.Fatalf("CreateTag lightweight failed: %v", err)
	}
	if err := g.PushAllTags(ctx, repoB); err != nil {
		t.Fatalf("PushAllTags failed: %v", err)
	}
	_, rtags2, err := g.RemoteTags(ctx, repoA)
	if err != nil {
		t.Fatalf("RemoteTags after PushAllTags failed: %v", err)
	}
	if rtags2["v1.1.0"] == "" {
		t.Fatalf("expected v1.1.0 on remote, got %v", rtags2)
	}

	// Delete remote tag & local tag cleanly.
	if err := g.DeleteTag(ctx, repoB, "v1.1.0", true); err != nil {
		t.Fatalf("DeleteTag remote failed: %v", err)
	}
	if err := g.DeleteTag(ctx, repoB, "v1.1.0", false); err != nil {
		t.Fatalf("DeleteTag local failed: %v", err)
	}
	_, rtags3, err := g.RemoteTags(ctx, repoA)
	if err != nil {
		t.Fatalf("RemoteTags after DeleteTag failed: %v", err)
	}
	if _, still := rtags3["v1.1.0"]; still {
		t.Fatalf("expected v1.1.0 removed from remote, got %v", rtags3)
	}
}
