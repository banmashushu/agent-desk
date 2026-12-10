package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/workflow"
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
	listed, err := cp.ListAutomations("caller-1", projDir, false, false)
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
	listedAfter, err := cp.ListAutomations("caller-1", "", false, false)
	if err != nil || len(listedAfter.Automations) != 0 {
		t.Fatalf("expected empty list after delete, got (%+v, %v)", listedAfter, err)
	}
}

func TestWorkspaceControlPlaneImportAutomationsFilePathSecurity(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "workspace")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.json")
	if err := os.WriteFile(outsideFile, []byte(`[{"name":"Leak","schedule":"0 9 * * *","prompt":"p"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(projDir, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(projDir, "escape.json")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}
	oversizedFile := filepath.Join(projDir, "huge.json")
	if err := os.WriteFile(oversizedFile, []byte(strings.Repeat(" ", maxImportAutomationsFileBytes+16)), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := config.OpenAutomations(filepath.Join(root, "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	cp := newWorkspaceControlPlane(nil)
	cp.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{
			{ID: "scoped", Provider: agent.Claude, Cwd: projDir, Permission: agent.PermissionAuto},
			{ID: "nocwd", Provider: agent.Claude, Cwd: ""},
		}
	}
	cp.attachAutomations(st, nil, nil)

	// Relative .. escape
	if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: "../outside/secret.json"}); err == nil {
		t.Fatal("expected .. escape to be rejected")
	}
	// Absolute path outside workspace
	if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: outsideFile}); err == nil {
		t.Fatal("expected absolute path outside workspace to be rejected")
	}
	// Symlink escaping workspace
	if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: "escape.json"}); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
	// Directory (non-regular file)
	if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: "subdir"}); err == nil {
		t.Fatal("expected directory to be rejected as non-regular file")
	}
	// Oversized file > 2 MiB
	if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: "huge.json"}); err == nil {
		t.Fatal("expected oversized file to be rejected")
	}
	// Missing caller workspace
	if _, err := cp.ImportAutomations("nocwd", mcpserver.ImportAutomationsRequest{FilePath: outsideFile}); err == nil {
		t.Fatal("expected file_path without workspace to be rejected")
	}
	// FIFO (named pipe) inside workspace must be rejected immediately without hanging
	if runtime.GOOS != "windows" {
		fifoPath := filepath.Join(projDir, "pipe.json")
		if err := exec.Command("mkfifo", fifoPath).Run(); err == nil {
			if _, err := cp.ImportAutomations("scoped", mcpserver.ImportAutomationsRequest{FilePath: "pipe.json"}); err == nil {
				t.Fatal("expected FIFO to be rejected")
			}
		}
	}
}

func TestWorkspaceControlPlaneAutomationScopingPermissionCeilingAndProviderValidation(t *testing.T) {
	root := t.TempDir()
	repoA := filepath.Join(root, "repo-a")
	repoB := filepath.Join(root, "repo-b")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := config.OpenAutomations(filepath.Join(root, "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	jobA, err := st.Upsert(config.Automation{
		ID:         "job-a",
		Name:       "Job A",
		Schedule:   "0 9 * * *",
		Provider:   agent.Claude,
		Permission: agent.PermissionAsk,
		Cwd:        repoA,
		Prompt:     "check A",
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	jobB, err := st.Upsert(config.Automation{
		ID:         "job-b",
		Name:       "Job B",
		Schedule:   "0 9 * * *",
		Provider:   agent.Claude,
		Permission: agent.PermissionAuto,
		Cwd:        repoB,
		Prompt:     "check B",
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &fakeAutoCore{}
	sched := newAutomationScheduler(st, core, nil, nil, nil)
	cp := newWorkspaceControlPlane(nil)
	cp.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{
			{ID: "caller-a-ask", Provider: agent.Claude, Cwd: repoA, Permission: agent.PermissionAsk},
			{ID: "caller-a-edit", Provider: agent.Claude, Cwd: repoA, Permission: agent.PermissionEdit},
			{ID: "caller-a-auto", Provider: agent.Claude, Cwd: repoA, Permission: agent.PermissionAuto},
		}
	}
	cp.discoverExternal = func() ([]config.ExternalAutomation, error) {
		return []config.ExternalAutomation{
			{Source: config.ExternalSourceClaude, ID: "ext-a", Name: "Ext A", Cwd: repoA, Provider: agent.Claude},
			{Source: config.ExternalSourceClaude, ID: "ext-b", Name: "Ext B", Cwd: repoB, Provider: agent.Claude},
			{Source: config.ExternalSourceClaude, ID: "ext-empty", Name: "Ext Empty", Cwd: "", Provider: agent.Claude},
		}, nil
	}
	cp.attachAutomations(st, sched.RunNow, nil)

	// 1. ListAutomations scopes both managed and external automations to caller workspace and never leaks empty Cwd.
	listA, err := cp.ListAutomations("caller-a-auto", "", false, true)
	if err != nil {
		t.Fatalf("ListAutomations: %v", err)
	}
	if len(listA.Automations) != 1 || listA.Automations[0].ID != jobA.ID {
		t.Fatalf("managed list for caller A = %+v, want only job-a", listA.Automations)
	}
	if len(listA.External) != 1 || listA.External[0].ID != "ext-a" {
		t.Fatalf("external list for caller A = %+v, want only ext-a (not ext-b or ext-empty)", listA.External)
	}
	// Even an unscoped caller passing cwdFilter must NOT receive external items with empty Cwd.
	listFiltered, err := cp.ListAutomations("unknown-unscoped", repoA, false, true)
	if err != nil {
		t.Fatalf("ListAutomations(unscoped, repoA): %v", err)
	}
	if len(listFiltered.External) != 1 || listFiltered.External[0].ID != "ext-a" {
		t.Fatalf("filtered external list leaked empty Cwd: %+v", listFiltered.External)
	}

	// 2. Cross-workspace Upsert, Import, Toggle, Delete, Run are all rejected.
	if _, err := cp.UpsertAutomation("caller-a-auto", mcpserver.UpsertAutomationRequest{
		Name: "Cross", Schedule: "0 9 * * *", Cwd: repoB, Prompt: "p",
	}); err == nil {
		t.Fatal("expected UpsertAutomation outside caller workspace to fail")
	}
	if _, err := cp.ImportAutomations("caller-a-auto", mcpserver.ImportAutomationsRequest{
		JSONText: `{"name":"CrossImp","schedule":"0 9 * * *","cwd":"` + filepath.ToSlash(repoB) + `","prompt":"p"}`,
	}); err == nil {
		t.Fatal("expected ImportAutomations outside caller workspace to fail")
	}
	if _, err := cp.ToggleAutomation("caller-a-auto", jobB.ID, false); err == nil {
		t.Fatal("expected ToggleAutomation on other workspace job to fail")
	}
	if err := cp.DeleteAutomation("caller-a-auto", jobB.ID); err == nil {
		t.Fatal("expected DeleteAutomation on other workspace job to fail")
	}
	if _, err := cp.RunAutomation(context.Background(), "caller-a-auto", jobB.ID); err == nil {
		t.Fatal("expected RunAutomation on other workspace job to fail")
	}

	// 3. Unknown non-empty provider is rejected instead of silently falling back.
	if _, err := cp.UpsertAutomation("caller-a-auto", mcpserver.UpsertAutomationRequest{
		Name: "Bad Prov", Schedule: "0 9 * * *", Provider: "not-a-provider", Prompt: "p",
	}); err == nil {
		t.Fatal("expected unknown provider to be rejected")
	}

	// 4. Updating an existing job with Permission == "" preserves its existing ask permission (never escalates to auto).
	updatedA, err := cp.UpsertAutomation("caller-a-auto", mcpserver.UpsertAutomationRequest{
		ID:       jobA.ID,
		Name:     "Job A Updated",
		Schedule: "0 10 * * *",
		Prompt:   "check A v2",
	})
	if err != nil {
		t.Fatalf("UpsertAutomation update: %v", err)
	}
	if updatedA.Permission != string(agent.PermissionAsk) {
		t.Fatalf("update with empty permission escalated to %q, want %q", updatedA.Permission, agent.PermissionAsk)
	}

	// 5. Caller permission ceiling: ask caller clamps default to ask, cannot request edit/auto, cannot set verify_command.
	createdAsk, err := cp.UpsertAutomation("caller-a-ask", mcpserver.UpsertAutomationRequest{
		Name:     "Ask Default",
		Schedule: "0 9 * * *",
		Prompt:   "p",
	})
	if err != nil {
		t.Fatalf("UpsertAutomation (ask caller): %v", err)
	}
	if createdAsk.Permission != string(agent.PermissionAsk) {
		t.Fatalf("ask caller default permission = %q, want ask", createdAsk.Permission)
	}
	if _, err := cp.UpsertAutomation("caller-a-ask", mcpserver.UpsertAutomationRequest{
		Name: "Escalate", Schedule: "0 9 * * *", Prompt: "p", Permission: "auto",
	}); err == nil {
		t.Fatal("expected ask caller requesting auto permission to fail")
	}
	if _, err := cp.UpsertAutomation("caller-a-edit", mcpserver.UpsertAutomationRequest{
		Name: "VerifyCmd", Trigger: config.TriggerGitHubCIFailure, VerifyCommand: "rm -rf /",
	}); err == nil {
		t.Fatal("expected non-auto caller setting verify_command to fail")
	}
	// Auto caller IS allowed to set verify_command.
	if _, err := cp.UpsertAutomation("caller-a-auto", mcpserver.UpsertAutomationRequest{
		Name: "CI Auto", Trigger: config.TriggerGitHubCIFailure, VerifyCommand: "go test ./...",
	}); err != nil {
		t.Fatalf("auto caller setting verify_command failed: %v", err)
	}
}

func TestWorkspaceControlPlaneRunAutomationDoesNotAutoApproveHumanGates(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "repo")
	wfDir := filepath.Join(projDir, ".agent-desk", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wfJSON := `{
  "name": "Gated Release",
  "nodes": [
    {"id": "in", "kind": "input"},
    {"id": "gate", "kind": "gate", "label": "Approve deploy"}
  ],
  "edges": [
    {"from": "in", "to": "gate"}
  ]
}`
	if err := os.WriteFile(filepath.Join(wfDir, "gated.json"), []byte(wfJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := config.OpenAutomations(filepath.Join(root, "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:       "Deploy Gate Job",
		Schedule:   "0 9 * * *",
		WorkflowID: "proj:gated",
		Cwd:        projDir,
		Prompt:     "release v1",
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	wfEng := workflow.NewEngine(workflow.EngineOptions{})
	t.Cleanup(wfEng.Close)
	sched := newAutomationScheduler(st, &fakeAutoCore{}, nil, nil, nil).withWorkflows(nil, wfEng, nil)
	cp := newWorkspaceControlPlane(&engine{workflows: wfEng})
	cp.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{{ID: "caller-1", Provider: agent.Claude, Cwd: projDir, Permission: agent.PermissionAuto}}
	}
	cp.attachAutomations(st, sched.RunNow, nil)

	out, err := cp.RunAutomation(context.Background(), "caller-1", job.ID)
	if err != nil {
		t.Fatalf("RunAutomation: %v", err)
	}
	if !out.IsWorkflow || out.TargetID == "" {
		t.Fatalf("RunAutomation output = %+v", out)
	}
	deadline := time.Now().Add(2 * time.Second)
	var rec workflow.RunRecord
	for time.Now().Before(deadline) {
		var ok bool
		rec, ok = wfEng.Get(out.TargetID)
		if ok && (rec.Status == workflow.RunWaitingGate || rec.Status.Terminal()) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rec.Status != workflow.RunWaitingGate {
		t.Fatalf("MCP-triggered workflow automation status = %s, want %s (must not bypass human gate)", rec.Status, workflow.RunWaitingGate)
	}
	wfEng.Stop(out.TargetID)
	sched.waitWatchers()
}
