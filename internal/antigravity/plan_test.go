package antigravity

import (
	"encoding/json"
	"testing"

	"agent-desk/internal/agent"
)

func TestACPPlanAndUpdateStepsEmitPlanUpdated(t *testing.T) {
	var plans []agent.PlanUpdated
	s := &acpSession{
		onEvent: func(e agent.Event) {
			if pu, ok := e.(agent.PlanUpdated); ok {
				plans = append(plans, pu)
			}
		},
		tools: map[string]toolState{},
	}

	// Native ACP plan update.
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "plan",
		"entries": [
			{"content": "Locate first PR", "status": "completed"},
			{"content": "Compare parents", "status": "in_progress"},
			{"content": "Summarize changes", "status": "pending"}
		]
	}`))
	if len(plans) != 1 || len(plans[0].Steps) != 3 || plans[0].Steps[0].Status != agent.StepDone || plans[0].Steps[1].Status != agent.StepInProgress {
		t.Fatalf("ACP plan = %+v", plans)
	}

	// Tool call update_steps.
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-steps",
		"name": "update_steps",
		"title": "Run update_steps",
		"status": "completed",
		"rawInput": {
			"steps": [
				{"title": "Step A", "status": "done"},
				{"title": "Step B", "status": "in_progress"}
			]
		}
	}`))
	if len(plans) != 2 || len(plans[1].Steps) != 2 || plans[1].Steps[0].Title != "Step A" || plans[1].Steps[1].Status != agent.StepInProgress {
		t.Fatalf("update_steps plan = %+v", plans)
	}
}
