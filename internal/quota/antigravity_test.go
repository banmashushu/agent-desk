package quota

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestAntigravityCLIUsageAndService(t *testing.T) {
	sample := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.872,"reset_time":"2026-12-08T06:02:59Z"},
			{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.978,"reset_time":"2026-12-04T04:46:18Z"}
		]},
		{"name":"Claude and GPT models","buckets":[
			{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-07T14:47:00Z"},
			{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","disabled":true,"remaining_fraction":1}
		]}
	]}}}`)

	src := AntigravityCLI{
		Path: "/fake/agy",
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "/fake/agy" || len(args) != 2 || args[0] != "usage" || args[1] != "--json" {
				t.Fatalf("unexpected command: %s %v", name, args)
			}
			return sample, nil
		},
	}

	svc := NewService(Options{Antigravity: src})
	svc.Refresh(context.Background())

	snaps := svc.Snapshots()
	if len(snaps) != 3 || snaps[2].Provider != agent.Antigravity {
		t.Fatalf("snapshots = %+v", snaps)
	}
	ag := snaps[2]
	// Disabled 3p-5h bucket is omitted, and Gemini 5h precedes Gemini weekly.
	if !ag.Available || len(ag.Windows) != 3 {
		t.Fatalf("antigravity quota = %+v, want 3 windows", ag)
	}
	if ag.Windows[0].Label != "Gemini" || ag.Windows[0].Kind != FiveHour || ag.Windows[0].UsedPercent != 2.2 {
		t.Fatalf("window[0] = %+v", ag.Windows[0])
	}
	if ag.Windows[1].Label != "Gemini" || ag.Windows[1].Kind != Weekly || ag.Windows[1].UsedPercent != 12.8 {
		t.Fatalf("window[1] = %+v", ag.Windows[1])
	}
	if ag.Windows[2].Label != "Claude / GPT" || ag.Windows[2].Kind != Weekly || ag.Windows[2].UsedPercent != 100 {
		t.Fatalf("window[2] = %+v", ag.Windows[2])
	}
}

func TestServicePreservesGeminiFiveHourWhenPollDegrades(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	prev := []Window{
		{Kind: FiveHour, Label: "Gemini", UsedPercent: 3.5, ResetsAt: now.Add(4 * time.Hour)},
		{Kind: Weekly, Label: "Gemini", UsedPercent: 6.4, ResetsAt: now.Add(5 * 24 * time.Hour)},
		{Kind: FiveHour, Label: "Claude / GPT", UsedPercent: 9.3, ResetsAt: now.Add(2 * time.Hour)},
		{Kind: Weekly, Label: "Claude / GPT", UsedPercent: 54.6, ResetsAt: now.Add(6 * 24 * time.Hour)},
	}
	next := []Window{
		{Kind: OtherWindow, Label: "Claude / GPT", UsedPercent: 0, ResetsAt: now.Add(5 * time.Hour)},
	}
	got := mergeAntigravityWindows(prev, next, now)
	if len(got) != 4 {
		t.Fatalf("expected all 4 unexpired summary buckets preserved, got %+v", got)
	}
	if got[0].Label != "Gemini" || got[0].Kind != FiveHour || got[0].UsedPercent != 3.5 {
		t.Fatalf("expected Gemini 5-hour intact, got %+v", got[0])
	}
}

// TestAWeeklyWindowPastItsResetIsNotKept drops a week that has reset when
// a poll gives only the five-hour windows: its old use is no longer true.
func TestAWeeklyWindowPastItsResetIsNotKept(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	prev := []Window{
		{Kind: Weekly, UsedPercent: 100, ResetsAt: now.Add(-time.Hour), Label: "Gemini"},
		{Kind: Weekly, UsedPercent: 40, ResetsAt: now.Add(time.Hour), Label: "Claude / GPT"},
		{Kind: Weekly, UsedPercent: 10, Label: "Unknown end"},
	}
	next := []Window{{Kind: FiveHour, UsedPercent: 5, Label: "Gemini"}}
	got := mergeAntigravityWindows(prev, next, now)
	if len(got) != 3 || got[1].Label != "Claude / GPT" || got[2].Label != "Unknown end" {
		t.Fatalf("windows = %+v", got)
	}
}

func TestAntigravityPrimaryWindowsPrioritizesGemini(t *testing.T) {
	snap := Snapshot{
		Provider:  agent.Antigravity,
		Available: true,
		Windows: []Window{
			{Kind: FiveHour, Label: "Gemini", UsedPercent: 3},
			{Kind: Weekly, Label: "Gemini", UsedPercent: 7},
			{Kind: FiveHour, Label: "Claude / GPT", UsedPercent: 9},
			{Kind: Weekly, Label: "Claude / GPT", UsedPercent: 55},
		},
	}
	primary := snap.PrimaryWindows()
	if len(primary) != 2 || primary[0].Label != "Gemini" || primary[1].Label != "Gemini" {
		t.Fatalf("PrimaryWindows = %+v, want only Gemini windows", primary)
	}
}

func TestAntigravityOmittedRemainingFractionIsSkippedNotExhausted(t *testing.T) {
	// Per agy 1.5.30+, an unavailable bucket omits remaining_fraction (or sends null).
	// It must not be treated as 0.0 remaining (100% used) nor marked disabled.
	raw := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.8,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","reset_time":"2026-12-09T06:00:00Z"}
		]},
		{"name":"Claude and GPT models","buckets":[
			{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":null,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-09T06:00:00Z"}
		]}
	]}}}`)

	snap, err := parseAntigravityCLIUsage(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.disabled) != 0 {
		t.Fatalf("disabled = %+v, want empty (omitted remaining_fraction is unavailable, not disabled)", snap.disabled)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("windows = %+v, want 2 (Gemini 5h and Claude/GPT weekly)", snap.Windows)
	}
	if snap.Windows[0].Label != "Gemini" || snap.Windows[0].Kind != FiveHour || snap.Windows[0].UsedPercent != 20 {
		t.Fatalf("window[0] = %+v, want Gemini 5h at 20%%", snap.Windows[0])
	}
	if snap.Windows[1].Label != "Claude / GPT" || snap.Windows[1].Kind != Weekly || snap.Windows[1].UsedPercent != 100 {
		t.Fatalf("window[1] = %+v, want Claude / GPT weekly explicitly 0 remaining => 100%% used", snap.Windows[1])
	}

	// Across consecutive polls, an omitted remaining_fraction does not erase an
	// unexpired prior reading (unlike disabled:true) and never overwrites it with 100%.
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	first := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.7,"reset_time":"2026-12-09T06:00:00Z"}
		]}
	]}}}`)
	second := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.85,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","reset_time":"2026-12-09T06:00:00Z"}
		]}
	]}}}`)
	call := 0
	src := AntigravityCLI{
		Path: "/fake/agy",
		Run: func(context.Context, string, ...string) ([]byte, error) {
			call++
			if call == 1 {
				return first, nil
			}
			return second, nil
		},
	}
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return now }})
	svc.Refresh(context.Background())
	svc.Refresh(context.Background())
	snaps := svc.Snapshots()
	ag := snaps[len(snaps)-1]
	if !ag.Available || len(ag.Windows) != 2 {
		t.Fatalf("merged snapshot = %+v, want 2 windows", ag)
	}
	if ag.Windows[0].Kind != FiveHour || ag.Windows[0].UsedPercent != 15 {
		t.Fatalf("5h window = %+v, want 15%% used", ag.Windows[0])
	}
	if ag.Windows[1].Kind != Weekly || ag.Windows[1].UsedPercent != 30 {
		t.Fatalf("weekly window = %+v, want prior 30%% preserved (not 100%% or dropped)", ag.Windows[1])
	}

	// If every bucket omits remaining_fraction and none is disabled, Fetch treats it as no windows.
	allUnavailable := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h"}
		]}
	]}}}`)
	_, err = (AntigravityCLI{
		Path: "/fake/agy",
		Run:  func(context.Context, string, ...string) ([]byte, error) { return allUnavailable, nil },
	}).Fetch(context.Background())
	if err == nil {
		t.Fatal("expected error when all buckets omit remaining_fraction")
	}
}
