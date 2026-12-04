package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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
	syncAndRead := func(wantErr bool) []agent.Item {
		t.Helper()
		if err := m.SyncSession(context.Background(), id); (err != nil) != wantErr {
			t.Fatalf("SyncSession error = %v, want error = %v", err, wantErr)
		}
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
	if got := syncAndRead(true); !reflect.DeepEqual(got, old) {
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
	// A future record that the importer cannot interpret also prevents a
	// rewrite. The caller gets an error and the original bytes stay on disk.
	logPath := filepath.Join(logDir, id+".jsonl")
	original, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	unknown := string(original) + "{\"v\":99,\"future\":true}\n"
	if err := os.WriteFile(logPath, []byte(unknown), 0600); err != nil {
		t.Fatal(err)
	}
	if got := syncAndRead(true); !reflect.DeepEqual(got, old) {
		t.Fatalf("unknown record changed the snapshot: %+v", got)
	}
	if got, err := os.ReadFile(logPath); err != nil || string(got) != unknown {
		t.Fatalf("unknown record was lost: %q, %v", got, err)
	}
	if err := os.WriteFile(logPath, original, 0600); err != nil {
		t.Fatal(err)
	}

	want := []agent.Item{user, note, change, failedTool, answer, localUser, localReply, newAnswer}
	for _, label := range []string{"retry", "repeat"} {
		if got := syncAndRead(false); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, want %+v", label, got, want)
		}
	}
	m.Close()
	m = NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	t.Cleanup(m.Close)
	if got := syncAndRead(false); !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen = %+v", got)
	}
}

func TestSyncRetriesAppendingHistoryAndAcknowledgesDurableMetadata(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	drv := &historyDriver{fakeDriver: newFakeDriver()}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	defer m.Close()
	id, err := m.Import(agent.ExternalSession{Provider: agent.Codex, ProviderID: "thread", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	hist := window(10, 3)
	hist.Model = "history-model"
	drv.setHistory(hist)
	logs := filepath.Join(dir, "sessions")
	parked := filepath.Join(dir, "parked")
	if err := os.Rename(logs, parked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logs, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncSession(context.Background(), id); err == nil {
		t.Fatal("accepted a failed append")
	}
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parked, logs); err != nil {
		t.Fatal(err)
	}
	// Appending now succeeds, but saving the imported model and history
	// offset fails. A retry must save the index without appending twice.
	index := filepath.Join(dir, "sessions.json")
	oldIndex := filepath.Join(dir, "parked-index")
	if err := os.Rename(index, oldIndex); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncSession(context.Background(), id); err == nil {
		t.Fatal("accepted a failed metadata write")
	}
	if disk, _, err := st.Items(id); err != nil || !reflect.DeepEqual(disk, hist.Items) {
		t.Fatalf("transcript after metadata failure = %+v, %v", disk, err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldIndex, index); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.SyncSession(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		got, skipped, err := st.Items(id)
		snap, _ := snapshotOf(m, id)
		if err != nil || skipped != 0 || !reflect.DeepEqual(got, hist.Items) || !reflect.DeepEqual(snap.Items, got) || snap.Model != hist.Model || skippedIn(st, id) != 7 {
			t.Fatalf("sync returned before durable history: items=%+v skipped=%d snapshot=%+v err=%v", got, skipped, snap, err)
		}
	}
}

type heldHistoryDriver struct {
	*fakeDriver
	entered, release chan struct{}
}

func (d *heldHistoryDriver) LoadExternalHistory(ctx context.Context, _ agent.ExternalSession) (agent.SessionHistory, error) {
	close(d.entered)
	select {
	case <-ctx.Done():
		return agent.SessionHistory{}, ctx.Err()
	case <-d.release:
		return agent.SessionHistory{Model: "stale", Items: []agent.Item{{ID: "cli", Kind: agent.ItemAgent, Text: "old history"}}}, nil
	}
}

func TestManualHistorySyncRechecksWorkAndCancellationAfterLoading(t *testing.T) {
	for _, stage := range []string{"active turn", "completed turn", "canceled", "closed"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.OpenSessions(dir)
			if err != nil {
				t.Fatal(err)
			}
			const id = "session"
			if err := st.Put(store.SessionMeta{ID: id, ProviderID: "thread", Provider: agent.Codex, Cwd: dir}); err != nil {
				t.Fatal(err)
			}
			d := &heldHistoryDriver{fakeDriver: newFakeDriver(), entered: make(chan struct{}), release: make(chan struct{})}
			m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: d}})
			defer m.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- m.SyncSession(ctx, id) }()
			<-d.entered
			want := ErrBusy
			switch stage {
			case "active turn", "completed turn":
				if err := m.Send(id, "work locally"); err != nil {
					t.Fatal(err)
				}
				side := <-d.started
				<-side.sent
				if stage == "completed turn" {
					side.emit(agent.TurnEnded{Status: agent.StatusDone})
					waitFor(t, func() bool { s, _ := snapshotOf(m, id); return s.Status == agent.StatusDone })
				}
				close(d.release)
			case "canceled":
				want = context.Canceled
				cancel()
			case "closed":
				want = agent.ErrClosed
				m.Close()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("SyncSession error=%v, want %v", err, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("manual synchronization did not finish")
			}
			for _, s := range m.Sessions() {
				if s.Model == "stale" {
					t.Fatal("stale CLI model overwrote the local turn")
				}
				for _, it := range s.Items {
					if it.ID == "cli" {
						t.Fatal("stale CLI item overwrote the local turn")
					}
				}
			}
		})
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
