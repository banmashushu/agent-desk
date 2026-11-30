package view

import (
	"math"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/codex"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// humanDuration says how long d is, to the minute, rounding up so that a
// few seconds left still reads as a minute.
func humanDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	mins := int(math.Ceil(d.Minutes()))
	switch {
	case mins >= 24*60:
		return locales.DurationDaysHours(mins/(24*60), mins%(24*60)/60)
	case mins >= 60:
		return locales.DurationHoursMinutes(mins/60, mins%60)
	default:
		return locales.DurationMinutes(mins)
	}
}

// windowName names a usage window, with its label when it has one.
func windowName(w quota.Window) string {
	switch w.Kind {
	case quota.FiveHour:
		if w.Label != "" {
			return locales.QuotaFiveHour() + " · " + w.Label
		}
		return locales.QuotaFiveHour()
	case quota.Weekly:
		if w.Label != "" {
			return locales.QuotaWeekly() + " · " + w.Label
		}
		return locales.QuotaWeekly()
	default:
		if w.Label != "" {
			return w.Label
		}
		return locales.QuotaOther()
	}
}

// usageSummary says a window's use and when it resets, in one line.
func usageSummary(w quota.Window, now time.Time) string {
	s := windowName(w) + " " + usedText(w)
	if !w.ResetsAt.IsZero() {
		s += " · " + resetsText(w, now)
	}
	return s
}

func usedText(w quota.Window) string {
	return locales.QuotaUsed(int(math.Round(w.UsedPercent)))
}

func resetsText(w quota.Window, now time.Time) string {
	return locales.QuotaResetsIn(humanDuration(w.ResetsAt.Sub(now)))
}

// resultMessage says how a use of a reset credit ended, and how to show it.
func resultMessage(r quota.Result) (string, feedback.ToastType) {
	if r.Failed {
		return locales.ResultFailed(), feedback.ToastError
	}
	switch r.Outcome {
	case codex.OutcomeReset:
		return locales.ResultReset(), feedback.ToastSuccess
	case codex.OutcomeAlreadyRedeemed:
		return locales.ResultAlready(), feedback.ToastSuccess
	case codex.OutcomeNoCredit:
		return locales.ResultNoCredit(), feedback.ToastWarning
	default:
		return locales.ResultNothing(), feedback.ToastInfo
	}
}
