package desktop

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
)

func TestWorkspaceControlPlaneAutomationsMCPAndHotReload(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	autoPath := filepath.Join(dir, "automations.json")
	st, err := config.OpenAutomations(autoPath)
	if err != nil {
		t.Fatal(err)
	}

	core := &fakeAutoCore{}
	sched := newAutomationScheduler(st, core, nil, nil, nil)
	var refreshes atomic.Int32

	cp := newWorkspaceControlPlane(nil)
	cp.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{{
			ID:       "caller-1",
			Provider: agent.Codex,
			Cwd:      projDir,
		}}
	}
	cp.attachAutomations(st, sched.RunNow, func() {
		refreshes.Add(1)
	})

	// 1. UpsertAutomation fills caller defaults (Cwd, Provider, Permission=auto, Enabled=true).
	created, err := cp.UpsertAutomation("caller-1", mcpserver.UpsertAutomationRequest{
		Name:         "Daily Digest",
		Schedule:     "0 9 * * 1-5",
		Prompt:       "summarize git changes",
		ReuseSession: true,
	})
	if err != nil {
		t.Fatalf("UpsertAutomation: %v", err)
	}
	if created.Cwd != projDir || created.Provider != string(agent.Codex) || created.Permission != string(agent.PermissionAuto) || !created.Enabled || !created.ReuseSession {
		t.Fatalf("created automation defaults mismatch: %+v", created)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("onChange refreshes = %d, want 1", refreshes.Load())
	}

	// 2. ImportAutomations from a relative JSON file inside the workspace + raw JSON text.
	extFile := filepath.Join(projDir, "external-cron.json")
	if err := os.WriteFile(extFile, []byte(`{
  "automations": [
    {"name": "Nightly Lint", "schedule": "0 2 * * *", "prompt": "run go vet"},
    {"name": "Daily Digest", "schedule": "0 9 * * 1-5", "prompt": "duplicate skipped"}
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	imp, err := cp.ImportAutomations("caller-1", mcpserver.ImportAutomationsRequest{
		FilePath: "external-cron.json",
		JSONText: `{"name": "Hourly Check", "schedule": "0 * * * *", "prompt": "check health", "enabled": false}`,
	})
	if err != nil {
		t.Fatalf("ImportAutomations: %v", err)
	}
	if imp.Added != 2 || imp.Updated != 0 || imp.Skipped != 1 {
		t.Fatalf("ImportAutomations = %+v, want added=2 updated=0 skipped=1", imp)
	}

	// 3. External script modifies automations.json directly -> ListAutomations & RunAutomation pick it up immediately.
	extDirect := `[
  {"id": "ext-direct-1", "name": "Direct Disk Job", "schedule": "*/5 * * * *", "cwd": "` + projDir + `", "prompt": "ping from disk", "provider": "codex"}
]`
	if err := os.WriteFile(autoPath, []byte(extDirect), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := cp.ListAutomations("caller-1", projDir, false)
	if err != nil {
		t.Fatalf("ListAutomations: %v", err)
	}
	if listed.FilePath != autoPath || len(listed.Automations) != 1 || listed.Automations[0].ID != "ext-direct-1" || !listed.Automations[0].Enabled {
		t.Fatalf("ListAutomations after external edit = %+v", listed)
	}

	// 4. Trigger externally added job via RunAutomation.
	runOut, err := cp.RunAutomation(context.Background(), "caller-1", "ext-direct-1")
	if err != nil {
		t.Fatalf("RunAutomation: %v", err)
	}
	if runOut.AutomationID != "ext-direct-1" || runOut.TargetID == "" || runOut.IsWorkflow {
		t.Fatalf("RunAutomation output = %+v", runOut)
	}

	// 5. Toggle and Delete.
	toggled, err := cp.ToggleAutomation("caller-1", "ext-direct-1", false)
	if err != nil || toggled.Enabled {
		t.Fatalf("ToggleAutomation = (%+v, %v)", toggled, err)
	}
	if err := cp.DeleteAutomation("caller-1", "ext-direct-1"); err != nil {
		t.Fatalf("DeleteAutomation: %v", err)
	}
	listedAfter, err := cp.ListAutomations("caller-1", "", false)
	if err != nil || len(listedAfter.Automations) != 0 {
		t.Fatalf("expected empty list after delete, got (%+v, %v)", listedAfter, err)
	}
}
