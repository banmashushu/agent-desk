package orchestrator

import (
	"testing"

	"agent-desk/internal/agent"
)

// TestAChildWithWorkInTheBackgroundReportsWhenItIsDone keeps a child's
// report until the tasks its turn left running in the background end:
// what it says before then is not its result.
func TestAChildWithWorkInTheBackgroundReportsWhenItIsDone(t *testing.T) {
	o, f, tm := newOrch(t)
	id, err := createID(o, "root", CreateRequest{Agent: "claude", Prompt: "fix the review"})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	s := f.snaps[id]
	s.Background = []agent.BackgroundTask{{ID: "a1", Status: "running"}}
	f.snaps[id] = s
	f.mu.Unlock()
	f.finish(o, id, "launched 6 agents", agent.StatusDone)
	tm.fire()
	if d := toRoot(f.deliveries()); len(d) != 0 {
		t.Fatalf("reported while its agents ran: %+v", d)
	}
	f.mu.Lock()
	s = f.snaps[id]
	s.Background = []agent.BackgroundTask{{ID: "a1", Status: "completed"}}
	f.snaps[id] = s
	f.mu.Unlock()
	f.finish(o, id, "all 6 fixed", agent.StatusDone)
	tm.fire()
	d := toRoot(f.deliveries())
	if len(d) != 1 || d[0].notes[0].Text != "all 6 fixed" {
		t.Fatalf("delivered = %+v", d)
	}
}

func toRoot(ds []delivery) []delivery {
	var out []delivery
	for _, d := range ds {
		if d.id == "root" {
			out = append(out, d)
		}
	}
	return out
}
