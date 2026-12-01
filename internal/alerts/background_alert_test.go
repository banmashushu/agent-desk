package alerts

import (
	"testing"

	"agent-desk/internal/agent"
)

// TestFinishedWaitsUntilTheBackgroundWorkEnds tells of a session's end
// once: not as its turn ends with work left in the background, nor as that
// work goes on, but as it ends.
func TestFinishedWaitsUntilTheBackgroundWorkEnds(t *testing.T) {
	var w Watcher
	s := snap("root", agent.StatusWorking)
	w.Look([]agent.Snapshot{s})
	s.Status = agent.StatusDone
	s.Background = []agent.BackgroundTask{{ID: "job", Status: "running"}}
	first := w.Look([]agent.Snapshot{s})
	s.Background = []agent.BackgroundTask{{ID: "job", Status: "running", ToolUses: 1}}
	progress := w.Look([]agent.Snapshot{s})
	s.Background = []agent.BackgroundTask{{ID: "job", Status: "completed", ToolUses: 1}}
	end := w.Look([]agent.Snapshot{s})
	again := w.Look([]agent.Snapshot{s})
	if len(first) != 0 || len(progress) != 0 || len(end) != 1 || len(again) != 0 {
		t.Fatalf("finished alerts at the turn's end=%d, background progress=%d, its end=%d, after=%d; want 0/0/1/0",
			len(first), len(progress), len(end), len(again))
	}
}

// TestFinishedWaitsForTheReportOnBackgroundWork tells of a session's end
// once its agent reported on the background work that ended, with that
// report, not as the work ends.
func TestFinishedWaitsForTheReportOnBackgroundWork(t *testing.T) {
	var w Watcher
	s := snap("root", agent.StatusWorking)
	w.Look([]agent.Snapshot{s})
	s.Status = agent.StatusDone
	s.Items = []agent.Item{{Kind: agent.ItemAgent, Text: "started the job"}}
	s.Background = []agent.BackgroundTask{{ID: "job", Status: "running"}}
	w.Look([]agent.Snapshot{s})
	s.Background = []agent.BackgroundTask{{ID: "job", Status: "completed"}}
	s.ReportDue = true
	if got := w.Look([]agent.Snapshot{s}); len(got) != 0 {
		t.Fatalf("alerted before the report: %+v", got)
	}
	s.ReportDue, s.Status = false, agent.StatusWorking
	w.Look([]agent.Snapshot{s})
	s.Status = agent.StatusDone
	s.Items = append(s.Items, agent.Item{Kind: agent.ItemAgent, Text: "the final report"})
	got := w.Look([]agent.Snapshot{s})
	if len(got) != 1 || got[0].Detail != "the final report" {
		t.Fatalf("alerts = %+v, want one with the final report", got)
	}
}
