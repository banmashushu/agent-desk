package main

import (
	"errors"
	"log/slog"
	"sync/atomic"

	"agent-desk/internal/agent"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/orchestrator"
	"agent-desk/internal/session"
)

var errOrchestrationStarting = errors.New("agent-desk is still starting; try again in a moment")

// orchestration lets agents hand work to each other: the MCP server they
// call, and the orchestrator behind it. The MCP server must exist before
// the session engine, which gives each agent its own access, and the
// orchestrator after it, as it creates sessions: so calls go through here.
type orchestration struct {
	srv  *mcpserver.Server
	orch atomic.Pointer[orchestrator.Orchestrator]
}

// startOrchestration starts the MCP server. Without it, sessions run as
// they are, without handing work around.
func startOrchestration(logger *slog.Logger) *orchestration {
	o := &orchestration{}
	srv, err := mcpserver.Start(mcpserver.Options{Agents: o, Version: appVersion, Logger: logger})
	if err != nil {
		logger.Warn("the MCP server did not start; agents cannot hand work to each other", "error", err)
		return o
	}
	o.srv = srv
	return o
}

// attach puts the orchestrator over the session engine.
func (o *orchestration) attach(sessions *session.Manager, logger *slog.Logger) {
	o.orch.Store(orchestrator.New(orchestrator.Options{Sessions: sessions, Logger: logger}))
}

// CreateAgent serves the MCP server's create_agent.
func (o *orchestration) CreateAgent(callerID string, req orchestrator.CreateRequest) (string, error) {
	orch := o.orch.Load()
	if orch == nil {
		return "", errOrchestrationStarting
	}
	return orch.CreateAgent(callerID, req)
}

// issue gives a session's agent its own access to the MCP server.
func (o *orchestration) issue(sessionID string) (*agent.MCPServer, func()) {
	if o.srv == nil {
		return nil, func() {}
	}
	return o.srv.Issue(sessionID)
}

// turnEnded tells the orchestrator about a finished turn.
func (o *orchestration) turnEnded(s agent.Snapshot) {
	if orch := o.orch.Load(); orch != nil {
		orch.TurnEnded(s)
	}
}

// interrupted and userSent tell the orchestrator what the user did, so a
// session the user stopped is not woken by results.
func (o *orchestration) interrupted(sessionID string) {
	if orch := o.orch.Load(); orch != nil {
		orch.Interrupted(sessionID)
	}
}

func (o *orchestration) userSent(sessionID string) {
	if orch := o.orch.Load(); orch != nil {
		orch.UserSent(sessionID)
	}
}

func (o *orchestration) close(logger *slog.Logger) {
	if o.srv == nil {
		return
	}
	if err := o.srv.Close(); err != nil {
		logger.Debug("closing the MCP server", "error", err)
	}
}
