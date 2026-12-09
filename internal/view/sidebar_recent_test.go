package view

import (
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestSessionFreshnessTiers(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, loc)

	cases := []struct {
		name string
		snap agent.Snapshot
		want freshnessTier
	}{
		{
			name: "working is active",
			snap: agent.Snapshot{Status: agent.StatusWorking, UpdatedAt: now.Add(-2 * time.Hour)},
			want: freshActive,
		},
		{
			name: "waiting approval is active",
			snap: agent.Snapshot{Status: agent.StatusDone, Approvals: []agent.Approval{{ID: "a1"}}, UpdatedAt: now.Add(-48 * time.Hour)},
			want: freshActive,
		},
		{
			name: "idle with no items is never run",
			snap: agent.Snapshot{Status: agent.StatusIdle, UpdatedAt: now.Add(-2 * time.Minute)},
			want: freshNeverRun,
		},
		{
			name: "done 5m ago is just ran",
			snap: agent.Snapshot{Status: agent.StatusDone, UpdatedAt: now.Add(-5 * time.Minute)},
			want: freshJustRan,
		},
		{
			name: "done 2h ago same day is today",
			snap: agent.Snapshot{Status: agent.StatusDone, UpdatedAt: now.Add(-2 * time.Hour)},
			want: freshToday,
		},
		{
			name: "done yesterday is yesterday",
			snap: agent.Snapshot{Status: agent.StatusDone, UpdatedAt: time.Date(2026, 12, 8, 20, 0, 0, 0, loc)},
			want: freshYesterday,
		},
		{
			name: "done 5 days ago is stale",
			snap: agent.Snapshot{Status: agent.StatusDone, UpdatedAt: now.AddDate(0, 0, -5)},
			want: freshStale,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionFreshness(tc.snap, now); got != tc.want {
				t.Fatalf("sessionFreshness = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSidebarRecentFlatViewBucketsAndProjectBadges(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, loc)

	core := &fakeCore{
		sessions: []agent.Snapshot{
			{
				ID:        "s-stale",
				Title:     "Old cleanup",
				Cwd:       "/src/alpha",
				Provider:  agent.Claude,
				Status:    agent.StatusDone,
				UpdatedAt: now.AddDate(0, 0, -4),
			},
			{
				ID:        "s-never",
				Title:     "Empty scratch",
				Cwd:       "/src/beta",
				Provider:  agent.Codex,
				Status:    agent.StatusIdle,
				UpdatedAt: now.Add(-1 * time.Minute),
			},
			{
				ID:        "s-just-2",
				Title:     "Fix beta bug",
				Cwd:       "/src/beta",
				Provider:  agent.Codex,
				Status:    agent.StatusDone,
				UpdatedAt: now.Add(-12 * time.Minute),
			},
			{
				ID:        "s-just-1",
				Title:     "Ship alpha feature",
				Cwd:       "/src/alpha",
				Provider:  agent.Claude,
				Status:    agent.StatusDone,
				UpdatedAt: now.Add(-3 * time.Minute),
			},
			{
				ID:        "s-today",
				Title:     "Morning refactor",
				Cwd:       "/src/gamma",
				Provider:  agent.Antigravity,
				Status:    agent.StatusDone,
				UpdatedAt: now.Add(-3 * time.Hour),
			},
			{
				ID:        "s-work",
				Title:     "Active deploy",
				Cwd:       "/src/gamma",
				Provider:  agent.Claude,
				Status:    agent.StatusWorking,
				UpdatedAt: now.Add(-1 * time.Minute),
			},
		},
	}

	m := NewModel(core)
	m.now = func() time.Time { return now }
	// Folding projects in project view must NOT hide items in cross-project Recent view.
	m.foldedProjects = map[string]bool{
		filepath.Clean("/src/alpha"): true,
		filepath.Clean("/src/beta"):  true,
	}

	if got := m.sidebarRecentCount(); got != 2 {
		t.Fatalf("sidebarRecentCount = %d, want 2 (s-just-1 and s-just-2)", got)
	}

	m.sidebarFilter = filterRecent
	items := m.sidebarItems()

	// Verify exact chronological bucket order and cross-project ordering inside "just-ran".
	var got []string
	for _, it := range items {
		if it.timeBucket != "" {
			got = append(got, "bucket:"+it.timeBucket)
			continue
		}
		if it.row.ID != "" {
			if !it.showProjectBadge {
				t.Fatalf("recent row %q missing showProjectBadge", it.row.ID)
			}
			got = append(got, it.row.ID)
		}
	}
	want := []string{
		"bucket:active", "s-work",
		"bucket:just-ran", "s-just-1", "s-just-2",
		"bucket:today", "s-today",
		"bucket:earlier", "s-stale",
		"bucket:never-run", "s-never",
	}
	if len(got) != len(want) {
		t.Fatalf("recent items = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("recent items[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}

	// Optional single-project dropdown narrows the Recent timeline too.
	m.sidebarProject = filepath.Clean("/src/beta")
	betaItems := m.sidebarItems()
	var betaIDs []string
	for _, it := range betaItems {
		if it.row.ID != "" {
			betaIDs = append(betaIDs, it.row.ID)
		}
	}
	if len(betaIDs) != 2 || betaIDs[0] != "s-just-2" || betaIDs[1] != "s-never" {
		t.Fatalf("beta recent IDs = %v, want [s-just-2 s-never]", betaIDs)
	}

	// Render the full sidebar in Recent view and verify UI click + bucket headings + project pill text.
	m.sidebarProject = ""
	m.sidebarFilter = filterAll
	storePath := filepath.Join(t.TempDir(), "settings.json")
	st, err := config.Open(storePath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	m.UseSettings(Settings{Store: st, Locale: func() string { return "en" }})

	tt := newTester(t, m)
	if err := tt.Click(locales.SidebarFilterRecent()); err != nil {
		t.Fatalf("Click(Recent): %v", err)
	}
	tt.Frame()
	if m.sidebarFilter != filterRecent {
		t.Fatalf("sidebarFilter = %d, want filterRecent", m.sidebarFilter)
	}
	if gotMode := st.Get().SidebarViewMode; gotMode != "recent" {
		t.Fatalf("persisted SidebarViewMode = %q, want recent", gotMode)
	}
	if !tt.HasText(locales.SidebarRecentJustRan()) {
		t.Fatalf("missing Just ran bucket heading; texts=%q", tt.Texts())
	}
	if !tt.HasText("alpha") || !tt.HasText("beta") {
		t.Fatalf("missing inline project pills in Recent view; texts=%q", tt.Texts())
	}
}
