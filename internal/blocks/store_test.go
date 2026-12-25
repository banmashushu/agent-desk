package blocks

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/dossier"
)

func TestCatalogStoreBlocksAndPlaybooksPersistence(t *testing.T) {
	dir := t.TempDir()
	bPath := filepath.Join(dir, "blocks.json")
	pPath := filepath.Join(dir, "playbooks.json")

	cat, err := OpenCatalog(bPath, pPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Save custom shell verification block and verify it merges into live Registry.
	savedBlk, err := cat.SaveBlock(CapabilityBlock{
		Name:        "MyGo Vet & Race Check",
		Category:    CategoryVerify,
		Description: "Run mygo vet and race tests",
		Executor: BlockExecutor{
			Kind:    ExecutorShell,
			Command: "go tool mygo vet . && go test -race ./...",
		},
	})
	if err != nil {
		t.Fatalf("SaveBlock: %v", err)
	}
	if savedBlk.ID == "" {
		t.Fatal("expected generated custom block ID")
	}

	// 2. Capture a dynamic ExecutionPlan as a reusable soft Playbook.
	plan := dossier.ExecutionPlan{
		ID:        "plan-1",
		DossierID: "dos-1",
		Rationale: "Verify Go race safety before review",
		Worktree:  true,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: BlockAnalyzeRoot, Title: "Trace", Goal: "Find race", Enabled: true, Status: dossier.StepDone},
			{ID: "s2", BlockID: BlockImplCode, Title: "Fix", Goal: "Add mutex", Enabled: true, Status: dossier.StepDone},
			{ID: "s3", BlockID: savedBlk.ID, Title: "Vet & Race", Goal: "Run race check", Enabled: true, Status: dossier.StepDone},
			{ID: "s4", BlockID: BlockDeliverReply, Title: "Skipped", Enabled: false, Status: dossier.StepSkipped},
		},
	}
	pb, err := cat.SavePlaybookFromPlan("Go Race Fix Recipe", "", plan, dossier.TaskBugfix)
	if err != nil {
		t.Fatalf("SavePlaybookFromPlan: %v", err)
	}
	if len(pb.RecommendedBlocks) != 3 {
		t.Fatalf("expected 3 enabled blocks saved into playbook, got %d", len(pb.RecommendedBlocks))
	}

	// 3. Reload from disk and verify both custom block and custom playbook persisted.
	cat2, err := OpenCatalog(bPath, pPath)
	if err != nil {
		t.Fatalf("reopen catalog: %v", err)
	}
	if _, ok := cat2.Registry().Get(savedBlk.ID); !ok {
		t.Fatalf("custom block %q missing after reload", savedBlk.ID)
	}
	if gotPB, ok := cat2.PlaybookByID(pb.ID); !ok || gotPB.Name != "Go Race Fix Recipe" {
		t.Fatalf("custom playbook missing after reload: %+v, %v", gotPB, ok)
	}

	// 4. Delete custom block & playbook; built-ins stay intact.
	if err := cat2.DeleteBlock(savedBlk.ID); err != nil {
		t.Fatal(err)
	}
	if err := cat2.DeletePlaybook(pb.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := cat2.Registry().Get(BlockAnalyzeRoot); !ok {
		t.Fatal("built-in block unexpectedly missing")
	}

	// 5. Corrupt file protection refuses overwrite.
	if err := os.WriteFile(bPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	cat3, err := OpenCatalog(bPath, pPath)
	if !errors.Is(err, ErrCorruptCatalog) {
		t.Fatalf("expected ErrCorruptCatalog, got %v", err)
	}
	if _, err := cat3.SaveBlock(CapabilityBlock{Name: "Test", Executor: BlockExecutor{Kind: ExecutorAgent, Provider: agent.Claude}}); !errors.Is(err, ErrCorruptCatalog) {
		t.Fatalf("expected SaveBlock refused on corrupt catalog, got %v", err)
	}
}
