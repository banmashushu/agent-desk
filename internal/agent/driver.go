package agent

import (
	"context"
	"errors"
	"time"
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
	ProviderID  string
	Model       string
	ServiceTier string
}

// PermissionChanged reports the permission the agent says it works with,
// as when it left plan mode with the user's yes. Allowed is false for a
// mode agent-desk never lets an agent use, which it is switched out of.
type PermissionChanged struct {
	Permission Permission
	Allowed    bool
}

// UsageReported reports tokens the agent used: a turn's, to add up, or
// with Total set, the session's whole so far.
type UsageReported struct {
	Usage Usage
	Total bool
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

// Notice reports a problem or warning the agent ran into.
type Notice struct {
	Message string
	// Retrying means the agent retries on its own.
	Retrying bool
	// Warning means a non-fatal advisory warning rather than an agent error.
	Warning bool
}

// Disconnected reports that the agent's process or connection ended.
type Disconnected struct{ Err error }

// Dropped reports messages that never reached the agent: they waited behind
// a turn the user stopped.
type Dropped struct{ Count int }

// MCPStatusUpdated reports MCP server status for the session. When Replace is
// true, Servers replaces the full list; otherwise each entry updates by Name.
type MCPStatusUpdated struct {
	Servers []MCPStatus
	Replace bool
}

// PlanUpdated reports the agent's latest live task checklist/plan.
type PlanUpdated struct {
	Steps []Step
}

// PromptSuggestion carries a predicted next user follow-up prompt (ghost text)
// emitted by the agent after a turn finishes.
type PromptSuggestion struct {
	Text string
}

func (SessionStarted) isEvent()    {}
func (PermissionChanged) isEvent() {}
func (UsageReported) isEvent()     {}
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
func (MCPStatusUpdated) isEvent()  {}
func (PlanUpdated) isEvent()       {}
func (PromptSuggestion) isEvent()  {}
func (BackgroundTasks) isEvent()   {}

// StartOptions configures a new or resumed session.
type StartOptions struct {
	// Cwd is the session's working directory.
	Cwd string
	// Model is the model to use; the agent's default when empty.
	Model string
	// OnEvent receives the session's events in order. It must not block.
	OnEvent func(Event)
	// MCP is agent-desk's own MCP server for this session, if any.
	MCP *MCPServer
	// Effort is the reasoning effort, for agents that have one; their
	// default when empty.
	Effort string
	// Permission is how freely the agent works; one the agent offers.
	Permission Permission
	// PlanMode runs the agent in read-only planning mode independently of the
	// user's approval permission (ask / edit / auto).
	PlanMode bool
	// ServiceTier is the optional speed/service tier (e.g. "priority"/"fast" or "default").
	ServiceTier string
	// Env are optional extra KEY=VALUE environment variables from the
	// session's project environment.
	Env []string
}

// Model is a model an agent can run.
type Model struct {
	// ID is what the agent is asked for.
	ID string
	// Name is how the user sees it.
	Name string
	// Efforts are the reasoning efforts it takes, for agents that have them.
	Efforts       []string
	DefaultEffort string
	// FastTier is the service tier ID used for Fast Mode when supported (e.g. "priority" or "fast").
	FastTier string
	// Runs is the full model it stands for, as the agent reports it while
	// it runs; IsDefault marks the one the agent runs by default.
	Runs      string
	IsDefault bool
}

// ErrNeedsRestart is returned for a change that holds once the agent
// starts again, as it cannot take it while it runs.
var ErrNeedsRestart = errors.New("agent: the change holds once the agent starts again")

// ErrHeldElsewhere is returned for a session another client of the agent,
// such as its own app, has open for writing: only one may write to it.
var ErrHeldElsewhere = errors.New("agent: the session is open in another client")

// ModelLister is a Driver that can list the models it runs.
type ModelLister interface {
	Models(ctx context.Context) ([]Model, error)
}

// ModelSwitcher is a Session that can change its model, from the next turn
// on. An empty model means the agent's default; effort is ignored by agents
// without one.
type ModelSwitcher interface {
	SetModel(ctx context.Context, model, effort string) error
}

// ServiceTierSwitcher is a Session that can switch speed tiers (e.g. Codex
// Fast Mode "priority"/"fast" vs "default") from the next turn on.
type ServiceTierSwitcher interface {
	SetServiceTier(ctx context.Context, tier string) error
}

// AnswerResponder is a Session that can answer an ApprovalQuestion with the
// user's choices, keyed by Question.ID.
type AnswerResponder interface {
	Answer(approvalID string, answers map[string][]string) error
}

// Compacter is a Session that can compact its conversation context via RPC.
type Compacter interface {
	Compact(ctx context.Context) error
}

// MCPServer is how one session reaches agent-desk's MCP server, which lets
// its agent hand work to other agents.
type MCPServer struct {
	// Name is the server's name as the agent sees it.
	Name string
	URL  string
	// Token is the session's own bearer token. It is a secret: it goes to
	// the agent's process only, never onto a command line or into a log.
	Token string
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

// Forker is a Driver that can fork a new session from an existing provider
// session ID.
type Forker interface {
	Fork(ctx context.Context, providerID string, opts StartOptions) (Session, error)
}

// ExternalSession describes an existing CLI session (from Codex or Claude
// Code) that agent-desk can import and resume.
type ExternalSession struct {
	Provider   Provider
	ProviderID string
	Title      string
	Cwd        string
	UpdatedAt  time.Time
}

// SessionLister is a Driver that can list existing CLI sessions on this
// machine for import.
type SessionLister interface {
	ListExternal(ctx context.Context) ([]ExternalSession, error)
}

// SessionHistory is the historical transcript and context usage loaded from an
// external CLI session during import.
type SessionHistory struct {
	Items []Item
	Steps []Step
	Usage Usage
	Model string
	// Total is how many items the whole history has, when Items are only
	// its newest; 0 when Items are all of it.
	Total int
	// NativeItemIDs maps stable imported item IDs to the live provider's
	// item IDs when a loader returns the complete, ordered history.
	NativeItemIDs map[string]string
}

// SessionHistoryLoader is a Driver that can load historical transcript items
// and context usage for an external CLI session.
type SessionHistoryLoader interface {
	LoadExternalHistory(ctx context.Context, ext ExternalSession) (SessionHistory, error)
}
