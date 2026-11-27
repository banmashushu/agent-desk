// Package app is the boundary between the interface and the engine that
// runs agent sessions. The interface depends only on Core, so its tests run
// against a fake and the engine can change behind it.
package app

import (
	"errors"

	"agent-desk/internal/agent"
)

var (
	// ErrUnknownSession is returned for a session ID the core does not know.
	ErrUnknownSession = errors.New("unknown session")
	// ErrEmptyMessage is returned when the text to send is blank.
	ErrEmptyMessage = errors.New("message is empty")
)

// Core runs agent sessions for the interface.
//
// Its methods never block on an agent: Send records the user's message in
// the session right away and leaves the agent's I/O to other goroutines.
// Sessions returns snapshots the caller may keep; they do not change.
type Core interface {
	// Sessions returns every session, newest activity first.
	Sessions() []agent.Snapshot
	// Send sends the user's text to a session.
	Send(sessionID, text string) error
	// Subscribe calls fn after sessions change, on the goroutine that
	// changed them, and returns a function that stops the calls. fn must not
	// block; the interface coalesces the calls into frames.
	Subscribe(fn func()) (cancel func())
}
