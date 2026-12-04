package quota

import (
	"context"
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

	// Verify fallback triggers when claude CLI fails.
	fb := ClaudeCLI{
		Path: "/fake/claude",
		Now:  func() time.Time { return now },
		Run: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, context.DeadlineExceeded
		},
		Fallback: CodexBar{
			Provider: "claude",
			Run: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				return []byte(`[{"provider":"claude","usage":{"loginMethod":"Max","primary":{"usedPercent":15,"windowMinutes":300}}}]`), nil
			},
		},
	}
	fbSnap, err := fb.Fetch(context.Background())
	if err != nil || fbSnap.Plan != "Max" || len(fbSnap.Windows) != 1 || fbSnap.Windows[0].UsedPercent != 15 {
		t.Fatalf("fallback = %+v, err = %v", fbSnap, err)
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
