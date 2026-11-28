package claude

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// busyWithQueue has a turn running and one message waiting behind it.
func busyWithQueue(t *testing.T) (*session, *peer, *recorder) {
	t.Helper()
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "first") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	if err := s.Send(ctxT(t), "second"); err != nil {
		t.Fatal(err)
	}
	return s, p, rec
}

// quiet fails if the client writes anything soon.
func (p *peer) quiet(t *testing.T) {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		if p.in.Scan() {
			got <- p.in.Text()
		}
	}()
	select {
	case line := <-got:
		t.Fatalf("unexpected write: %s", line)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestStopDropsTheMessagesWaitingBehindTheTurn(t *testing.T) {
	s, p, rec := busyWithQueue(t)
	errs := make(chan error, 1)
	go func() { errs <- s.Interrupt(ctxT(t)) }()
	req := p.read()
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `"}}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if d := rec.next(t, is[agent.Dropped]).(agent.Dropped); d.Count != 1 {
		t.Fatalf("dropped = %+v", d)
	}
	p.send(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusInterrupted {
		t.Fatalf("turn ended = %+v", end)
	}
	p.quiet(t)
}

func TestDenyAndStopDropsWaitingMessagesToo(t *testing.T) {
	s, p, rec := busyWithQueue(t)
	p.send(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	go func() { _ = s.Respond(a.ID, agent.DenyAndStop) }()
	p.read()
	if d := rec.next(t, is[agent.Dropped]).(agent.Dropped); d.Count != 1 {
		t.Fatalf("dropped = %+v", d)
	}
	p.send(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	rec.next(t, is[agent.TurnEnded])
	p.quiet(t)
}

func TestTheEndOfATurnAnswersWhatItLeavesWaiting(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "go") }()
	p.read()
	p.send(`{"type":"control_request","request_id":"r7","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
	rec.next(t, is[agent.ApprovalRequested])
	p.send(`{"type":"result","subtype":"success","is_error":false}`)
	reply := p.read()["response"].(map[string]any)
	if reply["request_id"] != "r7" || reply["response"].(map[string]any)["behavior"] != "deny" {
		t.Fatalf("reply = %v", reply)
	}
	rec.next(t, is[agent.ApprovalResolved])
}

func TestTurnsClaudeStartsItselfAreTracked(t *testing.T) {
	_, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"result","subtype":"success","is_error":false}`)
	p.send(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"text","text":"background task done"}]}}`)
	p.send(`{"type":"result","subtype":"success","is_error":false}`)
	rec.next(t, is[agent.TurnEnded])
	var starts, ends int
	for _, e := range rec.all() {
		switch e.(type) {
		case agent.TurnStarted:
			starts++
		case agent.TurnEnded:
			ends++
		}
	}
	if starts != 1 || ends != 1 {
		t.Fatalf("starts %d, ends %d: a stray result is ignored and a turn Claude starts is tracked", starts, ends)
	}
}

func TestQuestionsForTheUserAreRefused(t *testing.T) {
	_, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[]}}}`)
	reply := p.read()["response"].(map[string]any)
	body := reply["response"].(map[string]any)
	if reply["request_id"] != "q1" || body["behavior"] != "deny" || body["message"] == "" {
		t.Fatalf("reply = %v", reply)
	}
	for _, e := range rec.all() {
		if is[agent.ApprovalRequested](e) {
			t.Fatal("a question is not an approval")
		}
	}
}

func TestARequestBetweenTurnsStartsNoTurn(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"bg","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	go func() { _ = s.Respond(a.ID, agent.Allow) }()
	p.read()
	// No result follows; the next message still goes straight out.
	go func() { _ = s.Send(ctxT(t), "hello") }()
	if msg := p.read(); msg["type"] != "user" {
		t.Fatalf("next = %v", msg)
	}
}

func TestInterruptWaitsForTheWaitingMessageItStops(t *testing.T) {
	s, p, rec := busyWithQueue(t)
	p.send(`{"type":"result","subtype":"success","is_error":false}`)
	rec.next(t, is[agent.TurnEnded])
	// The queued message is being written: nobody has read it yet.
	errs := make(chan error, 1)
	go func() { errs <- s.Interrupt(ctxT(t)) }()
	if first := p.read(); first["type"] != "user" {
		t.Fatalf("the interrupt overtook the message it stops: %v", first)
	}
	req := p.read()
	if req["type"] != "control_request" {
		t.Fatalf("then = %v", req)
	}
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `"}}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	p.send(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusInterrupted {
		t.Fatalf("turn ended = %+v", end)
	}
}
