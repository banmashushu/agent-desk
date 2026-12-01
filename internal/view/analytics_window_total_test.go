package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// TestUsageAnalyticsWindowTotalsOnlyItsDays: a 7- or 30-day range totals the
// tokens used on its days, not the session's whole history.
func TestUsageAnalyticsWindowTotalsOnlyItsDays(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	u := agent.Usage{Output: 9010}.WithDaily(now.AddDate(0, 0, -40).Format(agent.DayLayout), 9000).WithDaily(now.Format(agent.DayLayout), 10)
	for _, window := range []int{7, 30} {
		s := agent.Snapshot{ID: "s", Provider: agent.Codex, Usage: u, UpdatedAt: now}
		got := computeUsageAnalytics([]agent.Snapshot{s}, nil, window, now)
		if got.total != 10 {
			t.Errorf("%d-day KPI = %d, daily chart today = %d, expected 10 for both", window, got.total, got.byDay[6].total)
		}
	}
}

// TestUsageAnalyticsWindowLeavesOutUndatedUsage: usage on no day (kept
// before days were, or imported whole) is in no 7- or 30-day range, as the
// daily trend leaves it out, but still counts for all time.
func TestUsageAnalyticsWindowLeavesOutUndatedUsage(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	legacy := agent.Snapshot{ID: "legacy", Provider: agent.Codex, UpdatedAt: now, Usage: agent.Usage{Output: 9010}}
	mixed := agent.Snapshot{ // 9000 undated, 10 today
		ID: "mixed", Provider: agent.Claude, UpdatedAt: now,
		Usage: agent.Usage{Input: 9000, Cached: 900, Output: 10}.WithDaily(now.Format(agent.DayLayout), 10),
	}
	for _, window := range []int{7, 30} {
		got := computeUsageAnalytics([]agent.Snapshot{legacy, mixed}, nil, window, now)
		if got.total != 10 || got.byDay[6].total != 10 {
			t.Errorf("%d-day KPI = %d, today = %d; want 10 for both", window, got.total, got.byDay[6].total)
		}
		if got.byProvider[0].total != 10 || got.byProvider[1].total != 0 {
			t.Errorf("%d-day providers = %+v", window, got.byProvider)
		}
	}
	if all := computeUsageAnalytics([]agent.Snapshot{legacy, mixed}, nil, -1, now); all.total != 18020 {
		t.Errorf("all-time total = %d, want 18020", all.total)
	}
}
