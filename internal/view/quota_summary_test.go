package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestThePanelShowsOneLineOfQuota(t *testing.T) {
	core := newFakeCore()
	hot := claudeQuota()
	hot.Windows = append(hot.Windows, quota.Window{Kind: quota.Weekly, UsedPercent: 95.4})
	core.quotas = []quota.Snapshot{codexQuota(card("c1", quota.CardAvailable)), hot, {Provider: agent.Antigravity}}
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 900)
	for _, want := range []string{locales.PanelQuota(), locales.QuotaHighest("Codex", "55"), locales.QuotaHighest("Claude", "95")} {
		if !shows(tt, want) {
			t.Fatalf("the line lacks %q: %q", want, tt.Texts())
		}
	}
	if shows(tt, "Full reset c1") || shows(tt, locales.QuotaCards()) {
		t.Fatal("the panel shows the quota in full")
	}
	if err := tt.Click(locales.QuotaShow()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !m.quotaOpen || !shows(tt, "Full reset c1") || !shows(tt, locales.QuotaPlan("Team")) {
		t.Fatalf("the popup = %q", tt.Texts())
	}
}

func TestHighestUseSkipsAgentsNotRead(t *testing.T) {
	got := highestUse([]quota.Snapshot{
		{Provider: agent.Codex, Available: true, Windows: []quota.Window{{UsedPercent: 10}, {UsedPercent: 40}}},
		{Provider: agent.Claude},
		{Provider: agent.Claude, Available: true},
	})
	if len(got) != 1 || got[0].provider != agent.Codex || got[0].used != 40 {
		t.Fatalf("highest = %+v", got)
	}
}

// TestTheQuotaPopupAnimatesAway keeps the popup on screen while it fades
// out after it is closed, as every dialog does, and gone after.
func TestTheQuotaPopupAnimatesAway(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("c1", quota.CardAvailable))}
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 900)
	if err := tt.Click(locales.QuotaShow()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(30 * time.Millisecond)
	if m.quotaOpen || !shows(tt, "Full reset c1") {
		t.Fatalf("open %v; the popup left without its animation: %q", m.quotaOpen, tt.Texts())
	}
	tt.Advance(time.Second)
	if shows(tt, "Full reset c1") {
		t.Fatal("the popup stayed after closing")
	}
}
