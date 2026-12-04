package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/router"
	"agent-desk/internal/store"
)

// TestAnImportWhoseHistoryCannotBeWrittenFails keeps an import that could
// not write its transcript from counting as done: it leaves nothing
// behind, the session stays importable, and a retry brings the history.
func TestAnImportWhoseHistoryCannotBeWrittenFails(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	ext := agent.ExternalSession{Provider: agent.Codex, ProviderID: "cli-1", Title: "CLI chat", Cwd: "/repo", UpdatedAt: time.Now()}
	drv := &historyDriver{fakeDriver: newFakeDriver(), hist: window(3, 3)}
	lister := &listingHistoryDriver{historyDriver: drv, external: []agent.ExternalSession{ext}}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: lister}})
	defer m.Close()

	// The transcripts' folder cannot be written to.
	logs := filepath.Join(dir, "sessions")
	if err := os.RemoveAll(logs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logs, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := m.Import(ext); err == nil {
		t.Fatalf("an import whose history was not written succeeded as %q", id)
	}
	if got := st.List(); len(got) != 0 {
		t.Fatalf("a failed import left sessions behind: %+v", got)
	}
	if got := m.Sessions(); len(got) != 0 {
		t.Fatalf("a failed import left sessions running: %+v", got)
	}
	listed, err := m.ListExternal(context.Background())
	if err != nil || len(listed) != 1 {
		t.Fatalf("after a failed import listed = %+v, %v (want it still importable)", listed, err)
	}

	// Once the folder is back, a retry imports the whole history.
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := m.Import(ext)
	if err != nil {
		t.Fatal(err)
	}
	items, _, err := st.Items(id)
	if err != nil || len(items) != 3 {
		t.Fatalf("stored history = %d items, %v; want 3", len(items), err)
	}
}

// TestAnArchivedImportIsNotImportedAgain keeps one CLI session from ending
// up with two records: one in the archive counts as imported.
func TestAnArchivedImportIsNotImportedAgain(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ext := agent.ExternalSession{Provider: agent.Codex, ProviderID: "thread-1", Title: "CLI chat", Cwd: "/repo", UpdatedAt: time.Now()}
	drv := &listingDriver{fakeDriver: newFakeDriver(), external: []agent.ExternalSession{ext}}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	defer m.Close()

	id, err := m.Import(ext)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(m.Archived()) == 1 })

	listed, err := m.ListExternal(context.Background())
	if err != nil || len(listed) != 0 {
		t.Fatalf("an archived import is listed as importable: %+v, %v", listed, err)
	}
	if again, err := m.Import(ext); !errors.Is(err, ErrImportArchived) {
		t.Fatalf("importing an archived session again = %q, %v; want ErrImportArchived", again, err)
	}
	if n := len(st.List()); n != 1 {
		t.Fatalf("stored sessions = %d, want 1", n)
	}
	// Bringing it back is the way to have it again.
	if _, err := m.Unarchive(id); err != nil {
		t.Fatal(err)
	}
	if got := m.Sessions(); len(got) != 1 || got[0].ID != id {
		t.Fatalf("sessions after bringing it back = %+v", got)
	}
}

// TestBringingBackADuplicateImportIsRefused keeps a restore from making a
// second active session of a CLI session that already has one, as records
// written before imports checked the archive may.
func TestBringingBackADuplicateImportIsRefused(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	archived := store.SessionMeta{
		ID: "arch1", Title: "old", Provider: agent.Codex, ProviderID: "thread-1", Cwd: "/repo",
		Status: agent.StatusIdle, Archived: true, CreatedAt: now, UpdatedAt: now,
	}
	active := archived
	active.ID, active.Title, active.Archived = "live1", "new", false
	if err := st.PutAll([]store.SessionMeta{archived, active}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: newFakeDriver()}})
	defer m.Close()

	if _, err := m.Unarchive("arch1"); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("bringing back a duplicate = %v, want ErrAlreadyActive", err)
	}
	if got := m.Sessions(); len(got) != 1 || got[0].ID != "live1" {
		t.Fatalf("sessions = %+v, want only live1", got)
	}
	if len(m.Archived()) != 1 {
		t.Fatalf("the archived record should stay archived: %+v", m.Archived())
	}
}

func TestLegacyDuplicateImportsCountOneThreadForBudgets(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	old := store.SessionMeta{
		ID: "arch1", Provider: agent.Claude, ProviderID: "thread-1", Archived: true, UpdatedAt: now,
		Usage: agent.Usage{Input: 1_000_000, Daily: "2026-12-04=1000000"},
	}
	live := old
	live.ID, live.Archived = "live1", false
	if err := st.PutAll([]store.SessionMeta{old, live}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{Store: st})
	defer m.Close()
	snaps := m.UsageSnapshots()
	if len(snaps) != 2 || len(m.Sessions()) != 1 || len(m.Archived()) != 1 {
		t.Fatal("the archived and active local sessions should keep their separate identities")
	}
	if got := router.DailySpendUSD(snaps, now); got != 3 {
		t.Fatalf("daily estimate for two copies of one thread = %v, want $3", got)
	}
}

// listingHistoryDriver lists external sessions and loads their history.
type listingHistoryDriver struct {
	*historyDriver
	external []agent.ExternalSession
}

func (l *listingHistoryDriver) ListExternal(context.Context) ([]agent.ExternalSession, error) {
	return l.external, nil
}
