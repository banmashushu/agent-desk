package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/orchestrator"
)

type createAgentInput struct {
	Agent   string `json:"agent,omitempty" jsonschema:"which agent works on the task (e.g. codex, claude, antigravity, or any enabled discovered agent); optional when profile is specified"`
	Profile string `json:"profile,omitempty" jsonschema:"optional reusable Agent Profile name or ID; applies its provider, model, permission ceiling, and system instructions"`
	Prompt  string `json:"prompt" jsonschema:"the whole task; the agent sees nothing else from this conversation"`
	Title   string `json:"title,omitempty" jsonschema:"a short name for the task"`
}

type createAgentOutput struct {
	AgentID string `json:"agent_id" jsonschema:"the new agent session"`
	// Worktree and Branch are where the agent works, when that is its own
	// git worktree.
	Worktree string `json:"worktree,omitempty" jsonschema:"the agent's own git worktree, if it has one"`
	Branch   string `json:"branch,omitempty" jsonschema:"the worktree's branch"`
	// Next repeats the guidance, as some agents read only this output.
	Next string `json:"next" jsonschema:"what happens next"`
}

const nextStep = "Its result will be sent to you as a message when it finishes; do not wait or poll for it."

const createAgentDescription = "Start a new coding agent session on a task. " +
	"Prefer reusing an existing agent session via send_agent_prompt first: check list_agents to see whether your existing child sessions " +
	"(especially idle or done ones) are already sufficient to handle the work, and only call create_agent when actual needs require another session " +
	"(such as genuinely independent parallel tasks, a different agent provider, or a fresh git worktree). " +
	"When this session works in a git repository with commits, the new agent gets its own git worktree on a new branch, cut from this session's " +
	"current commit (your uncommitted changes are not in it); otherwise it works in this session's working directory. " +
	"It works in its own session in the background, and this call returns at once. When it finishes, " +
	"agent-desk sends you its result as a message, so do not wait or poll for it. " +
	"You may pass a reusable Agent Profile name or ID in profile (agent becomes optional when profile is set). " +
	"Write the whole task into prompt: the agent sees nothing else from this conversation."

// newServer is the MCP server for one session: its tools act for that
// session and no other.
func (s *Server) newServer(sessionID string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: Name, Title: "agent-desk", Version: s.opts.Version}, nil)
	if s.opts.Agents != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "create_agent", Description: createAgentDescription},
			func(_ context.Context, _ *mcp.CallToolRequest, in createAgentInput) (*mcp.CallToolResult, createAgentOutput, error) {
				out, err := s.createAgent(sessionID, in)
				if err != nil {
					return nil, createAgentOutput{}, err
				}
				return textResult(fmt.Sprintf("Started agent session %s. %s", out.AgentID, out.Next)), out, nil
			})
		s.addAgentTools(srv, sessionID)
	}
	var policy SessionPolicy
	if s.opts.SessionPolicy != nil {
		policy = s.opts.SessionPolicy(sessionID)
	}
	if policy.PlanToolEnabled {
		s.addPlanTools(srv, sessionID)
	}
	if s.opts.Workspace != nil {
		s.addWorkspaceTools(srv, sessionID, policy)
		if ap, ok := s.opts.Workspace.(AutomationControlPlane); ok {
			s.addAutomationTools(srv, sessionID, policy, ap)
		}
		if dp, ok := s.opts.Workspace.(DossierControlPlane); ok {
			s.addDossierTools(srv, sessionID, policy, dp)
		}
	}
	if s.opts.Browser != nil && policy.BrowserEnabled {
		s.addBrowserTools(srv, sessionID, policy)
	}
	if s.opts.Computer != nil && policy.ComputerEnabled {
		s.addComputerTools(srv, sessionID, policy)
	}
	return srv
}

// createAgent acts for a session whose agent still runs.
func (s *Server) createAgent(sessionID string, in createAgentInput) (createAgentOutput, error) {
	if err := s.live(sessionID); err != nil {
		return createAgentOutput{}, err
	}
	res, err := s.opts.Agents.CreateAgent(sessionID, orchestrator.CreateRequest{
		Agent:   in.Agent,
		Profile: in.Profile,
		Prompt:  in.Prompt,
		Title:   in.Title,
	})
	if err != nil {
		return createAgentOutput{}, err
	}
	return createAgentOutput{AgentID: res.ID, Worktree: res.Worktree, Branch: res.Branch, Next: nextFor(res)}, nil
}

// nextFor says what happens next, and where the agent works.
func nextFor(res orchestrator.CreateResult) string {
	if res.Worktree == "" {
		return nextStep
	}
	where := fmt.Sprintf("It works in its own git worktree %s, on branch %s. ", res.Worktree, res.Branch)
	if res.SourceDirty {
		where += "Your uncommitted changes are not in it. "
	}
	return where + nextStep
}
