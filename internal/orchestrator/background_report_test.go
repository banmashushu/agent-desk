package orchestrator

import (
	"testing"

	"agent-desk/internal/agent"
)

// TestAFastBackgroundJobWaitsForTheFinalReply keeps a child's report for
// the turn that follows its background work, even when that work ends
// within the settle delay of the turn that started it.
func TestAFastBackgroundJobWaitsForTheFinalReply(t *testing.T) {
	o, f, timers := newOrch(t)
	id, err := createID(o, "root", CreateRequest{Agent: "claude", Prompt: "compile the report"})
	if err != nil {
		t.Fatal(err)
	}
	set := func(status string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		s := f.snaps[id]
		s.Background = []agent.BackgroundTask{{ID: "a", Status: status}}
		f.snaps[id] = s
	}
	set("running")
	f.finish(o, id, "I started the background agent", agent.StatusDone)
	// The job ends before the first turn's settle delay is up; the session
	// ends its turn again once the agent reported on it.
	set("completed")
	timers.fire()
	if before := toRoot(f.deliveries()); len(before) != 0 {
		t.Fatalf("delivered before the final turn: %q", before[0].notes[0].Text)
	}
	f.finish(o, id, "Here is the final report", agent.StatusDone)
	timers.fire()
	got := toRoot(f.deliveries())
	if len(got) != 1 || got[0].notes[0].Text != "Here is the final report" {
		t.Fatalf("parent deliveries = %+v, want the final report alone", got)
	}
}

// TestAgentStatusShowsBackgroundWorkAsWorking tells the parent a child
// whose turn ended with tasks still running in the background works.
func TestAgentStatusShowsBackgroundWorkAsWorking(t *testing.T) {
	o, f, _ := newOrch(t)
	id, err := createID(o, "root", CreateRequest{Agent: "claude", Prompt: "analyze"})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	s := f.snaps[id]
	s.Status = agent.StatusDone
	s.Background = []agent.BackgroundTask{{ID: "active", Status: "running"}}
	f.snaps[id] = s
	f.mu.Unlock()
	info, err := o.AgentStatus("root", id)
	if err != nil {
		t.Fatal(err)
	}
	if info.Status != "working" {
		t.Fatalf("status = %q, want working for a child with background work", info.Status)
	}
}
