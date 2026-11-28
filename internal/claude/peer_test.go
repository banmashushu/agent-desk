package claude

import (
	"bufio"
	"errors"
	"io"
	"testing"

	"agent-desk/internal/agent"
)

// openPeerSession is a session on a scripted Claude Code.
func openPeerSession(t *testing.T) (*session, *peer, *recorder, *bool) {
	t.Helper()
	rwc, p := newRawPair(t)
	rec := newRecorder()
	stopped := new(bool)
	s := newSession(rwc, sessionOptions{ID: "sid", Cwd: "/repo", OnEvent: rec.on, Stop: func() { *stopped = true }})
	t.Cleanup(func() { s.Close() })
	return s, p, rec, stopped
}

// newRawPair returns a client stream and Claude Code's end of it.
func newRawPair(t *testing.T) (io.ReadWriteCloser, *peer) {
	t.Helper()
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	t.Cleanup(func() { pw.Close(); pr.Close() })
	return duplex{cr, cw}, &peer{t: t, in: sc, out: pw}
}

func TestMessagesSentMidTurnWaitForTheTurnToEnd(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "first") }()
	if msg := p.read(); msg["message"].(map[string]any)["content"] != "first" {
		t.Fatalf("first = %v", msg)
	}
	rec.next(t, is[agent.TurnStarted])
	if err := s.Send(ctxT(t), "second"); err != nil {
		t.Fatal(err)
	}
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
	rec.next(t, is[agent.TurnEnded])
	if msg := p.read(); msg["message"].(map[string]any)["content"] != "second" {
		t.Fatalf("second = %v", msg)
	}
	if started := rec.next(t, is[agent.TurnStarted]).(agent.TurnStarted); started.TurnID != "turn-2" {
		t.Fatalf("second turn = %+v", started)
	}
}

func TestFailedResults(t *testing.T) {
	cases := []struct {
		result string
		status agent.Status
		msg    string
	}{
		{`{"type":"result","subtype":"success","is_error":true,"result":"API Error: 529 overloaded"}`, agent.StatusFailed, "API Error: 529 overloaded"},
		{`{"type":"result","subtype":"error_max_turns","is_error":true}`, agent.StatusFailed, "error_max_turns"},
		{`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["tool crashed"]}`, agent.StatusFailed, "tool crashed"},
	}
	for _, tc := range cases {
		s, p, rec, _ := openPeerSession(t)
		go func() { _ = s.Send(ctxT(t), "go") }()
		p.read()
		p.send(tc.result)
		end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
		if end.Status != tc.status || end.Message != tc.msg {
			t.Errorf("%s -> %+v", tc.result, end)
		}
	}
}

func TestDenyAndStopInterruptsTheTurn(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "go") }()
	p.read()
	p.send(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm -rf /tmp/x","description":"clean up"},"tool_use_id":"t1"}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Kind != agent.ApprovalCommand || a.Title != "rm -rf /tmp/x" || a.Detail != "clean up" {
		t.Fatalf("approval = %+v", a)
	}
	errs := make(chan error, 1)
	go func() { errs <- s.Respond(a.ID, agent.DenyAndStop) }()
	reply := p.read()["response"].(map[string]any)
	if body := reply["response"].(map[string]any); body["behavior"] != "deny" || body["interrupt"] != true {
		t.Fatalf("reply = %v", reply)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	p.send(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusInterrupted {
		t.Fatalf("turn ended = %+v", end)
	}
}

func TestAllowSendsTheInputBack(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"r2","request":{"subtype":"can_use_tool","tool_name":"mcp__gh__search","input":{"q":"bug"},"tool_use_id":"t2"}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Kind != agent.ApprovalTool || a.Title != "mcp__gh__search" || a.Detail != `{"q":"bug"}` {
		t.Fatalf("approval = %+v", a)
	}
	go func() { _ = s.Respond(a.ID, agent.Allow) }()
	body := p.read()["response"].(map[string]any)["response"].(map[string]any)
	if body["behavior"] != "allow" || body["updatedInput"].(map[string]any)["q"] != "bug" {
		t.Fatalf("reply = %v", body)
	}
	if err := s.Respond(a.ID, "maybe"); err == nil {
		t.Fatal("unknown decisions are refused")
	}
}

func TestCancelledAndUnknownControlRequests(t *testing.T) {
	_, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"r3","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/repo/a.go","content":"x"},"tool_use_id":"t3"}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Title != "a.go" {
		t.Fatalf("approval = %+v", a)
	}
	p.send(`{"type":"control_cancel_request","request_id":"r3"}`)
	if got := rec.next(t, is[agent.ApprovalResolved]).(agent.ApprovalResolved); got.ID != a.ID {
		t.Fatalf("resolved = %+v", got)
	}
	p.send(`{"type":"control_request","request_id":"r4","request":{"subtype":"hook_callback"}}`)
	if reply := p.read()["response"].(map[string]any); reply["subtype"] != "error" || reply["request_id"] != "r4" {
		t.Fatalf("reply = %v", reply)
	}
}

func TestSubagentMessagesStayOutOfTheTranscript(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "go") }()
	p.read()
	p.send(`{"type":"assistant","parent_tool_use_id":"task1","message":{"id":"m9","content":[{"type":"text","text":"inner"}]}}`)
	p.send(`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"text","text":"outer"}]}}`)
	p.send(`{"type":"result","subtype":"success","is_error":false}`)
	rec.next(t, is[agent.TurnEnded])
	if items := rec.completed(); len(items) != 1 || items[0].Text != "outer" {
		t.Fatalf("items = %+v", items)
	}
}

func TestCloseAndDisconnect(t *testing.T) {
	s, p, rec, stopped := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"r5","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"t5"}}`)
	rec.next(t, is[agent.ApprovalRequested])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ApprovalResolved])
	if !*stopped {
		t.Fatal("closing stops Claude Code")
	}
	if err := s.Send(ctxT(t), "hi"); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("send after close = %v", err)
	}
	if err := s.Interrupt(ctxT(t)); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("interrupt after close = %v", err)
	}

	s2, p2, rec2, _ := openPeerSession(t)
	_ = s2
	p2.out.Close()
	if d := rec2.next(t, is[agent.Disconnected]).(agent.Disconnected); d.Err == nil {
		t.Fatal("disconnected without a cause")
	}
}
