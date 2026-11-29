package app

import (
	"errors"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/orchestrator"
)

type fakeDelegator struct {
	reqs []orchestrator.CreateRequest
	fail string
}

func (f *fakeDelegator) Delegate(parentID string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
	if req.Agent == f.fail {
		return orchestrator.CreateResult{}, orchestrator.ErrTooMany
	}
	f.reqs = append(f.reqs, req)
	return orchestrator.CreateResult{ID: parentID + "-" + req.Agent}, nil
}

func TestTasksAreHandedToEachAgent(t *testing.T) {
	del := &fakeDelegator{}
	d := NewDesk(NewDemo(fixedNow), nil).WithDelegator(del)
	ids, err := d.Delegate("p", []agent.Provider{agent.Codex}, "write tests")
	if err != nil || len(ids) != 1 || del.reqs[0].Title != "" {
		t.Fatalf("one agent = %v, %v, %+v", ids, err, del.reqs)
	}
	ids, err = d.Delegate("p", []agent.Provider{agent.Codex, agent.Claude}, strings.Repeat("compare ", 20))
	if err != nil || len(ids) != 2 || !strings.HasSuffix(del.reqs[1].Title, " · Codex") || !strings.HasSuffix(del.reqs[2].Title, " · Claude") {
		t.Fatalf("both = %v, %v, %+v", ids, err, del.reqs)
	}
	del.fail = "claude"
	ids, err = d.Delegate("p", []agent.Provider{agent.Codex, agent.Claude}, "x")
	if len(ids) != 1 || ids[0] != agent.Codex || !errors.Is(err, orchestrator.ErrTooMany) {
		t.Fatalf("one refused = %v, %v", ids, err)
	}
	if _, err := NewDesk(NewDemo(fixedNow), nil).Delegate("p", []agent.Provider{agent.Codex}, "x"); !errors.Is(err, ErrNoOrchestration) {
		t.Fatalf("without orchestration = %v", err)
	}
}
