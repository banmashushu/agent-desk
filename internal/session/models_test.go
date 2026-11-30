package session

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestTheChosenModelIsKeptApartFromTheReportedOne(t *testing.T) {
	h := newHarness(t)
	id, err := h.m.NewSession(agent.Codex, "/repo", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetModel(id, "fast", "high"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Effort == "high" })
	h.sendAndStart(id, "go")
	h.driver.mu.Lock()
	opts := h.driver.starts[0]
	h.driver.mu.Unlock()
	if opts.Model != "fast" || opts.Effort != "high" {
		t.Fatalf("start options = %+v", opts)
	}
	// The agent reports what it runs; the choice stays.
	s := h.session(id, func(s agent.Snapshot) bool { return s.Model == "model-x" })
	if s.ModelChoice != "fast" || s.Effort != "high" {
		t.Fatalf("snapshot = %+v", s)
	}
	h.m.Close()
	h.open()
	if s := h.session(id, func(agent.Snapshot) bool { return true }); s.ModelChoice != "fast" || s.Effort != "high" {
		t.Fatalf("after restart = %+v", s)
	}
}

func TestSetModelSwitchesARunningAgent(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	if err := h.m.SetModel(id, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetModel(id, "fast", "low"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.models) == 2 && agentSide.models[1] == "fast:low"
	})
	for _, bad := range []string{"--bare", "a b", string(make([]byte, 200))} {
		if err := h.m.SetModel(id, bad, ""); err == nil {
			t.Errorf("model %q should be refused", bad)
		}
	}
	if err := h.m.SetModel(id, "fast", "-x"); err == nil {
		t.Error("an effort that reads as a flag should be refused")
	}
	if err := h.m.SetModel("nope", "fast", ""); err == nil {
		t.Error("an unknown session should be refused")
	}
}

func TestModelsAreFetchedOnceAndAnnounced(t *testing.T) {
	h := newHarness(t)
	calls := make(chan struct{}, 16)
	cancel := h.m.Subscribe(func() { calls <- struct{}{} })
	defer cancel()
	if got := h.m.Models(agent.Codex); got != nil {
		t.Fatalf("the first call starts fetching and has nothing yet: %+v", got)
	}
	waitFor(t, func() bool { return len(h.m.Models(agent.Codex)) == 1 })
	got := h.m.Models(agent.Codex)
	if got[0].ID != "fast" || len(got[0].Efforts) != 2 {
		t.Fatalf("models = %+v", got)
	}
	h.driver.mu.Lock()
	listed := h.driver.listed
	h.driver.mu.Unlock()
	if listed != 1 {
		t.Fatalf("listed %d times", listed)
	}
	if h.m.Models(agent.Claude) != nil {
		t.Fatal("a provider without a driver has no models")
	}
}

func TestARejectedModelIsNotKept(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	agentSide.mu.Lock()
	agentSide.rejected = "nonsense"
	agentSide.mu.Unlock()
	if err := h.m.SetModel(id, "fast", "low"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.ModelChoice == "fast" })
	if err := h.m.SetModel(id, "nonsense", ""); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, func(s agent.Snapshot) bool {
		last, _ := s.LastItem()
		return last.Code == agent.NoteModelFailed
	})
	if s.ModelChoice != "fast" || s.Effort != "low" {
		t.Fatalf("the choice goes back to what the agent runs: %q/%q", s.ModelChoice, s.Effort)
	}
	if s.Model == "nonsense" {
		t.Fatal("a model the agent never confirmed is not shown as running")
	}
}

func TestModelSwitchesGoOneAtATime(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.gate, agentSide.rejected = gate, "a"
	agentSide.mu.Unlock()
	switches := func() []string {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return append([]string(nil), agentSide.models...)
	}
	if err := h.m.SetModel(id, "a", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(switches()) == 1 })
	for _, m := range []string{"b", "c"} {
		if err := h.m.SetModel(id, m, "high"); err != nil {
			t.Fatal(err)
		}
	}
	h.session(id, func(s agent.Snapshot) bool { return s.ModelChoice == "c" })
	if got := switches(); len(got) != 1 {
		t.Fatalf("a second switch went out while one was in flight: %v", got)
	}
	close(gate)
	// The refused "a" is noted; only the latest choice follows it.
	waitFor(t, func() bool { got := switches(); return len(got) == 2 && got[1] == "c:high" })
	s := h.session(id, func(s agent.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Code == agent.NoteModelFailed
	})
	if s.ModelChoice != "c" {
		t.Fatalf("choice = %q", s.ModelChoice)
	}
	if err := h.m.SetModel(id, "d", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got := switches(); return len(got) == 3 && got[2] == "d:" })
}

func TestAnEffortTakenOnlyAtAStartStartsTheAgentAgain(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	agentSide.mu.Lock()
	agentSide.rejected = "" // the fake takes models; effort below needs a restart
	agentSide.modelErr = agent.ErrNeedsRestart
	agentSide.mu.Unlock()
	if err := h.m.SetModel(id, "", "max"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, _, closed := agentSide.state(); return closed })
	s := h.session(id, status(agent.StatusDone))
	if s.Effort != "max" || len(s.Items) == 0 || s.Items[len(s.Items)-1].Code == agent.NoteModelFailed {
		t.Fatalf("effort %q, last note %+v", s.Effort, s.Items[len(s.Items)-1])
	}
}

func TestALaterChoiceSparesARestartTheEarlierNeeded(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.gate, agentSide.rejected, agentSide.restartFor = gate, "", "max"
	agentSide.mu.Unlock()
	if err := h.m.SetModel(id, "", "max"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { agentSide.mu.Lock(); defer agentSide.mu.Unlock(); return len(agentSide.models) == 1 })
	if err := h.m.SetModel(id, "", "high"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Effort == "high" })
	close(gate)
	waitUntil(t, func() bool { agentSide.mu.Lock(); defer agentSide.mu.Unlock(); return len(agentSide.models) == 2 })
	h.session(id, status(agent.StatusDone))
	if _, _, closed := agentSide.state(); closed {
		t.Fatal("the agent started again for a choice already replaced")
	}
}
