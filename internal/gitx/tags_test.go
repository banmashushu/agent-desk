package gitx

import (
	"context"
	"errors"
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
	if err := g.PushTag(ctx, repoA, TagRef{Name: "v1.0.0"}); err != nil {
		t.Fatalf("PushTag failed: %v", err)
	}

	// repoB sees v1.0.0 on remote via RemoteTags BEFORE fetching!
	rtags, err := g.RemoteTags(ctx, repoB)
	if err != nil {
		t.Fatalf("RemoteTags failed: %v", err)
	}
	if rtags.Remote != "origin" || rtags.Tags["v1.0.0"].Object == "" || rtags.Tags["v1.0.0"].Commit == rtags.Tags["v1.0.0"].Object {
		t.Fatalf("expected origin to have annotated v1.0.0, got %+v", rtags)
	}

	// A background Fetch leaves tags alone; FetchTag brings the one tag in.
	if err := g.Fetch(ctx, repoB); err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if treeB, err := g.LoadTree(ctx, repoB, 20); err != nil || len(treeB.Tags) != 0 {
		t.Fatalf("Fetch should not fetch tags, got %+v (%v)", treeB.Tags, err)
	}
	if err := g.FetchTag(ctx, repoB, TagRef{Remote: "origin", Name: "v1.0.0"}); err != nil {
		t.Fatalf("FetchTag failed: %v", err)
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
	if err := g.PushTags(ctx, repoB, []TagRef{{Remote: "origin", Name: "v1.1.0"}}); err != nil {
		t.Fatalf("PushTags failed: %v", err)
	}
	rtags2, err := g.RemoteTags(ctx, repoA)
	if err != nil {
		t.Fatalf("RemoteTags after PushTags failed: %v", err)
	}
	if rtags2.Tags["v1.1.0"].Object == "" {
		t.Fatalf("expected v1.1.0 on remote, got %+v", rtags2)
	}

	// Deleting from the remote needs the remote and object shown.
	if err := g.DeleteTag(ctx, repoB, TagRef{Name: "v1.1.0"}, true); !errors.Is(err, ErrTagChanged) {
		t.Fatalf("unbound remote delete: err = %v, want ErrTagChanged", err)
	}
	// Delete remote tag & local tag cleanly.
	if err := g.DeleteTag(ctx, repoB, TagRef{Remote: "origin", Name: "v1.1.0", Object: rtags2.Tags["v1.1.0"].Object}, true); err != nil {
		t.Fatalf("DeleteTag remote failed: %v", err)
	}
	if err := g.DeleteTag(ctx, repoB, TagRef{Name: "v1.1.0"}, false); err != nil {
		t.Fatalf("DeleteTag local failed: %v", err)
	}
	rtags3, err := g.RemoteTags(ctx, repoA)
	if err != nil {
		t.Fatalf("RemoteTags after DeleteTag failed: %v", err)
	}
	if _, still := rtags3.Tags["v1.1.0"]; still {
		t.Fatalf("expected v1.1.0 removed from remote, got %+v", rtags3)
	}
}
