package desktop

import (
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/orchestrator"
	"agent-desk/internal/router"
	"agent-desk/internal/session"
)

var errOrchestrationStarting = errors.New("agent-desk is still starting; try again in a moment")

// orchestration lets agents hand work to each other: the MCP server they
// call, and the orchestrator behind it. The MCP server must exist before
// the session engine, which gives each agent its own access, and the
// orchestrator after it, as it creates sessions: so calls go through here.
type orchestration struct {
	srv      *mcpserver.Server
	orch     atomic.Pointer[orchestrator.Orchestrator]
	profiles atomic.Pointer[config.ProfilesStore]
}

// startOrchestration starts the MCP server. Without it, sessions run as
// they are, without handing work around.
func startOrchestration(logger *slog.Logger, workspace mcpserver.WorkspaceControlPlane, browser mcpserver.BrowserController, computer mcpserver.ComputerController, policy func(sessionID string) mcpserver.SessionPolicy) *orchestration {
	o := &orchestration{}
	srv, err := mcpserver.Start(mcpserver.Options{
		Agents:        o,
		Workspace:     workspace,
		Browser:       browser,
		Computer:      computer,
		SessionPolicy: policy,
		Version:       appVersion,
		Logger:        logger,
	})
	if err != nil {
		logger.Warn("the MCP server did not start; agents cannot hand work to each other", "error", err)
		return o
	}
	o.srv = srv
	return o
}

// attach puts the orchestrator over the session engine; with worktrees,
// children of a session in a repository get their own. model is the model
// the user chose for each agent's children.
func (o *orchestration) attach(sessions *session.Manager, logger *slog.Logger, worktrees orchestrator.Worktrees, model func(agent.Provider) string) {
	o.attachWithRouting(sessions, logger, worktrees, model, nil, nil)
}

func (o *orchestration) attachWithRouting(
	sessions *session.Manager,
	logger *slog.Logger,
	worktrees orchestrator.Worktrees,
	model func(agent.Provider) string,
	route func(preferred agent.Provider, allowFallback bool) (router.Decision, error),
	treeMaxCost func() float64,
) {
	log := logger
	if log == nil {
		log = slog.Default()
	}
	o.orch.Store(orchestrator.New(orchestrator.Options{
		Sessions:       sessions,
		Logger:         logger,
		Worktrees:      worktrees,
		ChildModel:     model,
		Route:          route,
		TreeMaxCostUSD: treeMaxCost,
		ProfileResolver: func(nameOrID string) (orchestrator.ProfileSpec, bool) {
			if st := o.profiles.Load(); st != nil {
				return resolveAgentProfile(st, nameOrID)
			}
			if dir, err := dataDir(); err == nil {
				return resolveAgentProfile(openProfiles(dir, log), nameOrID)
			}
			return resolveAgentProfile(config.NewMemoryProfilesStore(), nameOrID)
		},
	}))
}

func (o *orchestration) setProfiles(st *config.ProfilesStore) {
	o.profiles.Store(st)
}

func resolveAgentProfile(st *config.ProfilesStore, nameOrID string) (orchestrator.ProfileSpec, bool) {
	q := strings.TrimSpace(nameOrID)
	if q == "" || st == nil {
		return orchestrator.ProfileSpec{}, false
	}
	profiles := st.Profiles()
	for _, p := range profiles {
		if p.ID == q {
			return toProfileSpec(p), true
		}
	}
	for _, p := range profiles {
		if strings.EqualFold(strings.TrimSpace(p.Name), q) {
			return toProfileSpec(p), true
		}
	}
	return orchestrator.ProfileSpec{}, false
}

func toProfileSpec(p config.AgentProfile) orchestrator.ProfileSpec {
	return orchestrator.ProfileSpec{
		ID:           p.ID,
		Name:         p.Name,
		Provider:     p.Provider,
		Model:        p.Model,
		Permission:   p.Permission,
		Instructions: p.Instructions,
	}
}

// CreateAgent serves the MCP server's create_agent.
func (o *orchestration) CreateAgent(callerID string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
	orch := o.orch.Load()
	if orch == nil {
		return orchestrator.CreateResult{}, errOrchestrationStarting
	}
	return orch.CreateAgent(callerID, req)
}

// Delegate hands the user's task to another agent.
func (o *orchestration) Delegate(parentID string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
	orch := o.orch.Load()
	if orch == nil {
		return orchestrator.CreateResult{}, errOrchestrationStarting
	}
	return orch.Delegate(parentID, req)
}

// SendPrompt, AgentStatus, AgentResult, ListAgents and CancelAgent serve
// the MCP server's other tools.
func (o *orchestration) SendPrompt(callerID, id, prompt string) error {
	orch := o.orch.Load()
	if orch == nil {
		return errOrchestrationStarting
	}
	return orch.SendPrompt(callerID, id, prompt)
}

func (o *orchestration) AgentStatus(callerID, id string) (orchestrator.AgentInfo, error) {
	orch := o.orch.Load()
	if orch == nil {
		return orchestrator.AgentInfo{}, errOrchestrationStarting
	}
	return orch.AgentStatus(callerID, id)
}

func (o *orchestration) AgentResult(callerID, id string) (orchestrator.AgentResult, error) {
	orch := o.orch.Load()
	if orch == nil {
		return orchestrator.AgentResult{}, errOrchestrationStarting
	}
	return orch.AgentResult(callerID, id)
}

func (o *orchestration) ListAgents(callerID string) ([]orchestrator.AgentInfo, error) {
	orch := o.orch.Load()
	if orch == nil {
		return nil, errOrchestrationStarting
	}
	return orch.ListAgents(callerID)
}

func (o *orchestration) CancelAgent(callerID, id string) (int, error) {
	orch := o.orch.Load()
	if orch == nil {
		return 0, errOrchestrationStarting
	}
	return orch.CancelAgent(callerID, id)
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

// archived tells the orchestrator a tree was put away.
func (o *orchestration) archived(sessionIDs []string) {
	if orch := o.orch.Load(); orch != nil {
		orch.Forget(sessionIDs)
	}
}

// unarchived tells the orchestrator sessions came back from the archive.
func (o *orchestration) unarchived(snaps []agent.Snapshot) {
	if orch := o.orch.Load(); orch != nil {
		orch.Adopted(snaps)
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
