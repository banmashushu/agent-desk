package orchestrator

import (
	"agent-desk/internal/agent"
)

// Delegate hands a task the user wrote to another agent, as a child of
// parentID, as the parent's own agent could with create_agent: the same
// limits hold, the child is never freer than the parent, and its result
// comes back to the parent. The user acting counts as writing to the tree.
// The parent's transcript keeps a note of what went where.
func (o *Orchestrator) Delegate(parentID string, req CreateRequest) (CreateResult, error) {
	if err := checkPrompt(req.Prompt); err != nil {
		return CreateResult{}, err
	}
	o.UserSent(parentID)
	res, err := o.createAgent(parentID, req, true)
	if err != nil {
		return CreateResult{}, err
	}
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteDelegated, Title: req.Agent, Text: req.Prompt, Ref: res.ID}
	if err := o.s.Record(parentID, []agent.Item{note}); err != nil {
		o.log.Warn("orchestrator: noting a hand-off failed", "parent", parentID, "error", err)
	}
	return res, nil
}
