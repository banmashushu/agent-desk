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
	Claude Provider = "claude"
	Codex  Provider = "codex"
)

// Valid reports whether p is a provider agent-desk can drive.
func (p Provider) Valid() bool {
	return p == Claude || p == Codex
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
	Model    string
	Status   Status
	// Items are the finished items, oldest first.
	Items []Item
	// Live is the item being streamed, or nil when none is. When it
	// finishes it moves to Items under the same ID.
	Live      *Item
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
