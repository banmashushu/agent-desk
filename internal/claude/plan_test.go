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

func TestClaudeUpdatePlanToolSchemas(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ccd-session.jsonl")
	raw := "" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u1","name":"mcp__ccd_turn__update_plan","input":{"items":[{"content":"Read logs","status":"in_progress"},{"content":"Locate bug","status":"pending"},{"content":"Verify fix","status":"pending"}],"scope":"first_task"}}]}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u2","name":"mcp__ccd_turn__update_plan","input":{"advance":true}}]}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u3","name":"mcp__ccd_turn__update_plan","input":{"done":[1,2],"start":3}}]}}` + "\n"
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	hist := loadClaudeSessionHistory(p)
	if len(hist.Steps) != 3 {
		t.Fatalf("hist.Steps = %+v", hist.Steps)
	}
	if hist.Steps[0].Title != "Read logs" || hist.Steps[0].Status != agent.StepDone ||
		hist.Steps[1].Title != "Locate bug" || hist.Steps[1].Status != agent.StepDone ||
		hist.Steps[2].Title != "Verify fix" || hist.Steps[2].Status != agent.StepInProgress {
		t.Fatalf("unexpected steps: %+v", hist.Steps)
	}

	// Verify live stream advance finishes the last step when no pending step remains.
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
	s.maybeEmitPlanLocked("mcp__ccd_turn__update_plan", json.RawMessage(`{"items":[{"content":"Step A","status":"in_progress"},{"content":"Step B","status":"pending"}]}`))
	s.maybeEmitPlanLocked("mcp__ccd_turn__update_plan", json.RawMessage(`{"advance":true}`))
	s.maybeEmitPlanLocked("mcp__ccd_turn__update_plan", json.RawMessage(`{"advance":true}`))
	if len(plans) != 3 {
		t.Fatalf("expected 3 plan updates, got %+v", plans)
	}
	last := plans[2].Steps
	if last[0].Status != agent.StepDone || last[1].Status != agent.StepDone {
		t.Fatalf("expected all done after final advance, got %+v", last)
	}
}
