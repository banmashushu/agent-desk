package session

import (
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// TestASpeedTierChosenWhileStartingIsApplied keeps Fast Mode turned off
// while the agent starts from sending requests at the old tier.
func TestASpeedTierChosenWhileStartingIsApplied(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.SetServiceTier(id, "priority"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.ServiceTier == "priority" })

	gate := make(chan struct{})
	h.driver.mu.Lock()
	h.driver.gate = gate
	h.driver.mu.Unlock()
	if err := h.m.Send(id, "go"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusWorking))
	// Fast Mode goes off while the agent is still starting.
	if err := h.m.SetServiceTier(id, "default"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.ServiceTier == "default" })
	close(gate)

	var side *fakeSession
	select {
	case side = <-h.driver.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was never started")
	}
	<-side.sent
	h.driver.mu.Lock()
	startedWith := h.driver.starts[0].ServiceTier
	h.driver.mu.Unlock()
	if startedWith != "priority" {
		t.Fatalf("started with tier %q, want the tier of the start, priority", startedWith)
	}
	if got := side.serviceTiers(); !slices.Equal(got, []string{"default"}) {
		t.Fatalf("tiers asked of the started agent = %v, want [default]", got)
	}
}
