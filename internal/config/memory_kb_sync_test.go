package config

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func replaceInTestFile(t *testing.T, path, old, repl string) string {
	t.Helper()
	text := readTestFile(t, path)
	if !strings.Contains(text, old) {
		t.Fatalf("%s does not contain %q:\n%s", path, old, text)
	}
	text = strings.Replace(text, old, repl, 1)
	writeTestFile(t, path, text)
	return text
}

// writeLegacyMemories writes a memories.json in the pre-KB-link format (no
// kbPath / kbSyncFingerprint fields).
func writeLegacyMemories(t *testing.T, path string, entries []map[string]any) {
	t.Helper()
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(raw))
}

func contentsOf(entries []MemoryEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Content)
	}
	sort.Strings(out)
	return out
}

// A1: legacy JSON → export → teammate edits the Markdown body → reopen,
// search, and re-export must keep the teammate's text, including frontmatter
// keys and hand-written content Agent Desk does not understand.
func TestKBExportKeepsExternalMarkdownEditFromLegacyJSON(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	writeLegacyMemories(t, memPath, []map[string]any{{
		"id":        "mem-legacy-1",
		"project":   proj,
		"category":  "pitfall",
		"title":     "Avoid stale cache",
		"content":   "Original body from JSON.",
		"updatedAt": "2026-01-02T03:04:05Z",
	}})

	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.ExportProjectKB(proj)
	if err != nil || n != 1 {
		t.Fatalf("first ExportProjectKB = (%d, %v), want (1, nil)", n, err)
	}
	notePath := filepath.Join(proj, ".agent-desk", "kb", "pitfall", "avoid-stale-cache.md")
	if !strings.Contains(readTestFile(t, notePath), "Original body from JSON.") {
		t.Fatalf("exported note missing JSON body")
	}
	if raw := readTestFile(t, memPath); !strings.Contains(raw, `"kbPath": "pitfall/avoid-stale-cache.md"`) {
		t.Fatalf("export did not record the KB link in JSON:\n%s", raw)
	}

	// A teammate edits the body and adds a frontmatter key and an appendix.
	replaceInTestFile(t, notePath, "Original body from JSON.", "Teammate rewrote this body.\n\nHand-written appendix.")
	edited := replaceInTestFile(t, notePath, "category: pitfall\n", "category: pitfall\nowner: team-infra\n")

	st2, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	listed := st2.ListForProject(proj)
	if len(listed) != 1 {
		t.Fatalf("ListForProject len = %d, want 1: %+v", len(listed), listed)
	}
	if got := listed[0]; got.Content != "Teammate rewrote this body.\n\nHand-written appendix." || got.FilePath == "" || got.Conflict {
		t.Fatalf("listed entry = %+v, want the teammate's Markdown copy", got)
	}
	hits := st2.Search(proj, "teammate", nil, 5)
	if len(hits) == 0 || !strings.Contains(hits[0].Content, "Teammate rewrote") {
		t.Fatalf("Search(teammate) = %+v, want the edited body", hits)
	}

	n2, err := st2.ExportProjectKB(proj)
	if err != nil || n2 != 1 {
		t.Fatalf("re-export = (%d, %v), want (1, nil)", n2, err)
	}
	if got := readTestFile(t, notePath); got != edited {
		t.Fatalf("re-export rewrote the teammate's file:\n--- got ---\n%s\n--- want ---\n%s", got, edited)
	}
	st3, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if listed := st3.ListForProject(proj); len(listed) != 1 || !strings.Contains(listed[0].Content, "Teammate rewrote") {
		t.Fatalf("after re-export ListForProject = %+v", listed)
	}
	if raw := readTestFile(t, memPath); !strings.Contains(raw, "Original body from JSON.") {
		t.Fatalf("local JSON copy was dropped:\n%s", raw)
	}
}

// A1: a legacy JSON entry whose title matches a Markdown file with different
// content (written by an older version, then edited) cannot tell which side
// changed: both copies stay visible as a conflict and nothing is overwritten.
func TestKBLegacySameTitleDifferentBodyIsVisibleConflict(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	notePath := filepath.Join(proj, ".agent-desk", "kb", "pitfall", "avoid-stale-cache.md")
	md := "---\ntitle: \"Avoid stale cache\"\ncategory: pitfall\nsource: \"manual\"\n---\n\nTeammate version of the note.\n"
	writeTestFile(t, notePath, md)
	writeLegacyMemories(t, memPath, []map[string]any{{
		"id":        "mem-legacy-2",
		"project":   proj,
		"category":  "pitfall",
		"title":     "Avoid stale cache",
		"content":   "My local version.",
		"updatedAt": "2026-01-02T03:04:05Z",
	}})

	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	listed := st.ListForProject(proj)
	if len(listed) != 2 || !listed[0].Conflict || !listed[1].Conflict {
		t.Fatalf("ListForProject = %+v, want both copies flagged as conflict", listed)
	}
	want := []string{"My local version.", "Teammate version of the note."}
	if got := contentsOf(listed); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("listed contents = %v, want %v", got, want)
	}

	n, err := st.ExportProjectKB(proj)
	if err != nil || n != 1 {
		t.Fatalf("ExportProjectKB = (%d, %v), want (1, nil)", n, err)
	}
	if got := readTestFile(t, notePath); got != md {
		t.Fatalf("conflicting Markdown was overwritten:\n%s", got)
	}
	index := readTestFile(t, filepath.Join(proj, ".agent-desk", "kb", "INDEX.md"))
	if !strings.Contains(index, "conflict") {
		t.Fatalf("INDEX.md does not surface the conflict:\n%s", index)
	}
	st2, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := contentsOf(st2.ListForProject(proj)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after reopen contents = %v, want %v", got, want)
	}
}

// A1: after a link exists, a local-only edit wins and is exported to the same
// file; when both sides change, both are kept and the file is not touched.
func TestKBLinkedLocalEditWinsAndDoubleEditConflicts(t *testing.T) {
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
	notePath := filepath.Join(proj, ".agent-desk", "kb", "build", "release-steps.md")

	listed := st.ListForProject(proj)
	if len(listed) != 1 || listed[0].ID != e.ID {
		t.Fatalf("ListForProject after export = %+v", listed)
	}
	local := listed[0]
	local.Content = "Step v2."
	if _, err := st.Upsert(local); err != nil {
		t.Fatal(err)
	}
	if listed := st.ListForProject(proj); len(listed) != 1 || listed[0].Content != "Step v2." {
		t.Fatalf("local edit not shown: %+v", listed)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readTestFile(t, notePath), "Step v2.") {
		t.Fatalf("local edit not exported to the linked file:\n%s", readTestFile(t, notePath))
	}
	if entries, _ := filepath.Glob(filepath.Join(proj, ".agent-desk", "kb", "build", "*.md")); len(entries) != 1 {
		t.Fatalf("export created extra files: %v", entries)
	}

	// Both sides change.
	local = st.ListForProject(proj)[0]
	local.Content = "Step v3 local."
	if _, err := st.Upsert(local); err != nil {
		t.Fatal(err)
	}
	teammate := replaceInTestFile(t, notePath, "Step v2.", "Step v3 teammate.")
	listed = st.ListForProject(proj)
	want := []string{"Step v3 local.", "Step v3 teammate."}
	if got := contentsOf(listed); len(listed) != 2 || strings.Join(got, "|") != strings.Join(want, "|") || !listed[0].Conflict || !listed[1].Conflict {
		t.Fatalf("double edit listed = %+v, want both copies as conflict", listed)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, notePath); got != teammate {
		t.Fatalf("conflict export overwrote the teammate's file:\n%s", got)
	}
	if raw := readTestFile(t, memPath); !strings.Contains(raw, "Step v3 local.") {
		t.Fatalf("local conflict copy lost:\n%s", raw)
	}
}

// A2: a new JSON note whose slug collides with an existing hand-written file
// (or with another note in the same export) gets its own free path; existing
// and unrelated files stay byte-identical and INDEX.md links every file.
func TestKBExportPlansUniqueTargetsAroundExistingFiles(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	kbRoot := filepath.Join(proj, ".agent-desk", "kb")
	ciPath := filepath.Join(kbRoot, "build", "ci.md")
	ciMD := "---\ntitle: \"CI checklist\"\ncategory: build\npinned: true\nowner: release-team\n---\n\nRun the full CI checklist before tagging.\n"
	writeTestFile(t, ciPath, ciMD)
	scratchPath := filepath.Join(kbRoot, "notes", "handwritten.md")
	scratchMD := "# Scratch\n\nFree-form team notes.\n"
	writeTestFile(t, scratchPath, scratchMD)

	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []MemoryEntry{
		{Project: proj, Category: MemoryCategoryBuildTest, Title: "CI", Content: "Run go vet in CI before pushing."},
		{Project: proj, Category: MemoryCategoryBuildTest, Title: "ci", Content: "Second CI note body."},
	} {
		if _, err := st.Upsert(e); err != nil {
			t.Fatal(err)
		}
	}

	n, err := st.ExportProjectKB(proj)
	if err != nil || n != 4 {
		t.Fatalf("ExportProjectKB = (%d, %v), want (4, nil)", n, err)
	}
	if got := readTestFile(t, ciPath); got != ciMD {
		t.Fatalf("hand-written build/ci.md was overwritten:\n%s", got)
	}
	if got := readTestFile(t, scratchPath); got != scratchMD {
		t.Fatalf("unrelated Markdown was rewritten:\n%s", got)
	}
	var newBodies []string
	for _, name := range []string{"ci-2.md", "ci-3.md"} {
		raw := readTestFile(t, filepath.Join(kbRoot, "build", name))
		switch {
		case strings.Contains(raw, "Run go vet in CI before pushing."):
			newBodies = append(newBodies, "vet")
		case strings.Contains(raw, "Second CI note body."):
			newBodies = append(newBodies, "second")
		}
	}
	sort.Strings(newBodies)
	if strings.Join(newBodies, ",") != "second,vet" {
		t.Fatalf("new notes not written to distinct files: %v", newBodies)
	}
	index := readTestFile(t, filepath.Join(kbRoot, "INDEX.md"))
	for _, link := range []string{"(build/ci.md)", "(build/ci-2.md)", "(build/ci-3.md)", "(notes/handwritten.md)"} {
		if !strings.Contains(index, link) {
			t.Fatalf("INDEX.md missing %s:\n%s", link, index)
		}
	}

	// Re-export is stable: no new files.
	if n2, err := st.ExportProjectKB(proj); err != nil || n2 != 4 {
		t.Fatalf("re-export = (%d, %v), want (4, nil)", n2, err)
	}
	if _, err := os.Stat(filepath.Join(kbRoot, "build", "ci-4.md")); !os.IsNotExist(err) {
		t.Fatalf("re-export allocated another file: %v", err)
	}

	// A brand-new personal store reads every distinct body back from the repo.
	fresh, err := OpenMemories(filepath.Join(t.TempDir(), "fresh.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := contentsOf(fresh.ListForProject(proj))
	want := []string{"Free-form team notes.", "Run go vet in CI before pushing.", "Run the full CI checklist before tagging.", "Second CI note body."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("fresh store contents = %v, want %v", got, want)
	}
}

// A3: unknown categories are refused at the storage boundary; aliases still
// work.
func TestMemoryCategoryValidationAtStorageBoundary(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(MemoryEntry{Project: proj, Category: "misc", Title: "T", Content: "C"}); err == nil {
		t.Fatal("Upsert accepted an unknown category")
	}
	if _, _, err := st.AddDraft(MemoryEntry{Project: proj, Category: "misc", Title: "T", Content: "C"}); err == nil {
		t.Fatal("AddDraft accepted an unknown category")
	}
	if got := len(st.ListForProject(proj)) + st.DraftCountForProject(proj); got != 0 {
		t.Fatalf("rejected entries were stored: %d", got)
	}
	cases := map[MemoryCategory]MemoryCategory{
		"":             MemoryCategoryPitfall,
		"arch":         MemoryCategoryArchitecture,
		"CI":           MemoryCategoryBuildTest,
		" Convention ": MemoryCategoryConvention,
		"gotcha":       MemoryCategoryPitfall,
	}
	for in, want := range cases {
		saved, err := st.Upsert(MemoryEntry{Project: proj, Category: in, Title: "Alias " + string(in), Content: "Body " + string(in)})
		if err != nil || saved.Category != want {
			t.Fatalf("Upsert(category %q) = (%q, %v), want %q", in, saved.Category, err, want)
		}
	}
}

// A3: a legacy entry with an unknown category is listed and exported as a
// pitfall, every exported file stays inside the KB root, and the stored JSON
// keeps the original value so it can be recovered.
func TestKBExportLegacyUnknownCategoryStaysInsideRoot(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	writeLegacyMemories(t, memPath, []map[string]any{{
		"id":        "mem-legacy-misc",
		"project":   proj,
		"category":  "misc",
		"title":     "Legacy misc note",
		"content":   "Kept from an older build.",
		"updatedAt": "2026-01-02T03:04:05Z",
	}})
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	listed := st.ListForProject(proj)
	if len(listed) != 1 || listed[0].Category != MemoryCategoryPitfall {
		t.Fatalf("legacy entry listed as %+v, want pitfall", listed)
	}
	if n, err := st.ExportProjectKB(proj); err != nil || n != 1 {
		t.Fatalf("ExportProjectKB = (%d, %v), want (1, nil)", n, err)
	}
	kbRoot := filepath.Join(proj, ".agent-desk", "kb")
	if _, err := os.Stat(filepath.Join(kbRoot, "pitfall", "legacy-misc-note.md")); err != nil {
		t.Fatalf("legacy entry not exported under pitfall/: %v", err)
	}
	// Invariant: the export created nothing in the project outside the KB root.
	err = filepath.WalkDir(proj, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !pathWithin(kbRoot, p) {
			t.Errorf("export wrote outside the KB root: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if raw := readTestFile(t, memPath); !strings.Contains(raw, `"category": "misc"`) {
		t.Fatalf("original legacy category not preserved:\n%s", raw)
	}
}

func TestKBTitleWithQuotesRoundTripsWithoutSpuriousEdit(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(MemoryEntry{
		Project: proj, Category: MemoryCategoryConvention,
		Title: `Say "hi" in logs`, Content: "Body.", Paths: []string{`a "b"/**`}, Pinned: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExportProjectKB(proj); err != nil {
		t.Fatal(err)
	}
	listed := st.ListForProject(proj)
	if len(listed) != 1 || listed[0].FilePath != "" || listed[0].Conflict || listed[0].Title != `Say "hi" in logs` {
		t.Fatalf("round-tripped entry = %+v, want the in-sync JSON copy", listed)
	}
}
