package todos

import (
	"errors"
	"time"
)

var (
	// ErrClaudeMissing indicates that no local Claude Code CLI executable is available.
	ErrClaudeMissing = errors.New("todos: Claude CLI is not installed or configured")
	// ErrSlackMCPNotConfigured indicates that Claude reported MCP servers, none of which is Slack.
	ErrSlackMCPNotConfigured = errors.New("todos: no Slack MCP connector is connected in Claude")
	// ErrSlackMCPNeedsAuth indicates that a Slack MCP server exists in Claude but needs OAuth login.
	ErrSlackMCPNeedsAuth = errors.New("todos: Slack MCP connector requires OAuth authentication")
)

// SyncResult summarizes one completed Slack MCP pull & extraction pass.
type SyncResult struct {
	Connector string
	Items     []Item
	Channels  []string
	SyncedAt  time.Time
}
