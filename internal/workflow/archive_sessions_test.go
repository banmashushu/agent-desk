package workflow

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

type archivingFakeRunner struct {
	*fakeAgentRunner
	archMu   sync.Mutex
	archived []string
}

func (a *archivingFakeRunner) NewSession(req app.NewSessionRequest) (string, error) {
	id, err := a.fakeAgentRunner.NewSession(req)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	if s := a.sessions[id]; s != nil {
		s.WorkflowRunID = req.WorkflowRunID
		s.WorkflowNodeID = req.WorkflowNodeID
	}
	a.mu.Unlock()
	return id, nil
}

func (a *archivingFakeRunner) Archive(id string) error {
	a.mu.Lock()
	if _, ok := a.sessions[id]; !ok {
		a.mu.Unlock()
		return agent.ErrUnknownSession
	}
	delete(a.sessions, id)
	a.mu.Unlock()

	a.archMu.Lock()
	a.archived = append(a.archived, id)
	a.archMu.Unlock()
	return nil
}

func (a *archivingFakeRunner) archivedIDs() []string {
	a.archMu.Lock()
	defer a.archMu.Unlock()
	return slices.Clone(a.archived)
}

func TestWorkflowAutoArchivesWorkerSessionsOnDoneAndDelete(t *testing.T) {
	runner := &archivingFakeRunner{
		fakeAgentRunner: newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
			return "all good", agent.StatusDone
		}),
	}
	eng := NewEngine(EngineOptions{Agents: runner})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "wf-arch",
		Name: "Auto Archive",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "a1", Kind: config.NodeAgent, Title: "Worker", Provider: string(agent.Codex), Prompt: "{{input}}"},
		},
		Edges: []config.WorkflowEdge{
			{From: "in", To: "a1", Condition: config.EdgeAlways},
		},
	}

	rec, err := eng.Start(context.Background(), RunRequest{Graph: graph, Task: "ship it", Cwd: "/repo"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final, err := eng.Wait(context.Background(), rec.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("Wait = %+v (err=%v), want RunDone", final, err)
	}

	// Wait briefly for the async post-completion archive goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(runner.archivedIDs()) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := runner.archivedIDs(); len(got) != 1 || got[0] != final.Nodes["a1"].SessionID {
		t.Fatalf("archived after RunDone = %v, want [%s]", got, final.Nodes["a1"].SessionID)
	}

	// Failed runs keep their worker session live for log inspection, and
	// DeleteRun archives it when the user removes the run.
	failRunner := &archivingFakeRunner{
		fakeAgentRunner: newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
			return "boom", agent.StatusFailed
		}),
	}
	failEng := NewEngine(EngineOptions{Agents: failRunner})
	defer failEng.Close()

	failRec, err := failEng.Start(context.Background(), RunRequest{Graph: graph, Task: "broken", Cwd: "/repo"})
	if err != nil {
		t.Fatalf("Start failed run: %v", err)
	}
	failFinal, err := failEng.Wait(context.Background(), failRec.ID)
	if err != nil || failFinal.Status != RunFailed {
		t.Fatalf("Wait = %+v (err=%v), want RunFailed", failFinal, err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := failRunner.archivedIDs(); len(got) != 0 {
		t.Fatalf("failed run worker should stay live until deleted, got archived=%v", got)
	}
	if err := failEng.DeleteRun(failRec.ID); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if got := failRunner.archivedIDs(); len(got) != 1 || got[0] != failFinal.Nodes["a1"].SessionID {
		t.Fatalf("archived after DeleteRun = %v, want [%s]", got, failFinal.Nodes["a1"].SessionID)
	}
}
