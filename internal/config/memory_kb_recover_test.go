package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ① Publishing the new version fails after the original was moved aside
// (here: the prepared temp file vanished, a non-EEXIST error). The original
// is put back at its path, the error is returned, nothing is recorded as
// synced, the index is untouched, and a plain retry succeeds.
func TestKBExportPublishFailureAfterMoveRestoresOriginal(t *testing.T) {
	f := newPublishFixture(t)
	linkBefore := storedEntry(t, f.memPath, f.id)["kbFileHash"]
	indexBefore := readTestFile(t, f.indexPath)
	dir := filepath.Dir(f.notePath)
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if stage != kbStageAside || rel != "build/release-steps.md" {
			return
		}
		tmps, err := filepath.Glob(filepath.Join(dir, ".release-steps.md.*.tmp"))
		if err != nil || len(tmps) != 1 {
			t.Fatalf("prepared temp file = %v, %v", tmps, err)
		}
		if err := os.Remove(tmps[0]); err != nil {
			t.Fatal(err)
		}
	})

	_, err := f.st.ExportProjectKB(f.proj)
	if err == nil {
		t.Fatal("export reported success although the new version was never published")
	}
	if got := readTestFile(t, f.notePath); got != f.v1 {
		t.Fatalf("original not restored after failed publish:\n%s", got)
	}
	assertNoHiddenLeftovers(t, dir)
	if got := storedEntry(t, f.memPath, f.id)["kbFileHash"]; got != linkBefore {
		t.Fatalf("failed publish recorded as synced: %v -> %v", linkBefore, got)
	}
	if got := readTestFile(t, f.indexPath); got != indexBefore {
		t.Fatalf("index rewritten after failed publish:\n%s", got)
	}

	kbCommitHook = nil
	if n, err := f.st.ExportProjectKB(f.proj); err != nil || n != 1 {
		t.Fatalf("retry = (%d, %v), want (1, nil)", n, err)
	}
	if !strings.Contains(readTestFile(t, f.notePath), "Step v2 local.") {
		t.Fatalf("retry did not publish:\n%s", readTestFile(t, f.notePath))
	}
	assertNoHiddenLeftovers(t, dir)
}

// interruptedFixture exports "Step v1." and then leaves the file moved aside
// exactly as an export interrupted between the move and the publish would.
func interruptedFixture(t *testing.T) (publishFixture, string) {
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
	f.notePath = filepath.Join(f.proj, ".agent-desk", "kb", "build", "release-steps.md")
	f.indexPath = filepath.Join(f.proj, ".agent-desk", "kb", "INDEX.md")
	f.v1 = readTestFile(t, f.notePath)
	aside := filepath.Join(filepath.Dir(f.notePath), ".release-steps.md.4242"+kbAsideSuffix)
	if err := os.Rename(f.notePath, aside); err != nil {
		t.Fatal(err)
	}
	return f, aside
}

// ③ Interrupted after the move: reopening still shows the note and its link,
// and the next export puts the original bytes back at the original path and
// leaves no backup behind.
func TestKBInterruptedMoveIsRecoveredOnReopenAndRetry(t *testing.T) {
	f, aside := interruptedFixture(t)

	reopened, err := OpenMemories(f.memPath)
	if err != nil {
		t.Fatal(err)
	}
	if listed := reopened.ListForProject(f.proj); len(listed) != 1 || listed[0].Content != "Step v1." || listed[0].Conflict {
		t.Fatalf("after reopen listed = %+v, want the note in sync", listed)
	}
	fresh, err := OpenMemories(filepath.Join(t.TempDir(), "fresh.json"))
	if err != nil {
		t.Fatal(err)
	}
	if listed := fresh.ListForProject(f.proj); len(listed) != 1 || listed[0].Content != "Step v1." {
		t.Fatalf("fresh store listed = %+v, want the moved-aside note", listed)
	}

	n, err := reopened.ExportProjectKB(f.proj)
	if err != nil || n != 1 {
		t.Fatalf("retry export = (%d, %v), want (1, nil)", n, err)
	}
	if got := readTestFile(t, f.notePath); got != f.v1 {
		t.Fatalf("original bytes not restored at the original path:\n%s", got)
	}
	if _, err := os.Stat(aside); !os.IsNotExist(err) {
		t.Fatalf("aside file left behind: %v", err)
	}
	assertNoHiddenLeftovers(t, filepath.Dir(f.notePath))
	if got := storedEntry(t, f.memPath, f.id)["kbPath"]; got != "build/release-steps.md" {
		t.Fatalf("link lost: kbPath = %v", got)
	}
}

// ③ Interrupted after the move, and someone saved a new file at the path in
// the meantime: the newer file is never overwritten, the previous version is
// kept as a conflict copy, the recovery is reported, and a retry is clean.
func TestKBInterruptedMoveRecoveryKeepsNewerFile(t *testing.T) {
	f, aside := interruptedFixture(t)
	team := strings.Replace(f.v1, "Step v1.", "Step team.", 1)
	atomicSave(t, f.notePath, team)

	_, err := f.st.ExportProjectKB(f.proj)
	if !errors.Is(err, ErrKBRecoveredConflict) || !strings.Contains(err.Error(), "release-steps.conflict-1.md") {
		t.Fatalf("export error = %v, want ErrKBRecoveredConflict naming the copy", err)
	}
	if got := readTestFile(t, f.notePath); got != team {
		t.Fatalf("newer file was overwritten:\n%s", got)
	}
	if got := readTestFile(t, filepath.Join(filepath.Dir(f.notePath), "release-steps.conflict-1.md")); got != f.v1 {
		t.Fatalf("previous version not kept:\n%s", got)
	}
	if _, err := os.Stat(aside); !os.IsNotExist(err) {
		t.Fatalf("aside file left behind: %v", err)
	}

	if _, err := f.st.ExportProjectKB(f.proj); err != nil {
		t.Fatalf("retry: %v", err)
	}
	want := []string{"Step team.", "Step v1."}
	if got := contentsOf(f.st.ListForProject(f.proj)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after retry contents = %v, want %v", got, want)
	}
}

// The copy fallback never leaves a partial file that looks complete, and never
// deletes a file someone else put at the path.
func TestCopyNoClobberFailureNeverLeavesPartialOrDeletesOthers(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "note.md")
	shortWrite := func(f *os.File, data []byte) error {
		if _, err := f.Write(data[:len(data)/2]); err != nil {
			return err
		}
		return errors.New("simulated short write")
	}
	if err := copyNoClobber([]byte("complete body"), dst, shortWrite); err == nil {
		t.Fatal("short write reported as success")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial file left at the path: %v", err)
	}

	replacedThenFail := func(f *os.File, data []byte) error {
		if _, err := f.Write(data[:3]); err != nil {
			return err
		}
		atomicSave(t, dst, "theirs")
		return errors.New("simulated sync failure")
	}
	if err := copyNoClobber([]byte("complete body"), dst, replacedThenFail); err == nil {
		t.Fatal("failed copy reported as success")
	}
	if got := readTestFile(t, dst); got != "theirs" {
		t.Fatalf("someone else's file was removed or changed: %q", got)
	}

	if err := copyNoClobber([]byte("x"), dst, writeAllAndSync); !errors.Is(err, errKBTargetExists) {
		t.Fatalf("copy over an existing file = %v, want errKBTargetExists", err)
	}
	if err := linkNoClobber(filepath.Join(dir, "missing.tmp"), filepath.Join(dir, "other.md")); err == nil {
		t.Fatal("publishing a missing source reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "other.md")); !os.IsNotExist(err) {
		t.Fatalf("failed publish created the target: %v", err)
	}
}

func TestKBAsideTargetNames(t *testing.T) {
	cases := map[string]string{
		".release-steps.md.4242.kbprev": "release-steps.md",
		".a.b.md.1.kbprev":              "a.b.md",
		"release-steps.md":              "",
		".notes.txt.1.kbprev":           "",
		".release-steps.md.4242.tmp":    "",
	}
	for name, want := range cases {
		got, ok := kbAsideTarget(name)
		if (want != "") != ok || got != want {
			t.Errorf("kbAsideTarget(%q) = (%q, %v), want %q", name, got, ok, want)
		}
	}
}
