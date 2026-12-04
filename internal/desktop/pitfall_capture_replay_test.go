package desktop

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func failFixSnapshot(proj, failText string) agent.Snapshot {
	return agent.Snapshot{
		ID:    "sess-replay",
		Title: "Fix sidebar toggle",
		Repo:  proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Fix the failing sidebar unit test"},
			{Kind: agent.ItemTool, Title: "CGO_ENABLED=0 go test ./internal/view/...", Failed: true, Text: failText},
			{Kind: agent.ItemTool, Title: "edit_file internal/view/sidebar.go", Text: "Updated internal/view/sidebar.go"},
			{Kind: agent.ItemTool, Title: "CGO_ENABLED=0 go test ./internal/view/...", Failed: false, Text: "ok  agent-desk/internal/view 0.42s"},
			{Kind: agent.ItemAgent, Text: "Placed kidToggle after hovered actions so hover buttons no longer shift it left."},
		},
	}
}

// A draft captured by the real detector, then edited and approved the way the
// memory modal saves it (fresh struct, no fingerprint), must not come back
// when the same turn is captured again; a different failure still does.
func TestCapturedDraftEditApproveThenReplayIsDeduplicated(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "agent-desk")
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	cp := newWorkspaceControlPlane(nil)
	cp.attachStores(mem, nil)

	first := failFixSnapshot(proj, "--- FAIL: TestSidebarToggle (0.01s)\ninternal/view/sidebar_test.go:42: expected pill pinned right\nFAIL")
	cp.captureTurnPitfalls(first)
	drafts := mem.ListDraftsForProject(proj)
	if len(drafts) != 1 || drafts[0].Fingerprint == "" {
		t.Fatalf("captured drafts = %+v, want 1 with a fingerprint", drafts)
	}
	d := drafts[0]
	approved, err := mem.Upsert(config.MemoryEntry{
		ID: d.ID, Project: proj, Status: config.MemoryStatusActive, Category: d.Category,
		Title: d.Title + " (edited)", Content: "Keep kidToggle after the hovered actions.",
		Paths: d.Paths, Tags: d.Tags, Source: "Dev session",
	})
	if err != nil {
		t.Fatal(err)
	}
	if approved.Fingerprint != d.Fingerprint {
		t.Fatalf("edit-approve changed the detection fingerprint %q -> %q", d.Fingerprint, approved.Fingerprint)
	}

	cp.captureTurnPitfalls(first)
	if got := mem.DraftCountForProject(proj); got != 0 {
		t.Fatalf("replayed capture re-entered the inbox: drafts = %d", got)
	}

	second := failFixSnapshot(proj, "--- FAIL: TestSidebarCollapse (0.01s)\ninternal/view/sidebar_test.go:77: collapsed width mismatch\nFAIL")
	cp.captureTurnPitfalls(second)
	if got := mem.DraftCountForProject(proj); got != 1 {
		t.Fatalf("different failure drafts = %d, want 1", got)
	}
}
