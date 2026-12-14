// Package agent holds the provider-neutral model of agent sessions that the
// rest of agent-desk shares: which agent runs a session, what it is doing,
// and the items of its transcript.
//
// Snapshots are values. A Snapshot's Items are append-only: methods return a
// new Snapshot and never write to an Item another Snapshot can see, so a
// snapshot handed to the UI stays valid while the session moves on.
package agent

import (
	"slices"
	"time"
)

// Provider names the coding agent behind a session.
type Provider string

const (
	Claude      Provider = "claude"
	Codex       Provider = "codex"
	Antigravity Provider = "antigravity"
)

// Valid reports whether p is a valid provider identifier (built-in or a
// safe lowercase slug such as "zcode", "opencode", "gemini").
func (p Provider) Valid() bool {
	if len(p) == 0 || len(p) > 32 {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLower {
				return false
			}
		} else if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// BuiltIn reports whether p is one of Agent Desk's three core bundled drivers.
func (p Provider) BuiltIn() bool {
	return p == Claude || p == Codex || p == Antigravity
}

// Status is what a session is doing.
type Status int

const (
	StatusIdle Status = iota
	StatusWorking
	// StatusWaiting means the agent waits for the user to approve an action.
	StatusWaiting
	StatusDone
	StatusFailed
	StatusInterrupted
)

// Busy reports whether a turn is in progress.
func (s Status) Busy() bool {
	return s == StatusWorking || s == StatusWaiting
}

// ItemKind is the kind of a transcript item.
type ItemKind int

const (
	ItemUser ItemKind = iota
	ItemAgent
	ItemTool
	// ItemNote is a message from agent-desk itself, such as a child task's result.
	ItemNote
	// ItemThinking is the agent's reasoning or thinking summary.
	ItemThinking
)

// Item is one finished entry of a transcript.
type Item struct {
	ID   string
	Kind ItemKind
	// Text is a message's text, or a tool call's output.
	Text string
	// Title is a tool call's command or summary.
	Title string
	// Failed marks a tool call that failed.
	Failed bool
	// Code names what an agent-desk note is about, for the interface to
	// word; Text then holds the details, if any.
	Code NoteCode
	// Ref is the session a note is about, as the child whose result it
	// carries.
	Ref string
	// Files are the files the user attached to a message, by path.
	Files []string
	// Checkpoint is an optional hidden git ref capturing the workspace state
	// right before a user turn, allowing one-click rollback.
	Checkpoint string
	// Local marks an item only agent-desk has, as a note of its own: the
	// agent's history lacks it, so a sync with that history does not count
	// it.
	Local bool
	// GenTokens and GenDurationMs record output token throughput for a
	// streamed assistant reply (0 when unknown or not streamed).
	GenTokens     int64 `json:"genTokens,omitempty"`
	GenDurationMs int64 `json:"genDurationMs,omitempty"`
	// Questions holds structured non-blocking follow-up questions attached to
	// an assistant message (e.g. Codex v2 AgentMessageThreadItem.questions).
	Questions []Question `json:"questions,omitempty"`
}

// TokensPerSecond returns the reply's streaming output speed (tok/s) when
// enough streamed text and duration were recorded.
func (it Item) TokensPerSecond() (float64, bool) {
	if it.GenTokens < 20 || it.GenDurationMs < 250 {
		return 0, false
	}
	return float64(it.GenTokens) * 1000.0 / float64(it.GenDurationMs), true
}

// SessionSearchHit is one session matched by a global cross-session search.
type SessionSearchHit struct {
	SessionID string
	Title     string
	Provider  Provider
	Cwd       string
	Archived  bool
	// ArchiveRoot is, for an archived hit, the archived session at the top
	// of its archived tree: the one restoring brings the tree back by. It
	// is SessionID itself for an archived root.
	ArchiveRoot string
	UpdatedAt   time.Time
	ItemID      string
	ItemKind    ItemKind
	Snippet     string
	MatchCount  int
}

// NoteCode names a note agent-desk adds to a transcript.
type NoteCode string

const (
	// NoteAgentError carries an error the agent reported, in Text.
	NoteAgentError NoteCode = "agentError"
	// NoteWarning carries a non-fatal advisory warning from the agent, in Text.
	NoteWarning NoteCode = "warning"
	// NoteDisconnected means the agent's process or connection went away.
	NoteDisconnected NoteCode = "disconnected"
	// NoteSendFailed means agent-desk could not reach the agent.
	NoteSendFailed NoteCode = "sendFailed"
	// NoteSendRateLimited is a local send/start failure explicitly caused by
	// the provider's quota. The raw transport error stays out of the transcript.
	NoteSendRateLimited NoteCode = "sendRateLimited"
	// NoteHeldElsewhere means agent-desk could not reach the agent because
	// another of its clients has the session open for writing.
	NoteHeldElsewhere NoteCode = "heldElsewhere"
	// NoteNotSent means the user stopped the session before the messages
	// above reached the agent.
	NoteNotSent NoteCode = "notSent"
	// NoteModelFailed means the agent would not switch to the chosen model.
	NoteModelFailed NoteCode = "modelFailed"
	// NoteMerged records that the user merged a child's changes into the
	// session's folder: Title is the child, Text how many files, Ref the
	// child.
	NoteMerged NoteCode = "merged"
	// NoteDelegated records a task the user handed to another agent: Title
	// is the agent, Text the task, Ref the session doing it.
	NoteDelegated NoteCode = "delegated"
	// NotePermissionLater means the agent could not switch permission while
	// it runs: the permission holds from its next start.
	NotePermissionLater NoteCode = "permissionLater"
	// NoteTask is a task another agent gave this session, in Text.
	NoteTask NoteCode = "task"
	// NoteCancelled means the agent session that started this one stopped
	// it.
	NoteCancelled NoteCode = "cancelled"
	// NoteInterrupted means the running turn was interrupted by the user
	// (either via Stop or by editing/promoting a revised message).
	NoteInterrupted NoteCode = "interrupted"
	// NoteOutOfTime means the agents this session started ran too long on
	// their own, so agent-desk stopped them; Text is how many hours.
	NoteOutOfTime NoteCode = "outOfTime"
	// NoteChildResult is what a child session reported back: Title names
	// the child, Text holds its result.
	NoteChildResult NoteCode = "childResult"
)

// MCPStatus is the live connection state of one MCP server or cloud connector
// attached to a session.
type MCPStatus struct {
	Name   string
	Status string
	Source string
	Error  string
}

// Connector describes an external app / cloud connector reported by an engine
// (e.g. Codex app/list or Claude claude.ai managed connectors).
type Connector struct {
	ID          string
	Name        string
	Description string
	Provider    Provider
	Connected   bool
	Enabled     bool
	InstallURL  string
	Source      string
}

// QueuedMessage is a user message waiting to be sent once the running turn
// finishes.
type QueuedMessage struct {
	ID    string
	Text  string
	Files []string
	// FromUser marks the user's own message, not one agent-desk delivered
	// (a task, a child's result).
	FromUser bool
	// Kept marks a message kept on disk until the agent takes it, as one
	// to send once a turn stopped, or one brought back after a restart.
	Kept bool
	// ItemID is the transcript row a user's message has already, when it
	// was recorded before it was held: sent, it adds no second one.
	ItemID string
}

// StepStatus is the progress state of one item in an agent's live plan/checklist.
type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepDone       StepStatus = "done"
	StepSkipped    StepStatus = "skipped"
	StepFailed     StepStatus = "failed"
)

// NormalizeStepStatus maps provider-specific plan/todo statuses (Codex
// "inProgress"/"completed", Claude "in_progress"/"completed", Antigravity
// "in_progress"/"done"/"skipped"/"failed") into a canonical StepStatus.
func NormalizeStepStatus(raw string) StepStatus {
	switch raw {
	case "in_progress", "inProgress", "running", "active":
		return StepInProgress
	case "done", "completed", "complete":
		return StepDone
	case "skipped", "cancelled", "canceled":
		return StepSkipped
	case "failed", "error":
		return StepFailed
	default:
		return StepPending
	}
}

// Step is one entry in an agent's live task checklist.
type Step struct {
	Title  string
	Status StepStatus
}

// PendingReport is a child session's completed delegated answer persisted
// until its parent durably records it.
type PendingReport struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Status Status `json:"status"`
	Result string `json:"result"`
	Task   string `json:"task,omitempty"`
}

// Snapshot is a session as of one moment.
//
// Item IDs are unique within a session, including the live item's: the
// interface keys rows by them. Holders of a snapshot treat it as read-only;
// an engine that appends often keeps one growing slice and publishes it
// capped (items[:n:n]) rather than calling WithItem, which copies.
type Snapshot struct {
	ID       string
	Title    string
	Provider Provider
	// ProviderID is the CLI's thread ID. Legacy duplicate imports can share it.
	ProviderID string `json:"-"`
	Model      string
	Status     Status
	// Items are the finished items, oldest first.
	Items []Item
	// Live is the item being streamed, or nil when none is. When it
	// finishes it moves to Items under the same ID.
	Live *Item
	// Approvals are the actions waiting for the user's decision.
	Approvals []Approval
	// Queued are the user's messages waiting for the running turn to finish.
	Queued []QueuedMessage
	// MCPServers are the MCP servers reported by the running agent session.
	MCPServers []MCPStatus
	// Steps is the agent's latest live plan / task checklist, if any.
	Steps []Step
	// Background are the tasks the agent runs in the background, as agents
	// it left running past its turn, and those that ended since.
	Background []BackgroundTask
	// ReportDue is set once its background work ended between turns, while
	// the turn in which the agent reports on that work may yet come: what
	// it said before is not its result.
	ReportDue bool
	// Suggestion is an optional predicted next user follow-up prompt emitted
	// natively by the agent (e.g. Claude Code --prompt-suggestions).
	Suggestion string
	// Cwd is the session's working directory.
	Cwd string
	// ParentID is the session that created this one to work on a task, or
	// "" for a session the user started.
	ParentID string
	// WorkflowRunID and WorkflowNodeID identify the workflow run & node that
	// own this internal worker session (empty for regular user/child sessions).
	WorkflowRunID  string
	WorkflowNodeID string
	// ModelChoice is the model the user chose, "" for the agent's default;
	// Model is what the agent says it runs. Effort is the chosen reasoning
	// effort, "" for the default.
	ModelChoice string
	Effort      string
	// ServiceTier is the session's active speed tier ("priority"/"fast" for Fast Mode, "default" for standard, "" for server default).
	ServiceTier string
	// Permission is how freely the session's agent works.
	Permission Permission
	// PlanMode reports whether orthogonal read-only planning mode is active.
	PlanMode bool
	// Reporting is set while a child still owes its parent its result.
	Reporting bool
	// PendingReports are completed delegated results persisted on a child
	// until the parent durably records each one.
	PendingReports []PendingReport
	// Pinned keeps a session at the top of its project group in the sidebar.
	Pinned bool
	// Worktree is the session's own git worktree, if it has one, on Branch;
	// Base is the commit its changes are measured against, "" for HEAD.
	Worktree, Branch, Base string
	// Repo is the checkout the worktree was cut from.
	Repo string
	// Env are the KEY=VALUE project environment overrides the session's
	// agent runs with. A non-nil slice, even empty, says what they are; nil
	// says nothing about them.
	Env []string
	// Usage is what the session used so far.
	Usage     Usage
	UpdatedAt time.Time
}

// WithItem returns s with it appended to its items.
func (s Snapshot) WithItem(it Item) Snapshot {
	s.Items = append(slices.Clip(s.Items), it)
	return s
}

// WithStatus returns s with its status set, as of at.
func (s Snapshot) WithStatus(st Status, at time.Time) Snapshot {
	s.Status = st
	s.UpdatedAt = at
	return s
}

// WithLive returns s with it as the item being streamed. The item is copied.
func (s Snapshot) WithLive(it Item) Snapshot {
	s.Live = &it
	return s
}

// WithLiveDelta returns s with delta added to the live item's text, when the
// live item has the given ID.
func (s Snapshot) WithLiveDelta(id, delta string) Snapshot {
	if s.Live == nil || s.Live.ID != id {
		return s
	}
	live := *s.Live
	live.Text += delta
	s.Live = &live
	return s
}

// CompleteItem returns s with a finished item appended. When it is the live
// item, it takes the live item's place.
func (s Snapshot) CompleteItem(it Item) Snapshot {
	if s.Live != nil && s.Live.ID == it.ID {
		s.Live = nil
	}
	return s.WithItem(it)
}

// CompleteLive returns s with the live item finished with its final text and
// moved to the items. It returns s unchanged when nothing is live.
func (s Snapshot) CompleteLive(text string) Snapshot {
	if s.Live == nil {
		return s
	}
	done := *s.Live
	done.Text = text
	s.Live = nil
	return s.WithItem(done)
}

// LastItem returns the newest item, if there is one.
func (s Snapshot) LastItem() (Item, bool) {
	if len(s.Items) == 0 {
		return Item{}, false
	}
	return s.Items[len(s.Items)-1], true
}
