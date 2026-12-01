package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestTodoWriteAndTasksEmitPlanUpdated(t *testing.T) {
	var plans []agent.PlanUpdated
	s := &session{
		opts: sessionOptions{
			OnEvent: func(e agent.Event) {
				if pu, ok := e.(agent.PlanUpdated); ok {
					plans = append(plans, pu)
				}
			},
		},
		ready:    true,
		blocks:   map[string]int{},
		tools:    map[string]string{},
		thinking: map[string]bool{},
		pending:  map[string]waiting{},
	}

	s.maybeEmitPlanLocked("TodoWrite", json.RawMessage(`{
		"todos": [
			{"content": "Inspect quota parser", "status": "completed"},
			{"content": "Render steps card", "status": "in_progress"},
			{"content": "Run unit tests", "status": "pending"}
		]
	}`))
	if len(plans) != 1 || len(plans[0].Steps) != 3 {
		t.Fatalf("TodoWrite plans = %+v", plans)
	}
	if plans[0].Steps[0].Status != agent.StepDone || plans[0].Steps[1].Status != agent.StepInProgress {
		t.Fatalf("TodoWrite steps = %+v", plans[0].Steps)
	}

	s.maybeEmitPlanLocked("TaskCreate", json.RawMessage(`{"subject": "Check merge commit"}`))
	s.maybeEmitPlanLocked("TaskUpdate", json.RawMessage(`{"taskId": "1", "status": "in_progress"}`))
	if len(plans) != 3 || len(plans[2].Steps) != 1 || plans[2].Steps[0].Title != "Check merge commit" || plans[2].Steps[0].Status != agent.StepInProgress {
		t.Fatalf("TaskCreate/Update plans = %+v", plans)
	}
}

func TestLoadClaudeSessionHistoryExtractsSteps(t *testing.T) {
	p := filepath.Join(t.TempDir(), "session.jsonl")
	raw := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"TodoWrite","input":{"todos":[{"content":"Audit code","status":"completed"},{"content":"Write tests","status":"in_progress"}]}}]}}` + "\n"
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	hist := loadClaudeSessionHistory(p)
	if len(hist.Steps) != 2 || hist.Steps[0].Title != "Audit code" || hist.Steps[0].Status != agent.StepDone || hist.Steps[1].Status != agent.StepInProgress {
		t.Fatalf("hist.Steps = %+v", hist.Steps)
	}
}
