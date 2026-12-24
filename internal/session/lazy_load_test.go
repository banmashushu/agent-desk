package session

import (
	"context"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

func TestStartupLazyTranscriptLoadingEnsureLoadedSearchAndArchivedSnapshot(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatalf("store.OpenSessions: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seed := func(id, title, text string, updated time.Time, pinned, archived bool) {
		t.Helper()
		meta := store.SessionMeta{
			ID:        id,
			Provider:  agent.Codex,
			Title:     title,
			Cwd:       "/src/shop",
			Pinned:    pinned,
			Archived:  archived,
			UpdatedAt: updated,
		}
		if err := st.Put(meta); err != nil {
			t.Fatalf("Put(%s): %v", id, err)
		}
		if _, err := st.ReplaceItems(id, []agent.Item{
			{ID: id + "-u", Kind: agent.ItemUser, Text: "Please check " + text},
			{ID: id + "-a", Kind: agent.ItemAgent, Text: "Completed " + text},
		}); err != nil {
			t.Fatalf("ReplaceItems(%s): %v", id, err)
		}
	}

	seed("s-newest", "Newest", "alpha-token", now, false, false)
	seed("s-pinned", "Pinned older", "beta-token", now.Add(-2*time.Hour), true, false)
	seed("s-old", "Old active", "gamma-unique-needle", now.Add(-4*time.Hour), false, false)
	seed("s-arch", "Archived chat", "archived-transcript-line", now.Add(-6*time.Hour), false, true)

	drv := newFakeDriver()
	m := NewManager(Options{
		Store:                   st,
		Drivers:                 map[agent.Provider]agent.Driver{agent.Codex: drv},
		EagerStartupTranscripts: 1,
	})
	defer m.Close()

	byID := map[string]agent.Snapshot{}
	for _, s := range m.Sessions() {
		byID[s.ID] = s
	}
	if len(byID["s-newest"].Items) != 2 {
		t.Fatalf("newest session should load eagerly, got %d items", len(byID["s-newest"].Items))
	}
	if len(byID["s-pinned"].Items) != 2 {
		t.Fatalf("pinned session should load eagerly, got %d items", len(byID["s-pinned"].Items))
	}
	if len(byID["s-old"].Items) != 0 {
		t.Fatalf("older unpinned active session should start lazy (0 items), got %d", len(byID["s-old"].Items))
	}

	// Global search still finds content inside lazily-unloaded active sessions.
	hits := m.SearchSessions("gamma-unique-needle", false, 10)
	if len(hits) != 1 || hits[0].SessionID != "s-old" {
		t.Fatalf("SearchSessions missed lazy session: %+v", hits)
	}

	// EnsureLoaded hydrates the older session's transcript on demand.
	m.EnsureLoaded("s-old")
	deadline := time.Now().Add(3 * time.Second)
	for {
		var loaded int
		for _, s := range m.Sessions() {
			if s.ID == "s-old" {
				loaded = len(s.Items)
				break
			}
		}
		if loaded == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("EnsureLoaded did not hydrate s-old items, got %d", loaded)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// ArchivedSnapshot loads an archived session + its saved items read-only without unarchiving it.
	archSnap, ok := m.ArchivedSnapshot("s-arch")
	if !ok {
		t.Fatal("ArchivedSnapshot(s-arch) returned ok=false")
	}
	if len(archSnap.Items) != 2 || archSnap.Items[1].Text != "Completed archived-transcript-line" {
		t.Fatalf("ArchivedSnapshot items = %+v", archSnap.Items)
	}
	if listed(m, "s-arch") {
		t.Fatal("ArchivedSnapshot must not unarchive s-arch")
	}
}

type countingHistoryDriver struct {
	*fakeDriver
	mu     sync.Mutex
	loaded []string
}

func (d *countingHistoryDriver) LoadExternalHistory(_ context.Context, ext agent.ExternalSession) (agent.SessionHistory, error) {
	d.mu.Lock()
	d.loaded = append(d.loaded, ext.ProviderID)
	d.mu.Unlock()
	return agent.SessionHistory{
		Items: []agent.Item{
			{ID: ext.ProviderID + "-u1", Kind: agent.ItemUser, Text: "imported prompt"},
			{ID: ext.ProviderID + "-a1", Kind: agent.ItemAgent, Text: "imported reply"},
		},
		Total: 2,
		Usage: agent.Usage{ContextWindow: 200000, ContextUsed: 1000},
	}, nil
}

func (d *countingHistoryDriver) loadedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.loaded...)
}

func TestHydrateImportedSkipsLazySessionsWithLocalTranscript(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatalf("store.OpenSessions: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seed := func(meta store.SessionMeta, items []agent.Item) {
		t.Helper()
		if err := st.Put(meta); err != nil {
			t.Fatalf("Put(%s): %v", meta.ID, err)
		}
		if len(items) > 0 {
			if _, err := st.ReplaceItems(meta.ID, items); err != nil {
				t.Fatalf("ReplaceItems(%s): %v", meta.ID, err)
			}
		}
	}

	// Eager session (newest): already hydrated with items & context window.
	seed(store.SessionMeta{
		ID:         "s-eager",
		Provider:   agent.Codex,
		ProviderID: "p-eager",
		Title:      "Eager",
		Cwd:        "/repo",
		Status:     agent.StatusDone,
		Usage:      agent.Usage{ContextWindow: 200000, ContextUsed: 500},
		UpdatedAt:  now,
	}, []agent.Item{
		{ID: "e-u", Kind: agent.ItemUser, Text: "eager hi"},
		{ID: "e-a", Kind: agent.ItemAgent, Text: "eager ok"},
	})

	// Lazy session with local transcript + populated metadata.
	seed(store.SessionMeta{
		ID:         "s-lazy-meta",
		Provider:   agent.Codex,
		ProviderID: "p-lazy-meta",
		Title:      "Lazy With Meta",
		Cwd:        "/repo",
		Status:     agent.StatusDone,
		Usage:      agent.Usage{ContextWindow: 200000, ContextUsed: 1200},
		UpdatedAt:  now.Add(-2 * time.Hour),
	}, []agent.Item{
		{ID: "lm-u", Kind: agent.ItemUser, Text: "lazy meta hi"},
		{ID: "lm-a", Kind: agent.ItemAgent, Text: "lazy meta ok"},
	})

	// Lazy session with local JSONL on disk but idle status and zero usage metadata.
	seed(store.SessionMeta{
		ID:         "s-lazy-jsonl",
		Provider:   agent.Codex,
		ProviderID: "p-lazy-jsonl",
		Title:      "Lazy With JSONL Only",
		Cwd:        "/repo",
		Status:     agent.StatusIdle,
		UpdatedAt:  now.Add(-3 * time.Hour),
	}, []agent.Item{
		{ID: "lj-u", Kind: agent.ItemUser, Text: "lazy jsonl hi"},
	})

	// Truly empty lazy imported session (no local JSONL on disk, zero usage, idle).
	seed(store.SessionMeta{
		ID:         "s-lazy-empty",
		Provider:   agent.Codex,
		ProviderID: "p-lazy-empty",
		Title:      "Lazy Truly Empty",
		Cwd:        "/repo",
		Status:     agent.StatusIdle,
		UpdatedAt:  now.Add(-4 * time.Hour),
	}, nil)

	drv := &countingHistoryDriver{fakeDriver: newFakeDriver()}
	m := NewManager(Options{
		Store:                   st,
		Drivers:                 map[agent.Provider]agent.Driver{agent.Codex: drv},
		EagerStartupTranscripts: 1,
	})
	defer m.Close()

	m.HydrateImported(context.Background(), agent.Codex)

	// Wait for s-lazy-empty to finish hydrating via cmdHydrate.
	waitSnap(t, m, "s-lazy-empty", func(s agent.Snapshot) bool {
		return len(s.Items) == 2 && s.Usage.ContextWindow == 200000
	})

	// Only the truly empty imported session should have triggered LoadExternalHistory.
	loaded := drv.loadedIDs()
	if len(loaded) != 1 || loaded[0] != "p-lazy-empty" {
		t.Fatalf("LoadExternalHistory called for %v, want only [p-lazy-empty]", loaded)
	}

	// Both lazy sessions with persisted local transcripts must remain unloaded.
	for _, id := range []string{"s-lazy-meta", "s-lazy-jsonl"} {
		a, err := m.actor(id)
		if err != nil {
			t.Fatalf("actor(%s): %v", id, err)
		}
		if !a.unloaded.Load() {
			t.Fatalf("session %s was unexpectedly hydrated; expected unloaded=true", id)
		}
		if snap := a.published.Load(); len(snap.Items) != 0 {
			t.Fatalf("session %s published %d items while lazy, want 0", id, len(snap.Items))
		}
	}
}
