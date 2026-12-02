package desktop

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

type dotAutoCore struct {
	fakeAutoCore
	mu      sync.Mutex
	snaps   []agent.Snapshot
	observe func()
	posted  chan string
}

func (c *dotAutoCore) Subscribe(fn func()) func() {
	c.mu.Lock()
	c.observe = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.observe = nil
		c.mu.Unlock()
	}
}

func (c *dotAutoCore) Sessions() []agent.Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]agent.Snapshot(nil), c.snaps...)
}

func (c *dotAutoCore) Record(_ string, items []agent.Item) error {
	for _, it := range items {
		c.posted <- it.Text
	}
	return nil
}

func (c *dotAutoCore) update(snaps ...agent.Snapshot) {
	c.mu.Lock()
	c.snaps = snaps
	fn := c.observe
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func setupDotScheduler(t *testing.T) (*automationScheduler, *dotAutoCore) {
	t.Helper()
	st, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Get()
	cfg.Companion.SessionID = "dot"
	cfg.Companion.DeliverAutomations = true
	if err := st.Save(cfg); err != nil {
		t.Fatal(err)
	}
	c := &dotAutoCore{posted: make(chan string, 8)}
	c.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking})
	sched := newAutomationScheduler(nil, c, nil, st, nil)
	if _, err := sched.RunJob(context.Background(), config.Automation{Name: "Check", Provider: agent.Claude, Prompt: "check"}); err != nil {
		t.Fatal(err)
	}
	return sched, c
}

func TestAutomationBriefWaitsForDelegatedChildReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, c := setupDotScheduler(t)
		synctest.Wait()

		root := agent.Snapshot{ID: "s-auto-1", Status: agent.StatusDone, Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Delegated to child"}}}
		kid := agent.Snapshot{ID: "child", ParentID: root.ID, Reporting: true, Status: agent.StatusWorking}
		c.update(root, kid)
		synctest.Wait()

		select {
		case got := <-c.posted:
			t.Fatalf("Dot received premature intermediate reply %q while child was still active", got)
		default:
		}

		root.Items = append(root.Items, agent.Item{Kind: agent.ItemAgent, Text: "Final report"})
		kid.Status = agent.StatusDone
		kid.Reporting = false
		c.update(root, kid)
		synctest.Wait()

		select {
		case got := <-c.posted:
			if got != "Final report" {
				t.Fatalf("Dot received %q, want Final report", got)
			}
		default:
			t.Fatal("Dot never received Final report")
		}
	})
}

func TestLongRunningAutomationStillDeliversBrief(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, c := setupDotScheduler(t)
		synctest.Wait()
		time.Sleep(16 * time.Minute)
		synctest.Wait()

		c.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusDone, Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Long run completed"}}})
		synctest.Wait()

		select {
		case got := <-c.posted:
			if got != "Long run completed" {
				t.Fatalf("Dot received %q, want Long run completed", got)
			}
		default:
			t.Fatal("Dot missed briefing after 16-minute run")
		}
	})
}

func TestManualRunBriefSurvivesLaunchContextCancel(t *testing.T) {
	st, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Get()
	cfg.Companion.SessionID = "dot"
	cfg.Companion.DeliverAutomations = true
	if err := st.Save(cfg); err != nil {
		t.Fatal(err)
	}
	c := &dotAutoCore{posted: make(chan string, 4)}
	c.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking})
	sched := newAutomationScheduler(nil, c, nil, st, nil)

	launchCtx, cancel := context.WithCancel(context.Background())
	if _, err := sched.RunJob(launchCtx, config.Automation{Name: "Manual", Provider: agent.Claude, Prompt: "run"}); err != nil {
		t.Fatal(err)
	}
	// Mimic UI Run Now cancelling its short-lived request context once started.
	cancel()
	time.Sleep(20 * time.Millisecond)

	c.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusDone, Items: []agent.Item{{Kind: agent.ItemAgent, Text: "manual finished"}}})
	select {
	case got := <-c.posted:
		if got != "manual finished" {
			t.Fatalf("Dot received %q, want manual finished", got)
		}
	case <-time.After(time.Second):
		t.Fatal("Dot subscription died when launch context was cancelled")
	}
}
