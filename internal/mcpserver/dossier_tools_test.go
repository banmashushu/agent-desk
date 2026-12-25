package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeDossierWorkspace struct {
	fakeWorkspacePlane
	bound map[string]bool
	reads []string
	arts  []DossierArtifactResult
	facts   []DossierFactResult
	mems    []DossierMemoryResult
	replans []PlanReplanInput
}

func (f *fakeDossierWorkspace) PlanProposeReplan(_ string, in PlanReplanInput) (PlanReplanResult, error) {
	f.replans = append(f.replans, in)
	return PlanReplanResult{Accepted: true, Action: in.Action, Reason: in.Reason, Status: "pending_approval"}, nil
}

func (f *fakeDossierWorkspace) HasDossier(sessionID string) bool { return f.bound[sessionID] }

func (f *fakeDossierWorkspace) DossierRead(_ string, section, artifactID, sourceID string) (string, error) {
	f.reads = append(f.reads, section+":"+artifactID+":"+sourceID)
	return "Goal: Fix 504 timeout", nil
}

func (f *fakeDossierWorkspace) DossierWriteArtifact(_ string, kind, title, summary, content, _ string) (DossierArtifactResult, error) {
	res := DossierArtifactResult{
		ID:       "art-1",
		Kind:     kind,
		Title:    title,
		Summary:  summary,
		Path:     "artifacts/" + kind + ".v1.md",
		Revision: len(f.arts) + 1,
	}
	f.arts = append(f.arts, res)
	return res, nil
}

func (f *fakeDossierWorkspace) DossierRecordFact(_ string, statement string, confirmed bool, _ []string) (DossierFactResult, error) {
	if strings.Contains(statement, "LOCKED") {
		return DossierFactResult{}, errors.New("human locked")
	}
	res := DossierFactResult{ID: "fact-1", Statement: statement, Confirmed: confirmed}
	f.facts = append(f.facts, res)
	return res, nil
}

func (f *fakeDossierWorkspace) DossierProposeMemory(_ string, category, title, _ string) (DossierMemoryResult, error) {
	res := DossierMemoryResult{ID: "mem-1", Category: category, Title: title}
	f.mems = append(f.mems, res)
	return res, nil
}

func TestDossierMCPToolsExposedOnlyWhenBoundAndAllowedInPlanMode(t *testing.T) {
	ws := &fakeDossierWorkspace{bound: map[string]bool{"sess-dossier": true}}
	srv, err := Start(Options{
		Workspace: ws,
		SessionPolicy: func(string) SessionPolicy {
			return SessionPolicy{PlanMode: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Unbound session should NOT see dossier_* tools.
	unboundClient := connectMCP(t, srv, "sess-plain")
	defer unboundClient.Close()
	toolsUnbound, err := unboundClient.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range toolsUnbound.Tools {
		if strings.HasPrefix(tl.Name, "dossier_") {
			t.Fatalf("unbound session unexpectedly exposed %s", tl.Name)
		}
	}

	// 2. Bound session in PlanMode gets all 4 dossier_* tools and can write deliverables.
	client := connectMCP(t, srv, "sess-dossier")
	defer client.Close()
	if _, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "dossier_read",
		Arguments: map[string]any{"section": "overview"},
	}); err != nil {
		t.Fatalf("dossier_read failed: %v", err)
	}
	if _, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "dossier_write_artifact",
		Arguments: map[string]any{
			"kind":    "root_cause",
			"title":   "Missing SQL index",
			"summary": "orders.exported_at lacks index",
			"content": "# Root Cause\nFull table scan on orders.",
		},
	}); err != nil {
		t.Fatalf("dossier_write_artifact in PlanMode failed: %v", err)
	}
	if _, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "dossier_record_fact",
		Arguments: map[string]any{
			"statement":     "Table scan confirmed in EXPLAIN",
			"confirmed":     true,
			"evidence_refs": []string{"sql/export.go:42"},
		},
	}); err != nil {
		t.Fatalf("dossier_record_fact in PlanMode failed: %v", err)
	}
	if _, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "dossier_propose_memory",
		Arguments: map[string]any{
			"category": "pitfall",
			"title":    "Index exported_at",
			"content":  "Always index export cursor columns.",
		},
	}); err != nil {
		t.Fatalf("dossier_propose_memory in PlanMode failed: %v", err)
	}
	if _, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "plan_propose_replan",
		Arguments: map[string]any{
			"action": "replace_remaining",
			"reason": "Missing prod DB index, no code change needed",
			"new_steps": []map[string]any{
				{"block_id": "deliver.reply-draft", "title": "Draft Ops Reply", "goal": "Share index SQL"},
			},
		},
	}); err != nil {
		t.Fatalf("plan_propose_replan in PlanMode failed: %v", err)
	}
	if len(ws.arts) != 1 || len(ws.facts) != 1 || len(ws.mems) != 1 || len(ws.replans) != 1 {
		t.Fatalf("unexpected recorded mutations: arts=%d facts=%d mems=%d replans=%d", len(ws.arts), len(ws.facts), len(ws.mems), len(ws.replans))
	}
}
