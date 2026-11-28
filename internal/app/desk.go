package app

import (
	"context"
	"log/slog"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

const (
	refreshTimeout = time.Minute
	redeemTimeout  = time.Minute
)

// SessionSource runs agent sessions; see session.Manager.
type SessionSource interface {
	Sessions() []agent.Snapshot
	Providers() []agent.Provider
	Models(p agent.Provider) []agent.Model
	SetModel(sessionID, model, effort string) error
	NewSession(p agent.Provider, cwd, model string) (string, error)
	Send(sessionID, text string) error
	Interrupt(sessionID string) error
	Respond(sessionID, approvalID string, d agent.Decision) error
	Subscribe(fn func()) (cancel func())
}

// QuotaSource tracks quota; see quota.Service.
type QuotaSource interface {
	Snapshots() []quota.Snapshot
	Refresh(ctx context.Context)
	Redeem(ctx context.Context, creditID string) error
	Subscribe(fn func()) (cancel func())
}

// Desk is the Core of the app: sessions from one source, quota from another.
type Desk struct {
	sessions SessionSource
	quotas   QuotaSource
}

// NewDesk returns a Desk. quotas may be nil when no agent's quota can be read.
func NewDesk(sessions SessionSource, quotas QuotaSource) *Desk {
	return &Desk{sessions: sessions, quotas: quotas}
}

func (d *Desk) Sessions() []agent.Snapshot { return d.sessions.Sessions() }

func (d *Desk) Providers() []agent.Provider { return d.sessions.Providers() }

func (d *Desk) Models(p agent.Provider) []agent.Model { return d.sessions.Models(p) }

func (d *Desk) SetModel(sessionID, model, effort string) error {
	return d.sessions.SetModel(sessionID, model, effort)
}

func (d *Desk) NewSession(p agent.Provider, cwd, model string) (string, error) {
	return d.sessions.NewSession(p, cwd, model)
}

func (d *Desk) Send(sessionID, text string) error { return d.sessions.Send(sessionID, text) }

func (d *Desk) Interrupt(sessionID string) error { return d.sessions.Interrupt(sessionID) }

func (d *Desk) Respond(sessionID, approvalID string, decision agent.Decision) error {
	return d.sessions.Respond(sessionID, approvalID, decision)
}

func (d *Desk) Quotas() []quota.Snapshot {
	if d.quotas == nil {
		return nil
	}
	return d.quotas.Snapshots()
}

func (d *Desk) RefreshQuotas() {
	if d.quotas == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		d.quotas.Refresh(ctx)
	}()
}

func (d *Desk) RedeemResetCard(creditID string) {
	if d.quotas == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), redeemTimeout)
		defer cancel()
		if err := d.quotas.Redeem(ctx, creditID); err != nil {
			slog.Warn("app: using a reset credit failed", "error", err)
		}
	}()
}

func (d *Desk) Subscribe(fn func()) (cancel func()) {
	cancels := []func(){d.sessions.Subscribe(fn)}
	if d.quotas != nil {
		cancels = append(cancels, d.quotas.Subscribe(fn))
	}
	return func() {
		for _, c := range cancels {
			c()
		}
	}
}
