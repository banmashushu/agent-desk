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
			Usage: agent.Usage{Input: 20000, Cached: 80000, Output: 5000, Work: 4 * time.Minute},
		},
		{
			ID: "s2", Provider: agent.Codex, Cwd: "/work/app-b", UpdatedAt: now.AddDate(0, 0, -2),
			Usage: agent.Usage{Input: 10000, Cached: 10000, Output: 2000, Work: 2 * time.Minute},
		},
	}
	archived := []agent.Snapshot{
		{
			ID: "s3", Provider: agent.Antigravity, Cwd: "/work/app-a", UpdatedAt: now.AddDate(0, 0, -20),
			Usage: agent.Usage{Input: 50000, Cached: 0, Output: 10000, Work: 5 * time.Minute},
		},
	}

	// 7-day window includes s1 + s2, excludes 20-day-old s3.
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
