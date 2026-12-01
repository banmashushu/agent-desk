package session

import (
	"sync/atomic"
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

func TestStreamingOutputSpeedIsMeasuredAccurately(t *testing.T) {
	h := newHarness(t)
	var clockNano atomic.Int64
	base := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	clockNano.Store(base.UnixNano())
	h.m.opts.Now = func() time.Time { return time.Unix(0, clockNano.Load()).UTC() }

	id := h.newSession()
	agentSide := h.sendAndStart(id, "write code")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	agentSide.emit(agent.ItemStarted{Item: agent.Item{ID: "a1", Kind: agent.ItemAgent}})
	// First delta starts the generation clock (TTFT excluded).
	clockNano.Store(base.Add(2 * time.Second).UnixNano())
	firstPart := "Here is a detailed explanation of the architecture "
	agentSide.emit(agent.ItemDelta{ID: "a1", Delta: firstPart})
	h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && s.Live.Text == firstPart })
	// Stream over 2 seconds.
	clockNano.Store(base.Add(4 * time.Second).UnixNano())
	secondPart := "and implementation details with tests and benchmarks across every package."
	full := firstPart + secondPart
	agentSide.emit(agent.ItemDelta{ID: "a1", Delta: secondPart})
	h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && s.Live.Text == full })
	agentSide.emit(agent.ItemCompleted{Item: agent.Item{ID: "a1", Kind: agent.ItemAgent, Text: full}})
	// Provider reports 220 output tokens -> 220 / 2s = 110 tok/s.
	agentSide.emit(agent.UsageReported{Usage: agent.Usage{Input: 1000, Cached: 800, Output: 220}})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})

	s := h.session(id, status(agent.StatusDone))
	tps, ok := s.Usage.TokensPerSecond()
	if !ok || tps < 105 || tps > 115 {
		t.Fatalf("session tok/s = %.2f (ok=%v), usage=%+v; want ~110 tok/s", tps, ok, s.Usage)
	}
	var foundReply bool
	for _, it := range s.Items {
		if it.ID == "a1" {
			foundReply = true
			if rtps, rok := it.TokensPerSecond(); !rok || rtps <= 0 {
				t.Fatalf("reply item speed = %.2f (ok=%v), item=%+v", rtps, rok, it)
			}
		}
	}
	if !foundReply {
		t.Fatalf("missing completed reply a1 in %+v", s.Items)
	}

	// Verify both reply-level and session-level tok/s survive restart.
	h.m.Close()
	h.open()
	reloaded := h.session(id, status(agent.StatusDone))
	if rtps, ok := reloaded.Usage.TokensPerSecond(); !ok || rtps < 105 || rtps > 115 {
		t.Fatalf("reloaded session tok/s = %.2f (ok=%v), usage=%+v", rtps, ok, reloaded.Usage)
	}
	var foundAfter bool
	for _, it := range reloaded.Items {
		if it.ID == "a1" {
			foundAfter = true
			if rtps, rok := it.TokensPerSecond(); !rok || rtps <= 0 {
				t.Fatalf("reloaded reply speed = %.2f (ok=%v), item=%+v", rtps, rok, it)
			}
		}
	}
	if !foundAfter {
		t.Fatalf("missing reloaded reply a1 in %+v", reloaded.Items)
	}
}

func TestSingleChunkReplyMeasuresSpeedFromLastActivity(t *testing.T) {
	h := newHarness(t)
	var clockNano atomic.Int64
	base := time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC)
	clockNano.Store(base.UnixNano())
	h.m.opts.Now = func() time.Time { return time.Unix(0, clockNano.Load()).UTC() }

	id := h.newSession()
	agentSide := h.sendAndStart(id, "summarize changes")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	// Tool finishes at +5s, resetting lastActivityAt.
	clockNano.Store(base.Add(5 * time.Second).UnixNano())
	agentSide.emit(agent.ItemCompleted{Item: agent.Item{ID: "tool1", Kind: agent.ItemTool, Title: "git diff"}})
	h.session(id, func(s agent.Snapshot) bool { return len(s.Items) >= 2 })

	// Agent delivers entire reply in a single chunk 2 seconds after the tool finished.
	clockNano.Store(base.Add(7 * time.Second).UnixNano())
	reply := "Here is a complete summary of every change across internal/store, internal/session, and internal/view with persistence and single-chunk speed tracking."
	agentSide.emit(agent.ItemStarted{Item: agent.Item{ID: "msg-1", Kind: agent.ItemAgent}})
	agentSide.emit(agent.ItemDelta{ID: "msg-1", Delta: reply})
	agentSide.emit(agent.ItemCompleted{Item: agent.Item{ID: "msg-1", Kind: agent.ItemAgent, Text: reply}})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})

	s := h.session(id, status(agent.StatusDone))
	var got *agent.Item
	for i := range s.Items {
		if s.Items[i].ID == "msg-1" {
			got = &s.Items[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("missing msg-1 in %+v", s.Items)
	}
	tps, ok := got.TokensPerSecond()
	if !ok || tps <= 0 {
		t.Fatalf("single-chunk reply tok/s = %.2f (ok=%v), item=%+v", tps, ok, *got)
	}
	if got.GenDurationMs != 2000 {
		t.Fatalf("GenDurationMs = %d, want 2000 (excluding 5s tool time)", got.GenDurationMs)
	}
}
