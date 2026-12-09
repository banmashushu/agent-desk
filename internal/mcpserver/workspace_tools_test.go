package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeWorkspacePlane struct {
	memories      []MemoryHit
	kv            map[string]string
	diff          string
	wfRun         WorkflowRunInfo
	rerunFromNode string
	rerunNote     string
	ciRuns        []CIRunSummary
	ciLogs        string
}

func (f *fakeWorkspacePlane) SearchMemory(_, q string) ([]MemoryHit, error) {
	var out []MemoryHit
	for _, m := range f.memories {
		if q == "" || strings.Contains(strings.ToLower(m.Title+m.Content), strings.ToLower(q)) {
			out = append(out, m)
		}
	}
	return out, nil
}
func (f *fakeWorkspacePlane) SaveMemory(_, cat, title, content string) (MemoryHit, error) {
	hit := MemoryHit{ID: "mem-1", Category: cat, Title: title, Content: content}
	f.memories = append(f.memories, hit)
	return hit, nil
}
func (f *fakeWorkspacePlane) KVGet(_, key string) (string, bool, error) {
	v, ok := f.kv[key]
	return v, ok, nil
}
func (f *fakeWorkspacePlane) KVSet(_, key, value string) error {
	if f.kv == nil {
		f.kv = map[string]string{}
	}
	f.kv[key] = value
	return nil
}
func (f *fakeWorkspacePlane) KVList(_ string) (map[string]string, error) { return f.kv, nil }
func (f *fakeWorkspacePlane) AgentDiff(_, _ string) (string, error)      { return f.diff, nil }
func (f *fakeWorkspacePlane) RunWorkflow(_ context.Context, _, wfID, _ string, _ bool) (WorkflowRunInfo, error) {
	f.wfRun = WorkflowRunInfo{RunID: "run-99", WorkflowID: wfID, WorkflowName: "CI Auto-Fix", Status: "running"}
	return f.wfRun, nil
}
func (f *fakeWorkspacePlane) RerunWorkflow(_ context.Context, _, runID, fromNodeID, note string) (WorkflowRunInfo, error) {
	if f.wfRun.RunID != runID {
		return WorkflowRunInfo{}, mcp.ResourceNotFoundError(runID)
	}
	f.rerunFromNode = fromNodeID
	f.rerunNote = note
	f.wfRun.Status = "running"
	return f.wfRun, nil
}
func (f *fakeWorkspacePlane) WorkflowStatus(_ string) (WorkflowRunInfo, error) { return f.wfRun, nil }
func (f *fakeWorkspacePlane) CancelWorkflow(_, runID string) (WorkflowRunInfo, error) {
	if f.wfRun.RunID != runID {
		return WorkflowRunInfo{}, mcp.ResourceNotFoundError(runID)
	}
	f.wfRun.Status = "cancelled"
	return f.wfRun, nil
}
func (f *fakeWorkspacePlane) ListCIRuns(_ context.Context, _, _ string, _ int) ([]CIRunSummary, error) {
	return f.ciRuns, nil
}
func (f *fakeWorkspacePlane) FailedCILogs(_ context.Context, _ string, _ int64) (string, error) {
	return f.ciLogs, nil
}

func TestWorkspaceControlPlaneTools(t *testing.T) {
	ws := &fakeWorkspacePlane{
		diff:   "a.go | 2 +-",
		ciRuns: []CIRunSummary{{RunID: 77, WorkflowName: "CI", Branch: "main", Conclusion: "failure"}},
		ciLogs: "FAIL TestX",
	}
	planMode := false
	srv, err := Start(Options{
		Workspace: ws,
		SessionPolicy: func(string) SessionPolicy {
			return SessionPolicy{PlanMode: planMode}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx := context.Background()
	cs := connectMCP(t, srv, "parent-1")
	defer cs.Close()

	// Save & search memory.
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "memory_save",
		Arguments: map[string]any{
			"category": "build",
			"title":    "Run mygo generate",
			"content":  "Always regenerate locales after editing JSON",
		},
	}); err != nil {
		t.Fatalf("memory_save: %v", err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "memory_search",
		Arguments: map[string]any{"query": "locales"},
	})
	if err != nil || res.IsError || !strings.Contains(resultText(res), "Run mygo generate") {
		t.Fatalf("memory_search = (%+v, %v)", res, err)
	}

	// Blackboard KV set/get/list.
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shared_kv_set",
		Arguments: map[string]any{"key": "schema", "value": `{"v":2}`},
	}); err != nil {
		t.Fatalf("shared_kv_set: %v", err)
	}
	kvRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shared_kv_get",
		Arguments: map[string]any{"key": "schema"},
	})
	if err != nil || kvRes.IsError || !strings.Contains(resultText(kvRes), `{"v":2}`) {
		t.Fatalf("shared_kv_get = (%+v, %v)", kvRes, err)
	}

	// Child diff, GitHub CI runs & logs.
	diffRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_agent_diff",
		Arguments: map[string]any{"agent_id": "child-1"},
	})
	if err != nil || diffRes.IsError || !strings.Contains(resultText(diffRes), "a.go") {
		t.Fatalf("get_agent_diff = (%+v, %v)", diffRes, err)
	}
	ciRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "github_ci_logs",
		Arguments: map[string]any{"run_id": 77},
	})
	if err != nil || ciRes.IsError || !strings.Contains(resultText(ciRes), "FAIL TestX") {
		t.Fatalf("github_ci_logs = (%+v, %v)", ciRes, err)
	}

	// Run workflow allowed in normal mode, blocked in Plan mode.
	wfRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "run_workflow",
		Arguments: map[string]any{"workflow_id": "ci-autofix", "task": "fix CI"},
	})
	if err != nil || wfRes.IsError || !strings.Contains(resultText(wfRes), "run-99") {
		t.Fatalf("run_workflow = (%+v, %v)", wfRes, err)
	}
	cancelRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "cancel_workflow",
		Arguments: map[string]any{"run_id": "run-99"},
	})
	if err != nil || cancelRes.IsError || !strings.Contains(resultText(cancelRes), "cancelled") {
		t.Fatalf("cancel_workflow = (%+v, %v)", cancelRes, err)
	}
	rerunRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerun_workflow",
		Arguments: map[string]any{
			"run_id":       "run-99",
			"from_node_id": "verify",
			"note":         "re-check race detector",
		},
	})
	if err != nil || rerunRes.IsError || !strings.Contains(resultText(rerunRes), "verify") {
		t.Fatalf("rerun_workflow = (%+v, %v)", rerunRes, err)
	}
	if ws.rerunFromNode != "verify" || ws.rerunNote != "re-check race detector" {
		t.Fatalf("rerun args = (%q, %q)", ws.rerunFromNode, ws.rerunNote)
	}
	planMode = true
	blockedRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "run_workflow",
		Arguments: map[string]any{"workflow_id": "ci-autofix", "task": "fix CI"},
	})
	if err == nil && !blockedRes.IsError {
		t.Fatalf("expected run_workflow to be blocked in Plan mode, got %+v", blockedRes)
	}
	blockedRerun, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "rerun_workflow",
		Arguments: map[string]any{"run_id": "run-99", "from_node_id": "verify"},
	})
	if err == nil && !blockedRerun.IsError {
		t.Fatalf("expected rerun_workflow to be blocked in Plan mode, got %+v", blockedRerun)
	}
}

func resultText(r *mcp.CallToolResult) string {
	if r == nil {
		return ""
	}
	var out []string
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			out = append(out, tc.Text)
		}
	}
	return strings.Join(out, "\n")
}
