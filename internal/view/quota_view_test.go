package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/codex"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

var quotaNow = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func codexQuota(cards ...quota.Card) quota.Snapshot {
	return quota.Snapshot{
		Provider: agent.Codex, Configured: true, Available: true, Plan: "plus",
		Windows: []quota.Window{{Kind: quota.Weekly, UsedPercent: 55, ResetsAt: quotaNow.Add(54 * time.Hour)}},
		Cards:   cards,
	}
}

func claudeQuota() quota.Snapshot {
	return quota.Snapshot{
		Provider: agent.Claude, Configured: true, Available: true, Plan: "Team",
		Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 52, ResetsAt: quotaNow.Add(150 * time.Minute)}},
	}
}

func card(id string, state quota.CardState) quota.Card {
	return quota.Card{ID: id, Title: "Full reset " + id, ExpiresAt: quotaNow.Add(109 * time.Hour), State: state}
}

func newQuotaTester(t *testing.T, core *fakeCore) (*Model, *ui.Tester) {
	t.Helper()
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 900)
	// The panel shows a line of quota; the rest opens from it.
	if err := tt.Click(locales.QuotaShow()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	return m, tt
}

func TestQuotaPanelShowsWindowsAndCards(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("a", quota.CardAvailable)), claudeQuota()}
	_, tt := newQuotaTester(t, core)

	for _, want := range []string{
		"Codex", "Claude", locales.QuotaPlan("plus"), locales.QuotaPlan("Team"),
		locales.QuotaUsed(55), locales.QuotaResetsIn(locales.DurationDaysHours(2, 6)),
		locales.QuotaUsed(52), locales.QuotaResetsIn(locales.DurationHoursMinutes(2, 30)),
		locales.QuotaCards(), "Full reset a", locales.QuotaCardExpiresIn(locales.DurationDaysHours(4, 13)),
		locales.QuotaCardUse(),
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestQuotaPanelStates(t *testing.T) {
	core := newFakeCore()
	failed := codexQuota()
	failed.Failed = true
	core.quotas = []quota.Snapshot{
		failed,
		{Provider: agent.Claude},
	}
	m, tt := newQuotaTester(t, core)
	followNow(m)
	for _, want := range []string{locales.QuotaFailed(), locales.QuotaNoCards(), locales.QuotaClaudeHint()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}

	core.setQuotas([]quota.Snapshot{{Provider: agent.Codex, Configured: true}, claudeQuota()})
	tt.Frame()
	if !tt.HasText(locales.QuotaLoading()) {
		t.Errorf("missing loading text in %q", tt.Texts())
	}
}

func TestUsingACardAsksFirst(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("a", quota.CardAvailable))}
	_, tt := newQuotaTester(t, core)

	if err := tt.Click(locales.QuotaCardUse()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{locales.ConfirmTitle(), locales.ConfirmBody(), "Full reset a"} {
		if !tt.HasText(want) {
			t.Errorf("confirm dialog missing %q in %q", want, tt.Texts())
		}
	}
	if len(core.redeemCalls()) != 0 {
		t.Fatal("used the card before the user confirmed")
	}

	if err := tt.Click(locales.ConfirmCancel()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(core.redeemCalls()) != 0 || tt.HasText(locales.ConfirmBody()) {
		t.Fatalf("cancel used the card or left the dialog open: %v", core.redeemCalls())
	}

	if err := tt.Click(locales.QuotaCardUse()); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.ConfirmOk()); err != nil {
		t.Fatal(err)
	}
	if got := core.redeemCalls(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("redeemed = %v", got)
	}
}

func TestRedeemingAndUnknownCards(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("busy", quota.CardRedeeming), card("lost", quota.CardUnknown))}
	_, tt := newQuotaTester(t, core)

	for _, want := range []string{locales.QuotaCardUsing(), locales.QuotaCardUnknown(), locales.QuotaCardRetry()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if err := tt.Click(locales.QuotaCardRetry()); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.ConfirmRetryBody()) {
		t.Errorf("retry dialog missing its explanation in %q", tt.Texts())
	}
	if err := tt.Click(locales.ConfirmOk()); err != nil {
		t.Fatal(err)
	}
	if got := core.redeemCalls(); len(got) != 1 || got[0] != "lost" {
		t.Fatalf("redeemed = %v", got)
	}
}

func TestNewResultShowsAToastOnce(t *testing.T) {
	core := newFakeCore()
	old := codexQuota()
	old.Result = &quota.Result{Seq: 1, Outcome: codex.OutcomeReset}
	core.quotas = []quota.Snapshot{old}
	m, tt := newQuotaTester(t, core)
	followNow(m)

	if tt.HasText(locales.ResultReset()) {
		t.Fatal("showed a result from before the window opened")
	}

	next := codexQuota()
	next.Result = &quota.Result{Seq: 2, Outcome: codex.OutcomeNothingToReset}
	core.setQuotas([]quota.Snapshot{next})
	tt.Frame()

	if !tt.HasText(locales.ResultNothing()) {
		t.Errorf("no toast for the new result in %q", tt.Texts())
	}
}

func TestRefreshButtonRefreshesQuota(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota()}
	_, tt := newQuotaTester(t, core)
	if err := tt.Click(locales.QuotaRefresh()); err != nil {
		t.Fatal(err)
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.refreshes != 1 {
		t.Fatalf("refreshes = %d", core.refreshes)
	}
}

func TestUnavailableCardCannotBeUsed(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("odd", quota.CardUnavailable))}
	_, tt := newQuotaTester(t, core)
	if !tt.HasText(locales.QuotaCardUnavailable()) {
		t.Fatalf("missing disabled button in %q", tt.Texts())
	}
	_ = tt.Click(locales.QuotaCardUnavailable())
	if tt.HasText(locales.ConfirmTitle()) || len(core.redeemCalls()) != 0 {
		t.Fatal("an unavailable card opened the dialog or was used")
	}
}

func TestDialogClosesWhenTheCardChangesUnderIt(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{codexQuota(card("a", quota.CardAvailable))}
	m, tt := newQuotaTester(t, core)
	followNow(m)
	if err := tt.Click(locales.QuotaCardUse()); err != nil {
		t.Fatal(err)
	}

	core.setQuotas([]quota.Snapshot{codexQuota(card("a", quota.CardRedeeming))})
	tt.Frame()

	if tt.HasText(locales.ConfirmBody()) {
		t.Fatal("dialog still open for a card that is being used")
	}
	m.redeemConfirmed() // a late OK must not use it either
	if len(core.redeemCalls()) != 0 {
		t.Fatalf("redeemed = %v", core.redeemCalls())
	}
}
