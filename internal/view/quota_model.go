package view

import (
	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

// confirmation is the reset credit waiting for the user's yes.
type confirmation struct {
	open     bool
	creditID string
	// retry means the last use of this credit lost its answer.
	retry bool
}

// refreshQuotas reads the quota from the core and notes a new result of
// using a reset credit, to show it once. A result that was already there
// when the window opened is not shown.
func (m *Model) refreshQuotas() {
	m.quotas = m.core.Quotas()
	for _, s := range m.quotas {
		if s.Provider != agent.Codex || s.Result == nil || s.Result.Seq <= m.lastResultSeq {
			continue
		}
		if m.quotasRead {
			r := *s.Result
			m.resultToast = &r
		}
		m.lastResultSeq = s.Result.Seq
	}
	m.quotasRead = true
}

// codexQuota returns Codex's quota, if the core reports it.
func (m *Model) codexQuota() (quota.Snapshot, bool) {
	for _, s := range m.quotas {
		if s.Provider == agent.Codex {
			return s, true
		}
	}
	return quota.Snapshot{}, false
}

// askToRedeem opens the confirmation for a card. Nothing is used until the
// user confirms.
func (m *Model) askToRedeem(card quota.Card) {
	m.confirm = confirmation{open: true, creditID: card.ID, retry: card.State == quota.CardUnknown}
}

// confirmedCard returns the card being confirmed, if it is still listed.
func (m *Model) confirmedCard() (quota.Card, bool) {
	s, ok := m.codexQuota()
	if !ok {
		return quota.Card{}, false
	}
	for _, c := range s.Cards {
		if c.ID == m.confirm.creditID {
			return c, true
		}
	}
	return quota.Card{}, false
}

// redeemConfirmed uses the confirmed card and closes the confirmation. The
// card is checked again first: it may have changed while the dialog was up.
func (m *Model) redeemConfirmed() {
	if card, ok := m.confirmedCard(); ok && cardUsable(card) {
		m.core.RedeemResetCard(card.ID)
	}
	m.confirm = confirmation{}
}

// cardUsable reports whether the user may use a card: a fresh one, or one
// whose last answer was lost, retried with its recorded key.
func cardUsable(card quota.Card) bool {
	return card.State == quota.CardAvailable || card.State == quota.CardUnknown
}
