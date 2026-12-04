package router

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
)

func snap(p agent.Provider, used ...float64) quota.Snapshot {
	wins := make([]quota.Window, len(used))
	for i, u := range used {
		wins[i] = quota.Window{Kind: quota.FiveHour, UsedPercent: u}
	}
	return quota.Snapshot{
		Provider:   p,
		Configured: true,
		Available:  true,
		Windows:    wins,
	}
}

func TestSelectAutoPicksHighestHeadroomAndBreaksTiesByOrder(t *testing.T) {
	cfg := config.DefaultRoutingSettings()
	quotas := []quota.Snapshot{
		snap(agent.Claude, 80),      // 20% left
		snap(agent.Codex, 20),       // 80% left
		snap(agent.Antigravity, 50), // 50% left
	}
	dec, err := Select(Request{
		Preferred:     AutoProvider,
		AllowFallback: true,
		Available:     []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity},
		Quotas:        quotas,
		Settings:      cfg,
	})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if dec.Provider != agent.Codex || dec.Headroom != 80 || dec.Reason != ReasonBestHeadroom {
		t.Fatalf("dec = %+v, want Codex 80%% best_headroom", dec)
	}

	// Equal headroom breaks ties by FallbackOrder (Claude before Codex).
	tied := []quota.Snapshot{snap(agent.Claude, 40), snap(agent.Codex, 40)}
	dec2, err := Select(Request{
		Preferred:     AutoProvider,
		AllowFallback: true,
		Available:     []agent.Provider{agent.Codex, agent.Claude},
		Quotas:        tied,
		Settings:      cfg,
	})
	if err != nil || dec2.Provider != agent.Claude {
		t.Fatalf("tie-break = (%+v, %v), want Claude", dec2, err)
	}
}

func TestSelectFallsBackWhenPreferredExhaustedOrBackgroundReserveHit(t *testing.T) {
	cfg := config.DefaultRoutingSettings() // Min=5%, BackgroundReserve=15%
	quotas := []quota.Snapshot{
		snap(agent.Claude, 97),      // 3% left -> below 5%
		snap(agent.Codex, 100),      // 0% left
		snap(agent.Antigravity, 30), // 70% left
	}
	dec, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: true,
		Available:     []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity},
		Quotas:        quotas,
		Settings:      cfg,
	})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if dec.Provider != agent.Antigravity || dec.FallbackFrom != agent.Claude || dec.Reason != ReasonQuotaFallback {
		t.Fatalf("dec = %+v, want Antigravity fallback from Claude", dec)
	}

	// Explicit user choice (AllowFallback=false) keeps preferred even when exhausted.
	decPinned, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: false,
		Available:     []agent.Provider{agent.Claude, agent.Antigravity},
		Quotas:        quotas,
		Settings:      cfg,
	})
	if err != nil || decPinned.Provider != agent.Claude || !decPinned.Exhausted {
		t.Fatalf("pinned dec = (%+v, %v), want Claude exhausted", decPinned, err)
	}

	// Background job respects 15% reserve floor: Claude has 10% left (OK interactively, too low for cron).
	bgQuotas := []quota.Snapshot{
		snap(agent.Claude, 90), // 10% left
		snap(agent.Codex, 25),  // 75% left
	}
	decBG, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: true,
		Background:    true,
		Available:     []agent.Provider{agent.Claude, agent.Codex},
		Quotas:        bgQuotas,
		Settings:      cfg,
	})
	if err != nil {
		t.Fatalf("bg Select: %v", err)
	}
	if decBG.Provider != agent.Codex || decBG.Reason != ReasonReserveFallback {
		t.Fatalf("bg dec = %+v, want Codex reserve_fallback", decBG)
	}
}

func TestSelectFallsBackToDiscoveredAgentWhenQuotaEnginesExhausted(t *testing.T) {
	cfg := config.DefaultRoutingSettings()
	quotas := []quota.Snapshot{
		snap(agent.Claude, 99),
		snap(agent.Codex, 100),
	}
	dec, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: true,
		Available:     []agent.Provider{agent.Claude, agent.Codex, "opencode"},
		Quotas:        quotas,
		Settings:      cfg,
	})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if dec.Provider != "opencode" || dec.FallbackFrom != agent.Claude {
		t.Fatalf("dec = %+v, want opencode fallback", dec)
	}
}

func TestSelectRespectsDisabledFallbackWhenPreferredCannotRun(t *testing.T) {
	cfg := config.DefaultRoutingSettings()
	cfg.AutoFallback = false
	req := Request{
		Preferred: agent.Claude, AllowFallback: true, Settings: cfg,
		Available: []agent.Provider{agent.Codex},
	}
	if dec, err := Select(req); !errors.Is(err, ErrNoAvailableProvider) {
		t.Fatalf("unavailable preferred engine: got (%+v, %v)", dec, err)
	}

	req.Available = append(req.Available, agent.Claude)
	req.Exclude = []agent.Provider{agent.Claude}
	if dec, err := Select(req); !errors.Is(err, ErrNoAvailableProvider) {
		t.Fatalf("retry after rate limit: got (%+v, %v)", dec, err)
	}

	req.Preferred = AutoProvider
	req.Exclude = nil
	req.Quotas = []quota.Snapshot{snap(agent.Claude, 99), snap(agent.Codex, 20)}
	if dec, err := Select(req); err != nil || dec.Provider != agent.Codex {
		t.Fatalf("explicit auto selection: got (%+v, %v), want Codex", dec, err)
	}
}

func TestSelectExcludeAfterRateLimitAndDailyBudgetGuardrail(t *testing.T) {
	cfg := config.DefaultRoutingSettings()
	cfg.DailyBudgetUSD = 10.0

	// Background job blocked once daily spend reaches budget.
	_, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: true,
		Background:    true,
		Available:     []agent.Provider{agent.Claude, agent.Codex},
		Settings:      cfg,
		DailySpendUSD: 10.50,
	})
	if !errors.Is(err, ErrDailyBudgetExceeded) {
		t.Fatalf("err = %v, want ErrDailyBudgetExceeded", err)
	}

	// Retry excluding Claude after 429 switches to Codex with ReasonRateLimitFallback.
	dec, err := Select(Request{
		Preferred:     agent.Claude,
		AllowFallback: true,
		Exclude:       []agent.Provider{agent.Claude},
		Available:     []agent.Provider{agent.Claude, agent.Codex},
		Quotas:        []quota.Snapshot{snap(agent.Codex, 20)},
		Settings:      cfg,
	})
	if err != nil || dec.Provider != agent.Codex || dec.Reason != ReasonRateLimitFallback {
		t.Fatalf("retry dec = (%+v, %v), want Codex rate_limit_fallback", dec, err)
	}

	if !IsQuotaErrorText("HTTP 429 Too Many Requests: rate_limit_exceeded") {
		t.Fatal("expected IsQuotaErrorText true for 429")
	}
	if IsQuotaErrorText("syntax error: unexpected EOF") {
		t.Fatal("expected IsQuotaErrorText false for compile error")
	}
}

func TestDailyAndTreeSpendUSD(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 0, 0, 0, time.Local)
	today := now.Format(agent.DayLayout)
	yesterday := now.AddDate(0, 0, -1).Format(agent.DayLayout)

	sessions := []agent.Snapshot{
		{
			ID: "root", Provider: agent.Claude, Model: "claude-sonnet-4",
			Usage: agent.Usage{
				Input:  1_000_000,
				Output: 100_000,
				Daily:  yesterday + "=550000;" + today + "=550000",
			},
		},
		{
			ID: "child", ParentID: "root", Provider: agent.Codex, Model: "gpt-5-codex",
			Usage:     agent.Usage{Input: 1_000_000, Output: 100_000},
			UpdatedAt: now,
		},
		{
			ID: "other", Provider: agent.Claude, Model: "claude-opus-4",
			Usage:     agent.Usage{Input: 1_000_000, Output: 100_000},
			UpdatedAt: now.AddDate(0, 0, -2),
		},
	}

	daily := DailySpendUSD(sessions, now)
	// root today (0.5M*3 + 0.05M*15 = $2.25) + child today (1M*2.5 + 0.1M*10 = $3.50) = $5.75
	if daily < 5.70 || daily > 5.80 {
		t.Fatalf("DailySpendUSD = %.4f, want ~5.75", daily)
	}

	tree := TreeSpendUSD(sessions, "root")
	// root total (1M*3 + 0.1M*15 = $4.50) + child total ($3.50) = $8.00
	if tree < 7.95 || tree > 8.05 {
		t.Fatalf("TreeSpendUSD = %.4f, want ~8.00", tree)
	}
}

func TestThreadSpendPreservesDatesProvidersAndLocalTreeEdges(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	old := agent.Snapshot{
		ID: "root", Provider: agent.Claude, ProviderID: "same",
		Usage: agent.Usage{Input: 1_000_000, Daily: "2026-12-03=1000000"},
	}
	copyToday := old
	copyToday.ID, copyToday.ParentID = "archived-copy", "root"
	copyToday.Usage.Daily = "2026-12-04=1000000"
	live := copyToday
	live.ID = "live-copy"
	live.Usage = agent.Usage{Input: 1_500_000, Daily: "2026-12-04=1500000"}
	sessions := []agent.Snapshot{
		old, copyToday, live,
		{ID: "grandchild", ParentID: copyToday.ID, Provider: agent.Codex, ProviderID: "same", UpdatedAt: now, Usage: agent.Usage{Input: 1_000_000}},
		{ID: "local-1", ParentID: live.ID, Provider: agent.Claude, UpdatedAt: now, Usage: agent.Usage{Input: 1_000_000}},
		{ID: "local-2", ParentID: "root", Provider: agent.Claude, UpdatedAt: now, Usage: agent.Usage{Input: 500_000}},
	}
	if got := DailySpendUSD(sessions, now); got != 11.5 {
		t.Fatalf("today = %v, want $11.50", got)
	}
	if got := DailySpendUSD(sessions, now.AddDate(0, 0, -1)); got != 3 {
		t.Fatalf("yesterday = %v, want $3", got)
	}
	if got := TreeSpendUSD(sessions, "root"); got != 14.5 {
		t.Fatalf("root tree = %v, want $14.50 including both dates and all descendants", got)
	}
	if got := TreeSpendUSD(sessions, copyToday.ID); got != 5.5 {
		t.Fatalf("subtree = %v, want $5.50 from its own two members", got)
	}
}

func TestThreadSpendPrefersRecordedDaysAndUpdatedUsageDetails(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	old := agent.Snapshot{
		ID: "root", Provider: agent.Claude, ProviderID: "thread", UpdatedAt: now.Add(-time.Hour),
		Usage: agent.Usage{Input: 1_000_000, Daily: "2026-12-04=1000000"},
	}
	refined := old
	refined.ID, refined.ParentID, refined.UpdatedAt = "refined", "root", now
	refined.Usage.Cached = 1_000_000 // same token count, now known to be cached
	undated := old
	undated.ID, undated.ParentID = "import", "root"
	undated.Usage = agent.Usage{Input: 2_000_000} // thread lifetime, with no daily breakdown
	for _, rows := range [][]agent.Snapshot{{old, refined, undated}, {undated, refined, old}} {
		if got := DailySpendUSD(rows, now); got != 0.3 {
			t.Fatalf("recorded daily cost after cache detail arrived = %v, want $0.30", got)
		}
		if got := TreeSpendUSD(rows, "root"); got != 6 {
			t.Fatalf("lifetime cost including the known day = %v, want $6", got)
		}
	}
}
