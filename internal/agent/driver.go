package agent

import (
	"context"
	"errors"
)

// ErrClosed is returned by a session after it was closed or its agent went
// away.
var ErrClosed = errors.New("agent: session closed")

var (
	// ErrNoApproval is returned when answering an approval that no longer waits.
	ErrNoApproval = errors.New("agent: no such approval is waiting")
	// ErrUnknownSession is returned for a session ID nobody knows.
	ErrUnknownSession = errors.New("unknown session")
	// ErrEmptyMessage is returned when the text to send is blank.
	ErrEmptyMessage = errors.New("message is empty")
)

// Event is something a session's agent did. Drivers report events through
// StartOptions.OnEvent, in order, and never block on it.
type Event interface{ isEvent() }

// SessionStarted reports the provider's ID for the session, to resume it
// with, and the model it runs.
type SessionStarted struct {
	ProviderID string
	Model      string
}

// TurnStarted reports that the agent began working on a turn.
type TurnStarted struct{ TurnID string }

// TurnEnded reports that a turn finished, was interrupted or failed.
type TurnEnded struct {
	Status Status
	// Message explains a failure.
	Message string
}

// ItemStarted reports an item that is still being written.
type ItemStarted struct{ Item Item }

// ItemDelta adds text to a started item.
type ItemDelta struct {
	ID    string
	Delta string
}

// ItemCompleted reports a finished item, which replaces the started one of
// the same ID.
type ItemCompleted struct{ Item Item }

// ApprovalRequested reports an action waiting for the user.
type ApprovalRequested struct{ Approval Approval }

// ApprovalResolved reports that an approval no longer waits.
type ApprovalResolved struct{ ID string }

// Notice reports a problem the agent ran into.
type Notice struct {
	Message string
	// Retrying means the agent retries on its own.
	Retrying bool
}

// Disconnected reports that the agent's process or connection ended.
type Disconnected struct{ Err error }

// Dropped reports messages that never reached the agent: they waited behind
// a turn the user stopped.
type Dropped struct{ Count int }

func (SessionStarted) isEvent()    {}
func (TurnStarted) isEvent()       {}
func (TurnEnded) isEvent()         {}
func (ItemStarted) isEvent()       {}
func (ItemDelta) isEvent()         {}
func (ItemCompleted) isEvent()     {}
func (ApprovalRequested) isEvent() {}
func (ApprovalResolved) isEvent()  {}
func (Notice) isEvent()            {}
func (Disconnected) isEvent()      {}
func (Dropped) isEvent()           {}

// StartOptions configures a new or resumed session.
type StartOptions struct {
	// Cwd is the session's working directory.
	Cwd string
	// Model is the model to use; the agent's default when empty.
	Model string
	// OnEvent receives the session's events in order. It must not block.
	OnEvent func(Event)
}

// Session is one conversation with an agent.
type Session interface {
	// Send sends the user's text: it starts a turn, or joins the running
	// one when the agent supports that.
	Send(ctx context.Context, text string) error
	// Interrupt stops the running turn.
	Interrupt(ctx context.Context) error
	// Respond answers an approval request.
	Respond(approvalID string, d Decision) error
	// Close ends the session; waiting approvals are refused.
	Close() error
}

// Driver starts sessions of one agent.
type Driver interface {
	Start(ctx context.Context, opts StartOptions) (Session, error)
	// Resume continues the session the provider knows by providerID.
	Resume(ctx context.Context, providerID string, opts StartOptions) (Session, error)
}
