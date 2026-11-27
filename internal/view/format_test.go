package view

import (
	"testing"
	"time"

	"agent-desk/internal/codex"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestHumanDuration(t *testing.T) {
	cases := map[time.Duration]string{
		54*time.Hour + 10*time.Minute: locales.DurationDaysHours(2, 6),
		3*time.Hour + 25*time.Minute:  locales.DurationHoursMinutes(3, 25),
		45 * time.Minute:              locales.DurationMinutes(45),
		20 * time.Second:              locales.DurationMinutes(1),
		-time.Hour:                    locales.DurationMinutes(0),
	}
	for d, want := range cases {
		if got := humanDuration(d); got != want {
			t.Errorf("humanDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestWindowName(t *testing.T) {
	cases := []struct {
		w    quota.Window
		want string
	}{
		{quota.Window{Kind: quota.FiveHour}, locales.QuotaFiveHour()},
		{quota.Window{Kind: quota.Weekly}, locales.QuotaWeekly()},
		{quota.Window{Kind: quota.OtherWindow}, locales.QuotaOther()},
		{quota.Window{Kind: quota.Weekly, Label: "Fable only"}, locales.QuotaWeekly() + " · Fable only"},
	}
	for _, tc := range cases {
		if got := windowName(tc.w); got != tc.want {
			t.Errorf("windowName(%+v) = %q, want %q", tc.w, got, tc.want)
		}
	}
}

func TestResultMessage(t *testing.T) {
	cases := []struct {
		r    quota.Result
		want string
	}{
		{quota.Result{Outcome: codex.OutcomeReset}, locales.ResultReset()},
		{quota.Result{Outcome: codex.OutcomeNothingToReset}, locales.ResultNothing()},
		{quota.Result{Outcome: codex.OutcomeNoCredit}, locales.ResultNoCredit()},
		{quota.Result{Outcome: codex.OutcomeAlreadyRedeemed}, locales.ResultAlready()},
		{quota.Result{Failed: true}, locales.ResultFailed()},
	}
	for _, tc := range cases {
		if got, _ := resultMessage(tc.r); got != tc.want {
			t.Errorf("resultMessage(%+v) = %q, want %q", tc.r, got, tc.want)
		}
	}
}

func TestUsageSummary(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	w := quota.Window{Kind: quota.Weekly, UsedPercent: 55.4, ResetsAt: now.Add(54 * time.Hour)}
	want := locales.QuotaWeekly() + " " + locales.QuotaUsed(55) + " · " + locales.QuotaResetsIn(locales.DurationDaysHours(2, 6))
	if got := usageSummary(w, now); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	noReset := quota.Window{Kind: quota.FiveHour, UsedPercent: 10}
	if got := usageSummary(noReset, now); got != locales.QuotaFiveHour()+" "+locales.QuotaUsed(10) {
		t.Fatalf("got %q", got)
	}
}
