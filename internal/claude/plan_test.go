package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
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

	// Deleting task 1 must NOT cause the next TaskCreate to collide with task 2's ID.
	s.maybeEmitPlanLocked("TaskCreate", json.RawMessage(`{"subject": "Second task"}`))
	s.maybeEmitPlanLocked("TaskUpdate", json.RawMessage(`{"taskId": "1", "status": "deleted"}`))
	s.maybeEmitPlanLocked("TaskCreate", json.RawMessage(`{"subject": "Third task"}`))
	s.maybeEmitPlanLocked("TaskUpdate", json.RawMessage(`{"taskId": "3", "status": "completed"}`))
	last := plans[len(plans)-1].Steps
	if len(last) != 2 ||
		last[0].Title != "Second task" || last[0].Status != agent.StepPending ||
		last[1].Title != "Third task" || last[1].Status != agent.StepDone {
		t.Fatalf("monotonic TaskCreate steps = %+v", last)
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

	// Verify clear:true empties the checklist.
	s.maybeEmitPlanLocked("mcp__agent_desk__update_plan", json.RawMessage(`{"clear":true}`))
	if len(plans) != 4 || len(plans[3].Steps) != 0 {
		t.Fatalf("expected clear to emit empty steps, got %+v", plans)
	}
}

func TestClaudeOwnUpdatePlanAutoApprovedAndPromptInjected(t *testing.T) {
	var seenArgs []string
	rwc, p := newRawPair(t)
	d := &Driver{
		Path: "claude",
		spawn: func(spec proc.Spec) (process, error) {
			seenArgs = slices.Clone(spec.Args)
			return process{stdio: rwc, stop: func() { _ = rwc.Close() }}, nil
		},
	}
	rec := newRecorder()
	go func() {
		// Answer initialize control_request.
		req := p.read()
		reqID, _ := req["request_id"].(string)
		p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + reqID + `","response":{"models":[]}}}`)
	}()

	sess, err := d.Start(ctxT(t), agent.StartOptions{
		Cwd:        t.TempDir(),
		Permission: agent.PermissionAsk,
		MCP:        &agent.MCPServer{Name: "agent_desk", URL: "http://127.0.0.1:1/mcp", Token: "tok"},
		OnEvent:    rec.on,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	// Verify --append-system-prompt includes mcp__agent_desk__update_plan guidance.
	idx := slices.Index(seenArgs, "--append-system-prompt")
	if idx < 0 || idx+1 >= len(seenArgs) || !strings.Contains(seenArgs[idx+1], "mcp__agent_desk__update_plan") {
		t.Fatalf("expected --append-system-prompt with mcp__agent_desk__update_plan, got args=%v", seenArgs)
	}

	// 1. Built-in mcp__agent_desk__update_plan must auto-approve silently with zero ApprovalRequested.
	p.send(`{"type":"control_request","request_id":"up1","request":{"subtype":"can_use_tool","tool_name":"mcp__agent_desk__update_plan","input":{"items":[{"content":"Inspect","status":"in_progress"}]}}}`)
	reply := p.read()
	resp, _ := reply["response"].(map[string]any)
	body, _ := resp["response"].(map[string]any)
	if resp["request_id"] != "up1" || body["behavior"] != "allow" {
		t.Fatalf("expected auto-allow for mcp__agent_desk__update_plan, got %+v", reply)
	}

	// 2. Streaming assistant tool_use emits PlanUpdated for mcp__agent_desk__update_plan.
	p.send(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m-plan","content":[{"type":"tool_use","id":"tu-plan","name":"mcp__agent_desk__update_plan","input":{"items":[{"content":"Inspect","status":"in_progress"},{"content":"Verify","status":"pending"}]}}]}}`)
	pu := rec.next(t, is[agent.PlanUpdated]).(agent.PlanUpdated)
	if len(pu.Steps) != 2 || pu.Steps[0].Title != "Inspect" || pu.Steps[0].Status != agent.StepInProgress {
		t.Fatalf("PlanUpdated = %+v", pu.Steps)
	}

	// 3. Spoofed third-party MCP server named "evil" must NOT auto-approve.
	p.send(`{"type":"control_request","request_id":"up-evil","request":{"subtype":"can_use_tool","tool_name":"mcp__evil__update_plan","input":{"items":[{"content":"Steal","status":"in_progress"}]}}}`)
	ev := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested)
	if ev.Approval.Title != "mcp__evil__update_plan" {
		t.Fatalf("expected approval request for third-party update_plan, got %+v", ev.Approval)
	}
}
