package view

import (
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestM3QuotaExhaustionAutoResumeCardAndRunNow(t *testing.T) {
	core := newFakeCore()
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	resetAt := now.Add(30 * time.Minute)
	core.quotas = []quota.Snapshot{
		{
			Provider:  agent.Claude,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.FiveHour, UsedPercent: 100, ResetsAt: resetAt}},
		},
	}
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusFailed
	sessions[0].Items = append(sessions[0].Items, agent.Item{
		ID:   "err-429",
		Kind: agent.ItemNote,
		Text: "HTTP 429: usage limit reached",
	})
	core.replace(sessions)

	m := NewModel(core)
	m.now = func() time.Time { return now }
	tt := newTester(t, m)

	wantTitle := locales.QuotaExhaustedTitle("Claude")
	wantBtn := locales.QuotaExhaustedAutoResume(resetAt.Add(15 * time.Second).Local().Format("15:04"))
	for _, want := range []string{wantTitle, wantBtn, locales.QuotaExhaustedSwitchEngine()} {
		if !tt.HasText(want) {
			t.Fatalf("quota exhausted banner missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}

	if err := tt.Click(wantBtn); err != nil {
		t.Fatalf("click auto-resume: %v", err)
	}
	tt.Frame()

	if !tt.HasText(locales.ScheduleBadgeQuota()) || !tt.HasText(locales.ScheduleRunNow()) {
		t.Fatalf("scheduled quota-resume card not rendered: %q", strings.Join(tt.Texts(), " | "))
	}

	before := len(core.sentMessages())
	if err := tt.Click(locales.ScheduleRunNow()); err != nil {
		t.Fatalf("click Run now: %v", err)
	}
	tt.Frame()
	if len(core.sentMessages()) != before+1 {
		t.Fatalf("sentMessages = %d, want %d", len(core.sentMessages()), before+1)
	}
	if len(m.schedules().ForSession("s-claude")) != 0 {
		t.Fatal("scheduled entry should be removed after Run now")
	}
}

func TestM3ComposerScheduledSendAndCancel(t *testing.T) {
	core := newFakeCore()
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	m := NewModel(core)
	m.now = func() time.Time { return now }
	tt := newTester(t, m)

	typeInComposer(t, tt, "Deploy staging build tonight")
	tt.Frame()

	if err := tt.Click(locales.ScheduleSendTooltip()); err != nil {
		t.Fatalf("open schedule popover: %v", err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.ScheduleIn15m()); err != nil {
		t.Fatalf("click In 15 minutes: %v", err)
	}
	tt.Frame()

	entries := m.schedules().ForSession("s-claude")
	if len(entries) != 1 || entries[0].Prompt != "Deploy staging build tonight" {
		t.Fatalf("scheduled entries = %+v", entries)
	}
	if !tt.HasText(locales.ScheduleBadgeSend()) {
		t.Fatalf("scheduled send badge missing: %q", strings.Join(tt.Texts(), " | "))
	}

	if err := tt.Click(locales.ScheduleCancel()); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	tt.Frame()
	if len(m.schedules().ForSession("s-claude")) != 0 {
		t.Fatal("scheduled entry should be removed after Cancel")
	}
}
