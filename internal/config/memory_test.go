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
		Pinned:   true,
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	// Pending drafts must NOT be synced into rule files.
	if _, added, err := st.AddDraft(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryPitfall,
		Title:    "Unconfirmed draft pitfall",
		Content:  "Should stay in inbox until approved.",
	}); err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}

	n, err := st.SyncProjectRules(proj, MemorySyncTargets)
	if err != nil || n != 3 {
		t.Fatalf("SyncProjectRules = (%d, %v), want (3, nil)", n, err)
	}

	// Verify hand-written rules preserved, active entry present, draft excluded.
	for _, rel := range MemorySyncTargets {
		raw, err := os.ReadFile(filepath.Join(proj, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		if !strings.Contains(text, "Avoid field.TextArea PaddingY(8)") {
			t.Fatalf("%s missing synced memory:\n%s", rel, text)
		}
		if strings.Contains(text, "Unconfirmed draft pitfall") {
			t.Fatalf("%s leaked unconfirmed draft:\n%s", rel, text)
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

func TestMemoryDraftInboxDedupApproveAndIgnore(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	memPath := filepath.Join(dir, "memories.json")

	st, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}

	d1, added, err := st.AddDraft(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryPitfall,
		Title:    "Never run pkill agent-desk",
		Content:  "Use go tool mygo build -skip-dmg instead.",
		Source:   "auto:user-correction",
	})
	if err != nil || !added || !d1.IsDraft() {
		t.Fatalf("first AddDraft = (%+v, %v, %v)", d1, added, err)
	}
	if got := st.DraftCountForProject(proj); got != 1 {
		t.Fatalf("DraftCountForProject = %d, want 1", got)
	}
	if got := len(st.ListForProject(proj)); got != 0 {
		t.Fatalf("ListForProject should exclude drafts, got %d", got)
	}

	// Duplicate draft should be deduplicated.
	_, added2, err := st.AddDraft(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryPitfall,
		Title:    "Never run pkill agent-desk",
		Content:  "Use go tool mygo build -skip-dmg instead.",
	})
	if err != nil || added2 {
		t.Fatalf("duplicate AddDraft = (%v, %v), want (false, nil)", added2, err)
	}

	// Approve promotes draft to active.
	approved, err := st.ApproveDraft(d1.ID)
	if err != nil || !approved.IsActive() {
		t.Fatalf("ApproveDraft = (%+v, %v)", approved, err)
	}
	if st.DraftCountForProject(proj) != 0 || len(st.ListForProject(proj)) != 1 {
		t.Fatalf("after approve: drafts=%d active=%d", st.DraftCountForProject(proj), len(st.ListForProject(proj)))
	}

	// Second draft dismissed with rememberIgnore must stay ignored across restarts.
	d2, added, err := st.AddDraft(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryBuildTest,
		Title:    "Transient flaky test",
		Content:  "Ignore me forever.",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft d2 = (%v, %v)", added, err)
	}
	if err := st.DismissDraft(d2.ID, true); err != nil {
		t.Fatalf("DismissDraft: %v", err)
	}

	reopened, err := OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	_, addedAgain, err := reopened.AddDraft(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryBuildTest,
		Title:    "Transient flaky test",
		Content:  "Ignore me forever.",
	})
	if err != nil || addedAgain {
		t.Fatalf("ignored draft was re-added: (%v, %v)", addedAgain, err)
	}
}

func TestMarkdownKBExportLoadAndOverlay(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(proj, ".agent-desk", "kb", "architecture"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Hand-authored Markdown KB file committed in repo.
	mdNote := `---
title: "Single-goroutine actor model"
category: architecture
pinned: true
paths:
  - "internal/session/**"
tags: [actor, concurrency, session]
---

Each session owns one goroutine; external callers only read published snapshots.
`
	if err := os.WriteFile(filepath.Join(proj, ".agent-desk", "kb", "architecture", "actor-model.md"), []byte(mdNote), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryBuildTest,
		Title:    "Regenerate locales after JSON edit",
		Content:  "Run go tool mygo generate whenever locales/en.json or zh-Hans.json changes.",
		Paths:    []string{"locales/**"},
		Tags:     []string{"i18n", "locales"},
	}); err != nil {
		t.Fatal(err)
	}

	// ListForProject should overlay the Markdown KB note alongside JSON entry.
	listed := st.ListForProject(proj)
	if len(listed) != 2 {
		t.Fatalf("ListForProject len = %d, want 2: %+v", len(listed), listed)
	}
	if !listed[0].Pinned || listed[0].Title != "Single-goroutine actor model" {
		t.Fatalf("expected pinned KB note first, got %+v", listed[0])
	}

	// Exporting KB should write markdown files + INDEX.md without duplicating entries on reload.
	exported, err := st.ExportProjectKB(proj)
	if err != nil || exported != 2 {
		t.Fatalf("ExportProjectKB = (%d, %v), want (2, nil)", exported, err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".agent-desk", "kb", "INDEX.md")); err != nil {
		t.Fatalf("INDEX.md missing: %v", err)
	}
	afterExport := st.ListForProject(proj)
	if len(afterExport) != 2 {
		t.Fatalf("after export ListForProject len = %d, want 2 (no duplicates)", len(afterExport))
	}
}

func TestMatchPathGlobAndRankedSearchAndSessionContext(t *testing.T) {
	cases := []struct {
		pat, p string
		want   bool
	}{
		{"internal/view/**", "internal/view/chat.go", true},
		{"internal/view/**", "internal/view/sub/foo.go", true},
		{"internal/view/*.go", "internal/view/chat.go", true},
		{"internal/view/*.go", "internal/view/sub/chat.go", false},
		{"internal/view", "internal/view/sidebar.go", true},
		{"locales/**", "internal/view/sidebar.go", false},
	}
	for _, tc := range cases {
		if got := MatchPathGlob(tc.pat, tc.p); got != tc.want {
			t.Errorf("MatchPathGlob(%q, %q) = %v, want %v", tc.pat, tc.p, got, tc.want)
		}
	}

	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	st, err := OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Empty store must inject nothing (0 tokens).
	if ctx := st.BuildSessionContext(proj, "fix sidebar", nil); ctx != "" {
		t.Fatalf("empty store injected context: %q", ctx)
	}

	// Seed core rule + module pitfalls + global rule.
	mCore, _ := st.Upsert(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryBuildTest,
		Title:    "不要使用 pkill 重启桌面应用",
		Content:  "在 Agent Desk 内自举开发时，运行 go tool mygo build -skip-dmg。",
		Pinned:   true,
		Tags:     []string{"build", "自举"},
	})
	_, _ = st.Upsert(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryPitfall,
		Title:    "侧边栏子任务按钮定位规则",
		Content:  "kidToggle 必须放在 Hovered 动作之后，避免悬停图标将其左推。",
		Paths:    []string{"internal/view/sidebar*"},
		Tags:     []string{"sidebar", "侧边栏"},
	})
	_, _ = st.Upsert(MemoryEntry{
		Project:  proj,
		Category: MemoryCategoryArchitecture,
		Title:    "Quota refresh notification rule",
		Content:  "Notify quota subscribers once after wg.Wait, not per provider goroutine.",
		Paths:    []string{"internal/quota/**"},
		Tags:     []string{"quota"},
	})
	_, _ = st.Upsert(MemoryEntry{
		Scope:    MemoryScopeGlobal,
		Category: MemoryCategoryConvention,
		Title:    "Prefer atomic file writes",
		Content:  "Always write JSON state via WriteFileAtomic.",
	})

	// CJK + path search should put sidebar pitfall at top.
	hits := st.Search(proj, "修改侧边栏样式", []string{filepath.Join(proj, "internal/view/sidebar.go")}, 5)
	if len(hits) == 0 || hits[0].Title != "侧边栏子任务按钮定位规则" {
		t.Fatalf("expected sidebar pitfall first, got %+v", hits)
	}

	// BuildSessionContext should contain L0 core rule, L1 matched sidebar note, and L2 pointer for remaining notes.
	block := st.BuildSessionContext(proj, "帮我优化 internal/view/sidebar.go 的侧边栏折叠体验", nil)
	if !strings.Contains(block, "<project_knowledge>") || !strings.Contains(block, "不要使用 pkill") {
		t.Fatalf("missing L0 core rule in context:\n%s", block)
	}
	if !strings.Contains(block, "侧边栏子任务按钮定位规则") {
		t.Fatalf("missing L1 matched pitfall in context:\n%s", block)
	}
	if !strings.Contains(block, "memory_search") {
		t.Fatalf("missing L2 pointer in context:\n%s", block)
	}
	if len([]rune(block)) > maxSessionCtxRunes+100 {
		t.Fatalf("session context exceeded token budget: %d runes", len([]rune(block)))
	}

	// Verify Hits counter incremented on injected entry.
	for _, e := range st.ListForProject(proj) {
		if e.ID == mCore.ID && e.Hits < 1 {
			t.Fatalf("expected core entry Hits >= 1, got %d", e.Hits)
		}
	}
}
