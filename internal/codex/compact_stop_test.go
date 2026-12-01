package codex

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// startCompact asks th to compact and returns the server's view of it;
// done gets Compact's result.
func startCompact(t *testing.T, th *thread, s *fakeServer) (req map[string]any, done chan error) {
	t.Helper()
	done = make(chan error, 1)
	go func() { done <- th.Compact(testCtx(t)) }()
	return s.expect("thread/compact/start"), done
}

// expectNormalTurnUntouched starts a user turn and steers it: the server
// sees turn/start, then turn/steer, and no interrupt between them.
func expectNormalTurnUntouched(t *testing.T, th *thread, s *fakeServer) {
	t.Helper()
	sent := make(chan error, 1)
	go func() { sent <- th.Send(testCtx(t), "next task") }()
	s.reply(s.expect("turn/start"), `{"turn":{"id":"t2"}}`)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t2","status":"inProgress"}}`)
	go func() { sent <- th.Send(testCtx(t), "more") }()
	s.reply(s.expect("turn/steer"), `{}`)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
}

func stopState(th *thread) (compacting, stop bool) {
	th.mu.Lock()
	defer th.mu.Unlock()
	return th.compacting, th.stopCompact
}

func TestStopBeforeTheCompactionTurnStartsInterruptsThatTurn(t *testing.T) {
	th, s, rec := openThread(t)
	req, done := startCompact(t, th, s)
	s.reply(req, `{}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := th.Interrupt(testCtx(t)); err != nil {
		t.Fatal(err)
	}

	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"compact1","status":"inProgress"}}`)
	stop := s.expect("turn/interrupt")
	if p := stop["params"].(map[string]any); p["turnId"] != "compact1" || p["threadId"] != tid {
		t.Fatalf("turn/interrupt params = %v, want the compaction turn", p)
	}
	s.reply(stop, `{}`)
	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"interrupted"}}`)
	end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
	if end.Status != agent.StatusInterrupted {
		t.Fatalf("compaction ended %v, want interrupted", end.Status)
	}
	expectNormalTurnUntouched(t, th, s)
}

func TestFailedCompactionForgetsTheStop(t *testing.T) {
	th, s, _ := openThread(t)
	req, done := startCompact(t, th, s)
	if err := th.Interrupt(testCtx(t)); err != nil { // while the request is out
		t.Fatal(err)
	}
	s.send(fmt.Sprintf(`{"id":%v,"error":{"code":-32600,"message":"cannot compact now"}}`, req["id"]))
	if err := <-done; err == nil {
		t.Fatal("compaction was refused, yet Compact succeeded")
	}
	if c, stop := stopState(th); c || stop {
		t.Fatalf("after a failed compaction compacting=%v stop=%v", c, stop)
	}
	expectNormalTurnUntouched(t, th, s)
}

func TestStopOutsideACompactionIsNotRemembered(t *testing.T) {
	th, s, _ := openThread(t)
	if err := th.Interrupt(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	if _, stop := stopState(th); stop {
		t.Fatal("a stop between turns was kept for later")
	}
	expectNormalTurnUntouched(t, th, s)
}

func TestDisconnectForgetsAPendingCompactionStop(t *testing.T) {
	th, s, _ := openThread(t)
	req, done := startCompact(t, th, s)
	s.reply(req, `{}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := th.Interrupt(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	if _, stop := stopState(th); !stop {
		t.Fatal("the stop was not remembered")
	}
	th.shut(errors.New("app server went away"))
	if c, stop := stopState(th); c || stop {
		t.Fatalf("after a disconnect compacting=%v stop=%v", c, stop)
	}
}

func TestCompactionEndingBeforeItsStartForgetsTheStop(t *testing.T) {
	th, s, _ := openThread(t)
	req, done := startCompact(t, th, s)
	s.reply(req, `{}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := th.Interrupt(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"completed"}}`)
	waitFor(t, func() bool { c, stop := stopState(th); return !c && !stop })
	expectNormalTurnUntouched(t, th, s)
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition never held")
}
