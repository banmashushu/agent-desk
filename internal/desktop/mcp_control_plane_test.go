package desktop

import (
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestWorkspaceControlPlaneBlackboardPersistenceAndMemorySearch(t *testing.T) {
	dir := t.TempDir()
	boardPath := filepath.Join(dir, "blackboard.json")

	cp := newWorkspaceControlPlane(nil)
	cp.attachBlackboard(boardPath)
	if err := cp.KVSet("root-1", "schema", `{"v":1}`); err != nil {
		t.Fatalf("KVSet: %v", err)
	}
	if val, ok, err := cp.KVGet("root-1", "schema"); err != nil || !ok || val != `{"v":1}` {
		t.Fatalf("KVGet = (%q, %v, %v)", val, ok, err)
	}

	// Reopen a fresh control plane pointing at the same file: state survives restart.
	cp2 := newWorkspaceControlPlane(nil)
	cp2.attachBlackboard(boardPath)
	val, ok, err := cp2.KVGet("root-1", "schema")
	if err != nil || !ok || val != `{"v":1}` {
		t.Fatalf("after restart KVGet = (%q, %v, %v), want persisted value", val, ok, err)
	}
	listed, err := cp2.KVList("root-1")
	if err != nil || listed["schema"] != `{"v":1}` {
		t.Fatalf("after restart KVList = (%v, %v)", listed, err)
	}

	// Verify captureTurnPitfalls files drafts and SearchMemory returns only active entries.
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(dir, "repo")
	_, _ = mem.Upsert(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryConvention,
		Title:    "Always run mygo generate after editing locales",
		Content:  "Run go tool mygo generate whenever en.json or zh-Hans.json changes.",
	})
	cp2.attachStores(mem, nil)

	cp2.captureTurnPitfalls(agent.Snapshot{
		ID:    "s1",
		Title: "Correction",
		Repo:  proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "不要用 pkill 重启，统一用 mygo build"},
		},
	})
	if got := mem.DraftCountForProject(proj); got != 1 {
		t.Fatalf("DraftCountForProject = %d, want 1", got)
	}

	// SearchMemory with empty session (project="") searches all active entries, never drafts.
	hits, err := cp2.SearchMemory("", "pkill")
	if err != nil {
		t.Fatalf("SearchMemory: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("draft leaked into SearchMemory: %+v", hits)
	}
	hits2, err := cp2.SearchMemory("", "locales")
	if err != nil || len(hits2) != 1 {
		t.Fatalf("SearchMemory(locales) = (%+v, %v), want 1 hit", hits2, err)
	}
}

// MCP memory_save only accepts the supported categories (or their aliases);
// an unknown value is refused before anything is stored.
func TestSaveMemoryRejectsUnknownCategory(t *testing.T) {
	mem, err := config.OpenMemories(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	cp := newWorkspaceControlPlane(nil)
	cp.attachStores(mem, nil)

	_, err = cp.SaveMemory("s1", "misc", "Title", "Body")
	if err == nil || !strings.Contains(err.Error(), "unknown memory category") {
		t.Fatalf("SaveMemory(misc) error = %v, want unknown category", err)
	}
	// A known alias passes the category check; it then fails only because this
	// fake control plane has no session to resolve a workspace from.
	_, err = cp.SaveMemory("s1", "arch", "Title", "Body")
	if err == nil || strings.Contains(err.Error(), "unknown memory category") {
		t.Fatalf("SaveMemory(arch) error = %v, want a non-category error", err)
	}
	if got := len(mem.ListForProject("")); got != 0 {
		t.Fatalf("rejected memory was stored: %d entries", got)
	}
}
