package view

import (
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
	"agent-desk/locales"
)

func TestComposerAutoTargetCompletionAndChip(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	core.quotas = []quota.Snapshot{
		{Provider: agent.Claude, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 92}}},
		{Provider: agent.Codex, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 18}}},
	}
	m := NewModel(core)
	m.Refresh()

	items := m.agentCompletions("au")
	if len(items) == 0 || items[0].key != "agent:auto" {
		t.Fatalf("expected @auto completion first, got %+v", items)
	}
	if !strings.Contains(items[0].desc, "Codex") || !strings.Contains(items[0].desc, "82%") {
		t.Fatalf("@auto desc = %q, want Codex 82%%", items[0].desc)
	}

	m.addAgentTargets("s-claude", router.AutoProvider)
	if got := m.sendLabel("s-claude"); !strings.Contains(got, locales.DelegateAutoTag()) {
		t.Fatalf("sendLabel = %q, want auto tag", got)
	}
}

func TestSettingsRoutingControlsAndAnalyticsCostBreakdown(t *testing.T) {
	r := newSettingsRig(t)
	r.core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	tt := openSettingsPage(t, r)

	if !tt.HasText(locales.SettingsRoutingTitle()) {
		t.Fatalf("missing routing section in settings: %q", tt.Texts())
	}

	// Move Codex up in fallback priority order (ahead of Claude).
	if err := tt.Click(locales.SettingsRoutingMoveUp() + " Codex"); err != nil {
		t.Fatalf("click move up Codex: %v", err)
	}
	tt.Frame()
	if got := r.store.Get().Routing.FallbackOrder; len(got) < 2 || got[0] != agent.Codex {
		t.Fatalf("FallbackOrder after move up = %v, want Codex first", got)
	}

	// Verify analytics computes estimated USD cost, cache savings, and dynamic discovered engines.
	now := time.Date(2026, 12, 4, 14, 0, 0, 0, time.Local)
	snaps := []agent.Snapshot{
		{
			ID: "s1", Provider: agent.Claude, Model: "claude-sonnet-4", Cwd: "/repo", UpdatedAt: now,
			Usage: agent.Usage{Input: 1_000_000, Cached: 800_000, Output: 50_000}.WithDaily(now.Format(agent.DayLayout), 1_050_000),
		},
		{
			ID: "s2", Provider: "opencode", Model: "gpt-5", Cwd: "/repo", UpdatedAt: now,
			Usage: agent.Usage{Input: 200_000, Output: 20_000}.WithDaily(now.Format(agent.DayLayout), 220_000),
		},
	}
	stats := computeUsageAnalytics(snaps, nil, 7, now)
	if stats.costUSD <= 0 || stats.cacheSavingsUSD <= 0 {
		t.Fatalf("expected positive costUSD and cacheSavingsUSD, got cost=%.4f saved=%.4f", stats.costUSD, stats.cacheSavingsUSD)
	}
	if len(stats.byProvider) != 2 {
		t.Fatalf("expected dynamic byProvider len=2 (no zero-session built-in placeholders), got %+v", stats.byProvider)
	}
}
