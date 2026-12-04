package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// atomicSave saves like a normal editor: write a temp file, rename it over
// the target.
func atomicSave(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".editor-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func assertNoHiddenLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("leftover temp/aside file %s in %s", e.Name(), dir)
		}
	}
}

type publishFixture struct {
	st                      *MemoryStore
	proj, memPath, notePath string
	indexPath, id           string
	v1                      string // file bytes after the first export
}

// newPublishFixture exports "Step v1." and then edits the JSON copy locally,
// so the next export plans an in-place update of build/release-steps.md.
func newPublishFixture(t *testing.T) publishFixture {
	t.Helper()
	dir := t.TempDir()
	f := publishFixture{proj: filepath.Join(dir, "repo"), memPath: filepath.Join(dir, "memories.json")}
	st, err := OpenMemories(f.memPath)
	if err != nil {
		t.Fatal(err)
	}
	f.st = st
	e, err := st.Upsert(MemoryEntry{Project: f.proj, Category: MemoryCategoryBuildTest, Title: "Release steps", Content: "Step v1."})
	if err != nil {
		t.Fatal(err)
	}
	f.id = e.ID
	if _, err := st.ExportProjectKB(f.proj); err != nil {
		t.Fatal(err)
	}
	kbRoot := filepath.Join(f.proj, ".agent-desk", "kb")
	f.notePath = filepath.Join(kbRoot, "build", "release-steps.md")
	f.indexPath = filepath.Join(kbRoot, "INDEX.md")
	f.v1 = readTestFile(t, f.notePath)
	if _, err := st.Upsert(MemoryEntry{ID: e.ID, Project: f.proj, Category: MemoryCategoryBuildTest, Title: "Release steps", Content: "Step v2 local."}); err != nil {
		t.Fatal(err)
	}
	return f
}

// A normal in-place update with no concurrent editor still succeeds and
// leaves no temp/aside files behind.
func TestKBExportInPlaceUpdateWithoutConflict(t *testing.T) {
	f := newPublishFixture(t)
	n, err := f.st.ExportProjectKB(f.proj)
	if err != nil || n != 1 {
		t.Fatalf("ExportProjectKB = (%d, %v), want (1, nil)", n, err)
	}
	if !strings.Contains(readTestFile(t, f.notePath), "Step v2 local.") {
		t.Fatalf("update not published:\n%s", readTestFile(t, f.notePath))
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
	if listed := f.st.ListForProject(f.proj); len(listed) != 1 || listed[0].Conflict || listed[0].Content != "Step v2 local." {
		t.Fatalf("after update listed = %+v", listed)
	}
}

// An editor's atomic save that lands after the last comparison (right before
// replacement) is not overwritten: the export reports a conflict, records no
// link, leaves the index alone, and a retry shows both copies.
func TestKBExportKeepsAtomicSaveAfterLastCheck(t *testing.T) {
	f := newPublishFixture(t)
	linkBefore := storedEntry(t, f.memPath, f.id)["kbFileHash"]
	indexBefore := readTestFile(t, f.indexPath)
	teammate := strings.Replace(f.v1, "Step v1.", "Step v2 teammate.", 1)
	fired := false
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if stage == kbStagePublish && rel == "build/release-steps.md" && !fired {
			fired = true
			atomicSave(t, f.notePath, teammate)
		}
	})

	_, err := f.st.ExportProjectKB(f.proj)
	if !fired || !errors.Is(err, ErrKBExportConflict) {
		t.Fatalf("ExportProjectKB error = %v (hook fired=%v), want ErrKBExportConflict", err, fired)
	}
	if got := readTestFile(t, f.notePath); got != teammate {
		t.Fatalf("save made after the last check was overwritten:\n%s", got)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
	if got := storedEntry(t, f.memPath, f.id)["kbFileHash"]; got != linkBefore {
		t.Fatalf("unpublished version recorded as synced: %v -> %v", linkBefore, got)
	}
	if got := readTestFile(t, f.indexPath); got != indexBefore {
		t.Fatalf("index rewritten despite conflict:\n%s", got)
	}

	kbCommitHook = nil
	if n, err := f.st.ExportProjectKB(f.proj); err != nil || n != 1 {
		t.Fatalf("retry = (%d, %v), want (1, nil)", n, err)
	}
	if got := readTestFile(t, f.notePath); got != teammate {
		t.Fatalf("retry overwrote the teammate's file:\n%s", got)
	}
	want := []string{"Step v2 local.", "Step v2 teammate."}
	if got := contentsOf(f.st.ListForProject(f.proj)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after retry contents = %v, want %v", got, want)
	}
}

// Two more saves: one after the last comparison, and a third one while the
// old file is moved aside. The third save is not overwritten by a blind
// restore; the second one is kept as a visible conflict copy; nothing of
// ours is published.
func TestKBExportDoesNotRestoreOverThirdSave(t *testing.T) {
	f := newPublishFixture(t)
	second := strings.Replace(f.v1, "Step v1.", "Step second save.", 1)
	third := strings.Replace(f.v1, "Step v1.", "Step third save.", 1)
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if rel != "build/release-steps.md" {
			return
		}
		switch stage {
		case kbStagePublish:
			atomicSave(t, f.notePath, second)
		case kbStageAside:
			atomicSave(t, f.notePath, third)
		}
	})

	_, err := f.st.ExportProjectKB(f.proj)
	if !errors.Is(err, ErrKBExportConflict) || !strings.Contains(err.Error(), "release-steps.conflict-1.md") {
		t.Fatalf("ExportProjectKB error = %v, want a conflict naming the kept copy", err)
	}
	if got := readTestFile(t, f.notePath); got != third {
		t.Fatalf("third save was overwritten:\n%s", got)
	}
	copyPath := filepath.Join(filepath.Dir(f.notePath), "release-steps.conflict-1.md")
	if got := readTestFile(t, copyPath); got != second {
		t.Fatalf("second save not kept as conflict copy:\n%s", got)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))

	kbCommitHook = nil
	if _, err := f.st.ExportProjectKB(f.proj); err != nil {
		t.Fatalf("retry: %v", err)
	}
	want := []string{"Step second save.", "Step third save.", "Step v2 local."}
	if got := contentsOf(f.st.ListForProject(f.proj)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after retry contents = %v, want %v", got, want)
	}
}

// The moved-aside file is still our previous version, but an editor creates
// the path again before the new version is linked in: their file stays, our
// previous version is kept as a conflict copy, and ours is not published.
func TestKBExportDoesNotReplaceFileRecreatedDuringPublish(t *testing.T) {
	f := newPublishFixture(t)
	linkBefore := storedEntry(t, f.memPath, f.id)["kbFileHash"]
	recreated := strings.Replace(f.v1, "Step v1.", "Step recreated.", 1)
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if stage == kbStageAside && rel == "build/release-steps.md" {
			atomicSave(t, f.notePath, recreated)
		}
	})
	_, err := f.st.ExportProjectKB(f.proj)
	if !errors.Is(err, ErrKBExportConflict) || !strings.Contains(err.Error(), "release-steps.conflict-1.md") {
		t.Fatalf("ExportProjectKB error = %v, want a conflict naming the kept copy", err)
	}
	if got := readTestFile(t, f.notePath); got != recreated {
		t.Fatalf("recreated file was replaced:\n%s", got)
	}
	if got := readTestFile(t, filepath.Join(filepath.Dir(f.notePath), "release-steps.conflict-1.md")); got != f.v1 {
		t.Fatalf("moved-aside previous version not kept:\n%s", got)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
	if got := storedEntry(t, f.memPath, f.id)["kbFileHash"]; got != linkBefore {
		t.Fatalf("unpublished version recorded as synced: %v -> %v", linkBefore, got)
	}
}
