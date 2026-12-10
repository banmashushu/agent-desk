package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeAutomationWorkspace struct {
	fakeWorkspacePlane
	items   map[string]AutomationInfo
	deleted []string
	ran     []string
}

func (f *fakeAutomationWorkspace) ListAutomations(_, _ string, _, _ bool) (AutomationListOutput, error) {
	out := AutomationListOutput{FilePath: "/tmp/automations.json"}
	for _, item := range f.items {
		out.Automations = append(out.Automations, item)
	}
	return out, nil
}

func (f *fakeAutomationWorkspace) UpsertAutomation(_ string, req UpsertAutomationRequest) (AutomationInfo, error) {
	id := req.ID
	if id == "" {
		id = "auto-new"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	info := AutomationInfo{
		ID:         id,
		Name:       req.Name,
		Trigger:    "cron",
		Schedule:   req.Schedule,
		Permission: "auto",
		Cwd:        req.Cwd,
		Prompt:     req.Prompt,
		Enabled:    enabled,
	}
	f.items[id] = info
	return info, nil
}

func (f *fakeAutomationWorkspace) ImportAutomations(_ string, req ImportAutomationsRequest) (ImportAutomationsOutput, error) {
	return ImportAutomationsOutput{
		Added:    len(req.Automations),
		FilePath: "/tmp/automations.json",
		Automations: []AutomationInfo{
			{ID: "auto-imp-1", Name: "Imported Job", Schedule: "0 9 * * *", Permission: "auto", Enabled: true},
		},
	}, nil
}

func (f *fakeAutomationWorkspace) ToggleAutomation(_, id string, enabled bool) (AutomationInfo, error) {
	info := f.items[id]
	info.ID = id
	info.Enabled = enabled
	f.items[id] = info
	return info, nil
}

func (f *fakeAutomationWorkspace) DeleteAutomation(_, id string) error {
	delete(f.items, id)
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeAutomationWorkspace) RunAutomation(_ context.Context, _, id string) (RunAutomationOutput, error) {
	f.ran = append(f.ran, id)
	return RunAutomationOutput{AutomationID: id, Name: f.items[id].Name, TargetID: "sess-run-1"}, nil
}

func TestAutomationMCPToolsAndPlanModeGuard(t *testing.T) {
	ws := &fakeAutomationWorkspace{
		fakeWorkspacePlane: fakeWorkspacePlane{kv: map[string]string{}},
		items:              map[string]AutomationInfo{},
	}
	srv, err := Start(Options{
		Workspace: ws,
		SessionPolicy: func(sessionID string) SessionPolicy {
			return SessionPolicy{PlanMode: sessionID == "plan-sess"}
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	rw := connectMCP(t, srv, "rw-sess")
	defer rw.Close()

	upsertRes, err := rw.CallTool(ctx, &mcp.CallToolParams{
		Name: "upsert_automation",
		Arguments: map[string]any{
			"name":     "Morning Sync",
			"schedule": "0 9 * * 1-5",
			"prompt":   "summarize git log",
		},
	})
	if err != nil || upsertRes.IsError {
		t.Fatalf("upsert_automation = (%+v, %v)", upsertRes, err)
	}

	impRes, err := rw.CallTool(ctx, &mcp.CallToolParams{
		Name: "import_automations",
		Arguments: map[string]any{
			"automations": []map[string]any{
				{"name": "Imported Job", "schedule": "0 10 * * *", "prompt": "check deps"},
			},
		},
	})
	if err != nil || impRes.IsError {
		t.Fatalf("import_automations = (%+v, %v)", impRes, err)
	}

	listRes, err := rw.CallTool(ctx, &mcp.CallToolParams{Name: "list_automations"})
	if err != nil || listRes.IsError || !strings.Contains(resultText(listRes), "Morning Sync") {
		t.Fatalf("list_automations = (%+v, %v)", listRes, err)
	}

	toggleRes, err := rw.CallTool(ctx, &mcp.CallToolParams{
		Name:      "toggle_automation",
		Arguments: map[string]any{"id": "auto-new", "enabled": false},
	})
	if err != nil || toggleRes.IsError || ws.items["auto-new"].Enabled {
		t.Fatalf("toggle_automation = (%+v, %v)", toggleRes, err)
	}

	runRes, err := rw.CallTool(ctx, &mcp.CallToolParams{
		Name:      "run_automation",
		Arguments: map[string]any{"id": "auto-new"},
	})
	if err != nil || runRes.IsError || len(ws.ran) != 1 || ws.ran[0] != "auto-new" {
		t.Fatalf("run_automation = (%+v, %v)", runRes, err)
	}

	delRes, err := rw.CallTool(ctx, &mcp.CallToolParams{
		Name:      "delete_automation",
		Arguments: map[string]any{"id": "auto-new"},
	})
	if err != nil || delRes.IsError || len(ws.deleted) != 1 || ws.deleted[0] != "auto-new" {
		t.Fatalf("delete_automation = (%+v, %v)", delRes, err)
	}

	// Plan mode must allow read-only list_automations and block all mutating tools.
	plan := connectMCP(t, srv, "plan-sess")
	defer plan.Close()
	if res, err := plan.CallTool(ctx, &mcp.CallToolParams{Name: "list_automations"}); err != nil || res.IsError {
		t.Fatalf("list_automations should work in Plan mode: (%+v, %v)", res, err)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"upsert_automation", map[string]any{"name": "X", "schedule": "0 9 * * *", "prompt": "p"}},
		{"import_automations", map[string]any{"json_text": "[]"}},
		{"toggle_automation", map[string]any{"id": "a", "enabled": true}},
		{"delete_automation", map[string]any{"id": "a"}},
		{"run_automation", map[string]any{"id": "a"}},
	} {
		res, err := plan.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err == nil && !res.IsError {
			t.Fatalf("expected %s to be blocked in Plan mode, got %+v", tc.name, res)
		}
	}
}
