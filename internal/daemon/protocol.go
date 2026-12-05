// Package daemon implements Agent Desk's independent Agent Host Daemon.
//
// Running agent processes inside a standalone daemon process communicating over
// a token-authenticated local IPC socket allows the desktop UI to restart
// (including self-hosted "New build · Restart") without interrupting active
// Claude, Codex, Antigravity, or ACP sessions.
package daemon

import (
	"encoding/json"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
)

const (
	SocketFileName = "daemon.sock"
	AddrFileName   = "daemon.addr"
	TokenFileName  = "daemon.token"
	MetaFileName   = "daemon.json"

	defaultEventRingSize = 512
)

// Meta is persisted to daemon.json while the daemon is alive.
type Meta struct {
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	Transport string    `json:"transport"` // "unix" or "tcp"
	Address   string    `json:"address"`
	StartedAt time.Time `json:"startedAt"`
}

// Status is returned by the "ping" RPC method.
type Status struct {
	Running        bool      `json:"running"`
	PID            int       `json:"pid"`
	Version        string    `json:"version"`
	Transport      string    `json:"transport"`
	Address        string    `json:"address"`
	StartedAt      time.Time `json:"startedAt"`
	UptimeSeconds  int64     `json:"uptimeSeconds"`
	ActiveSessions int       `json:"activeSessions"`
	TotalSessions  int       `json:"totalSessions"`
}

// Request is one NDJSON RPC request line from a client to the daemon.
type Request struct {
	ID     uint64          `json:"id"`
	Token  string          `json:"token"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is one NDJSON RPC response line from the daemon to a client.
type Response struct {
	ID     uint64          `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Event  *Event          `json:"event,omitempty"`
}

// Event is a sequenced push notification emitted by the daemon to subscribers
// and retained in its ring buffer for seamless UI reconnect replay.
type Event struct {
	Seq       uint64          `json:"seq"`
	Kind      string          `json:"kind"` // "sessions", "quotas", "heartbeat"
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type sendParams struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

type sessionIDParams struct {
	SessionID string `json:"sessionId"`
}

type approveParams struct {
	SessionID  string         `json:"sessionId"`
	ApprovalID string         `json:"approvalId"`
	Decision   agent.Decision `json:"decision"`
}

type subscribeParams struct {
	LastSeq uint64 `json:"lastSeq"`
}

type createResult struct {
	ID string `json:"id"`
}

// Host is the minimal session/quota engine surface hosted by the daemon.
type Host interface {
	Sessions() []agent.Snapshot
	Providers() []agent.Provider
	Quotas() []quota.Snapshot
	NewSession(req app.NewSessionRequest) (string, error)
	Send(sessionID, text string) error
	Interrupt(sessionID string) error
	Respond(sessionID, approvalID string, d agent.Decision) error
	Subscribe(fn func()) (unsubscribe func())
}
