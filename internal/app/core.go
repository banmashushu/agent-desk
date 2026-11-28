// Package app is the boundary between the interface and the engine that
// runs agent sessions. The interface depends only on Core, so its tests run
// against a fake and the engine can change behind it.
package app

import (
	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

var (
	// ErrUnknownSession is returned for a session ID the core does not know.
	ErrUnknownSession = agent.ErrUnknownSession
	// ErrEmptyMessage is returned when the text to send is blank.
	ErrEmptyMessage = agent.ErrEmptyMessage
)

// Core runs agent sessions and tracks quota for the interface.
//
// Its methods never block on an agent or the network: Send records the
// user's message right away, and the quota actions run in the background.
// What they return are snapshots the caller may keep; they do not change.
type Core interface {
	// Sessions returns every session, newest activity first.
	Sessions() []agent.Snapshot
	// Providers returns the agents new sessions can run, Codex first.
	Providers() []agent.Provider
	// Models returns an agent's models as far as they are known; reading
	// them goes on in the background, and Subscribe hears when they arrive.
	Models(p agent.Provider) []agent.Model
	// SetModel chooses a session's model and reasoning effort, "" for the
	// agent's defaults.
	SetModel(sessionID, model, effort string) error
	// NewSession creates an idle session of an agent working in cwd and
	// returns its ID. An empty model means the agent's default.
	NewSession(p agent.Provider, cwd, model string) (string, error)
	// Send sends the user's text to a session.
	Send(sessionID, text string) error
	// Interrupt stops a session's running turn.
	Interrupt(sessionID string) error
	// Respond answers one of a session's waiting approvals. Only the
	// user's own click may call it.
	Respond(sessionID, approvalID string, d agent.Decision) error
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
