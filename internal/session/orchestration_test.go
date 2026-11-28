package session

import (
	"sync"
	"testing"

	"agent-desk/internal/agent"
)

func TestRestrictedAndReportingSessionsKeepThatAcrossRestarts(t *testing.T) {
	h := newHarness(t)
	parent := h.newSession()
	id, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: "/repo", ParentID: parent, Restricted: true, Reporting: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := h.session(id, func(agent.Snapshot) bool { return true }); !s.Restricted || !s.Reporting {
		t.Fatalf("snapshot = %+v", s)
	}
	h.sendAndStart(id, "go")
	h.driver.mu.Lock()
	restricted := h.driver.starts[0].Restricted
	h.driver.mu.Unlock()
	if !restricted {
		t.Fatal("a restricted session's agent starts restricted")
	}
	if err := h.m.Reported(id); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return !s.Reporting })
	h.m.Close()
	h.open()
	if s := h.session(id, func(agent.Snapshot) bool { return true }); !s.Restricted || s.Reporting {
		t.Fatalf("after restart = %+v", s)
	}
}

func TestStoppingIsSeenFirst(t *testing.T) {
	var mu sync.Mutex
	var stopped []string
	h := newHarnessWith(t, func(o *Options) {
		o.OnInterrupt = func(id string) { mu.Lock(); defer mu.Unlock(); stopped = append(stopped, id) }
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"},
		agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Options: []agent.Decision{agent.Allow, agent.DenyAndStop}}})
	h.session(id, status(agent.StatusWaiting))
	if err := h.m.Respond(id, "a1", agent.DenyAndStop); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stopped) != 1 || stopped[0] != id {
		t.Fatalf("deny and stop is a stop: %v", stopped)
	}
}

func TestAWaitBetweenTurnsEndsLikeATurn(t *testing.T) {
	var mu sync.Mutex
	ended := 0
	h := newHarnessWith(t, func(o *Options) {
		o.OnTurnEnded = func(agent.Snapshot) { mu.Lock(); defer mu.Unlock(); ended++ }
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.TurnEnded{Status: agent.StatusDone})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return ended == 1 })
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "bg", Options: []agent.Decision{agent.Allow}}})
	h.session(id, status(agent.StatusWaiting))
	agentSide.emit(agent.ApprovalResolved{ID: "bg"})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return ended == 2 })
}
