package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestComputeUsageAnalyticsAndModal(t *testing.T) {
	now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.Local)
	active := []agent.Snapshot{
		{
			ID: "s1", Provider: agent.Claude, Cwd: "/work/app-a", UpdatedAt: now.Add(-2 * time.Hour),
			Usage: agent.Usage{Input: 100000, Cached: 80000, Output: 5000, Work: 4 * time.Minute}.WithDaily(now.Format(agent.DayLayout), 105000),
		},
		{
			ID: "s2", Provider: agent.Codex, Cwd: "/work/app-b", UpdatedAt: now.AddDate(0, 0, -2),
			Usage: agent.Usage{Input: 20000, Cached: 10000, Output: 2000, Work: 2 * time.Minute}.WithDaily(now.AddDate(0, 0, -2).Format(agent.DayLayout), 22000),
		},
	}
	archived := []agent.Snapshot{
		{
			ID: "s3", Provider: agent.Antigravity, Cwd: "/work/app-a", UpdatedAt: now.AddDate(0, 0, -20),
			Usage: agent.Usage{Input: 50000, Cached: 0, Output: 10000, Work: 5 * time.Minute}.WithDaily(now.AddDate(0, 0, -20).Format(agent.DayLayout), 60000),
		},
	}

	// 7-day window includes s1 + s2, excludes 20-day-old s3. Each session's
	// usage is dated: undated usage counts in no range but all time.
	s7 := computeUsageAnalytics(active, archived, 7, now)
	if s7.sessions != 2 || s7.total != 127000 || s7.cacheHitPct != 75 {
		t.Fatalf("7d analytics = %+v", s7)
	}
	if len(s7.byProject) != 2 || s7.byProject[0].name != "app-a" {
		t.Fatalf("7d projects = %+v", s7.byProject)
	}

	// All-time window includes all 3 sessions.
	sAll := computeUsageAnalytics(active, archived, -1, now)
	if sAll.sessions != 3 || sAll.total != 187000 {
		t.Fatalf("all analytics = %+v", sAll)
	}

	// Modal renders cleanly.
	core := newFakeCore()
	core.replace(active)
	m := NewModel(core)
	tt := newTester(t, m)
	m.OpenAnalytics()
	tt.Frame()
	if !tt.HasText(locales.AnalyticsTitle()) || !tt.HasText("app-a") {
		t.Fatalf("analytics modal missing expected content: %q", tt.Texts())
	}
}

// TestUsageAnalyticsCountsCacheOnceAndPerDay: input already holds the
// cached tokens, and the trend shows each day's own tokens.
func TestUsageAnalyticsCountsCacheOnceAndPerDay(t *testing.T) {
	now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.Local)
	day := func(back int) string { return now.AddDate(0, 0, -back).Format(agent.DayLayout) }
	cached := agent.Snapshot{
		ID: "c", Provider: agent.Claude, UpdatedAt: now,
		Usage: agent.Usage{Input: 5000, Cached: 4000, Output: 120}.WithDaily(day(0), 5120),
	}
	st := computeUsageAnalytics([]agent.Snapshot{cached}, nil, 7, now)
	if st.total != 5120 || st.cacheHitPct != 80 || st.byProvider[0].total != 5120 {
		t.Fatalf("total = %d, cache = %d%%, claude = %d; want 5120, 80%%, 5120", st.total, st.cacheHitPct, st.byProvider[0].total)
	}

	long := agent.Snapshot{
		ID: "l", Provider: agent.Codex, UpdatedAt: now,
		Usage: agent.Usage{Input: 9000, Output: 10}.WithDaily(day(3), 9000).WithDaily(day(0), 10),
	}
	legacy := agent.Snapshot{ // usage kept before days were: no day is known
		ID: "o", Provider: agent.Codex, UpdatedAt: now,
		Usage: agent.Usage{Input: 7000, Output: 7},
	}
	st = computeUsageAnalytics([]agent.Snapshot{long, legacy}, nil, 7, now)
	if got := st.byDay[6].total; got != 10 {
		t.Fatalf("today = %d, want 10 (days %+v)", got, st.byDay)
	}
	if got := st.byDay[3].total; got != 9000 {
		t.Fatalf("3 days ago = %d, want 9000 (days %+v)", got, st.byDay)
	}
}

func TestAnalyticsAndReplyShowOutputSpeed(t *testing.T) {
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, time.Local)
	fast := agent.Snapshot{
		ID: "s-fast", Title: "Refactor parser", Provider: agent.Claude, UpdatedAt: now,
		Usage: agent.Usage{
			Input: 280_000, Cached: 280_000, Output: 15078,
			StreamOutput: 2200, StreamDuration: 20 * time.Second,
		}.WithDaily(now.AddDate(0, 0, -40).Format(agent.DayLayout), 147539).WithDaily(now.Format(agent.DayLayout), 147539),
		Items: []agent.Item{
			{ID: "a1", Kind: agent.ItemAgent, Text: "Done refactoring.", GenTokens: 220, GenDurationMs: 2000},
		},
	}
	tiny := agent.Snapshot{
		ID: "s-tiny", Title: "Quick check", Provider: agent.Codex, UpdatedAt: now.Add(-time.Minute),
		Usage: agent.Usage{Input: 144_000, Cached: 144_000, Output: 130, StreamOutput: 130, StreamDuration: time.Second}.WithDaily(now.Format(agent.DayLayout), 144130),
	}
	core := newFakeCore()
	sessions := []agent.Snapshot{fast, tiny}
	stats := computeUsageAnalytics(sessions, nil, 7, now)
	if stats.streamOut != 1230 || stats.streamDur != 11*time.Second {
		t.Fatalf("7-day streaming sample = %d tokens in %s", stats.streamOut, stats.streamDur)
	}
	core.replace(sessions)
	m := NewModel(core)
	m.now = func() time.Time { return now }
	tt := newTester(t, m)

	// Per-reply speed badge appears under the completed assistant reply.
	if !tt.HasText("≈110 tok/s · 2.0s") {
		t.Fatalf("reply speed missing from chat view: %q", tt.Texts())
	}

	// Analytics modal shows comma-formatted output, ≈110 tok/s for fast, and — for tiny.
	m.OpenAnalytics()
	tt.Frame()
	for _, want := range []string{"7,539", "≈110 tok/s", "—", locales.AnalyticsSessionTable()} {
		if !tt.HasText(want) {
			t.Errorf("analytics modal missing %q: %q", want, tt.Texts())
		}
	}
}
