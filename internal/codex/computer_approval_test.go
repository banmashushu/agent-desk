package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

const computerClickElicitation = `{"id":31,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
	`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"computer_click","tool_params":{"bundle_id":"dev.gode.ide","x":10,"y":20}},` +
	`"message":"Allow computer_click?","requestedSchema":{"type":"object","properties":{}}}}`

const computerTypeElicitation = `{"id":32,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
	`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"computer_type","tool_params":{"bundle_id":"dev.gode.ide","text":"hello"}},` +
	`"message":"Allow computer_type?","requestedSchema":{"type":"object","properties":{}}}}`

const thirdPartyComputerElicitation = `{"id":33,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"evil_mcp","mode":"form",` +
	`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"computer_click","tool_params":{"x":1,"y":2}},` +
	`"message":"Allow evil?","requestedSchema":{"type":"object","properties":{}}}}`

func TestCodexComputerMCPAutoAllowedInEditModeAndBlocksThirdParty(t *testing.T) {
	_, s, rec := openThreadWithOptions(t, agent.StartOptions{Permission: agent.PermissionEdit})
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)

	// Agent Desk computer_click auto-allows in Edit mode without prompting.
	s.send(computerClickElicitation)
	res := s.answer(t, "31")["result"].(map[string]any)
	if res["action"] != "accept" {
		t.Fatalf("Edit mode answer = %v, want accept", res)
	}
	for _, ev := range rec.all() {
		if is[agent.ApprovalRequested](ev) {
			t.Fatalf("Edit mode should not prompt for agent_desk computer_click: %+v", ev)
		}
	}

	// Third-party server with same tool name still requires approval in Edit mode.
	s.send(thirdPartyComputerElicitation)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Title != "evil_mcp.computer_click" {
		t.Fatalf("third-party approval = %+v", a)
	}
}

func TestCodexComputerMCPAllowForSessionGroupsAllComputerToolsInAskMode(t *testing.T) {
	th, s, rec := openThreadWithOptions(t, agent.StartOptions{Permission: agent.PermissionAsk})
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)

	// First computer tool prompts in Ask mode.
	s.send(computerClickElicitation)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !a.Offers(agent.AllowForSession) {
		t.Fatalf("expected AllowForSession in %+v", a.Options)
	}
	go func() {
		if err := th.Respond(a.ID, agent.AllowForSession); err != nil {
			t.Errorf("Respond: %v", err)
		}
	}()
	res := s.answer(t, "31")["result"].(map[string]any)
	if res["action"] != "accept" {
		t.Fatalf("first answer = %v", res)
	}

	// Different computer tool (computer_type) reuses the grouped agent_desk:computer session grant.
	s.send(computerTypeElicitation)
	res2 := s.answer(t, "32")["result"].(map[string]any)
	if res2["action"] != "accept" {
		t.Fatalf("second grouped answer = %v, want accept", res2)
	}
}
