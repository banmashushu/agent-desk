package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

const (
	// quotaModalWidth is the quota popup's width; quotaScrollGutter keeps
	// its content clear of the scrollbar.
	quotaModalWidth   = 420
	quotaScrollGutter = 14
)

// quotaSummary is the panel's one line of quota: each agent's most used
// window, red once one is nearly used up, as the side panel's room goes to
// the changes. A click shows it all, reset cards too.
func (m *Model) quotaSummary(c *ui.Context, tk *theme.Tokens) {
	row := ui.ButtonBase(c).Label(locales.QuotaShow()).Row().Gap(8).Padding(8, 12).AlignItems(ui.Center).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		ui.Icon(c, lucide.Gauge()).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, locales.PanelQuota()).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Gap(10).Wrap().Children(func() {
			highs := highestUse(m.quotas)
			if len(highs) == 0 {
				ui.Text(c, locales.PanelQuotaPending()).FontSize(12).TextColor(tk.TextDescription).SingleLine()
			}
			for _, h := range highs {
				color := tk.TextSecondary
				if h.used >= 90 {
					color = tk.ErrorText
				}
				ui.Text(c, locales.QuotaHighest(providerName(h.provider), strconv.Itoa(int(h.used)))).FontSize(12).TextColor(color).SingleLine()
			}
		})
		ui.Icon(c, lucide.ChevronRight()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
	})
	if row.Clicked() {
		m.quotaOpen = true
	}
}

// quotaModal shows the quota in full while quotaOpen is set. It is built
// closed too: the dialog plays its way out in the frames after it closes.
func (m *Model) quotaModal(c *ui.Context, tk *theme.Tokens) {
	feedback.Modal(c, &m.quotaOpen, feedback.ModalProps{
		Title:    locales.PanelQuota(),
		Width:    quotaModalWidth,
		NoFooter: true,
	}, func() {
		// Room on the right for the scrollbar, which shows over what is
		// under it: the percentages end there.
		ui.Scroll(c).MaxHeight(560).Padding(0, quotaScrollGutter, 0, 0).Children(func() { m.quotaBody(c, tk) })
	})
}

// providerUse is an agent's most used quota window.
type providerUse struct {
	provider agent.Provider
	used     float64
}

// highestUse is each agent's most used window, for the agents whose
// quota was read.
func highestUse(snaps []quota.Snapshot) []providerUse {
	var out []providerUse
	for _, s := range snaps {
		wins := s.PrimaryWindows()
		if !s.Available || len(wins) == 0 {
			continue
		}
		top := 0.0
		for _, w := range wins {
			top = max(top, w.UsedPercent)
		}
		out = append(out, providerUse{s.Provider, top})
	}
	return out
}
