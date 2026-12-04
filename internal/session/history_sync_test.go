package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

func TestSyncBackfillsLegacyCodexHistoryDurably(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	const id = "old-import"
	if err := st.Put(store.SessionMeta{ID: id, ProviderID: "thread", Provider: agent.Codex, Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	user := agent.Item{ID: "cx-u-1", Kind: agent.ItemUser, Text: "review"}
	note := agent.Item{ID: "note", Kind: agent.ItemNote, Local: true, Text: "kept locally"}
	tool := agent.Item{ID: "cx-mcp-2", Kind: agent.ItemTool, Title: "docs.find"}
	answer := agent.Item{ID: "cx-a-3", Kind: agent.ItemAgent, Text: "done"}
	localUser := agent.Item{ID: "user-local", Kind: agent.ItemUser, Text: "again", Files: []string{"attachment"}, Checkpoint: "save"}
	localReply := agent.Item{ID: "native-reply", Kind: agent.ItemAgent, Text: "live answer", GenTokens: 12}
	old := []agent.Item{user, note, tool, answer, localUser, localReply}
	log, err := st.OpenLog(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range old {
		if err := log.Append(it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	change := agent.Item{ID: "cx-extra-0-1", Kind: agent.ItemTool, Title: "file", Text: "+line", Failed: true}
	failedTool := tool
	failedTool.Text, failedTool.Failed = "index unavailable", true
	newAnswer := agent.Item{ID: "cx-a-6", Kind: agent.ItemAgent, Text: "new"}
	hist := agent.SessionHistory{
		Items: []agent.Item{user, change, failedTool, answer, {ID: "cx-u-4", Kind: agent.ItemUser, Text: "again"},
			{ID: "cx-a-5", Kind: agent.ItemAgent, Text: "live answer"}, newAnswer},
		NativeItemIDs: map[string]string{user.ID: "native-user", change.ID: "file", tool.ID: "call", answer.ID: "first",
			"cx-u-4": "sent", "cx-a-5": localReply.ID, newAnswer.ID: "last"},
	}
	drv := &historyDriver{fakeDriver: newFakeDriver(), hist: hist}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	t.Cleanup(m.Close)
	syncAndRead := func(label string) []agent.Item {
		t.Helper()
		if err := m.SyncSession(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if err := m.Rename(id, label); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { snap, _ := snapshotOf(m, id); return snap.Title == label })
		snap, _ := snapshotOf(m, id)
		return snap.Items
	}

	// A blocked transcript directory leaves both the visible and saved history intact.
	logDir := filepath.Join(dir, "sessions")
	parked := filepath.Join(dir, "parked-sessions")
	if err := os.Rename(logDir, parked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logDir, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := syncAndRead("blocked"); !reflect.DeepEqual(got, old) {
		t.Fatalf("failed write changed items: %+v", got)
	}
	if err := os.Remove(logDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parked, logDir); err != nil {
		t.Fatal(err)
	}
	if disk, _, err := st.Items(id); err != nil || !reflect.DeepEqual(disk, old) {
		t.Fatalf("saved after failed sync = %+v, %v", disk, err)
	}

	want := []agent.Item{user, note, change, failedTool, answer, localUser, localReply, newAnswer}
	for _, label := range []string{"retry", "repeat"} {
		if got := syncAndRead(label); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, want %+v", label, got, want)
		}
	}
	m.Close()
	m = NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	t.Cleanup(m.Close)
	if got := syncAndRead("reopened"); !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen = %+v", got)
	}
}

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
