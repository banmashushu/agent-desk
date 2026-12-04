package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errTestNoLinks = errors.New("test: hard links unsupported")

// withoutHardLinks simulates a file system without hard links, so every
// publish goes through the atomic no-replace rename. Tests are skipped where
// the platform has no such rename (publishing then fails safely with
// ErrKBNoSafePublish, covered separately).
func withoutHardLinks(t *testing.T) {
	t.Helper()
	probe := t.TempDir()
	src, dst := filepath.Join(probe, "a"), filepath.Join(probe, "b")
	writeTestFile(t, src, "x")
	if err := renameNoReplace(src, dst); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no atomic no-replace rename on this platform")
	} else if err != nil {
		t.Fatalf("probe renameNoReplace: %v", err)
	}
	kbLinkFile = func(string, string) error { return errTestNoLinks }
	t.Cleanup(func() { kbLinkFile = os.Link })
}

// publishNoClobber without hard links: success moves the complete file into
// place; an existing target is never replaced, even when it is saved right
// before the publishing syscall (there is no separate identity check or
// delete-by-name step left to race with); a missing source publishes nothing.
func TestPublishNoClobberWithoutHardLinks(t *testing.T) {
	withoutHardLinks(t)
	dir := t.TempDir()
	dst := filepath.Join(dir, "note.md")

	src := filepath.Join(dir, ".note.md.1.tmp")
	writeTestFile(t, src, "complete body")
	moved, err := publishNoClobber(src, dst)
	if err != nil || !moved {
		t.Fatalf("publishNoClobber = (%v, %v), want (true, nil)", moved, err)
	}
	if got := readTestFile(t, dst); got != "complete body" {
		t.Fatalf("published %q", got)
	}

	src2 := filepath.Join(dir, ".note.md.2.tmp")
	writeTestFile(t, src2, "ours")
	kbRenameNoReplace = func(a, b string) error {
		atomicSave(t, b, "theirs saved just before publish")
		return renameNoReplace(a, b)
	}
	t.Cleanup(func() { kbRenameNoReplace = renameNoReplace })
	if _, err := publishNoClobber(src2, dst); !errors.Is(err, errKBTargetExists) {
		t.Fatalf("publish over a just-saved file = %v, want errKBTargetExists", err)
	}
	if got := readTestFile(t, dst); got != "theirs saved just before publish" {
		t.Fatalf("someone else's file was replaced: %q", got)
	}
	if got := readTestFile(t, src2); got != "ours" {
		t.Fatalf("our unpublished file was lost: %q", got)
	}
	kbRenameNoReplace = renameNoReplace

	if _, err := publishNoClobber(filepath.Join(dir, "missing.tmp"), filepath.Join(dir, "other.md")); err == nil {
		t.Fatal("publishing a missing source reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "other.md")); !os.IsNotExist(err) {
		t.Fatalf("failed publish created the target: %v", err)
	}
}

// Neither hard links nor a no-replace rename: nothing is replaced and the
// error says so.
func TestPublishNoClobberWithoutAnySafePrimitive(t *testing.T) {
	kbLinkFile = func(string, string) error { return errTestNoLinks }
	kbRenameNoReplace = func(string, string) error { return errors.ErrUnsupported }
	t.Cleanup(func() { kbLinkFile, kbRenameNoReplace = os.Link, renameNoReplace })
	dir := t.TempDir()
	src := filepath.Join(dir, ".n.md.1.tmp")
	writeTestFile(t, src, "ours")
	if _, err := publishNoClobber(src, filepath.Join(dir, "n.md")); !errors.Is(err, ErrKBNoSafePublish) {
		t.Fatalf("publish = %v, want ErrKBNoSafePublish", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "n.md")); !os.IsNotExist(err) {
		t.Fatalf("target created without a safe primitive: %v", err)
	}
}

// Export without hard links: create and in-place update succeed and leave no
// temp/aside files.
func TestKBExportWithoutHardLinksSucceeds(t *testing.T) {
	f := newPublishFixture(t) // first export used hard links; now an update is planned
	withoutHardLinks(t)
	if n, err := f.st.ExportProjectKB(f.proj); err != nil || n != 1 {
		t.Fatalf("update export = (%d, %v), want (1, nil)", n, err)
	}
	if !strings.Contains(readTestFile(t, f.notePath), "Step v2 local.") {
		t.Fatalf("update not published:\n%s", readTestFile(t, f.notePath))
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))

	if _, err := f.st.Upsert(MemoryEntry{Project: f.proj, Category: MemoryCategoryBuildTest, Title: "Second note", Content: "Created without links."}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.st.ExportProjectKB(f.proj); err != nil || n != 2 {
		t.Fatalf("create export = (%d, %v), want (2, nil)", n, err)
	}
	if !strings.Contains(readTestFile(t, filepath.Join(filepath.Dir(f.notePath), "second-note.md")), "Created without links.") {
		t.Fatal("new note not published")
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
}

// A write/sync failure while preparing the file publishes nothing: no file
// at the target, nothing recorded as synced, no leftovers; a retry succeeds.
func TestKBExportTempWriteFailurePublishesNothing(t *testing.T) {
	withoutHardLinks(t)
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Upsert(MemoryEntry{Project: proj, Category: MemoryCategoryPitfall, Title: "Fresh note", Content: "Full body."})
	if err != nil {
		t.Fatal(err)
	}
	orig := kbWriteTemp
	kbWriteTemp = func(f *os.File, data []byte) error {
		if _, err := f.Write(data[:len(data)/2]); err != nil {
			return err
		}
		return errors.New("simulated sync failure")
	}
	t.Cleanup(func() { kbWriteTemp = orig })

	if _, err := st.ExportProjectKB(proj); err == nil {
		t.Fatal("export reported success after a failed write")
	}
	notePath := filepath.Join(proj, ".agent-desk", "kb", "pitfall", "fresh-note.md")
	if _, err := os.Stat(notePath); !os.IsNotExist(err) {
		t.Fatalf("partial file published: %v", err)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(notePath))
	if got := storedEntry(t, memPath, e.ID)["kbPath"]; got != nil {
		t.Fatalf("failed write recorded as synced: kbPath = %v", got)
	}

	kbWriteTemp = orig
	if n, err := st.ExportProjectKB(proj); err != nil || n != 1 {
		t.Fatalf("retry = (%d, %v), want (1, nil)", n, err)
	}
	if got := readTestFile(t, notePath); !strings.Contains(got, "Full body.") {
		t.Fatalf("retry published %q", got)
	}
}

// Without hard links, an editor's atomic save right before the publishing
// rename (after the last comparison and after the original was moved aside)
// is never replaced; the previous version is kept as a conflict copy, the
// conflict is reported, and a retry is clean.
func TestKBExportWithoutHardLinksKeepsSaveBeforePublish(t *testing.T) {
	f := newPublishFixture(t)
	withoutHardLinks(t)
	linkBefore := storedEntry(t, f.memPath, f.id)["kbFileHash"]
	theirs := strings.Replace(f.v1, "Step v1.", "Step theirs.", 1)
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if stage == kbStageAside && rel == "build/release-steps.md" {
			atomicSave(t, f.notePath, theirs)
		}
	})
	_, err := f.st.ExportProjectKB(f.proj)
	if !errors.Is(err, ErrKBExportConflict) || !strings.Contains(err.Error(), "release-steps.conflict-1.md") {
		t.Fatalf("export error = %v, want a conflict naming the kept copy", err)
	}
	if got := readTestFile(t, f.notePath); got != theirs {
		t.Fatalf("save before publish was replaced:\n%s", got)
	}
	if got := readTestFile(t, filepath.Join(filepath.Dir(f.notePath), "release-steps.conflict-1.md")); got != f.v1 {
		t.Fatalf("previous version not kept:\n%s", got)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
	if got := storedEntry(t, f.memPath, f.id)["kbFileHash"]; got != linkBefore {
		t.Fatalf("unpublished version recorded as synced: %v -> %v", linkBefore, got)
	}

	kbCommitHook = nil
	if _, err := f.st.ExportProjectKB(f.proj); err != nil {
		t.Fatalf("retry: %v", err)
	}
	want := []string{"Step theirs.", "Step v1.", "Step v2 local."}
	if got := contentsOf(f.st.ListForProject(f.proj)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after retry contents = %v, want %v", got, want)
	}
}
