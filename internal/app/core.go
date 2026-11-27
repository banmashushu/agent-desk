// Package app is the boundary between the interface and the engine that
// runs agent sessions. The interface depends only on Core, so its tests run
// against a fake and the engine can change behind it.
package app

import (
	"errors"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

var (
	// ErrUnknownSession is returned for a session ID the core does not know.
	ErrUnknownSession = errors.New("unknown session")
	// ErrEmptyMessage is returned when the text to send is blank.
	ErrEmptyMessage = errors.New("message is empty")
)

// Core runs agent sessions and tracks quota for the interface.
//
// Its methods never block on an agent or the network: Send records the
// user's message right away, and the quota actions run in the background.
// What they return are snapshots the caller may keep; they do not change.
type Core interface {
	// Sessions returns every session, newest activity first.
	Sessions() []agent.Snapshot
	// Send sends the user's text to a session.
	Send(sessionID, text string) error
	// Quotas returns each agent's quota, Codex first.
	Quotas() []quota.Snapshot
	// RefreshQuotas reads the quota again.
	RefreshQuotas()
	// RedeemResetCard uses a Codex reset credit; the outcome shows in
	// Quotas. The interface asks the user before calling it.
	RedeemResetCard(creditID string)
	// Subscribe calls fn after sessions or quota change, on the goroutine
	// that changed them, and returns a function that stops the calls. fn
	// must not block; the interface coalesces the calls into frames.
	Subscribe(fn func()) (cancel func())
}
