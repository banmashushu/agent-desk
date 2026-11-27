package quota

import (
	"context"
	"fmt"
	"slices"

	"agent-desk/internal/codex"
)

// Redeem uses a Codex reset credit. It cannot be undone: the interface asks
// the user first. Only a credit listed as usable can be used, and only one
// at a time. The idempotency key is on disk before the request goes out, so
// if the answer is lost the card shows as unknown and the user's retry
// reuses the key; nothing is ever retried automatically.
func (s *Service) Redeem(ctx context.Context, creditID string) error {
	if s.opts.Codex == nil {
		return ErrNoCodex
	}
	if s.opts.Ledger == nil {
		return ErrNoLedger
	}
	if err := s.startRedeem(creditID); err != nil {
		return err
	}
	r, err := s.opts.Ledger.Begin(creditID, s.opts.NewKey)
	if err != nil {
		s.finishRedeem(creditID, "", err)
		return fmt.Errorf("quota: record reset: %w", err)
	}
	outcome, err := s.opts.Codex.ConsumeResetCredit(ctx, creditID, r.Key)
	if err != nil {
		s.finishRedeem(creditID, "", err)
		return err
	}
	if err := s.opts.Ledger.Finish(creditID, string(outcome)); err != nil {
		s.opts.Logger.Warn("quota: recording the reset outcome failed", "outcome", outcome, "error", err)
	}
	s.finishRedeem(creditID, outcome, nil)
	s.refreshCodex(ctx)
	s.changes.Notify()
	return nil
}

// startRedeem claims the one use slot for a card that is listed as usable.
func (s *Service) startRedeem(creditID string) error {
	s.mu.Lock()
	if s.redeeming != "" {
		s.mu.Unlock()
		return ErrRedeemInProgress
	}
	i := slices.IndexFunc(s.codex.Cards, func(c Card) bool { return c.ID == creditID })
	if creditID == "" || i < 0 || !s.codex.Cards[i].State.usable() {
		s.mu.Unlock()
		return ErrCardNotUsable
	}
	s.redeeming = creditID
	s.codex.Cards = codexCards(s.credits, s.cardState)
	s.mu.Unlock()
	s.changes.Notify()
	return nil
}

// finishRedeem releases the use slot and records the result. A credit used
// up leaves the list at once, before any read of the server confirms it.
func (s *Service) finishRedeem(creditID string, outcome codex.Outcome, err error) {
	s.mu.Lock()
	s.redeeming = ""
	if err == nil && usedUp(outcome) {
		s.used[creditID] = true
	}
	s.gen++
	s.seq++
	s.codex.Result = &Result{Seq: s.seq, CreditID: creditID, Outcome: outcome, Failed: err != nil}
	s.codex.Cards = codexCards(s.credits, s.cardState)
	s.mu.Unlock()
	s.changes.Notify()
}
