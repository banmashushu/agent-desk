package session

import (
	"errors"
	"sync"
	"testing"

	"agent-desk/internal/agent"
)

func TestAChildSessionWorksOnADeliveredTask(t *testing.T) {
	h := newHarness(t)
	parent := h.newSession()
	child, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: "/repo", ParentID: parent, Title: "write the tests"})
	if err != nil {
		t.Fatal(err)
	}
	s := h.session(child, status(agent.StatusIdle))
	if s.ParentID != parent || s.Title != "write the tests" {
		t.Fatalf("child = %+v", s)
	}
	task := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: "add tests for the parser"}
	if err := h.m.Deliver(child, []agent.Item{task}, "[agent-desk] Task: add tests for the parser"); err != nil {
		t.Fatal(err)
	}
	agentSide := <-h.driver.started
	if got := <-agentSide.sent; got != "[agent-desk] Task: add tests for the parser" {
		t.Fatalf("agent got %q", got)
	}
	s = h.session(child, func(s agent.Snapshot) bool { return len(s.Items) == 1 })
	if it := s.Items[0]; it.Kind != agent.ItemNote || it.Code != agent.NoteTask || it.Text != "add tests for the parser" || it.ID == "" {
		t.Fatalf("the task shows as a note, not as the user's message: %+v", it)
	}
	if s.Status != agent.StatusWorking || s.Title != "write the tests" {
		t.Fatalf("child = %+v", s)
	}

	h.m.Close()
	h.open()
	if s := h.session(child, func(agent.Snapshot) bool { return true }); s.ParentID != parent {
		t.Fatalf("the parent is kept: %+v", s)
	}
}

func TestDeliverRefusesBadRequests(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.Deliver("nope", nil, "x"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("unknown = %v", err)
	}
	if err := h.m.Deliver(id, nil, "  "); !errors.Is(err, agent.ErrEmptyMessage) {
		t.Fatalf("empty = %v", err)
	}
	if _, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: "/repo", ParentID: "nope"}); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("unknown parent = %v", err)
	}
}

func TestTheTurnHookSeesEachFinishedTurn(t *testing.T) {
	var mu sync.Mutex
	var ended []agent.Snapshot
	h := newHarnessWith(t, func(o *Options) {
		o.OnTurnEnded = func(s agent.Snapshot) {
			mu.Lock()
			defer mu.Unlock()
			ended = append(ended, s)
		}
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"},
		agent.ItemCompleted{Item: agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "all done"}},
		agent.TurnEnded{Status: agent.StatusDone})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(ended) == 1 })
	mu.Lock()
	defer mu.Unlock()
	if s := ended[0]; s.ID != id || s.Status != agent.StatusDone {
		t.Fatalf("ended = %+v", s)
	}
	if last, _ := ended[0].LastItem(); last.Text != "all done" {
		t.Fatalf("the hook sees the turn's items: %+v", last)
	}
}

func TestEachStartGetsItsOwnMCPAccess(t *testing.T) {
	var mu sync.Mutex
	issued, revoked := 0, 0
	h := newHarnessWith(t, func(o *Options) {
		o.MCP = func(sessionID string) (*agent.MCPServer, func()) {
			mu.Lock()
			defer mu.Unlock()
			issued++
			return &agent.MCPServer{Name: "agent-desk", URL: "http://127.0.0.1:1/mcp", Token: sessionID + "-token"}, func() {
				mu.Lock()
				defer mu.Unlock()
				revoked++
			}
		}
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	h.driver.mu.Lock()
	got := h.driver.starts[0].MCP
	h.driver.mu.Unlock()
	if got == nil || got.Token != id+"-token" || got.Name != "agent-desk" {
		t.Fatalf("start options MCP = %+v", got)
	}
	agentSide.emit(agent.Disconnected{Err: errBoom})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return revoked == 1 })
	h.m.Close()
	mu.Lock()
	defer mu.Unlock()
	if issued != 1 || revoked != 1 {
		t.Fatalf("issued %d, revoked %d", issued, revoked)
	}
}

// hooked is a harness that records the orchestration hooks.
type hooked struct {
	*harness
	mu          sync.Mutex
	ended       []agent.Snapshot
	interrupted []string
	sent        []string
}

func newHooked(t *testing.T) *hooked {
	h := &hooked{}
	h.harness = newHarnessWith(t, func(o *Options) {
		o.OnTurnEnded = func(s agent.Snapshot) { h.mu.Lock(); h.ended = append(h.ended, s); h.mu.Unlock() }
		o.OnInterrupt = func(id string) { h.mu.Lock(); h.interrupted = append(h.interrupted, id); h.mu.Unlock() }
		o.OnSend = func(id string) { h.mu.Lock(); h.sent = append(h.sent, id); h.mu.Unlock() }
	})
	return h
}

func (h *hooked) endedWith(t *testing.T, st agent.Status) {
	t.Helper()
	waitFor(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.ended) > 0 && h.ended[len(h.ended)-1].Status == st
	})
}

func TestTheTurnHookSeesTurnsThatEndBadly(t *testing.T) {
	h := newHooked(t)
	h.driver.startErr = errBoom
	id := h.newSession()
	if err := h.m.Send(id, "go"); err != nil {
		t.Fatal(err)
	}
	h.endedWith(t, agent.StatusFailed)

	h.driver.startErr = nil
	other := h.newSession()
	agentSide := h.sendAndStart(other, "go")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.Disconnected{Err: errBoom})
	h.endedWith(t, agent.StatusInterrupted)

	h.driver.gate = make(chan struct{})
	third := h.newSession()
	if err := h.m.Send(third, "go"); err != nil {
		t.Fatal(err)
	}
	h.session(third, status(agent.StatusWorking))
	if err := h.m.Interrupt(third); err != nil {
		t.Fatal(err)
	}
	h.endedWith(t, agent.StatusInterrupted)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.interrupted) != 1 || h.interrupted[0] != third || len(h.sent) != 3 {
		t.Fatalf("interrupted %v, sent %v", h.interrupted, h.sent)
	}
}

func TestRecordAddsNotesWithoutWakingTheAgent(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "kid", Text: "done"}
	if err := h.m.Record(id, []agent.Item{note}); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 1 })
	if s.Status != agent.StatusIdle || s.Items[0].Code != agent.NoteChildResult || s.Items[0].ID == "" {
		t.Fatalf("session = %+v", s)
	}
	if starts, _ := h.driver.counts(); starts != 0 {
		t.Fatal("recording must not start the agent")
	}
	if err := h.m.Record("nope", nil); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("unknown = %v", err)
	}
}
