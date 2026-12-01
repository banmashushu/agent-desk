package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryStoreCRUDAndNonDestructiveThreeEngineSync(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-populate CLAUDE.md with hand-written user rules.
	claudePath := filepath.Join(proj, "CLAUDE.md")
	if err := os.WriteFile(claudePath, []byte("# Hand-written rules\nAlways use gofmt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.Upsert(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryPitfall,
		Title:    "Avoid field.TextArea PaddingY(8)",
		Content:  "Use ui.TextAreaBase directly for single-pill composer alignment.",
		Source:   "Composer polish",
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	n, err := st.SyncProjectRules(proj, MemorySyncTargets)
	if err != nil || n != 3 {
		t.Fatalf("SyncProjectRules = (%d, %v), want (3, nil)", n, err)
	}

	// Verify hand-written rules preserved AND managed block present in all 3 files.
	for _, rel := range MemorySyncTargets {
		raw, err := os.ReadFile(filepath.Join(proj, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		if !strings.Contains(text, "Avoid field.TextArea PaddingY(8)") {
			t.Fatalf("%s missing synced memory:\n%s", rel, text)
		}
		if rel == "CLAUDE.md" && !strings.Contains(text, "Always use gofmt.") {
			t.Fatalf("CLAUDE.md lost hand-written rules:\n%s", text)
		}
	}

	// Update memory and re-sync: managed block replaces in place without duplication.
	m1.Content = "Updated rule text."
	if _, err := st.Upsert(m1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncProjectRules(proj, []string{"CLAUDE.md"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(claudePath)
	if strings.Count(string(raw), memoryBlockStart) != 1 || !strings.Contains(string(raw), "Updated rule text.") {
		t.Fatalf("CLAUDE.md re-sync duplicated or missed update:\n%s", string(raw))
	}
}
