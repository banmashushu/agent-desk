package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestTurnPlanUpdatedEmitsPlanSteps(t *testing.T) {
	var got []agent.Event
	th := &thread{
		id:      "t-plan",
		onEvent: func(e agent.Event) { got = append(got, e) },
	}
	th.notify("turn/plan/updated", json.RawMessage(`{
		"threadId": "t-plan",
		"turnId": "turn-1",
		"plan": [
			{"step": "Locate PR", "status": "completed"},
			{"step": "Compare merge diff", "status": "inProgress"},
			{"step": "Summarize findings", "status": "pending"}
		]
	}`))

	if len(got) != 1 {
		t.Fatalf("events = %+v", got)
	}
	pu, ok := got[0].(agent.PlanUpdated)
	if !ok || len(pu.Steps) != 3 {
		t.Fatalf("got = %+v", got[0])
	}
	if pu.Steps[0].Status != agent.StepDone || pu.Steps[1].Status != agent.StepInProgress || pu.Steps[2].Status != agent.StepPending {
		t.Fatalf("steps = %+v", pu.Steps)
	}

	// Legacy codex/event/plan_update envelope.
	th.notify("codex/event/plan_update", json.RawMessage(`{
		"threadId": "t-plan",
		"msg": {
			"plan": [
				{"step": "Rebuild app", "status": "completed"}
			]
		}
	}`))
	if len(got) != 2 {
		t.Fatalf("expected legacy plan_update event, got %+v", got)
	}
	if pu2, ok := got[1].(agent.PlanUpdated); !ok || len(pu2.Steps) != 1 || pu2.Steps[0].Title != "Rebuild app" {
		t.Fatalf("legacy plan_update = %+v", got[1])
	}
}

func TestReadCodexRolloutSteps(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	raw := `{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"Fix bug\",\"status\":\"completed\"},{\"step\":\"Run tests\",\"status\":\"in_progress\"}]}"}}` + "\n"
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := readCodexRolloutSteps(p)
	if len(steps) != 2 || steps[0].Title != "Fix bug" || steps[0].Status != agent.StepDone || steps[1].Status != agent.StepInProgress {
		t.Fatalf("readCodexRolloutSteps = %+v", steps)
	}
}

func TestClientRoutesLegacyPlanNotificationAndPlanItemChecklist(t *testing.T) {
	var got []agent.Event
	th := &thread{
		id:        "t-legacy",
		onEvent:   func(e agent.Event) { got = append(got, e) },
		started:   map[string]agent.Item{},
		reasoning: map[string]string{},
	}
	c := &Client{threads: map[string]*thread{"t-legacy": th}}

	// Legacy codex/event/plan_update uses conversationId instead of threadId.
	c.onNotification("codex/event/plan_update", json.RawMessage(`{
		"conversationId": "t-legacy",
		"msg": {"plan": [{"step": "Inspect diff", "status": "completed"}, {"step": "Run tests", "status": "in_progress"}]}
	}`))
	if len(got) != 1 {
		t.Fatalf("expected routed plan event via conversationId, got %+v", got)
	}
	pu, ok := got[0].(agent.PlanUpdated)
	if !ok || len(pu.Steps) != 2 || pu.Steps[0].Status != agent.StepDone || pu.Steps[1].Status != agent.StepInProgress {
		t.Fatalf("unexpected plan event: %+v", got[0])
	}

	// Completed plan item with markdown checklist also emits PlanUpdated.
	c.onNotification("item/completed", json.RawMessage(`{
		"thread_id": "t-legacy",
		"item": {"type": "plan", "id": "p-1", "text": "- [x] Check schema\n- [ ] Add test"}
	}`))
	var foundPlan bool
	for _, e := range got[1:] {
		if pu2, ok := e.(agent.PlanUpdated); ok && len(pu2.Steps) == 2 && pu2.Steps[0].Title == "Check schema" && pu2.Steps[1].Status == agent.StepPending {
			foundPlan = true
		}
	}
	if !foundPlan {
		t.Fatalf("expected PlanUpdated from plan item checklist, got %+v", got[1:])
	}
}
