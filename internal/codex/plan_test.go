package codex

import (
	"encoding/json"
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
}
