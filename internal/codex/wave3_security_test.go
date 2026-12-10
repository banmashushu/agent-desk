package codex

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestPlanModeDoesNotAutoApproveAllowedTools(t *testing.T) {
	evCh := make(chan agent.Event, 8)
	th := &thread{
		id:               "t-plan-guard",
		onEvent:          func(e agent.Event) { evCh <- e },
		started:          map[string]agent.Item{},
		reasoning:        map[string]string{},
		pending:          map[string]*waiting{},
		settled:          map[string]bool{},
		allowedTools:     map[string]bool{"agent_desk.memory_save": true},
		activePermission: agent.PermissionEdit,
		planMode:         true,
	}

	var params approvalParams
	params.ServerName = "agent_desk"
	params.Mode = "form"
	params.Meta.ApprovalKind = "mcp_tool_call"
	params.Meta.ToolName = "memory_save"
	params.Meta.ToolParams = json.RawMessage(`{"title":"note"}`)
	// Verify toolKey matches the pre-populated allowedTools key.
	if got := params.toolKey(); got != "agent_desk.memory_save" {
		t.Fatalf("toolKey = %q, want agent_desk.memory_save", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	done := make(chan any, 1)
	go func() {
		ans, _ := th.awaitApproval(ctx, agent.ApprovalTool, params, "req-1")
		done <- ans
	}()

	select {
	case ev := <-evCh:
		asked, ok := ev.(agent.ApprovalRequested)
		if !ok {
			t.Fatalf("expected ApprovalRequested while planMode=true, got %T", ev)
		}
		if err := th.Respond(asked.Approval.ID, agent.Deny); err != nil {
			t.Fatalf("Respond: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("expected approval prompt in planMode, but awaitApproval auto-approved or hung")
	}
	<-done

	// When planMode is false, allowedTools auto-approves without prompting.
	th.mu.Lock()
	th.planMode = false
	th.mu.Unlock()

	if _, err := th.awaitApproval(ctx, agent.ApprovalTool, params, "req-2"); err != nil {
		t.Fatalf("awaitApproval (planMode=false): %v", err)
	}
	select {
	case ev := <-evCh:
		if _, isAsk := ev.(agent.ApprovalRequested); isAsk {
			t.Fatalf("expected auto-approval when planMode=false, got ApprovalRequested")
		}
	default:
	}
}
