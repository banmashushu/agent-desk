package view

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// wfRun holds what a run started with: the graph, the folder and the task.
// The runner reads only this, so edits made while a run waits at a human
// gate change the next run, never the one under way.
type wfRun struct {
	graph config.WorkflowGraph
	cwd   string
	task  string
}

// newWorkflowRun snapshots the canvas for a run of task.
func (m *Model) newWorkflowRun(task string) wfRun {
	cwd := strings.TrimSpace(m.wfCanvas.cwd)
	if cwd == "" {
		cwd = m.home
	}
	return wfRun{graph: m.wfCanvas.graph.Clone(), cwd: cwd, task: task}
}

// node returns the run's node with id, or nil.
func (r *wfRun) node(id string) *config.WorkflowNode {
	for i := range r.graph.Nodes {
		if r.graph.Nodes[i].ID == id {
			return &r.graph.Nodes[i]
		}
	}
	return nil
}

// wfLaunch is what starting an agent node's session came to.
type wfLaunch struct {
	id   string
	sent bool
	err  error
}

// startWorkflowAgent creates the node's session and sends its task off the
// main thread. Stop cancels the node's context, so a launch still queued
// creates nothing and one past creating sends nothing.
func (m *Model) startWorkflowAgent(nodeID, title string, rt *wfNodeRuntime, req app.NewSessionRequest, prompt string) {
	ctx, cancel := context.WithCancel(context.Background())
	rt.cancel = cancel
	rt.status = wfNodeRunning
	launch := func() wfLaunch { return m.launchWorkflowSession(ctx, title, req, prompt) }
	if m.post == nil {
		m.finishWorkflowAgent(ctx, nodeID, rt, launch())
		return
	}
	post := m.post
	m.background(func() {
		res := launch()
		post(func() { m.finishWorkflowAgent(ctx, nodeID, rt, res) })
	})
}

// launchWorkflowSession runs off the main thread. It checks for Stop before
// each step that reaches an agent.
func (m *Model) launchWorkflowSession(ctx context.Context, title string, req app.NewSessionRequest, prompt string) wfLaunch {
	if ctx.Err() != nil {
		return wfLaunch{}
	}
	id, err := m.core.NewSession(req)
	if err != nil {
		return wfLaunch{err: err}
	}
	_ = m.core.Rename(id, fmt.Sprintf("WF · %s", title))
	if ctx.Err() != nil {
		return wfLaunch{id: id}
	}
	if err := m.core.Send(id, prompt); err != nil {
		return wfLaunch{id: id, err: err}
	}
	return wfLaunch{id: id, sent: true}
}

// finishWorkflowAgent runs on the main thread once the launch is over.
func (m *Model) finishWorkflowAgent(ctx context.Context, nodeID string, rt *wfNodeRuntime, res wfLaunch) {
	stopped := ctx.Err() != nil
	if rt.cancel != nil {
		rt.cancel()
		rt.cancel = nil
	}
	if stopped {
		m.abandonWorkflowLaunch(nodeID, rt, res)
		return
	}
	if res.err != nil {
		slog.Warn("workflow agent node failed to launch", "node", nodeID, "error", res.err)
		rt.sessionID = res.id
		rt.errText = res.err.Error()
		// The log keeps the details; the card says only what failed.
		rt.output = locales.NewSessionFailed()
		if res.id != "" {
			rt.output = locales.ComposerSendFailed()
		}
		rt.status = wfNodeFailed
		m.stepWorkflowCanvas()
		return
	}
	rt.sessionID = res.id
	m.Refresh()
}

// abandonWorkflowLaunch handles a launch that Stop overtook. A session told
// its task before Stop landed is interrupted, as Stop does for running ones.
func (m *Model) abandonWorkflowLaunch(nodeID string, rt *wfNodeRuntime, res wfLaunch) {
	rt.sessionID = res.id
	if !res.sent {
		return
	}
	if err := m.core.Interrupt(res.id); err != nil {
		slog.Warn("interrupting a stopped workflow node failed", "node", nodeID, "error", err)
	}
}
