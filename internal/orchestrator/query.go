package orchestrator

import (
	"fmt"

	"agent-desk/internal/agent"
)

// maxFullResult bounds a reply handed over in full on request.
const maxFullResult = 64 << 10

// AgentInfo is what an agent may learn of a session it started, directly
// or through its children.
type AgentInfo struct {
	ID, Title, ParentID string
	// Agent is "codex" or "claude".
	Agent  string
	Status string
	// Worktree and Branch are where it works, when that is its own worktree.
	Worktree, Branch string
	// Reporting is set while its result is still to come to its parent.
	Reporting bool
	// Approvals counts its actions waiting for the user's decision.
	Approvals int
}

// AgentResult is a session's latest reply, wrapped as data.
type AgentResult struct {
	Info AgentInfo
	Text string
}

// ListAgents lists the sessions under the caller's, nearest first.
func (o *Orchestrator) ListAgents(callerID string) ([]AgentInfo, error) {
	tree := index(o.s.Sessions())
	if _, ok := tree[callerID]; !ok {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, callerID)
	}
	ids := descendants(tree, callerID)
	out := make([]AgentInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, o.info(tree[id]))
	}
	return out, nil
}

// AgentStatus describes one session under the caller's.
func (o *Orchestrator) AgentStatus(callerID, id string) (AgentInfo, error) {
	tree := index(o.s.Sessions())
	if !isDescendant(tree, callerID, id) {
		return AgentInfo{}, ErrNotYours
	}
	return o.info(tree[id]), nil
}

// AgentResult hands over the latest reply of a session under the caller's,
// in full up to a bound: results delivered on their own are cut shorter.
func (o *Orchestrator) AgentResult(callerID, id string) (AgentResult, error) {
	tree := index(o.s.Sessions())
	if !isDescendant(tree, callerID, id) {
		return AgentResult{}, ErrNotYours
	}
	s := tree[id]
	info := o.info(s)
	return AgentResult{Info: info, Text: replyMessage(info, turnResult(s), newNonce())}, nil
}

func (o *Orchestrator) info(s agent.Snapshot) AgentInfo {
	o.mu.Lock()
	owed := o.awaiting[s.ID]
	o.mu.Unlock()
	return AgentInfo{
		ID: s.ID, Title: s.Title, ParentID: s.ParentID, Agent: string(s.Provider),
		Status: progressWord(snapshotStatus(s)), Worktree: s.Worktree, Branch: s.Branch,
		Reporting: owed || s.Reporting, Approvals: len(s.Approvals),
	}
}

// snapshotStatus is a session's status, as working while tasks its turn
// left run in the background: what it said is not its result yet.
func snapshotStatus(s agent.Snapshot) agent.Status {
	if !s.Status.Busy() && (s.BackgroundRunning() > 0 || s.ReportDue) {
		return agent.StatusWorking
	}
	return s.Status
}

// progressWord says what a session is doing, for an agent to read.
func progressWord(st agent.Status) string {
	switch st {
	case agent.StatusIdle:
		return "idle"
	case agent.StatusWorking:
		return "working"
	case agent.StatusWaiting:
		return "waiting for the user's approval"
	default:
		return statusWord(st)
	}
}
