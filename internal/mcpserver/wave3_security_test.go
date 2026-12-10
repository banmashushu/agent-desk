package mcpserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIsLoopbackHost(t *testing.T) {
	allowed := []string{
		"127.0.0.1",
		"127.0.0.1:8080",
		"localhost",
		"localhost:9222",
		"LOCALHOST:1234",
		"[::1]",
		"[::1]:8080",
		"::1",
	}
	for _, h := range allowed {
		if !isLoopbackHost(h) {
			t.Errorf("isLoopbackHost(%q) = false, want true", h)
		}
	}

	blocked := []string{
		"",
		"   ",
		"evil.com",
		"evil.com:8080",
		"127.0.0.1.evil.com",
		"127.0.0.1.evil.com:8080",
		"localhost.evil.com:8080",
		"0.0.0.0:8080",
		"[::1",
		"127.0.0.1:1:2",
	}
	for _, h := range blocked {
		if isLoopbackHost(h) {
			t.Errorf("isLoopbackHost(%q) = true, want false", h)
		}
	}
}

func TestRefuseBrowsersBlocksDNSRebindingHost(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := refuseBrowsers(okHandler)

	// Non-loopback Host header (DNS rebinding attempt) must be rejected with 403.
	req := httptest.NewRequest(http.MethodPost, "http://rebind.evil.com:8080/mcp", nil)
	req.Host = "rebind.evil.com:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding host status = %d, want 403", rec.Code)
	}

	// Browser Origin header on loopback Host must still be rejected with 403.
	reqOrigin := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
	reqOrigin.Host = "127.0.0.1:8080"
	reqOrigin.Header.Set("Origin", "https://evil.com")
	recOrigin := httptest.NewRecorder()
	h.ServeHTTP(recOrigin, reqOrigin)
	if recOrigin.Code != http.StatusForbidden {
		t.Fatalf("Origin header status = %d, want 403", recOrigin.Code)
	}

	// Valid loopback Host without Origin is allowed.
	reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", nil)
	reqOK.Host = "127.0.0.1:8080"
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid loopback host status = %d, want 200", recOK.Code)
	}
}

type scopedWorkspacePlane struct {
	fakeWorkspacePlane
	ownerByRun map[string]string
}

func (s *scopedWorkspacePlane) WorkflowStatusForCaller(callerID, runID string) (WorkflowRunInfo, error) {
	if s.ownerByRun[runID] != callerID {
		return WorkflowRunInfo{}, fmt.Errorf("workflow run %q was not started by this session tree", runID)
	}
	return s.wfRun, nil
}

func TestPlanModeBlocksWorkspaceWritesAndWorkflowStatusEnforcesOwner(t *testing.T) {
	ws := &scopedWorkspacePlane{
		fakeWorkspacePlane: fakeWorkspacePlane{
			wfRun: WorkflowRunInfo{RunID: "run-1", WorkflowID: "wf", WorkflowName: "WF", Status: "running"},
		},
		ownerByRun: map[string]string{"run-1": "owner-sess"},
	}
	planMode := true
	s := &Server{
		opts: Options{
			Workspace: ws,
			SessionPolicy: func(string) SessionPolicy {
				return SessionPolicy{PlanMode: planMode}
			},
		},
		tokens: map[[sha256.Size]byte]string{
			sha256.Sum256([]byte("tok-owner")):    "owner-sess",
			sha256.Sum256([]byte("tok-intruder")): "intruder-sess",
		},
	}

	connectInMemory := func(sessionID string) *mcp.ClientSession {
		t.Helper()
		ct, st := mcp.NewInMemoryTransports()
		srv := s.newServer(sessionID)
		go func() { _ = srv.Run(context.Background(), st) }()
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		cs, err := client.Connect(context.Background(), ct, nil)
		if err != nil {
			t.Fatalf("Connect(%s): %v", sessionID, err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}

	ctx := context.Background()
	ownerCS := connectInMemory("owner-sess")

	// Plan mode blocks memory_save and shared_kv_set.
	memRes, err := ownerCS.CallTool(ctx, &mcp.CallToolParams{
		Name:      "memory_save",
		Arguments: map[string]any{"category": "build", "title": "t", "content": "c"},
	})
	if err == nil && !memRes.IsError {
		t.Fatalf("expected memory_save blocked in Plan mode, got %+v", memRes)
	}
	if !strings.Contains(resultText(memRes), "Plan mode") {
		t.Fatalf("expected Plan mode message for memory_save, got %q", resultText(memRes))
	}

	kvRes, err := ownerCS.CallTool(ctx, &mcp.CallToolParams{
		Name:      "shared_kv_set",
		Arguments: map[string]any{"key": "k", "value": "v"},
	})
	if err == nil && !kvRes.IsError {
		t.Fatalf("expected shared_kv_set blocked in Plan mode, got %+v", kvRes)
	}
	if !strings.Contains(resultText(kvRes), "Plan mode") {
		t.Fatalf("expected Plan mode message for shared_kv_set, got %q", resultText(kvRes))
	}

	// Owner can query get_workflow_status.
	stRes, err := ownerCS.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_workflow_status",
		Arguments: map[string]any{"run_id": "run-1"},
	})
	if err != nil || stRes.IsError || !strings.Contains(resultText(stRes), "run-1") {
		t.Fatalf("owner get_workflow_status = (%+v, %v)", stRes, err)
	}

	// Unrelated intruder session must be denied get_workflow_status.
	intruderCS := connectInMemory("intruder-sess")
	badRes, err := intruderCS.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_workflow_status",
		Arguments: map[string]any{"run_id": "run-1"},
	})
	if err == nil && !badRes.IsError {
		t.Fatalf("expected cross-session get_workflow_status to fail, got %+v", badRes)
	}
}
