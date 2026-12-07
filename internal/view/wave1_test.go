package view

import (
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestWave1LiveWorkingBarShowsPhaseElapsedAndTokens(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Live = &agent.Item{
		ID:        "live-th",
		Kind:      agent.ItemThinking,
		Text:      "**Checking database indexes**\nDetails",
		GenTokens: 1250,
	}
	core.replace(sessions)

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	m := NewModel(core)
	m.now = func() time.Time { return now }
	tt := newTester(t, m)

	// Advance clock by 78 seconds and redraw.
	now = now.Add(78 * time.Second)
	tt.Frame()

	for _, want := range []string{"1m 18s", "↓ 1.2k", locales.WorkingPhaseThinking(), "Checking database indexes"} {
		if !tt.HasText(want) {
			t.Fatalf("working bar missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
}

func TestWave1ProfilesAtMentionAndSquadLaunch(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	// 1. Typing @Code Reviewer matches built-in profile and delegates using its instructions & Plan permission.
	typeInComposer(t, tt, "@Code")
	tt.Frame()
	if !tt.HasText("@Code Reviewer") || !tt.HasText(locales.SquadsProfileTag()) {
		t.Fatalf("@ autocomplete missing profile item: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("@Code Reviewer"); err != nil {
		t.Fatalf("pick profile: %v", err)
	}
	tt.Frame()
	if m.composerTargets["s-claude"].profileID != "profile:reviewer" {
		t.Fatalf("composer target profileID = %q, want profile:reviewer", m.composerTargets["s-claude"].profileID)
	}

	// 2. Open Agents & Squads page, switch to Squads tab, and launch the built-in Feature Delivery Squad.
	if err := tt.Click(locales.SquadsNavTitle()); err != nil {
		t.Fatalf("open Squads page: %v", err)
	}
	tt.Frame()
	if !m.squads.open || !tt.HasText("Code Reviewer") {
		t.Fatalf("Squads page did not open with profiles")
	}
	if err := tt.Click(locales.SquadsTabSquads()); err != nil {
		t.Fatalf("switch to Squads tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Feature Delivery Squad") {
		t.Fatalf("missing built-in Feature Delivery Squad")
	}
	m.squads.launchPrompts = map[string]string{
		"squad:feature-delivery": "Add rate-limit headers",
	}
	m.squads.launchCwd = "/tmp"
	tt.Frame()
	if err := tt.Click(locales.SquadsLaunch()); err != nil {
		t.Fatalf("click Launch Squad: %v", err)
	}
	tt.Frame()
	if m.squads.open {
		t.Fatal("squads page should close and open launched squad session")
	}
	if len(core.sentMessages()) == 0 {
		t.Fatal("expected squad launch to send lead prompt")
	}
}
