package desktop

import (
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestDetectSessionPitfallsFailFixClosedLoop(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "agent-desk")
	snap := agent.Snapshot{
		ID:    "sess-1",
		Title: "Fix sidebar toggle",
		Repo:  proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Fix the failing sidebar unit test"},
			{
				Kind:   agent.ItemTool,
				Title:  "CGO_ENABLED=0 go test ./internal/view/...",
				Failed: true,
				Text:   "--- FAIL: TestSidebarToggle (0.01s)\ninternal/view/sidebar_test.go:42: expected pill pinned right\nFAIL",
			},
			{
				Kind:  agent.ItemTool,
				Title: "edit_file internal/view/sidebar.go",
				Text:  "Updated internal/view/sidebar.go",
			},
			{
				Kind:   agent.ItemTool,
				Title:  "CGO_ENABLED=0 go test ./internal/view/...",
				Failed: false,
				Text:   "ok  agent-desk/internal/view 0.42s",
			},
			{
				Kind: agent.ItemAgent,
				Text: "Placed kidToggle after hovered actions so hover buttons no longer shift it left.",
			},
		},
	}

	drafts := detectSessionPitfalls(snap)
	if len(drafts) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(drafts), drafts)
	}
	d := drafts[0]
	if !d.IsDraft() {
		t.Fatalf("expected draft status, got %q", d.Status)
	}
	if d.Category != config.MemoryCategoryBuildTest {
		t.Fatalf("category = %q, want %q", d.Category, config.MemoryCategoryBuildTest)
	}
	if !strings.Contains(d.Content, "TestSidebarToggle") || !strings.Contains(d.Content, "kidToggle") {
		t.Fatalf("unexpected draft content:\n%s", d.Content)
	}
	if len(d.Paths) == 0 || d.Paths[0] != "internal/view/**" {
		t.Fatalf("paths = %v, want [internal/view/**]", d.Paths)
	}
}

func TestDetectSessionPitfallsIgnoresNoisyExploreFailure(t *testing.T) {
	snap := agent.Snapshot{
		ID:   "sess-2",
		Repo: "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Check where userSend lives"},
			{Kind: agent.ItemTool, Title: "rg -n userSend internal/", Failed: true, Text: "zsh:1: command not found: rg"},
			{Kind: agent.ItemTool, Title: "grep -rn userSend internal/", Failed: false, Text: "internal/session/queue.go:20"},
			{Kind: agent.ItemAgent, Text: "Found userSend in queue.go."},
		},
	}
	if drafts := detectSessionPitfalls(snap); len(drafts) != 0 {
		t.Fatalf("expected 0 drafts for noisy exploration failure, got %+v", drafts)
	}
}

func TestDetectSessionPitfallsUserCorrection(t *testing.T) {
	snap := agent.Snapshot{
		ID:    "sess-3",
		Title: "Local build",
		Repo:  "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "不要用 pkill 重启 agent-desk，以后统一用 go tool mygo build -skip-dmg。"},
			{Kind: agent.ItemAgent, Text: "好的，已记住。"},
		},
	}
	drafts := detectSessionPitfalls(snap)
	if len(drafts) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(drafts), drafts)
	}
	if drafts[0].Category != config.MemoryCategoryPitfall {
		t.Fatalf("category = %q, want pitfall", drafts[0].Category)
	}
	if !strings.Contains(drafts[0].Title, "不要用 pkill") {
		t.Fatalf("unexpected title: %q", drafts[0].Title)
	}

	// Questions should NOT trigger false positive user-correction drafts.
	qSnap := agent.Snapshot{
		ID:   "sess-4",
		Repo: "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "为什么不要用 pkill 重启？"},
		},
	}
	if got := detectSessionPitfalls(qSnap); len(got) != 0 {
		t.Fatalf("question triggered false draft: %+v", got)
	}
}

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
