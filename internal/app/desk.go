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

// SessionSource runs agent sessions.
type SessionSource interface {
	Sessions() []agent.Snapshot
	Send(sessionID, text string) error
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

func (d *Desk) Send(sessionID, text string) error { return d.sessions.Send(sessionID, text) }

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
