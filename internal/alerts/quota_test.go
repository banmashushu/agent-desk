package alerts

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

func snapWith(p agent.Provider, used float64, resets time.Time) []quota.Snapshot {
	return []quota.Snapshot{{Provider: p, Available: true, Windows: []quota.Window{{Kind: quota.Weekly, UsedPercent: used, ResetsAt: resets}}}}
}

func TestAWindowWarnsOncePerPeriod(t *testing.T) {
	var w QuotaWatcher
	week := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := w.Look(snapWith(agent.Codex, 95, week)); len(got) != 0 {
		t.Fatalf("a window over the line at start warned: %+v", got)
	}
	w2 := QuotaWatcher{}
	w2.Look(snapWith(agent.Codex, 80, week))
	got := w2.Look(snapWith(agent.Codex, 91, week))
	if len(got) != 1 || got[0].Provider != agent.Codex || got[0].Window.UsedPercent != 91 {
		t.Fatalf("crossing the line = %+v", got)
	}
	if got := w2.Look(snapWith(agent.Codex, 97, week)); len(got) != 0 {
		t.Fatalf("warned twice in a period: %+v", got)
	}
	if got := w2.Look(snapWith(agent.Codex, 92, week.Add(7*24*time.Hour))); len(got) != 1 {
		t.Fatalf("a new period over the line does not warn: %+v", got)
	}
	if got := w2.Look(snapWith(agent.Claude, 10, week)); len(got) != 0 {
		t.Fatalf("a window under the line warned: %+v", got)
	}
}

func TestSourcesThatDisagreeALittleWarnOnce(t *testing.T) {
	var w QuotaWatcher
	ends := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	w.Look(snapWith(agent.Claude, 50, ends))
	if got := w.Look(snapWith(agent.Claude, 92, ends)); len(got) != 1 {
		t.Fatalf("crossing = %+v", got)
	}
	// One source rounds the end to the hour, the other has it to the
	// second; the share hovers at the line.
	for _, look := range []struct {
		used float64
		ends time.Time
	}{{89.6, ends.Add(-37 * time.Second)}, {90, ends}, {91, ends.Add(42 * time.Second)}, {89.9, time.Time{}}} {
		if got := w.Look(snapWith(agent.Claude, look.used, look.ends)); len(got) != 0 {
			t.Fatalf("warned again at %v, %v: %+v", look.used, look.ends, got)
		}
	}
	if got := w.Look([]quota.Snapshot{{Provider: agent.Claude, Available: true}}); len(got) != 0 {
		t.Fatal("a missing window warned")
	}
	if got := w.Look(snapWith(agent.Claude, 93, ends)); len(got) != 0 {
		t.Fatalf("a window that went missing for a look warned again: %+v", got)
	}
}

func TestAWindowThatDropsWellUnderMayWarnAgain(t *testing.T) {
	var w QuotaWatcher
	w.Look(snapWith(agent.Codex, 10, time.Time{}))
	if got := w.Look(snapWith(agent.Codex, 95, time.Time{})); len(got) != 1 {
		t.Fatalf("crossing = %+v", got)
	}
	w.Look(snapWith(agent.Codex, 5, time.Time{})) // a reset card
	if got := w.Look(snapWith(agent.Codex, 90, time.Time{})); len(got) != 1 {
		t.Fatalf("after a reset = %+v", got)
	}
}

func TestEachAgentPrimesWhenItsQuotaFirstShows(t *testing.T) {
	var w QuotaWatcher
	ends := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// At start nothing is read yet: that look must not prime.
	w.Look([]quota.Snapshot{{Provider: agent.Codex}, {Provider: agent.Claude}})
	if got := w.Look(snapWith(agent.Codex, 96, ends)); len(got) != 0 {
		t.Fatalf("a window over the line when first read warned: %+v", got)
	}
	if got := w.Look(append(snapWith(agent.Codex, 97, ends), snapWith(agent.Claude, 99, ends)...)); len(got) != 0 {
		t.Fatalf("the other agent's first read warned: %+v", got)
	}
}
