package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestWorkflowNodeResolvesPermissionForTheSelectedProvider(t *testing.T) {
	for _, tc := range []struct {
		set  string
		want agent.Permission
	}{{"", agent.PermissionAsk}, {"edit", agent.PermissionEdit}, {"unknown", agent.PermissionPlan}} {
		n := WorkflowNode{Permission: tc.set}
		got := n.AgentPermission(agent.Codex, func(p agent.Provider) agent.Permission {
			if tc.set != "" || p != agent.Codex {
				t.Fatalf("unexpected default lookup for %q, provider %q", tc.set, p)
			}
			return agent.PermissionAsk
		})
		if got != tc.want {
			t.Fatalf("permission %q resolved to %q, want %q", tc.set, got, tc.want)
		}
	}
}

func TestLegacyMigrationKeepsEachTemplateAcrossAnArchiveRetry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workflows.json")
	wf, err := OpenWorkflows(path)
	if err != nil {
		t.Fatal(err)
	}
	personal, err := wf.Save(WorkflowGraph{Name: "Review", Nodes: []WorkflowNode{{ID: "input", Kind: NodeInput}}})
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "templates.json")
	raw := `{"templates":[{"name":"Review","text":"Review {task}"},{"name":"review","text":"Explain {task}"},{"name":"Review","text":"Review {task}"}]}`
	if err := os.WriteFile(legacy, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	backup := legacy + ".migrated"
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	n, err := MigrateLegacyTemplates(legacy, wf)
	if err == nil || n != 3 {
		t.Fatalf("first migration = %d, %v; want 3 saved and an archive error", n, err)
	}
	stored := wf.List()
	if len(stored) != 4 || stored[0].ID != personal.ID || len(stored[0].Nodes) != 1 {
		t.Fatalf("personal workflow was replaced or a template was lost: %+v", stored)
	}
	ids := map[string]bool{personal.ID: true}
	for i, want := range []string{"Review {{task}}", "Explain {{task}}", "Review {{task}}"} {
		g := stored[i+1]
		if ids[g.ID] || len(g.Nodes) != 2 || g.Nodes[1].Prompt != want {
			t.Fatalf("template %d: %+v", i, g)
		}
		ids[g.ID] = true
	}
	stored[1].Name = "Edited before retry"
	if _, err := wf.Save(stored[1]); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	wf, err = OpenWorkflows(path)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := MigrateLegacyTemplates(legacy, wf); err != nil || n != 0 {
		t.Fatalf("retry = %d, %v; want only the archive step", n, err)
	}
	if saved := wf.List(); len(saved) != 4 || saved[1].Name != "Edited before retry" {
		t.Fatalf("retry changed saved workflows: %+v", saved)
	}
	if archived, err := os.ReadFile(backup); err != nil || string(archived) != raw {
		t.Fatalf("backup = %q, %v", archived, err)
	}
}

func TestLegacyMigrationReloadsTheCombinedCapacityOfBothOldStores(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workflows.json")
	var graphs []WorkflowGraph
	for i := range 60 {
		id := fmt.Sprintf("existing-%d", i)
		graphs = append(graphs, WorkflowGraph{ID: id, Name: id, Nodes: []WorkflowNode{{ID: "in", Kind: NodeInput}}})
	}
	raw, err := json.Marshal(map[string]any{"workflows": graphs})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var templates []map[string]string
	for i := range 50 {
		templates = append(templates, map[string]string{"name": fmt.Sprintf("legacy-%d", i), "text": "Task {task}"})
	}
	raw, err = json.Marshal(map[string]any{"templates": templates})
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "templates.json")
	if err := os.WriteFile(legacy, raw, 0600); err != nil {
		t.Fatal(err)
	}
	wf, err := OpenWorkflows(path)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := MigrateLegacyTemplates(legacy, wf); err != nil || n != 50 {
		t.Fatalf("migration = %d, %v; want 50 templates", n, err)
	}
	reopened, err := OpenWorkflows(path)
	if err != nil || len(reopened.List()) != 110 {
		t.Fatalf("reload = %d workflows, %v; want all 110", len(reopened.List()), err)
	}
}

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
	copy, err := wf.Save(loaded[0])
	if err != nil || copy.ID == loaded[0].ID || copy.FromProject {
		t.Fatalf("saving a local copy shadows the repository workflow: %+v, %v", copy, err)
	}
}

func TestWorkflowsHotReloadAndSaveCheckedConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	wf, err := OpenWorkflows(path)
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	v1, err := wf.Save(WorkflowGraph{
		Name: "Deploy Pipeline",
		Nodes: []WorkflowNode{
			{ID: "in", Kind: NodeInput, Title: "Input"},
			{ID: "build", Kind: NodeShell, Title: "Build", Command: "go build ./..."},
		},
		Edges: []WorkflowEdge{{ID: "e1", From: "in", To: "build"}},
	})
	if err != nil {
		t.Fatalf("Save v1: %v", err)
	}
	v1FP := WorkflowGraphFingerprint(v1)

	// Simulate an external editor / agent updating workflows.json directly on disk
	// (adding a gate + deploy step to v1 AND adding a second workflow).
	v2 := v1.Clone()
	v2.Nodes = append(v2.Nodes,
		WorkflowNode{ID: "gate", Kind: NodeGate, Title: "Confirm Deploy 02"},
		WorkflowNode{ID: "deploy", Kind: NodeShell, Title: "Deploy", Command: "echo deploy"},
	)
	v2.Edges = append(v2.Edges,
		WorkflowEdge{ID: "e2", From: "build", To: "gate"},
		WorkflowEdge{ID: "e3", From: "gate", To: "deploy"},
	)
	extFile := workflowFile{
		Version: workflowsVersion,
		Workflows: []WorkflowGraph{
			v2,
			{
				ID:   "ext-second",
				Name: "External Second",
				Nodes: []WorkflowNode{
					{ID: "in", Kind: NodeInput, Title: "In"},
				},
			},
		},
	}
	raw, err := json.MarshalIndent(extFile, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. List() transparently hot-reloads the new 4-node definition and second workflow.
	listed := wf.List()
	if len(listed) != 2 {
		t.Fatalf("hot-reloaded len = %d, want 2", len(listed))
	}
	if len(listed[0].Nodes) != 4 || listed[0].Nodes[2].ID != "gate" {
		t.Fatalf("expected hot-reloaded 4-node graph with gate, got %+v", listed[0].Nodes)
	}

	// 2. SaveChecked with stale v1 fingerprint refuses to overwrite external edits.
	staleEdit := v1.Clone()
	staleEdit.Description = "stale UI edit"
	if _, err := wf.SaveChecked(staleEdit, v1FP); !errors.Is(err, ErrWorkflowConflict) {
		t.Fatalf("SaveChecked with stale fingerprint = %v, want ErrWorkflowConflict", err)
	}
	// Verify disk definition was NOT clobbered.
	afterConflict := wf.List()
	if len(afterConflict[0].Nodes) != 4 {
		t.Fatalf("external 4-node edit was clobbered after conflict: %+v", afterConflict[0].Nodes)
	}

	// 3. Saving a different workflow preserves the external edits to v2 & ext-second.
	if _, err := wf.Save(WorkflowGraph{
		Name:  "Brand New",
		Nodes: []WorkflowNode{{ID: "in", Kind: NodeInput, Title: "In"}},
	}); err != nil {
		t.Fatalf("Save third workflow: %v", err)
	}
	all := wf.List()
	if len(all) != 3 || len(all[0].Nodes) != 4 {
		t.Fatalf("expected all 3 workflows with v2 intact, got %+v", all)
	}
}

func TestWorkflowGraphFingerprintNormalizesEmptySlices(t *testing.T) {
	a := WorkflowGraph{
		ID:          "wf-fp",
		Name:        "Single Step",
		BuiltIn:     true,
		FromProject: true,
		Nodes:       []WorkflowNode{{ID: "in", Kind: NodeInput, Title: "Task"}},
		Edges:       nil,
	}
	b := WorkflowGraph{
		ID:    "wf-fp",
		Name:  "Single Step",
		Nodes: []WorkflowNode{{ID: "in", Kind: NodeInput, Title: "Task"}},
		Edges: []WorkflowEdge{},
	}
	if WorkflowGraphFingerprint(a) != WorkflowGraphFingerprint(b) {
		t.Fatalf("expected identical fingerprint for nil vs empty Edges and transient flags")
	}
	b.Nodes[0].Title = "Updated Task"
	if WorkflowGraphFingerprint(a) == WorkflowGraphFingerprint(b) {
		t.Fatalf("expected different fingerprint after node edit")
	}

	// Semantic fingerprint ignores pure canvas coordinate moves (X, Y) while
	// still detecting meaningful node/edge changes.
	moved := a.Clone()
	moved.Nodes[0].X = 320
	moved.Nodes[0].Y = 180
	if WorkflowGraphFingerprint(a) == WorkflowGraphFingerprint(moved) {
		t.Fatal("expected WorkflowGraphFingerprint to include X/Y coordinates for canvas conflict guard")
	}
	if WorkflowGraphSemanticFingerprint(a) != WorkflowGraphSemanticFingerprint(moved) {
		t.Fatal("expected WorkflowGraphSemanticFingerprint to ignore X/Y coordinate tweaks")
	}
	if WorkflowGraphSemanticFingerprint(a) == WorkflowGraphSemanticFingerprint(b) {
		t.Fatal("expected WorkflowGraphSemanticFingerprint to change when node definition changes")
	}
}
