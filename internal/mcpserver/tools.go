package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/orchestrator"
)

type createAgentInput struct {
	Agent  string `json:"agent" jsonschema:"which agent works on the task: codex or claude"`
	Prompt string `json:"prompt" jsonschema:"the whole task; the agent sees nothing else from this conversation"`
	Title  string `json:"title,omitempty" jsonschema:"a short name for the task"`
}

type createAgentOutput struct {
	AgentID string `json:"agent_id" jsonschema:"the new agent session"`
	// Next repeats the guidance, as some agents read only this output.
	Next string `json:"next" jsonschema:"what happens next"`
}

const nextStep = "Its result will be sent to you as a message when it finishes; do not wait or poll for it."

const createAgentDescription = "Start another coding agent (codex or claude) on a task, in this session's working directory. " +
	"It works in its own session in the background, and this call returns at once. When it finishes, " +
	"agent-desk sends you its result as a message, so do not wait or poll for it. " +
	"Write the whole task into prompt: the agent sees nothing else from this conversation."

// newServer is the MCP server for one session: its tools act for that
// session and no other.
func (s *Server) newServer(sessionID string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: Name, Title: "agent-desk", Version: s.opts.Version}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "create_agent", Description: createAgentDescription},
		func(_ context.Context, _ *mcp.CallToolRequest, in createAgentInput) (*mcp.CallToolResult, createAgentOutput, error) {
			out, err := s.createAgent(sessionID, in)
			if err != nil {
				return nil, createAgentOutput{}, err
			}
			msg := fmt.Sprintf("Started agent session %s. %s", out.AgentID, nextStep)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: msg}}}, out, nil
		})
	return srv
}

// createAgent acts for a session whose agent still runs: a request that
// passed its token check just before the token was revoked stops here.
func (s *Server) createAgent(sessionID string, in createAgentInput) (createAgentOutput, error) {
	if !s.alive(sessionID) {
		return createAgentOutput{}, errors.New("this session's agent has stopped")
	}
	id, err := s.opts.Agents.CreateAgent(sessionID, orchestrator.CreateRequest{Agent: in.Agent, Prompt: in.Prompt, Title: in.Title})
	if err != nil {
		return createAgentOutput{}, err
	}
	return createAgentOutput{AgentID: id, Next: nextStep}, nil
}
