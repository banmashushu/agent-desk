package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setKBCommitHook installs the commit hook for one test.
func setKBCommitHook(t *testing.T, fn func(stage kbCommitStage, rel string)) {
	t.Helper()
	kbCommitHook = fn
	t.Cleanup(func() { kbCommitHook = nil })
}

// setKBBeforeCommit runs fn at the check stage (before the target is
// compared with the plan).
func setKBBeforeCommit(t *testing.T, fn func(rel string)) {
	t.Helper()
	setKBCommitHook(t, func(stage kbCommitStage, rel string) {
		if stage == kbStageCheck {
			fn(rel)
		}
	})
}

func storedEntry(t *testing.T, memPath, id string) map[string]any {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, memPath)), &list); err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e["id"] == id {
			return e
		}
	}
	t.Fatalf("entry %s not stored", id)
	return nil
}

// A1: after an export, a teammate adds a custom frontmatter key and a
// comment and re-indents the body (which the parsed-field fingerprint cannot
// see). The file is no longer byte-identical to what Agent Desk wrote, so it
// wins on its own, and a later local JSON edit becomes a visible conflict
// instead of a rewrite that would drop the team's text.
func TestKBByteLevelTeamEditIsNeverTreatedAsOurs(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Upsert(MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: "Deploy order", Content: "Line one.\nLine two."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(proj, ".agent-desk", "kb", "build", "deploy-order.md")
	replaceInTestFile(t, notePath, "category: build\n", "category: build\nreviewers:\n  - alice\n# reviewed by infra\n")
	teamRaw := replaceInTestFile(t, notePath, "Line one.\nLine two.", "Line one.\n\n    Line two.")

	listed := st.ListForProject(proj)
	if len(listed) != 1 || listed[0].FilePath == "" || listed[0].Conflict {
		t.Fatalf("after team-only edit listed = %+v, want the Markdown copy", listed)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, notePath); got != teamRaw {
		t.Fatalf("export rewrote the team's file:\n%s", got)
	}

	// The UI form saves a fresh struct with the JSON entry's ID.
	if _, err := st.Upsert(MemoryEntry{ID: e.ID, Project: proj, Category: MemoryCategoryBuildTest, Title: "Deploy order", Content: "Line one changed locally."}); err != nil {
		t.Fatal(err)
	}
	listed = st.ListForProject(proj)
	if len(listed) != 2 || !listed[0].Conflict || !listed[1].Conflict {
		t.Fatalf("after local edit listed = %+v, want both copies as conflict", listed)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, notePath); got != teamRaw {
		t.Fatalf("export overwrote the team's file after a local edit:\n%s", got)
	}
	if raw := readTestFile(t, memPath); !strings.Contains(raw, "Line one changed locally.") {
		t.Fatalf("local edit lost:\n%s", raw)
	}
}

// A1: editing a Markdown-backed entry rewrites only the fields Agent Desk
// owns and keeps custom frontmatter and comments.
func TestPatchMarkdownKBFileKeepsUnknownFrontmatter(t *testing.T) {
	raw := "---\ntitle: \"Old\"\nowner: infra\nreviewers:\n  - alice\ntags:\n  - stale\n# keep this comment\ncategory: pitfall\n---\n\nOld body.\n"
	out := patchMarkdownKBFile(raw, MemoryEntry{Title: "New", Category: MemoryCategoryConvention, Content: "New body.", Tags: []string{"fresh"}})
	for _, want := range []string{"title: \"New\"", "category: convention", "owner: infra", "reviewers:\n  - alice", "# keep this comment", "  - \"fresh\"", "New body."} {
		if !strings.Contains(out, want) {
			t.Fatalf("patched file missing %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"Old body.", "stale", "\"Old\"", "category: pitfall"} {
		if strings.Contains(out, gone) {
			t.Fatalf("patched file still contains %q:\n%s", gone, out)
		}
	}
}

// A2: a file created at the planned path after planning is never replaced;
// the note moves to the next free name, link and index follow it, and the
// index and count of this same export include the other file too.
func TestKBExportCreateDoesNotReplaceFileCreatedAfterPlanning(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Upsert(MemoryEntry{Project: proj, Category: MemoryCategoryPitfall, Title: "Fresh note", Content: "Body from Agent Desk."})
	if err != nil {
		t.Fatal(err)
	}
	kbRoot := filepath.Join(proj, ".agent-desk", "kb")
	editorPath := filepath.Join(kbRoot, "pitfall", "fresh-note.md")
	editorRaw := "# Fresh note\n\nEditor draft saved meanwhile.\n"
	fired := false
	setKBBeforeCommit(t, func(rel string) {
		if rel == "pitfall/fresh-note.md" && !fired {
			fired = true
			writeTestFile(t, editorPath, editorRaw)
		}
	})

	n, err := st.ExportProjectKB(proj)
	if err != nil || n != 2 || !fired {
		t.Fatalf("ExportProjectKB = (%d, %v), hook fired=%v; want 2 entries", n, err, fired)
	}
	if got := readTestFile(t, editorPath); got != editorRaw {
		t.Fatalf("file created after planning was replaced:\n%s", got)
	}
	moved := filepath.Join(kbRoot, "pitfall", "fresh-note-2.md")
	if !strings.Contains(readTestFile(t, moved), "Body from Agent Desk.") {
		t.Fatalf("note not written to the next free name")
	}
	if got := storedEntry(t, memPath, e.ID)["kbPath"]; got != "pitfall/fresh-note-2.md" {
		t.Fatalf("stored kbPath = %v, want pitfall/fresh-note-2.md", got)
	}
	index := readTestFile(t, filepath.Join(kbRoot, "INDEX.md"))
	for _, link := range []string{"(pitfall/fresh-note.md)", "(pitfall/fresh-note-2.md)"} {
		if !strings.Contains(index, link) {
			t.Fatalf("INDEX.md missing %s:\n%s", link, index)
		}
	}
	fresh, err := OpenMemories(filepath.Join(t.TempDir(), "fresh.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := contentsOf(fresh.ListForProject(proj))
	want := []string{"Body from Agent Desk.", "Editor draft saved meanwhile."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("fresh store contents = %v, want %v", got, want)
	}
}

// A2: an update target that changes between planning and commit is not
// overwritten; the export reports a conflict without touching the link or the
// index, and a plain retry succeeds and shows both copies.
func TestKBExportUpdateIsBoundToCheckedVersion(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Upsert(MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: "Release steps", Content: "Step v1."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	kbRoot := filepath.Join(proj, ".agent-desk", "kb")
	notePath := filepath.Join(kbRoot, "build", "release-steps.md")
	indexPath := filepath.Join(kbRoot, "INDEX.md")
	linkBefore := storedEntry(t, memPath, e.ID)["kbFileHash"]
	indexBefore := readTestFile(t, indexPath)

	if _, err := st.Upsert(MemoryEntry{ID: e.ID, Project: proj, Category: MemoryCategoryBuildTest, Title: "Release steps", Content: "Step v2 local."}); err != nil {
		t.Fatal(err)
	}
	var teammate string
	setKBBeforeCommit(t, func(rel string) {
		if rel == "build/release-steps.md" && teammate == "" {
			teammate = replaceInTestFile(t, notePath, "Step v1.", "Step v2 teammate.")
		}
	})
	if _, err := st.ExportProjectKB(proj); !errors.Is(err, ErrKBExportConflict) {
		t.Fatalf("ExportProjectKB error = %v, want ErrKBExportConflict", err)
	}
	if got := readTestFile(t, notePath); got != teammate {
		t.Fatalf("concurrent change was overwritten:\n%s", got)
	}
	if got := storedEntry(t, memPath, e.ID)["kbFileHash"]; got != linkBefore {
		t.Fatalf("link updated despite conflict: %v -> %v", linkBefore, got)
	}
	if got := readTestFile(t, indexPath); got != indexBefore {
		t.Fatalf("index rewritten despite conflict:\n%s", got)
	}

	kbCommitHook = nil
	n, err := st.ExportProjectKB(proj)
	if err != nil || n != 1 {
		t.Fatalf("retry ExportProjectKB = (%d, %v), want (1, nil)", n, err)
	}
	if got := readTestFile(t, notePath); got != teammate {
		t.Fatalf("retry overwrote the teammate's file:\n%s", got)
	}
	listed := st.ListForProject(proj)
	want := []string{"Step v2 local.", "Step v2 teammate."}
	if got := contentsOf(listed); strings.Join(got, "|") != strings.Join(want, "|") || !listed[0].Conflict || !listed[1].Conflict {
		t.Fatalf("after retry listed = %+v, want both copies as conflict", listed)
	}
}

// A4: editing/approving a draft keeps its detection fingerprint, so replaying
// the same capture is deduplicated while a different failure is not.
func TestUpsertKeepsDraftDetectionFingerprint(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	captured := MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: "go test failed", Content: "Error: A", Fingerprint: "fp-detected-a"}
	d, added, err := st.AddDraft(captured)
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}
	// Same shape as the memory modal's "edit & approve" save.
	approved, err := st.Upsert(MemoryEntry{ID: d.ID, Project: proj, Status: MemoryStatusActive, Category: MemoryCategoryBuildTest, Title: "go test failed (edited)", Content: "Rewritten by the user."})
	if err != nil {
		t.Fatal(err)
	}
	if approved.Fingerprint != "fp-detected-a" || !approved.IsActive() {
		t.Fatalf("approved = %+v, want active with the detection fingerprint", approved)
	}
	if _, added, err := st.AddDraft(captured); err != nil || added {
		t.Fatalf("replayed capture = (%v, %v), want deduplicated", added, err)
	}
	other := captured
	other.Content, other.Fingerprint = "Error: B", "fp-detected-b"
	if _, added, err := st.AddDraft(other); err != nil || !added {
		t.Fatalf("different failure = (%v, %v), want a new draft", added, err)
	}
}
