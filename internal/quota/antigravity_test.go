package quota

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestCodexBarAntigravityQuotaAndService(t *testing.T) {
	raw := `[{"provider":"antigravity","usage":{"loginMethod":"Google AI Ultra","primary":{"usedPercent":3.1,"windowMinutes":300},"extraRateWindows":[
		{"title":"Gemini 5-hour","window":{"usedPercent":3.1,"windowMinutes":300,"resetsAt":"2026-11-30T12:34:52Z"}},
		{"title":"Gemini weekly","window":{"usedPercent":2.5,"windowMinutes":10080,"resetsAt":"2026-12-07T02:34:52Z"}},
		{"title":"Claude/GPT 5-hour","window":{"usedPercent":0,"windowMinutes":300}},
		{"title":"Claude/GPT weekly","window":{"usedPercent":12,"windowMinutes":10080}}
	]}}]`

	var gotArgs []string
	cb := CodexBar{
		Path:     "/fake/CodexBarCLI",
		Provider: "antigravity",
		Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			gotArgs = args
			return []byte(raw), nil
		},
	}

	svc := NewService(Options{Antigravity: cb})
	svc.Refresh(context.Background())

	snaps := svc.Snapshots()
	if len(snaps) != 3 || snaps[2].Provider != agent.Antigravity {
		t.Fatalf("snapshots = %+v", snaps)
	}
	ag := snaps[2]
	if !ag.Available || ag.Plan != "Google AI Ultra" || len(ag.Windows) != 4 {
		t.Fatalf("antigravity quota = %+v (args=%v)", ag, gotArgs)
	}
	if ag.Windows[0].Label != "Gemini" || ag.Windows[0].Kind != FiveHour || ag.Windows[2].Label != "Claude/GPT" || ag.Windows[3].Kind != Weekly {
		t.Fatalf("windows = %+v", ag.Windows)
	}
	// Verify --source cli is passed for antigravity so CodexBar returns summary buckets.
	hasCLISource := false
	for i := 0; i+1 < len(gotArgs); i++ {
		if gotArgs[i] == "--source" && gotArgs[i+1] == "cli" {
			hasCLISource = true
		}
	}
	if !hasCLISource {
		t.Fatalf("expected --source cli in args, got %v", gotArgs)
	}
}

func TestCodexBarAntigravitySkipsPerModelFloodFallback(t *testing.T) {
	// Simulate the IDE-source payload that emits dozens of windowMinutes==0 model entries.
	raw := `[{"provider":"antigravity","rateWindowLabels":{"primary":"Gemini Models","secondary":"Claude and GPT"},"usage":{
		"loginMethod":"Google AI Ultra",
		"primary":{"usedPercent":5,"windowMinutes":300,"resetsAt":"2026-11-30T12:34:52Z"},
		"secondary":{"usedPercent":0,"windowMinutes":300},
		"extraRateWindows":[
			{"title":"Gemini 4 Argon (High)","window":{"usedPercent":5,"windowMinutes":0}},
			{"title":"Gemini 4 Carbon (High)","window":{"usedPercent":5,"windowMinutes":0}},
			{"title":"Gemini 4 Hydrogen (High)","window":{"usedPercent":5,"windowMinutes":0}},
			{"title":"Orchestrator (Argon)","window":{"usedPercent":5,"windowMinutes":0}}
		]
	}}]`
	cb := CodexBar{
		Path:     "/fake/CodexBarCLI",
		Provider: "antigravity",
		Run: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte(raw), nil
		},
	}
	snap, err := cb.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("expected 2 summary windows, got %+v", snap.Windows)
	}
	if snap.Windows[0].Label != "Gemini Models" || snap.Windows[1].Label != "Claude and GPT" {
		t.Fatalf("labels = %+v", snap.Windows)
	}
}

func TestServicePreservesAntigravityWeeklyOnDegradedPoll(t *testing.T) {
	full := `[{"provider":"antigravity","usage":{"loginMethod":"Google AI Ultra","extraRateWindows":[
		{"title":"Gemini 5-hour","id":"antigravity-quota-summary-gemini-5h","window":{"usedPercent":10,"windowMinutes":300}},
		{"title":"Gemini weekly","id":"antigravity-quota-summary-gemini-weekly","window":{"usedPercent":4,"windowMinutes":10080}},
		{"title":"Claude/GPT 5-hour","id":"antigravity-quota-summary-3p-5h","window":{"usedPercent":0,"windowMinutes":300}},
		{"title":"Claude/GPT weekly","id":"antigravity-quota-summary-3p-weekly","window":{"usedPercent":2,"windowMinutes":10080}}
	]}}]`
	degraded := `[{"provider":"antigravity","rateWindowLabels":{"primary":"Gemini Models","secondary":"Claude and GPT"},"usage":{
		"loginMethod":"Google AI Ultra",
		"primary":{"usedPercent":12,"windowMinutes":0},
		"secondary":{"usedPercent":1,"windowMinutes":0},
		"extraRateWindows":[{"title":"Gemini 4 Argon (High)","id":"MODEL_PLACEHOLDER_M417","window":{"usedPercent":12,"windowMinutes":0}}]
	}}]`
	calls := 0
	cb := CodexBar{
		Path:     "/fake/CodexBarCLI",
		Provider: "antigravity",
		Run: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			calls++
			if calls == 1 {
				return []byte(full), nil
			}
			return []byte(degraded), nil
		},
	}
	svc := NewService(Options{Antigravity: cb})
	svc.Refresh(context.Background())
	svc.Refresh(context.Background())

	ag := svc.Snapshots()[2]
	if !hasWeeklyWindow(ag.Windows) {
		t.Fatalf("expected weekly windows to be preserved across degraded poll, got %+v", ag.Windows)
	}
	if len(ag.Windows) != 4 {
		t.Fatalf("expected 4 windows (preserved full summary), got %+v", ag.Windows)
	}
	if ag.Windows[0].Label != "Gemini" || ag.Windows[0].Kind != FiveHour {
		t.Fatalf("expected Gemini 5-hour preserved on degraded IDE fallback, got %+v", ag.Windows)
	}
}

func TestServicePreservesGeminiFiveHourWhenFallbackDropsPrimary(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	prev := []Window{
		{Kind: FiveHour, Label: "Gemini", UsedPercent: 3.5, ResetsAt: now.Add(4 * time.Hour)},
		{Kind: Weekly, Label: "Gemini", UsedPercent: 6.4, ResetsAt: now.Add(5 * 24 * time.Hour)},
		{Kind: FiveHour, Label: "Claude/GPT", UsedPercent: 9.3, ResetsAt: now.Add(2 * time.Hour)},
		{Kind: Weekly, Label: "Claude/GPT", UsedPercent: 54.6, ResetsAt: now.Add(6 * 24 * time.Hour)},
	}
	// Degraded IDE fallback returning ONLY secondary "Claude and GPT" with windowMinutes=0 (OtherWindow).
	next := []Window{
		{Kind: OtherWindow, Label: "Claude and GPT", UsedPercent: 0, ResetsAt: now.Add(5 * time.Hour)},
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
		{Kind: Weekly, UsedPercent: 40, ResetsAt: now.Add(time.Hour), Label: "Claude/GPT"},
		{Kind: Weekly, UsedPercent: 10, Label: "Unknown end"},
	}
	next := []Window{{Kind: FiveHour, UsedPercent: 5, Label: "Gemini"}}
	got := mergeAntigravityWindows(prev, next, now)
	if len(got) != 3 || got[1].Label != "Claude/GPT" || got[2].Label != "Unknown end" {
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
			{Kind: FiveHour, Label: "Claude/GPT", UsedPercent: 9},
			{Kind: Weekly, Label: "Claude/GPT", UsedPercent: 55},
		},
	}
	primary := snap.PrimaryWindows()
	if len(primary) != 2 || primary[0].Label != "Gemini" || primary[1].Label != "Gemini" {
		t.Fatalf("PrimaryWindows = %+v, want only Gemini windows", primary)
	}
}
