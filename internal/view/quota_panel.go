package view

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// quotaBody is the quota in full: each agent's windows, and Codex's reset
// cards, as the quota popup shows it.
func (m *Model) quotaBody(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Gap(12).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if action.ActionIcon(c, lucide.RefreshCw(), small(locales.QuotaRefresh())).Clicked() {
				m.core.RefreshQuotas()
			}
		})
		if len(m.quotas) == 0 {
			ui.Text(c, locales.PanelQuotaPending()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			return
		}
		for _, s := range m.quotas {
			ui.Column(c.Key(s.Provider)).Gap(8).Children(func() { m.providerQuota(c, tk, s) })
		}
	})
}

func (m *Model) providerQuota(c *ui.Context, tk *theme.Tokens, s quota.Snapshot) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, providerName(s.Provider)).FontWeight(600).TextColor(tk.Text).Shrink(0)
		if s.Plan != "" {
			display.Tag(c, locales.QuotaPlan(s.Plan), display.TagProps{Size: theme.Small, Variant: display.TagBorderless}).MinWidth(0)
		}
	})
	note := func(text string) { ui.Text(c, text).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription) }
	switch {
	case !s.Configured && s.Provider == agent.Claude:
		note(locales.QuotaClaudeHint())
		return
	case !s.Configured:
		note(locales.QuotaNotConfigured())
		return
	case !s.Available && s.Failed:
		note(locales.QuotaFailed())
		return
	case !s.Available:
		note(locales.QuotaLoading())
		return
	}
	if s.Failed {
		note(locales.QuotaFailed())
	}
	primary := s.PrimaryWindows()
	for i, w := range primary {
		m.windowRow(c.Key(i), tk, w)
	}
	if s.Provider == agent.Antigravity && len(primary) < len(s.Windows) {
		ui.Column(c).Gap(6).Padding(4, 0, 0, 0).Opacity(0.65).Children(func() {
			for i, w := range s.Windows {
				if strings.Contains(strings.ToLower(w.Label), "gemini") {
					continue
				}
				m.windowRow(c.Key(100+i), tk, w)
			}
		})
	}
	if s.Provider == agent.Codex {
		m.cardList(c, tk, s.Cards)
	}
}

func (m *Model) windowRow(c *ui.Context, tk *theme.Tokens, w quota.Window) {
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, windowName(w)).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine()
			ui.Text(c, usedText(w)).FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine().Shrink(0)
		})
		feedback.Progress(c, float32(w.UsedPercent), feedback.ProgressProps{
			Size:   theme.Small,
			Status: usageStatus(w.UsedPercent),
		})
		if !w.ResetsAt.IsZero() && w.ResetsAt.After(m.now()) {
			ui.Text(c, resetsText(w, m.now())).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		}
	})
}

func usageStatus(used float64) feedback.ProgressStatus {
	if used >= 90 {
		return feedback.ProgressException
	}
	return feedback.ProgressNormal
}

func (m *Model) cardList(c *ui.Context, tk *theme.Tokens, cards []quota.Card) {
	ui.Text(c, locales.QuotaCards()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
	if len(cards) == 0 {
		ui.Text(c, locales.QuotaNoCards()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		return
	}
	for _, card := range cards {
		m.cardRow(c.Key(itemKey(card.ID)), tk, card)
	}
}

func (m *Model) cardRow(c *ui.Context, tk *theme.Tokens, card quota.Card) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(6, 8).Radius(tk.BorderRadius).
		Background(tk.FillQuaternary).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, card.Title).FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			ui.Text(c, m.expiryText(card)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
			if card.State == quota.CardUnknown {
				ui.Row(c).Children(func() {
					display.Tag(c, locales.QuotaCardUnknown(), display.TagProps{Size: theme.Small, Color: display.TagWarning})
				})
			}
		})
		switch card.State {
		case quota.CardRedeeming:
			ui.Button(c, locales.QuotaCardUsing()).Disabled(true)
		case quota.CardUnavailable:
			ui.Button(c, locales.QuotaCardUnavailable()).Disabled(true)
		case quota.CardUnknown:
			if ui.Button(c, locales.QuotaCardRetry()).Clicked() {
				m.askToRedeem(card)
			}
		default:
			if ui.Button(c, locales.QuotaCardUse()).Clicked() {
				m.askToRedeem(card)
			}
		}
	})
}

func (m *Model) expiryText(card quota.Card) string {
	if card.ExpiresAt.IsZero() {
		return locales.QuotaCardNoExpiry()
	}
	return locales.QuotaCardExpiresIn(humanDuration(card.ExpiresAt.Sub(m.now())))
}
