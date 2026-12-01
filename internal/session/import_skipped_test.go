package session

import (
	"context"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// historyDriver is a driver whose external sessions have the history its
// test sets.
type historyDriver struct {
	*fakeDriver
	mu   sync.Mutex
	hist agent.SessionHistory
}

func (d *historyDriver) LoadExternalHistory(context.Context, agent.ExternalSession) (agent.SessionHistory, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hist, nil
}

func (d *historyDriver) setHistory(h agent.SessionHistory) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hist = h
}

// TestALongImportCountsWhatItLeftOut keeps the first import's cut: a
// history longer than the loader's window comes in as its newest part, and
// a later sync must count from there, or it brings back the turns the
// session already has.
func TestALongImportCountsWhatItLeftOut(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := &historyDriver{fakeDriver: newFakeDriver(), hist: window(401, 400)}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Claude: drv}})
	defer m.Close()
	ext := agent.ExternalSession{Provider: agent.Claude, ProviderID: "cli-1", Title: "CLI chat", Cwd: "/repo", UpdatedAt: time.Now()}
	id, err := m.Import(ext)
	if err != nil {
		t.Fatal(err)
	}
	if got := skippedIn(st, id); got != 1 {
		t.Fatalf("the import left out %d, want 1", got)
	}

	// One round in agent-desk: the user's message and the agent's reply.
	if err := m.Send(id, "one more"); err != nil {
		t.Fatal(err)
	}
	side := <-drv.started
	<-side.sent
	side.emit(agent.ItemCompleted{Item: agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "done"}}, agent.TurnEnded{Status: agent.StatusDone})
	waitFor(t, func() bool {
		s, ok := snapshotOf(m, id)
		return ok && len(s.Items) == 402 && !s.Status.Busy()
	})

	// The CLI's history has the same round: nothing is new.
	drv.setHistory(window(403, 400))
	if err := m.SyncSession(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	// The sync runs on the session's actor: a rename queued after it lands
	// once it is done.
	if err := m.Rename(id, "synced"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s, _ := snapshotOf(m, id); return s.Title == "synced" })
	if s, _ := snapshotOf(m, id); len(s.Items) != 402 {
		t.Fatalf("the sync brought %d items back", len(s.Items)-402)
	}
}

func skippedIn(st *store.Sessions, id string) int {
	for _, sm := range st.List() {
		if sm.ID == id {
			return sm.HistorySkipped
		}
	}
	return -1
}

func snapshotOf(m *Manager, id string) (agent.Snapshot, bool) {
	for _, s := range m.Sessions() {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}
