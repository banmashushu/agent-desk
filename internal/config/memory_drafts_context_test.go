package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// A4: detectors reuse one title for different failures of the same command;
// each distinct fingerprint is its own draft, and only a replay of the same
// fingerprint is deduplicated.
func TestAddDraftDedupesByFingerprintNotTitle(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	title := "`go test ./internal/view/...` failed in internal/view"
	add := func(content, fp string) bool {
		t.Helper()
		_, added, err := st.AddDraft(MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: title, Content: content, Fingerprint: fp})
		if err != nil {
			t.Fatalf("AddDraft: %v", err)
		}
		return added
	}
	if !add("Error: nil map write in sidebar", "fp-a") {
		t.Fatal("first failure not added")
	}
	if !add("Error: index out of range in chat", "fp-b") {
		t.Fatal("second, different failure with the same title was dropped")
	}
	if add("Error: nil map write in sidebar (replayed)", "fp-a") {
		t.Fatal("replay of the same fingerprint was added again")
	}
	// Without an explicit fingerprint the content decides.
	if !add("Different auto-generated body", "") {
		t.Fatal("same title with different content was dropped")
	}
	if add("Different auto-generated body", "") {
		t.Fatal("identical title+content was added twice")
	}
	if got := st.DraftCountForProject(proj); got != 3 {
		t.Fatalf("DraftCountForProject = %d, want 3", got)
	}
}

// A4: legacy drafts saved without a fingerprint still dedupe by title.
func TestAddDraftLegacyEntryWithoutFingerprintDedupesByTitle(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	writeLegacyMemories(t, memPath, []map[string]any{{
		"id":        "draft-legacy",
		"project":   proj,
		"status":    "draft",
		"category":  "pitfall",
		"title":     "Legacy captured pitfall",
		"content":   "Old body.",
		"updatedAt": "2026-01-02T03:04:05Z",
	}})
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, added, err := st.AddDraft(MemoryEntry{Project: proj, Title: "Legacy captured pitfall", Content: "New body.", Fingerprint: "fp-new"}); err != nil || added {
		t.Fatalf("AddDraft over legacy title = (%v, %v), want (false, nil)", added, err)
	}
	if got := st.DraftCountForProject(proj); got != 1 {
		t.Fatalf("DraftCountForProject = %d, want 1", got)
	}
}

// blockPath makes atomic writes to path fail by putting a non-empty directory
// there; the returned func removes it again.
func blockPath(t *testing.T, path string) func() {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(path, "blocker"), "x")
	return func() {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// A5: a failed ignore-list write is reported, the draft stays retryable, and
// a successful retry survives a restart.
func TestDismissDraftIgnoreFailureIsReportedAndRetryable(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	ignoredPath := filepath.Join(dir, "memory-ignored.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	draft := MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: "Flaky", Content: "Ignore me."}
	d, added, err := st.AddDraft(draft)
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}

	unblock := blockPath(t, ignoredPath)
	if err := st.DismissDraft(d.ID, true); err == nil {
		t.Fatal("DismissDraft reported success although the ignore list could not be saved")
	}
	if got := st.DraftCountForProject(proj); got != 1 {
		t.Fatalf("draft removed despite failure: count = %d", got)
	}
	reopened, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.DraftCountForProject(proj); got != 1 {
		t.Fatalf("after failed ignore and restart: count = %d, want 1", got)
	}
	unblock()

	if err := st.DismissDraft(d.ID, true); err != nil {
		t.Fatalf("retry DismissDraft: %v", err)
	}
	reopened, err = OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.DraftCountForProject(proj); got != 0 {
		t.Fatalf("after successful ignore and restart: count = %d, want 0", got)
	}
	if _, added, err := reopened.AddDraft(draft); err != nil || added {
		t.Fatalf("ignored draft came back: (%v, %v)", added, err)
	}
}

// A5: when the ignore list is saved but the main file fails, the error is
// reported, the draft stays visible for a retry, and after the retry the
// draft neither stays in the main file nor comes back.
func TestDismissDraftMainFileFailureIsReportedAndRetryable(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")
	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	keep, _, err := st.AddDraft(MemoryEntry{Project: proj, Title: "Keep me", Content: "Still pending."})
	if err != nil {
		t.Fatal(err)
	}
	draft := MemoryEntry{Project: proj, Category: MemoryCategoryBuildTest, Title: "Noise", Content: "Ignore this one."}
	d, added, err := st.AddDraft(draft)
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}

	unblock := blockPath(t, memPath)
	if err := st.DismissDraft(d.ID, true); err == nil {
		t.Fatal("DismissDraft reported success although memories.json could not be saved")
	}
	if got := st.DraftCountForProject(proj); got != 2 {
		t.Fatalf("in-memory drafts after failure = %d, want 2 (retryable)", got)
	}
	unblock()

	if err := st.DismissDraft(d.ID, true); err != nil {
		t.Fatalf("retry DismissDraft: %v", err)
	}
	reopened, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	drafts := reopened.ListDraftsForProject(proj)
	if len(drafts) != 1 || drafts[0].ID != keep.ID {
		t.Fatalf("after retry and restart drafts = %+v, want only %q", drafts, keep.ID)
	}
	if _, added, err := reopened.AddDraft(draft); err != nil || added {
		t.Fatalf("ignored draft came back: (%v, %v)", added, err)
	}
}

var morePointerRE = regexp.MustCompile(`More KB notes \((\d+) more`)

// A6: the whole injected text — header, headings, lines, L2 pointer, closing
// tag — fits the rune budget even with very long CJK titles and many paths;
// core rules are placed first, and hits and the "N more" count only reflect
// entries that were actually displayed.
func TestBuildSessionContextBudgetsFinalText(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := 0; i < 8; i++ {
		paths = append(paths, fmt.Sprintf("internal/模块%d/深层目录/非常长的子目录名称/**", i))
	}
	type seeded struct {
		id, prefix string
	}
	var all []seeded
	for i := 0; i < 6; i++ {
		prefix := fmt.Sprintf("核心规则%02d", i)
		e, err := st.Upsert(MemoryEntry{
			Project: proj, Category: MemoryCategoryConvention, Pinned: true,
			Title:   prefix + strings.Repeat("长", 360-utf8.RuneCountInString(prefix)),
			Content: strings.Repeat("正文内容", 90),
			Paths:   paths,
		})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, seeded{e.ID, prefix})
	}
	for i := 0; i < 5; i++ {
		prefix := fmt.Sprintf("普通笔记%02d", i)
		e, err := st.Upsert(MemoryEntry{
			Project: proj, Category: MemoryCategoryPitfall,
			Title:   prefix + strings.Repeat("题", 360-utf8.RuneCountInString(prefix)),
			Content: "侧边栏 sidebar " + strings.Repeat("细节", 150),
			Paths:   []string{"internal/view/sidebar*"},
		})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, seeded{e.ID, prefix})
	}

	block := st.BuildSessionContext(proj, "帮我优化 internal/view/sidebar.go 的侧边栏", []string{filepath.Join(proj, "internal/view/sidebar.go")})
	if n := utf8.RuneCountInString(block); n > maxSessionCtxRunes {
		t.Fatalf("session context is %d runes, budget %d:\n%s", n, maxSessionCtxRunes, block)
	}
	if !strings.HasPrefix(block, "<project_knowledge>\n") || !strings.HasSuffix(block, "</project_knowledge>") {
		t.Fatalf("context not well formed:\n%s", block)
	}
	coreIdx := strings.Index(block, "Core rules:")
	if coreIdx < 0 {
		t.Fatalf("no core rule kept:\n%s", block)
	}
	if notesIdx := strings.Index(block, "Relevant notes:"); notesIdx >= 0 && notesIdx < coreIdx {
		t.Fatalf("notes placed before core rules:\n%s", block)
	}

	var shownLines []string
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, "- [") {
			shownLines = append(shownLines, line)
		}
	}
	if len(shownLines) == 0 {
		t.Fatalf("no entry displayed:\n%s", block)
	}
	m := morePointerRE.FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("missing L2 pointer:\n%s", block)
	}
	if more, _ := strconv.Atoi(m[1]); more != len(all)-len(shownLines) {
		t.Fatalf("pointer says %d more, want %d (total %d, displayed %d)", more, len(all)-len(shownLines), len(all), len(shownLines))
	}

	hits := map[string]int{}
	for _, e := range st.ListForProject(proj) {
		hits[e.ID] = e.Hits
	}
	for _, s := range all {
		shown := false
		for _, line := range shownLines {
			if strings.Contains(line, s.prefix) {
				shown = true
				break
			}
		}
		if shown != (hits[s.id] > 0) {
			t.Fatalf("entry %s shown=%v but hits=%d", s.prefix, shown, hits[s.id])
		}
	}
}
