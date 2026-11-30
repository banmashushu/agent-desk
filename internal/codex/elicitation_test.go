package codex

import (
	"encoding/json"
	"testing"

	"agent-desk/internal/agent"
)

const toolCallElicitation = `{"id":21,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
	`"_meta":{"codex_approval_kind":"mcp_tool_call","persist":["session","always"],"tool_name":"create_agent","tool_description":"Start another agent",` +
	`"tool_params":{"agent":"claude","prompt":"Reply with exactly the word: mango"}},` +
	`"message":"Allow the agent_desk MCP server to run tool \"create_agent\"?","requestedSchema":{"type":"object","properties":{}}}}`

func TestAnMCPToolCallAsksTheUser(t *testing.T) {
	th, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(toolCallElicitation)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Kind != agent.ApprovalTool || a.Title != "agent_desk.create_agent" || a.Partial ||
		a.Detail != `{"agent":"claude","prompt":"Reply with exactly the word: mango"}` || !a.Offers(agent.Allow) {
		t.Fatalf("approval = %+v", a)
	}
	go func() { _ = th.Respond(a.ID, agent.Allow) }()
	res := s.answer(t, "21")["result"].(map[string]any)
	if res["action"] != "accept" || res["content"] == nil {
		t.Fatalf("answer = %v", res)
	}
}

func TestRefusingAnMCPToolCall(t *testing.T) {
	for d, want := range map[agent.Decision]string{agent.Deny: "decline", agent.DenyAndStop: "cancel"} {
		th, s, rec := openThread(t)
		s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
		s.send(toolCallElicitation)
		a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
		go func() { _ = th.Respond(a.ID, d) }()
		if res := s.answer(t, "21")["result"].(map[string]any); res["action"] != want {
			t.Errorf("%s -> %v", d, res)
		}
	}
}

func TestOtherElicitationsAreDeclined(t *testing.T) {
	_, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(`{"id":22,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"x","mode":"url","elicitationId":"e","message":"Sign in","url":"https://example.com"}}`)
	s.send(`{"id":23,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"x","mode":"form","message":"Your name?","requestedSchema":{"type":"object","properties":{"name":{"type":"string"}}}}}`)
	// The client answers requests as each is handled, in either order.
	answers := map[string]map[string]any{}
	for range 2 {
		m := s.anyAnswer(t)
		id, _ := json.Marshal(m["id"])
		answers[string(id)] = m
	}
	for _, id := range []string{"22", "23"} {
		res, _ := answers[id]["result"].(map[string]any)
		if res["action"] != "decline" {
			t.Fatalf("answer %s = %v", id, answers[id])
		}
	}
	for _, e := range rec.all() {
		if is[agent.ApprovalRequested](e) {
			t.Fatal("only tool calls become approvals")
		}
	}
}

func TestAToolCallWithoutReadableArgumentsCanOnlyBeRefused(t *testing.T) {
	_, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(`{"id":24,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
		`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"create_agent"},"message":"Allow?","requestedSchema":{"type":"object","properties":{}}}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !a.Partial || a.Offers(agent.Allow) {
		t.Fatalf("approval = %+v", a)
	}
}
