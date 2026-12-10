package session

import (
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
