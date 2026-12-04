package view

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/router"
	"agent-desk/locales"
)

type handoffKey string

type handoffDialogState struct {
	open           bool
	sourceID       string
	target         agent.Provider
	includeHistory bool
	includeDiff    bool
	includeSteps   bool
	note           string
	problem        string
}

func (m *Model) routingSettings() config.RoutingSettings {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		return m.settings.hooks.Store.Get().Routing.Normalized()
	}
	return config.DefaultRoutingSettings()
}

// providerHeadroom returns the tightest remaining quota percentage (0..100)
// among the live quota windows for p.
func (m *Model) providerHeadroom(p agent.Provider) (int, bool) {
	return router.Headroom(p, m.quotas)
}

// bestQuotaProvider returns the healthiest provider from list using the shared
// backend router (remaining headroom + fallback priority order).
func (m *Model) bestQuotaProvider(list []agent.Provider) (agent.Provider, bool) {
	dec, err := router.Select(router.Request{
		Preferred:     router.AutoProvider,
		AllowFallback: true,
		Available:     list,
		Quotas:        m.quotas,
		Settings:      m.routingSettings(),
	})
	if err != nil {
		return "", false
	}
	return dec.Provider, dec.HasQuota || dec.Provider != ""
}

// previewAutoRoute returns the current live decision for @auto across all
// registered providers.
func (m *Model) previewAutoRoute() (router.Decision, bool) {
	dec, err := router.Select(router.Request{
		Preferred:     router.AutoProvider,
		AllowFallback: true,
		Available:     m.core.Providers(),
		Quotas:        m.quotas,
		Settings:      m.routingSettings(),
	})
	if err != nil {
		return router.Decision{}, false
	}
	return dec, true
}

func (m *Model) handoffCandidates(exclude agent.Provider) []agent.Provider {
	var out []agent.Provider
	for _, p := range m.core.Providers() {
		if p != exclude {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) openHandoffDialog(s agent.Snapshot) {
	candidates := m.handoffCandidates(s.Provider)
	var target agent.Provider
	if best, ok := m.bestQuotaProvider(candidates); ok {
		target = best
	} else if len(candidates) > 0 {
		target = candidates[0]
	}
	m.handoff = handoffDialogState{
		open:           true,
		sourceID:       s.ID,
		target:         target,
		includeHistory: true,
		includeDiff:    true,
		includeSteps:   len(s.Steps) > 0,
	}
}

func (m *Model) quotaHintTag(c *ui.Context, p agent.Provider, best agent.Provider, hasBest bool) {
	rem, ok := m.providerHeadroom(p)
	if !ok {
		return
	}
	if rem <= 15 {
		display.Tag(c, locales.HandoffQuotaTight(strconv.Itoa(rem)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
	} else {
		var color display.TagColor
		if hasBest && p == best {
			color = display.TagSuccess
		}
		display.Tag(c, locales.HandoffQuotaLeft(strconv.Itoa(rem)), display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
	}
	if hasBest && p == best && rem > 15 {
		display.Tag(c, locales.HandoffRecommended(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
	}
}

func (m *Model) handoffModal(c *ui.Context, tk *theme.Tokens) {
	src, ok := m.session(m.handoff.sourceID)
	if !ok {
		closedDialog(c, &m.handoff.open)
		return
	}
	candidates := m.handoffCandidates(src.Provider)
	best, hasBest := m.bestQuotaProvider(candidates)

	feedback.Modal(c, &m.handoff.open, feedback.ModalProps{
		Title:    locales.HandoffTitle(),
		Width:    520,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			ui.Text(c, locales.HandoffDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			if len(candidates) == 0 {
				ui.Text(c, locales.HandoffNoOther()).TextColor(tk.WarningText)
				return
			}
			formLabel(c, tk, locales.HandoffTarget())
			ui.Column(c).Gap(6).Children(func() {
				for _, p := range candidates {
					selected := p == m.handoff.target
					card := ui.ButtonBase(c.Key(handoffKey(p))).Label(providerName(p)).
						Row().Padding(10, 12).Gap(8).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
					if selected {
						card.Background(tk.FillSecondary).Border(1, tk.Primary)
					} else {
						card.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
						if card.Hovered() {
							card.Background(tk.FillTertiary)
						}
					}
					card.Children(func() {
						providerAvatar(c, tk, p, agent.StatusIdle, 22)
						ui.Text(c, providerName(p)).Grow(1).FontWeight(500).TextColor(tk.Text)
						m.quotaHintTag(c, p, best, hasBest)
					})
					if card.Clicked() {
						m.handoff.target = p
					}
				}
			})

			ui.Column(c).Gap(6).Children(func() {
				choice.Checkbox(c, &m.handoff.includeHistory, locales.HandoffIncludeHistory(), choice.CheckboxProps{})
				choice.Checkbox(c, &m.handoff.includeDiff, locales.HandoffIncludeDiff(), choice.CheckboxProps{})
				if len(src.Steps) > 0 {
					choice.Checkbox(c, &m.handoff.includeSteps, locales.HandoffIncludeSteps(), choice.CheckboxProps{})
				}
			})

			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.HandoffNote())
				field.TextArea(c, &m.handoff.note, field.TextAreaProps{
					Placeholder: locales.HandoffNotePlaceholder(),
					MinRows:     2,
					MaxRows:     5,
				}).Label(locales.HandoffNote())
			})

			if m.handoff.problem != "" {
				ui.Text(c, m.handoff.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}

			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Clicked() {
					m.handoff = handoffDialogState{}
				}
				if action.Button(c, locales.HandoffConfirm(), action.ButtonProps{Variant: action.Primary}).Disabled(!m.handoff.target.Valid()).Clicked() {
					m.executeHandoff(src)
				}
			})
		})
	})
}

func (m *Model) executeHandoff(src agent.Snapshot) {
	target := m.handoff.target
	if !target.Valid() {
		return
	}
	var envVars []string
	if env, ok := m.environmentFor(projectOf(src)); ok {
		envVars = env.EnvList()
	}
	perm, ok := agent.SupportedWithin(target, agent.Freedom(src.Provider, src.Permission))
	planMode := isPlanModeActive(src)
	if !ok || (planMode && !agent.Supports(target, agent.PermissionPlan)) {
		m.handoff.problem = locales.PermissionUnsupported()
		return
	}
	id, err := m.core.NewSession(app.NewSessionRequest{
		Provider:   target,
		Cwd:        src.Cwd,
		Permission: perm,
		PlanMode:   planMode || perm == agent.PermissionPlan,
		Env:        envVars,
	})
	if err != nil {
		slog.Warn("creating handoff session failed", "error", err)
		m.handoff.problem = locales.HandoffFailed()
		return
	}
	_ = m.core.Rename(id, sessionTitle(src)+" → "+providerName(target))
	prompt := m.buildHandoffPrompt(src)
	if err := m.core.Send(id, prompt); err != nil {
		slog.Warn("sending handoff prompt failed", "error", err)
		*m.draft(id) = prompt
	}
	m.handoff = handoffDialogState{}
	m.Refresh()
	m.Select(id)
	m.showSession()
	m.toast(feedback.ToastProps{Title: locales.HandoffDone(providerName(target)), Type: feedback.ToastSuccess})
}

func (m *Model) buildHandoffPrompt(src agent.Snapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are taking over an in-progress task previously worked on by %s in `%s`.\n", providerName(src.Provider), src.Cwd)
	if title := strings.TrimSpace(src.Title); title != "" {
		fmt.Fprintf(&b, "Task: %s\n", title)
	}
	if note := strings.TrimSpace(m.handoff.note); note != "" {
		fmt.Fprintf(&b, "\n### User Instructions\n%s\n", note)
	}
	if m.handoff.includeSteps && len(src.Steps) > 0 {
		b.WriteString("\n### Current Task Steps\n")
		for _, st := range src.Steps {
			mark := "[ ]"
			switch st.Status {
			case agent.StepDone:
				mark = "[x]"
			case agent.StepInProgress:
				mark = "[~]"
			case agent.StepFailed:
				mark = "[!]"
			}
			fmt.Fprintf(&b, "- %s %s\n", mark, st.Title)
		}
	}
	if m.handoff.includeDiff {
		res := m.core.Changes(src)
		if res.State == changes.Ready && len(res.Changes.Files) > 0 {
			b.WriteString("\n### Current Workspace Changes\n")
			for _, f := range res.Changes.Files {
				fmt.Fprintf(&b, "- `%s` (%s, +%d/-%d)\n", f.Path, f.Status, f.Added, f.Deleted)
			}
		}
	}
	if m.handoff.includeHistory && len(src.Items) > 0 {
		b.WriteString("\n### Recent Conversation Context\n")
		var excerpt []agent.Item
		for i := len(src.Items) - 1; i >= 0 && len(excerpt) < 6; i-- {
			it := src.Items[i]
			if (it.Kind == agent.ItemUser || it.Kind == agent.ItemAgent) && strings.TrimSpace(it.Text) != "" {
				excerpt = append(excerpt, it)
			}
		}
		for i := len(excerpt) - 1; i >= 0; i-- {
			it := excerpt[i]
			role := "User"
			if it.Kind == agent.ItemAgent {
				role = providerName(src.Provider)
			}
			text := strings.TrimSpace(it.Text)
			if r := []rune(text); len(r) > 600 {
				text = string(r[:600]) + "…"
			}
			fmt.Fprintf(&b, "**%s**: %s\n\n", role, text)
		}
	}
	b.WriteString("Please inspect the current files and continue from here.")
	return b.String()
}
