package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowsStoreSaveLoadDeleteAndCycleCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	store, err := OpenWorkflows(path)
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	if len(store.List()) != 0 {
		t.Fatalf("expected empty list, got %+v", store.List())
	}

	builtIns := BuiltInWorkflowGraphs([]string{"claude", "codex", "antigravity"})
	if len(builtIns) < 4 {
		t.Fatalf("expected 4 built-in workflows, got %d", len(builtIns))
	}
	for _, g := range builtIns {
		if WorkflowHasCycle(g) {
			t.Fatalf("built-in workflow %q has cycle", g.ID)
		}
	}

	// Save a copy of the roundtable template as a custom workflow.
	saved, err := store.Save(builtIns[0])
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.BuiltIn || saved.ID == builtIns[0].ID {
		t.Fatalf("expected custom copy with new ID, got %+v", saved)
	}

	// Reload from disk.
	reloaded, err := OpenWorkflows(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if list := reloaded.List(); len(list) != 1 || list[0].ID != saved.ID || len(list[0].Nodes) != len(builtIns[0].Nodes) {
		t.Fatalf("reloaded = %+v", list)
	}

	// Reject cyclic graph.
	cyclic := WorkflowGraph{
		Name: "Cycle",
		Nodes: []WorkflowNode{
			{ID: "a", Kind: NodeAgent, Title: "A"},
			{ID: "b", Kind: NodeAgent, Title: "B"},
		},
		Edges: []WorkflowEdge{
			{ID: "e1", From: "a", To: "b"},
			{ID: "e2", From: "b", To: "a"},
		},
	}
	if !WorkflowHasCycle(cyclic) {
		t.Fatal("expected WorkflowHasCycle true")
	}
	if _, err := store.Save(cyclic); err == nil {
		t.Fatal("expected cyclic workflow save to fail")
	}

	// Explicit bounded loop back-edge with condition is valid.
	boundedLoop := WorkflowGraph{
		Name:     "Test Fix Loop",
		Worktree: true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "Task"},
			{ID: "fix", Kind: NodeAgent, Title: "Fix", Provider: "claude", Worktree: true},
			{ID: "test", Kind: NodeShell, Title: "Test", Command: "go test ./..."},
		},
		Edges: []WorkflowEdge{
			{ID: "e1", From: "start", To: "fix"},
			{ID: "e2", From: "fix", To: "test"},
			{ID: "e3", From: "test", To: "fix", Condition: EdgeOnFailure, Loop: true, MaxIterations: 3},
		},
	}
	if WorkflowHasCycle(boundedLoop) {
		t.Fatal("expected bounded loop edge not to count as an invalid DAG cycle")
	}
	savedLoop, err := store.Save(boundedLoop)
	if err != nil {
		t.Fatalf("Save bounded loop failed: %v", err)
	}
	if !savedLoop.Worktree || !savedLoop.Edges[2].Loop || savedLoop.Edges[2].Condition != EdgeOnFailure {
		t.Fatalf("saved loop metadata lost: %+v", savedLoop)
	}
	if err := store.Delete(savedLoop.ID); err != nil {
		t.Fatalf("Delete saved loop: %v", err)
	}

	// Delete custom workflow.
	if err := store.Delete(saved.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(store.List()) != 0 {
		t.Fatalf("expected empty list after delete, got %+v", store.List())
	}
}

func TestMigrateLegacyTemplatesAndLoadProjectWorkflows(t *testing.T) {
	dir := t.TempDir()
	wf, err := OpenWorkflows(filepath.Join(dir, "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(dir, "templates.json")
	raw := `{"version":1,"templates":[` +
		`{"name":"Security pass","text":"Audit {task} for SQLi"},` +
		`{"name":"Quick polish","text":"Refine code style"}]}`
	if err := os.WriteFile(legacyPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := MigrateLegacyTemplates(legacyPath, wf)
	if err != nil || n != 2 {
		t.Fatalf("MigrateLegacyTemplates = (%d, %v), want (2, nil)", n, err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy templates.json to be renamed, err=%v", err)
	}
	if _, err := os.Stat(legacyPath + ".migrated"); err != nil {
		t.Fatalf("expected backup templates.json.migrated: %v", err)
	}

	saved := wf.List()
	if len(saved) != 2 {
		t.Fatalf("migrated workflows len = %d, want 2", len(saved))
	}
	if saved[0].Name != "Security pass" || !strings.Contains(saved[0].Nodes[1].Prompt, "{{task}}") || saved[0].Nodes[1].Provider != "auto" {
		t.Fatalf("unexpected migrated workflow[0]: %+v", saved[0])
	}
	if saved[1].Name != "Quick polish" || !strings.HasSuffix(saved[1].Nodes[1].Prompt, "{{task}}") {
		t.Fatalf("unexpected migrated workflow[1]: %+v", saved[1])
	}

	// Re-running migration when file is already moved is a safe no-op.
	if n2, err := MigrateLegacyTemplates(legacyPath, wf); err != nil || n2 != 0 {
		t.Fatalf("second migration = (%d, %v), want (0, nil)", n2, err)
	}

	// Project-tracked workflows in <repo>/.agent-desk/workflows/*.json load cleanly.
	proj := filepath.Join(dir, "repo")
	projDir := filepath.Join(proj, ".agent-desk", "workflows")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projGraph := WorkflowGraph{
		Name: "Repo Lint Loop",
		Nodes: []WorkflowNode{
			{ID: "in", Kind: NodeInput, Title: "Input"},
			{ID: "lint", Kind: NodeShell, Title: "Lint", Command: "go vet ./..."},
		},
		Edges: []WorkflowEdge{{ID: "e1", From: "in", To: "lint"}},
	}
	buf, _ := json.MarshalIndent(projGraph, "", "  ")
	if err := os.WriteFile(filepath.Join(projDir, "lint-loop.json"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded := LoadProjectWorkflows(proj)
	if len(loaded) != 1 || loaded[0].Name != "Repo Lint Loop" || loaded[0].ID != "proj:lint-loop" {
		t.Fatalf("LoadProjectWorkflows = %+v", loaded)
	}
}
