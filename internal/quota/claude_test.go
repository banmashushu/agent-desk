package quota

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestClaudeCLIUsageParsingAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 10, 0, 0, time.UTC)
	usageOut := []byte(`{"is_error":false,"local_command":"usage","result":"You are currently using your subscription to power your Claude Code usage\n\nCurrent session: 2% used · resets Dec 4 at 2:20pm (Asia/Singapore)\nCurrent week (all models): 26% used · resets Dec 7 at 7pm (Asia/Singapore)\nCurrent week (Fable): 0% used · resets Dec 7 at 7pm (Asia/Singapore)\n\nWhat's contributing to your usage?"}`)
	authOut := []byte("{\"loggedIn\":true,\"subscriptionType\":\"team\"}\nB ")

	src := ClaudeCLI{
		Path: "/fake/claude",
		Now:  func() time.Time { return now },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "/fake/claude" {
				t.Fatalf("unexpected binary %q", name)
			}
			if len(args) >= 2 && args[0] == "-p" && args[1] == "/usage" {
				return usageOut, nil
			}
			if len(args) == 2 && args[0] == "auth" && args[1] == "status" {
				return authOut, nil
			}
			t.Fatalf("unexpected args %v", args)
			return nil, nil
		},
	}

	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if snap.Plan != "team" {
		t.Fatalf("Plan = %q, want team", snap.Plan)
	}
	if len(snap.Windows) != 3 {
		t.Fatalf("got %d windows (%+v), want 3", len(snap.Windows), snap.Windows)
	}
	wantSessionReset := time.Date(2026, 12, 4, 6, 20, 0, 0, time.UTC) // 2:20pm UTC+8
	if snap.Windows[0].Kind != FiveHour || snap.Windows[0].Label != "" || snap.Windows[0].UsedPercent != 2 || !snap.Windows[0].ResetsAt.Equal(wantSessionReset) {
		t.Fatalf("window[0] = %+v, want 5h 2%% reset %v", snap.Windows[0], wantSessionReset)
	}
	wantWeekReset := time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC) // 7pm UTC+8
	if snap.Windows[1].Kind != Weekly || snap.Windows[1].Label != "" || snap.Windows[1].UsedPercent != 26 || !snap.Windows[1].ResetsAt.Equal(wantWeekReset) {
		t.Fatalf("window[1] = %+v, want weekly 26%% reset %v", snap.Windows[1], wantWeekReset)
	}
	if snap.Windows[2].Kind != Weekly || snap.Windows[2].Label != "Fable" || snap.Windows[2].UsedPercent != 0 {
		t.Fatalf("window[2] = %+v, want weekly Fable 0%%", snap.Windows[2])
	}
}

func TestParseClaudeResetTimeYearRolloverAndTimeOnly(t *testing.T) {
	dec30 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	got, ok := parseClaudeResetTime("Jan 2 at 3pm (UTC)", dec30)
	want := time.Date(2027, 1, 2, 15, 0, 0, 0, time.UTC)
	if !ok || !got.Equal(want) {
		t.Fatalf("rollover = %v (ok=%v), want %v", got, ok, want)
	}

	sameDay, ok := parseClaudeResetTime("2:30pm (UTC)", dec30)
	wantSame := time.Date(2026, 12, 30, 14, 30, 0, 0, time.UTC)
	if !ok || !sameDay.Equal(wantSame) {
		t.Fatalf("sameDay = %v (ok=%v), want %v", sameDay, ok, wantSame)
	}
}

func TestParseClaudeCLIUsageWithElapsedSegments(t *testing.T) {
	now := time.Date(2026, 12, 14, 3, 10, 0, 0, time.UTC)
	raw := []byte(`{"is_error":false,"local_command":"usage","result":"You are currently using your subscription to power your Claude Code usage\n\nCurrent session: 8% used · 1h 29m of 5h · resets Dec 14 at 2:40pm (Asia/Singapore)\nCurrent week (all models): 48% used · day 7 of 7 · resets Dec 14 at 7pm (Asia/Singapore)\nCurrent week (Fable): 0% used · resets Dec 14 at 7pm (Asia/Singapore)\nCurrent week (Sonnet): 12.5% used - day 3 of 7 - resets Dec 14 at 8pm (Etc/GMT-8) - on track\n\nLast 24h · 31 requests · 3 sessions"}`)

	snap, err := parseClaudeCLIUsage(raw, now)
	if err != nil {
		t.Fatalf("parseClaudeCLIUsage: %v", err)
	}
	if len(snap.Windows) != 4 {
		t.Fatalf("got %d windows (%+v), want 4", len(snap.Windows), snap.Windows)
	}

	wantSessionReset := time.Date(2026, 12, 14, 6, 40, 0, 0, time.UTC) // 2:40pm UTC+8
	if snap.Windows[0].Kind != FiveHour || snap.Windows[0].Label != "" || snap.Windows[0].UsedPercent != 8 || !snap.Windows[0].ResetsAt.Equal(wantSessionReset) {
		t.Fatalf("window[0] = %+v, want 5h 8%% reset %v", snap.Windows[0], wantSessionReset)
	}
	wantWeekReset := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC) // 7pm UTC+8
	if snap.Windows[1].Kind != Weekly || snap.Windows[1].Label != "" || snap.Windows[1].UsedPercent != 48 || !snap.Windows[1].ResetsAt.Equal(wantWeekReset) {
		t.Fatalf("window[1] = %+v, want weekly 48%% reset %v", snap.Windows[1], wantWeekReset)
	}
	if snap.Windows[2].Kind != Weekly || snap.Windows[2].Label != "Fable" || snap.Windows[2].UsedPercent != 0 || !snap.Windows[2].ResetsAt.Equal(wantWeekReset) {
		t.Fatalf("window[2] = %+v, want weekly Fable 0%% reset %v", snap.Windows[2], wantWeekReset)
	}
	wantSonnetReset := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) // 8pm Etc/GMT-8 (= UTC+8)
	if snap.Windows[3].Kind != Weekly || snap.Windows[3].Label != "Sonnet" || snap.Windows[3].UsedPercent != 12.5 || !snap.Windows[3].ResetsAt.Equal(wantSonnetReset) {
		t.Fatalf("window[3] = %+v, want weekly Sonnet 12.5%% reset %v", snap.Windows[3], wantSonnetReset)
	}
}

func TestLiveClaudeCLIQuota(t *testing.T) {
	if os.Getenv("AGENT_DESK_LIVE_CLAUDE_QUOTA") == "" {
		t.Skip("set AGENT_DESK_LIVE_CLAUDE_QUOTA=1 to run against local claude CLI")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("claude not in PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	snap, err := (ClaudeCLI{Path: bin, Env: os.Environ()}).Fetch(ctx)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	t.Logf("live Claude quota: plan=%q windows=%+v", snap.Plan, snap.Windows)
	var has5h, has7d bool
	for _, w := range snap.Windows {
		if w.Kind == FiveHour && w.Label == "" {
			has5h = true
		}
		if w.Kind == Weekly && w.Label == "" {
			has7d = true
		}
	}
	if !has5h || !has7d {
		t.Fatalf("missing primary windows (5h=%v 7d=%v): %+v", has5h, has7d, snap.Windows)
	}
}
