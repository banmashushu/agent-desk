package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/schedule"
	"agent-desk/locales"
)

type scheduleKey string

// SetScheduleStore attaches the persistent scheduled-resumes store so UI cards
// and the background runner share the same durable queue.
func (m *Model) SetScheduleStore(st *schedule.Store) {
	m.scheduleStore = st
}

func (m *Model) schedules() *schedule.Store {
	if m.scheduleStore == nil {
		m.scheduleStore = schedule.NewMemoryStore()
	}
	return m.scheduleStore
}

// scheduledResumeStrip renders above the composer:
//  1. Any pending scheduled send or quota-reset auto-resume for session s, with
//     live countdown, Run now, Switch Engine (handoff), and Cancel actions.
//  2. When session s hit a quota limit and has no auto-resume scheduled yet,
//     a 1-click "Auto-resume at HH:MM" & "Switch Engine" banner.
func (m *Model) scheduledResumeStrip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if s.ID == "" || isDraftSession(s.ID) {
		return
	}
	now := m.now()
	entries := m.schedules().ForSession(s.ID)
	hasQuotaResume := false

	for _, e := range entries {
		if e.Kind == schedule.KindQuotaResume {
			hasQuotaResume = true
		}
		m.scheduledEntryCard(c.Key(scheduleKey("ent:"+e.ID)), tk, s, e, now)
	}

	if hasQuotaResume {
		return
	}
	if m.quotaPromptDismissed[s.ID] == len(s.Items) && len(s.Items) > 0 {
		return
	}
	resetAt, _, exhausted := schedule.DetectQuotaExhaustion(s, m.quotas, now)
	if !exhausted {
		return
	}
	if m.tryAutoFailoverAccount(s) {
		return
	}
	m.quotaExhaustedBanner(c.Key(scheduleKey("exhaust:"+s.ID)), tk, s, resetAt)
}

func (m *Model) tryAutoFailoverAccount(s agent.Snapshot) bool {
	if !m.routingSettings().AutoFailoverAccount {
		return false
	}
	prompt := locales.QuotaExhaustedResumePrompt()
	if doneCount, done := m.quotaAutoFailoverDone[s.ID]; done {
		if doneCount == len(s.Items) {
			return true
		}
		if len(s.Items) == doneCount+1 && len(s.Items) > 0 {
			last := s.Items[len(s.Items)-1]
			if last.Kind == agent.ItemUser && strings.TrimSpace(last.Text) == strings.TrimSpace(prompt) {
				return true
			}
		}
	}
	alt, ok := m.accounts().NextAlternative(s.Provider)
	if !ok {
		return false
	}
	if m.quotaAutoFailoverDone == nil {
		m.quotaAutoFailoverDone = map[string]int{}
	}
	m.quotaAutoFailoverDone[s.ID] = len(s.Items)
	if _, err := m.accounts().SetActive(s.Provider, alt.ID); err != nil {
		return false
	}
	m.core.RefreshQuotas()
	if !s.AtWork() {
		m.sendAutoFailoverResume(s.ID, prompt)
	}
	m.toast(feedback.ToastProps{
		Title: locales.AccountsAutoSwitchedToast(providerName(s.Provider), alt.Name),
		Type:  feedback.ToastSuccess,
	})
	return true
}

func (m *Model) sendAutoFailoverResume(sessionID, prompt string) {
	if m.post == nil {
		_ = m.core.Send(sessionID, prompt)
		m.Refresh()
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		_ = core.Send(sessionID, prompt)
		post(func() { m.Refresh() })
	})
}

func (m *Model) scheduledEntryCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, e schedule.Entry, now time.Time) {
	badge := locales.ScheduleBadgeSend()
	tagCol := display.TagProcessing
	if e.Kind == schedule.KindQuotaResume {
		badge = locales.ScheduleBadgeQuota()
		tagCol = display.TagWarning
	}
	rem := e.FireAt.Sub(now)
	if rem < 0 {
		rem = 0
	}
	timeStr := e.FireAt.Local().Format("15:04")
	countdown := locales.ScheduleCountdown(formatCountdown(rem), timeStr)

	ui.Column(c).Margin(0, 20, 6, 20).Padding(8, 12).Gap(5).Radius(tk.BorderRadius).
		Border(1, tk.PrimaryBorder).Background(tk.BgContainerSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Clock()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			display.Tag(c, badge, display.TagProps{Size: theme.Small, Color: tagCol}).Shrink(0)
			ui.Text(c, countdown).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
			if action.Button(c.Key(scheduleKey("now:"+e.ID)), locales.ScheduleRunNow(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.runScheduledNow(e)
			}
			if e.Kind == schedule.KindQuotaResume {
				if action.Button(c.Key(scheduleKey("sw:"+e.ID)), locales.QuotaExhaustedSwitchEngine(), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					_ = m.schedules().Delete(e.ID)
					m.openHandoffDialog(s)
				}
			}
			if action.Button(c.Key(scheduleKey("cancel:"+e.ID)), locales.ScheduleCancel(), action.ButtonProps{
				Size: theme.Small, Variant: action.Text,
			}).Shrink(0).Clicked() {
				_ = m.schedules().Delete(e.ID)
				m.toast(feedback.ToastProps{Title: locales.ScheduleCancelledToast(), Type: feedback.ToastInfo})
			}
		})
		if preview := firstLine(e.Prompt); preview != "" {
			ui.Text(c, preview).FontSize(12).TextColor(tk.TextDescription).SingleLine()
		}
	})
}

func (m *Model) quotaExhaustedBanner(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, resetAt time.Time) {
	timeStr := resetAt.Local().Format("15:04")
	ui.Row(c).Margin(0, 20, 6, 20).Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.WarningBorder).Background(tk.WarningBg).Children(func() {
		ui.Icon(c, lucide.TimerReset()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
		ui.Text(c, locales.QuotaExhaustedTitle(providerName(s.Provider))).Grow(1).MinWidth(0).
			FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
		if action.Button(c.Key(scheduleKey("auto-resume:"+s.ID)), locales.QuotaExhaustedAutoResume(timeStr), action.ButtonProps{
			Size: theme.Small, Variant: action.Primary,
		}).Shrink(0).Clicked() {
			m.schedulePrompt(s, schedule.KindQuotaResume, locales.QuotaExhaustedResumePrompt(), resetAt, "quota reset")
		}
		if alt, ok := m.accounts().NextAlternative(s.Provider); ok {
			if action.Button(c.Key(scheduleKey("switch-acct:"+s.ID)), locales.AccountsSwitchFallback(alt.Name), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				if _, err := m.accounts().SetActive(s.Provider, alt.ID); err == nil {
					m.toast(feedback.ToastProps{Title: locales.AccountsSwitchedToast(providerName(s.Provider), alt.Name), Type: feedback.ToastSuccess})
					m.core.RefreshQuotas()
				}
			}
		}
		if action.Button(c.Key(scheduleKey("switch:"+s.ID)), locales.QuotaExhaustedSwitchEngine(), action.ButtonProps{
			Size: theme.Small,
		}).Shrink(0).Clicked() {
			m.openHandoffDialog(s)
		}
		if action.ActionIcon(c.Key(scheduleKey("dismiss:"+s.ID)), lucide.X(), small(locales.ScheduleCancel())).Clicked() {
			if m.quotaPromptDismissed == nil {
				m.quotaPromptDismissed = map[string]int{}
			}
			m.quotaPromptDismissed[s.ID] = len(s.Items)
		}
	})
}

// composerScheduleButton renders a compact clock icon beside the composer Send
// button so users can delay-send their current draft (15m / 30m / 1h / quota reset).
func (m *Model) composerScheduleButton(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	id := s.ID
	if isDraftSession(id) {
		return
	}
	draft := strings.TrimSpace(*m.draft(id))
	if draft == "" {
		return
	}
	if m.scheduleMenuOpen == nil {
		m.scheduleMenuOpen = map[string]bool{}
	}
	open := m.scheduleMenuOpen[id]
	trigger := ui.ButtonBase(c.Key(scheduleKey("btn:"+id))).Label(locales.ScheduleSendTooltip()).
		Size(28, 28).Radius(14).Center().Shrink(0).Cursor(ui.CursorPointer)
	if trigger.Hovered() || open {
		trigger.Background(tk.FillQuaternary).TextColor(tk.Primary)
	} else {
		trigger.TextColor(tk.TextSecondary)
	}
	trigger.Children(func() {
		ui.Icon(c, lucide.Clock()).FontSize(14)
	})
	overlay.Tooltip(c, trigger, locales.ScheduleSendTooltip(), overlay.TooltipProps{})
	overlay.Popover(c.Key(scheduleKey("pop:"+id)), trigger, &open, overlay.PopoverProps{Placement: overlay.Top}, func() {
		now := m.now()
		ui.Column(c).Width(220).Gap(3).Children(func() {
			ui.Text(c, locales.ScheduleSendTitle()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription).Padding(2, 8)
			presets := []struct {
				key   string
				label string
				at    time.Time
				kind  schedule.Kind
			}{
				{"15m", locales.ScheduleIn15m(), now.Add(15 * time.Minute), schedule.KindScheduled},
				{"30m", locales.ScheduleIn30m(), now.Add(30 * time.Minute), schedule.KindScheduled},
				{"1h", locales.ScheduleIn1h(), now.Add(time.Hour), schedule.KindScheduled},
			}
			if resetAt, ok := schedule.ProviderResetTime(s.Provider, m.quotas, now); ok {
				fire := resetAt.Add(15 * time.Second)
				presets = append(presets, struct {
					key   string
					label string
					at    time.Time
					kind  schedule.Kind
				}{"reset", locales.ScheduleAtQuotaReset(fire.Local().Format("15:04")), fire, schedule.KindQuotaResume})
			}
			for _, pr := range presets {
				if plusMenuItem(c.Key(scheduleKey("pr:"+pr.key)), tk, lucide.Clock(), pr.label) {
					open = false
					m.schedulePrompt(s, pr.kind, draft, pr.at, "")
					m.queueDraftReplace(id, "")
				}
			}
		})
	})
	m.scheduleMenuOpen[id] = open
}

func (m *Model) schedulePrompt(s agent.Snapshot, kind schedule.Kind, prompt string, fireAt time.Time, reason string) {
	if strings.TrimSpace(prompt) == "" {
		return
	}
	entry := schedule.Entry{
		SessionID: s.ID,
		Provider:  s.Provider,
		Kind:      kind,
		Prompt:    prompt,
		FireAt:    fireAt,
		Reason:    reason,
		CreatedAt: m.now(),
	}
	_ = m.schedules().Upsert(entry)
	m.toast(feedback.ToastProps{
		Title: locales.ScheduleScheduledToast(fireAt.Local().Format("15:04")),
		Type:  feedback.ToastSuccess,
	})
}

func (m *Model) runScheduledNow(e schedule.Entry) {
	_ = m.schedules().Delete(e.ID)
	if m.post == nil {
		_ = m.core.Send(e.SessionID, e.Prompt)
		m.Refresh()
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		_ = core.Send(e.SessionID, e.Prompt)
		post(func() { m.Refresh() })
	})
}

func formatCountdown(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	s := int((d % time.Minute) / time.Second)
	switch {
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm %ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}
