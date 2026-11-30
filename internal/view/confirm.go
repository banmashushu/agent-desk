package view

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// confirmDialog asks before a reset credit is used, saying what it does and
// where the quota stands now. Only its OK button uses the card.
func (m *Model) confirmDialog(c *ui.Context, tk *theme.Tokens) {
	var card quota.Card
	if m.confirm.open {
		var ok bool
		card, ok = m.confirmedCard()
		if !ok || !cardUsable(card) {
			// The card was used, or the server took it away, while the dialog was up.
			m.confirm = confirmation{}
		}
	}
	card = linger(m, "confirm", card, m.confirm.open)
	retry := linger(m, "confirmRetry", m.confirm.retry, m.confirm.open)
	ok := feedback.Modal(c, &m.confirm.open, feedback.ModalProps{
		Title:      locales.ConfirmTitle(),
		OkText:     locales.ConfirmOk(),
		CancelText: locales.ConfirmCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Text(c, card.Title).FontWeight(600).TextColor(tk.Text)
			ui.Text(c, m.expiryText(card)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			if usage := m.codexUsageLine(); usage != "" {
				ui.Text(c, locales.ConfirmCurrent(usage)).TextColor(tk.TextSecondary)
			}
			body := locales.ConfirmBody()
			if retry {
				body = locales.ConfirmRetryBody()
			}
			ui.Text(c, body).TextColor(tk.Text)
		})
	})
	if ok {
		m.redeemConfirmed()
	}
}

// codexUsageLine sums up Codex's windows for the confirmation.
func (m *Model) codexUsageLine() string {
	s, ok := m.codexQuota()
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(s.Windows))
	for _, w := range s.Windows {
		parts = append(parts, usageSummary(w, m.now()))
	}
	return strings.Join(parts, "；")
}

// showResultToast shows the outcome of the latest use of a reset credit.
func (m *Model) showResultToast(c *ui.Context) {
	if m.resultToast == nil {
		return
	}
	msg, kind := resultMessage(*m.resultToast)
	feedback.ShowToast(c, feedback.ToastProps{Title: msg, Type: kind})
	m.resultToast = nil
}
