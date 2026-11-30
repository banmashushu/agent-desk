package session

import (
	"errors"
	"fmt"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// window is the newest n of total history items, as a loader cut to n
// gives them.
func window(total, n int) agent.SessionHistory {
	items := make([]agent.Item, 0, n)
	for i := total - n + 1; i <= total; i++ {
		items = append(items, agent.Item{ID: fmt.Sprintf("h-%d", i), Kind: agent.ItemAgent})
	}
	return agent.SessionHistory{Items: items, Total: total}
}

func TestASyncPastTheLoadersCutTakesWhatIsNew(t *testing.T) {
	// The first import of 1000 takes the newest 400, and notes 600 left out.
	add, skipped := historyToAdd(0, 0, window(1000, 400))
	if len(add) != 400 || add[0].ID != "h-601" || skipped != 600 {
		t.Fatalf("first import: %d items from %s, skipped %d", len(add), add[0].ID, skipped)
	}
	// One more in the CLI: only it comes.
	add, skipped = historyToAdd(400, 600, window(1001, 400))
	if len(add) != 1 || add[0].ID != "h-1001" || skipped != 600 {
		t.Fatalf("sync: %v, skipped %d", add, skipped)
	}
	// Nothing new: nothing comes, though the window is full.
	if add, _ := historyToAdd(401, 600, window(1001, 400)); len(add) != 0 {
		t.Fatalf("nothing new brought %d", len(add))
	}
	// A loader that does not cut leaves Total out.
	full := window(3, 3)
	full.Total = 0
	if add, skipped := historyToAdd(2, 0, full); len(add) != 1 || add[0].ID != "h-3" || skipped != 0 {
		t.Fatalf("uncut: %v, skipped %d", add, skipped)
	}
}

// TestAnAgentThatCannotForkRefusesTheFork keeps a fork from looking like
// one: without the agent's own fork, the copy's model would not know the
// conversation it shows.
func TestAnAgentThatCannotForkRefusesTheFork(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newFakeDriver() // no Fork
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	defer m.Close()
	orig, err := m.NewSession(agent.Codex, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(orig, "initial task"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	s1.emit(agent.SessionStarted{ProviderID: "prov-orig"}, agent.TurnEnded{Status: agent.StatusDone})
	waitFor(t, func() bool {
		for _, sm := range st.List() {
			if sm.ID == orig && sm.ProviderID == "prov-orig" {
				return true
			}
		}
		return false
	})
	before := len(m.Sessions())
	if _, err := m.Fork(orig); !errors.Is(err, ErrCannotFork) {
		t.Fatalf("fork = %v", err)
	}
	if len(m.Sessions()) != before {
		t.Fatal("a fork that cannot be was made")
	}
}
