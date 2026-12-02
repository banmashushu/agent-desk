package desktop

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/orchestrator"
)

func TestToolsWaitForTheOrchestrator(t *testing.T) {
	o := &orchestration{}
	if _, err := o.CreateAgent("s", orchestrator.CreateRequest{}); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("create = %v", err)
	}
	if _, err := o.Delegate("s", orchestrator.CreateRequest{}); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("delegate = %v", err)
	}
	if err := o.SendPrompt("s", "c", "x"); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("send = %v", err)
	}
	if _, err := o.AgentStatus("s", "c"); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("status = %v", err)
	}
	if _, err := o.AgentResult("s", "c"); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("result = %v", err)
	}
	if _, err := o.ListAgents("s"); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("list = %v", err)
	}
	if _, err := o.CancelAgent("s", "c"); !errors.Is(err, errOrchestrationStarting) {
		t.Errorf("cancel = %v", err)
	}
	// Without an orchestrator, what sessions report goes nowhere.
	o.turnEnded(snapshotOf("s"))
	o.interrupted("s")
	o.userSent("s")
	o.archived([]string{"s"})
	if access, revoke := o.issue("s"); access != nil {
		t.Fatal("no server, no access")
	} else {
		revoke()
	}
	o.close(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func snapshotOf(id string) agent.Snapshot { return agent.Snapshot{ID: id} }
