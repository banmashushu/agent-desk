package orchestrator

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestChildInheritsWorkflowTagsFromCaller(t *testing.T) {
	o, f, _ := newOrch(t)
	root := f.snaps["root"]
	root.WorkflowRunID = "wf-run-42"
	root.WorkflowNodeID = "node-impl"
	f.snaps["root"] = root

	id, err := createID(o, "root", CreateRequest{
		Agent:  "codex",
		Title:  "helper subagent",
		Prompt: "write unit tests",
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	child := f.snaps[id]
	if child.WorkflowRunID != "wf-run-42" || child.WorkflowNodeID != "node-impl" {
		t.Fatalf("child workflow tags = (%q, %q), want (wf-run-42, node-impl)", child.WorkflowRunID, child.WorkflowNodeID)
	}

	// Grandchild created by that child also inherits the same workflow run/node tags.
	grandID, err := createID(o, id, CreateRequest{
		Agent:  "claude",
		Title:  "nested helper",
		Prompt: "review tests",
	})
	if err != nil {
		t.Fatalf("CreateAgent grandchild: %v", err)
	}
	gc := f.snaps[grandID]
	if gc.WorkflowRunID != "wf-run-42" || gc.WorkflowNodeID != "node-impl" {
		t.Fatalf("grandchild workflow tags = (%q, %q), want (wf-run-42, node-impl)", gc.WorkflowRunID, gc.WorkflowNodeID)
	}
	if gc.Provider != agent.Claude {
		t.Fatalf("grandchild provider = %q, want claude", gc.Provider)
	}
}
