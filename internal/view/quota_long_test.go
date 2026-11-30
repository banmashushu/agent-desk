package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// longQuotas is quota as a real account has it: four reset cards, and
// windows enough to scroll.
func longQuotas() []quota.Snapshot {
	cx := codexQuota(card("a", quota.CardAvailable), card("b", quota.CardAvailable), card("c", quota.CardAvailable), card("d", quota.CardAvailable))
	cx.Windows[0].UsedPercent = 10
	cl := claudeQuota()
	cl.Windows = []quota.Window{
		{Kind: quota.FiveHour, UsedPercent: 10, ResetsAt: quotaNow.Add(76 * time.Minute)},
		{Kind: quota.Weekly, UsedPercent: 95, ResetsAt: quotaNow.Add(56 * time.Minute)},
		{Kind: quota.Weekly, UsedPercent: 0, Label: "Fable only", ResetsAt: quotaNow.Add(56 * time.Minute)},
	}
	ag := quota.Snapshot{Provider: agent.Antigravity, Configured: true, Available: true, Windows: []quota.Window{
		{Kind: quota.FiveHour, UsedPercent: 9, Label: "Gemini", ResetsAt: quotaNow.Add(151 * time.Minute)},
		{Kind: quota.Weekly, UsedPercent: 5, Label: "Gemini", ResetsAt: quotaNow.Add(160 * time.Hour)},
		{Kind: quota.FiveHour, UsedPercent: 0, Label: "Claude/GPT"},
		{Kind: quota.Weekly, UsedPercent: 0, Label: "Claude/GPT"},
	}}
	return []quota.Snapshot{cx, cl, ag}
}

// TestTheScrollbarLeavesTheQuotaReadable keeps the percentages, at the
// popup's right, out from under its scrollbar once it scrolls.
func TestTheScrollbarLeavesTheQuotaReadable(t *testing.T) {
	core := newFakeCore()
	core.quotas = longQuotas()
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 720)
	if err := tt.Click(locales.QuotaShow()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	used, _ := tt.Find("95% used")
	tt.Wheel(used.X, used.Y, 0, 120)
	tt.Advance(200 * time.Millisecond)
	used, ok := tt.Find("95% used")
	close, ok2 := tt.Find("Close")
	if !ok || !ok2 {
		t.Fatalf("texts = %q", tt.Texts())
	}
	// The close button ends where the content may; the scrollbar takes
	// the last 8 or so before it.
	if gap := (close.X + close.W) - (used.X + used.W); gap < 12 {
		t.Fatalf("the percentage ends %.0f before the edge, under the scrollbar", gap)
	}
}
