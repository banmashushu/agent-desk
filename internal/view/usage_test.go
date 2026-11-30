package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestCompactCounts(t *testing.T) {
	for n, want := range map[int64]string{950: "950", 1234: "1.2k", 12_345: "12k", 3_400_000: "3.4M", 25_000_000: "25M"} {
		if got := compactCount(n); got != want {
			t.Errorf("compactCount(%d) = %q, want %q", n, got, want)
		}
	}
	if usageText(agent.Usage{}) != "" {
		t.Fatal("nothing used still says something")
	}
	if usageText(agent.Usage{Work: 10 * time.Second}) != "" {
		t.Fatal("zero tokens with work duration should not show 0/0 noise")
	}
	if got := usageText(agent.Usage{Input: 1500, Output: 20, Work: 30 * time.Second}); got != locales.TokenUsage("1.5k", "20", locales.WorkLessThanMinute()) {
		t.Fatalf("got %q", got)
	}
}

func TestUsageShowsForTheSessionAndItsTree(t *testing.T) {
	core := parentCore()
	sessions := core.Sessions()
	for i := range sessions {
		switch sessions[i].ID {
		case "s-claude":
			sessions[i].Usage = agent.Usage{Input: 10_000, Output: 500, Work: 2 * time.Minute}
		case "kid-1":
			sessions[i].Usage = agent.Usage{Input: 20_000, Output: 1500, Work: 3 * time.Minute}
		}
	}
	core.replace(sessions)
	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1280, 900)
	if err := tt.Click(locales.SessionMoreActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(usageText(agent.Usage{Input: 10_000, Output: 500, Work: 2 * time.Minute})) {
		t.Fatalf("the session menu lacks the session's usage: %q", tt.Texts())
	}
	m.OpenOverview()
	tt.Frame()
	want := locales.TreeUsage(usageText(agent.Usage{Input: 30_000, Output: 2000, Work: 5 * time.Minute}))
	if !tt.HasText(want) {
		t.Fatalf("the overview lacks the tree's usage %q: %q", want, tt.Texts())
	}
}
