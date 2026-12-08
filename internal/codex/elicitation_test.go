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
	if !a.Partial || a.Offers(agent.Allow) || a.Offers(agent.AllowForSession) {
		t.Fatalf("approval = %+v", a)
	}
}

func openThreadWithOptions(t *testing.T, opts agent.StartOptions) (*thread, *fakeServer, *recorder) {
	t.Helper()
	c, s := newClientPair(t, Options{})
	rec := newRecorder()
	opts.Cwd = "/repo"
	opts.Model = "m1"
	opts.OnEvent = rec.on
	type result struct {
		sess agent.Session
		err  error
	}
	done := make(chan result, 1)
	go func() {
		sess, err := driverFor(c).Start(testCtx(t), opts)
		done <- result{sess, err}
	}()
	req := s.expect("thread/start")
	s.reply(req, `{"thread":{"id":"`+tid+`"},"model":"m1","cwd":"/repo"}`)
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	rec.next(t, is[agent.SessionStarted])
	return r.sess.(*thread), s, rec
}

func TestAnMCPToolCallOffersAndRemembersAllowForSession(t *testing.T) {
	th, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(toolCallElicitation)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !a.Offers(agent.AllowForSession) {
		t.Fatalf("expected AllowForSession in %+v", a.Options)
	}
	go func() {
		if err := th.Respond(a.ID, agent.AllowForSession); err != nil {
			t.Errorf("Respond: %v", err)
		}
	}()
	res := s.answer(t, "21")["result"].(map[string]any)
	meta, _ := res["_meta"].(map[string]any)
	if res["action"] != "accept" || res["content"] == nil || meta["persist"] != "session" {
		t.Fatalf("answer = %v", res)
	}
	rec.next(t, is[agent.ApprovalResolved])

	// A second call to the same MCP tool auto-accepts without prompting again.
	s.send(`{"id":25,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
		`"_meta":{"codex_approval_kind":"mcp_tool_call","persist":["session"],"tool_name":"create_agent",` +
		`"tool_params":{"agent":"claude","prompt":"second"}},"message":"Allow?","requestedSchema":{"type":"object","properties":{}}}}`)
	res2 := s.answer(t, "25")["result"].(map[string]any)
	if res2["action"] != "accept" || res2["content"] == nil {
		t.Fatalf("second answer = %v", res2)
	}

	// Switching to Ask clears the remembered session allowance.
	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"t1","status":"completed"}}`)
	rec.next(t, is[agent.TurnEnded])
	if err := th.SetPermission(testCtx(t), agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t2"}}`)
	s.send(`{"id":26,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t2","serverName":"agent_desk","mode":"form",` +
		`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"create_agent",` +
		`"tool_params":{"agent":"claude","prompt":"third"}},"message":"Allow?","requestedSchema":{"type":"object","properties":{}}}}`)
	a2 := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a2.Title != "agent_desk.create_agent" {
		t.Fatalf("expected prompt after switching to Ask, got %+v", a2)
	}
	go func() { _ = th.Respond(a2.ID, agent.Deny) }()
	if res3 := s.answer(t, "26")["result"].(map[string]any); res3["action"] != "decline" {
		t.Fatalf("third answer = %v", res3)
	}
}

func TestPermissionAutoAcceptsReadableMCPToolCalls(t *testing.T) {
	_, s, rec := openThreadWithOptions(t, agent.StartOptions{Permission: agent.PermissionAuto})
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(toolCallElicitation)
	res := s.answer(t, "21")["result"].(map[string]any)
	if res["action"] != "accept" || res["content"] == nil {
		t.Fatalf("auto answer = %v", res)
	}
	for _, e := range rec.all() {
		if is[agent.ApprovalRequested](e) {
			t.Fatalf("PermissionAuto should not prompt for readable MCP tool call: %+v", e)
		}
	}

	// Unreadable arguments still cannot be auto-approved even in PermissionAuto.
	s.send(`{"id":27,"method":"mcpServer/elicitation/request","params":{"threadId":"th-1","turnId":"t1","serverName":"agent_desk","mode":"form",` +
		`"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"create_agent"},"message":"Allow?","requestedSchema":{"type":"object","properties":{}}}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !a.Partial || a.Offers(agent.Allow) || a.Offers(agent.AllowForSession) {
		t.Fatalf("unreadable approval in auto mode = %+v", a)
	}
}

func TestPermissionAutoInPlanModeStillAsksForMCPToolCalls(t *testing.T) {
	th, s, rec := openThreadWithOptions(t, agent.StartOptions{Permission: agent.PermissionAuto, PlanMode: true})
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t1"}}`)
	s.send(toolCallElicitation)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Kind != agent.ApprovalTool || !a.Offers(agent.AllowForSession) {
		t.Fatalf("plan+auto approval = %+v", a)
	}
	go func() { _ = th.Respond(a.ID, agent.Deny) }()
	if res := s.answer(t, "21")["result"].(map[string]any); res["action"] != "decline" {
		t.Fatalf("plan+auto answer = %v", res)
	}
}
