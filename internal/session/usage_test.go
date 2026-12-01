package session

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestASessionAddsUpWhatItUsed(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 1000, Cached: 800, Output: 50}})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	s := h.session(id, status(agent.StatusDone))
	if s.Usage.Input != 1000 || s.Usage.Cached != 800 || s.Usage.Output != 50 || s.Usage.Work <= 0 {
		t.Fatalf("usage = %+v", s.Usage)
	}
	work := s.Usage.Work
	if err := h.m.Send(id, "again"); err != nil {
		t.Fatal(err)
	}
	<-agentSide.sent
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 3000, Output: 70}, Total: true})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	s = h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && s.Usage.Work > work })
	if s.Usage.Input != 3000 || s.Usage.Output != 70 {
		t.Fatalf("a whole, as the agent counts it: %+v", s.Usage)
	}
	h.m.Close()
	h.open()
	if got := h.session(id, status(agent.StatusDone)).Usage; got.Input != 3000 || got.Work != s.Usage.Work {
		t.Fatalf("after a restart = %+v", got)
	}
	if (agent.Usage{Input: 1, Output: 2, Work: time.Second}).Plus(agent.Usage{Input: 3, Work: time.Second}).Tokens() != 6 {
		t.Fatal("Plus adds wrong")
	}
}

func TestWaitingForTheUserIsNotWork(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	s := h.session(id, status(agent.StatusDone))
	before := s.Usage.Work
	// An approval between turns: the user is away a while.
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "a", Title: "x"}})
	h.session(id, status(agent.StatusWaiting))
	for i := 0; i < 30; i++ {
		h.now() // the clock runs while nobody answers
	}
	agentSide.emit(agent.ApprovalResolved{ID: "a"})
	s = h.session(id, status(agent.StatusDone))
	if s.Usage.Work != before {
		t.Fatalf("waiting counted as work: %v, was %v", s.Usage.Work, before)
	}
}

func TestTheAgentsOwnCountNeverGoesDown(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 5000, Output: 100}, Total: true})
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 40, Output: 2}, Total: true}) // counting anew
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if s := h.session(id, status(agent.StatusDone)); s.Usage.Input != 5000 || s.Usage.Output != 100 {
		t.Fatalf("usage = %+v", s.Usage)
	}
}

// TestUsageIsKeptPerDay: the trend shows what was used each day, not a
// session's whole lifetime on the day it was last active.
func TestUsageIsKeptPerDay(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 1000, Cached: 800, Output: 50}})
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 3000, Output: 70}, Total: true})
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 40, Output: 2}, Total: true}) // counting anew: nothing new
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	s := h.session(id, status(agent.StatusDone))
	var sum int64
	for _, n := range s.Usage.DailyTokens() {
		sum += n
	}
	if sum != 3070 {
		t.Fatalf("daily = %v, want 3070 in all", s.Usage.DailyTokens())
	}
	h.m.Close()
	h.open()
	if got := h.session(id, status(agent.StatusDone)).Usage; got.Daily != s.Usage.Daily {
		t.Fatalf("after a restart daily = %q, want %q", got.Daily, s.Usage.Daily)
	}
}
