package view

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestMemoryDraftAIPolishAndClearAll(t *testing.T) {
	r := newSettingsRig(t)
	memPath := filepath.Join(t.TempDir(), "memories.json")
	ms, err := config.OpenMemories(memPath)
	if err != nil {
		t.Fatal(err)
	}
	r.m.settings.hooks.Memories = ms
	proj := r.m.home
	d1, _, err := ms.AddDraft(config.MemoryEntry{
		Project:     proj,
		Scope:       config.MemoryScopeProject,
		Status:      config.MemoryStatusDraft,
		Category:    config.MemoryCategoryBuildTest,
		Title:       "go test: failed",
		Content:     "Failed: `go test ./...`\nError: missing flag",
		Fingerprint: "fp-polish-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ms.AddDraft(config.MemoryEntry{
		Project:     proj,
		Scope:       config.MemoryScopeProject,
		Status:      config.MemoryStatusDraft,
		Category:    config.MemoryCategoryPitfall,
		Title:       "second draft",
		Content:     "some content",
		Fingerprint: "fp-polish-2",
	})
	if err != nil {
		t.Fatal(err)
	}

	r.m.SetRefineMemoryDraft(func(_ context.Context, entry config.MemoryEntry) (config.MemoryEntry, error) {
		entry.Title = "测试需带 CGO_ENABLED=0"
		entry.Content = "场景：运行 view 单测。\n规范：使用 CGO_ENABLED=0 go test ./internal/view/..."
		return entry, nil
	})

	r.m.OpenMemoryHub()
	r.m.memDlg.project = proj
	r.m.memDlg.tab = memoryTabDrafts

	tt := ui.NewTester(r.m.Root, 1280, 900)
	tt.Frame()

	// Click AI Polish on d1: updates draft in store and opens Edit & Approve form.
	if err := tt.Click("polish " + d1.ID); err != nil {
		t.Fatalf("click AI Polish: %v", err)
	}
	tt.Frame()
	if !r.m.memDlg.adding || !r.m.memDlg.editingDraft || r.m.memDlg.title != "测试需带 CGO_ENABLED=0" {
		t.Fatalf("polish did not open prefilled edit form: adding=%v editingDraft=%v title=%q",
			r.m.memDlg.adding, r.m.memDlg.editingDraft, r.m.memDlg.title)
	}

	// Click Clear drafts to sweep all pending drafts.
	if err := tt.Click(locales.MemoryDraftClearAll()); err != nil {
		t.Fatalf("click Clear drafts: %v", err)
	}
	tt.Frame()
	if got := len(ms.ListDraftsForProject(proj)); got != 0 {
		t.Fatalf("remaining drafts after clear all = %d, want 0", got)
	}
}

func TestSidebarMessyTitleDetectionAndBatchRetitle(t *testing.T) {
	if !isMessySessionTitle("https://chowbus.atlassian.net/browse/POS-60536") {
		t.Fatal("expected Jira URL title to be marked messy")
	}
	if !isMessySessionTitle("https://gendo.chowbus.com/#/workorder/12345") {
		t.Fatal("expected Gendo URL title to be marked messy")
	}
	if !isMessySessionTitle("这是一个非常长的对话标题超过二十四个字符会被判定为需要整理") {
		t.Fatal("expected >24 rune title to be marked messy")
	}
	if isMessySessionTitle("排查工单60536小费失败") {
		t.Fatal("concise short title should NOT be marked messy")
	}

	core := newFakeCore()
	proj := "/repo/harbor"
	core.replace([]agent.Snapshot{
		{
			ID:       "s-url",
			Provider: agent.Claude,
			Title:    "https://chowbus.atlassian.net/browse/POS-60536",
			Cwd:      proj,
			Status:   agent.StatusDone,
			Items:    []agent.Item{{Kind: agent.ItemUser, Text: "https://chowbus.atlassian.net/browse/POS-60536"}},
		},
		{
			ID:       "s-clean",
			Provider: agent.Codex,
			Title:    "排查工单60536小费失败",
			Cwd:      proj,
			Status:   agent.StatusDone,
			Items:    []agent.Item{{Kind: agent.ItemUser, Text: "排查工单60536小费失败"}},
		},
	})
	m := NewModel(core)
	var retitled []string
	m.SetRetitleSession(func(_ context.Context, sessionID string) (string, error) {
		retitled = append(retitled, sessionID)
		_ = core.Rename(sessionID, "POS-60536 小费排查")
		return "POS-60536 小费排查", nil
	})

	stats := m.computeProjectStats([]sessionRow{
		{Snapshot: core.Sessions()[0], depth: 0},
		{Snapshot: core.Sessions()[1], depth: 0},
	})
	if len(stats.messyTitleIDs) != 1 || stats.messyTitleIDs[0] != "s-url" {
		t.Fatalf("messyTitleIDs = %v, want [s-url]", stats.messyTitleIDs)
	}

	m.batchRetitleProject(proj, stats.messyTitleIDs)
	if len(retitled) != 1 || retitled[0] != "s-url" {
		t.Fatalf("retitled = %v, want [s-url]", retitled)
	}
	if got := core.Sessions()[0].Title; got != "POS-60536 小费排查" {
		t.Fatalf("updated session title = %q, want POS-60536 小费排查", got)
	}
}
