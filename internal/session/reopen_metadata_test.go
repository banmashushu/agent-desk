package session

import (
	"context"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

// envRecordingDriver is a fake driver that tells what env each resume got.
type envRecordingDriver struct {
	*fakeDriver
	resumedEnv chan []string
}

func (d *envRecordingDriver) Resume(ctx context.Context, id string, o agent.StartOptions) (agent.Session, error) {
	d.resumedEnv <- slices.Clone(o.Env)
	return d.fakeDriver.Resume(ctx, id, o)
}

func TestReopenedSessionKeepsPinStepsAndResumesWithItsEnv(t *testing.T) {
	d := &envRecordingDriver{newFakeDriver(), make(chan []string, 2)}
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Codex] = d })
	env := []string{"REVIEW_KEY=one=two", "REVIEW_OTHER=with spaces"}
	id, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: t.TempDir(), Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetPinned(id, true); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Send(id, "initial"); err != nil {
		t.Fatal(err)
	}
	s := <-d.started
	<-s.sent
	steps := []agent.Step{{Title: "plan", Status: agent.StepPending}}
	s.emit(agent.PlanUpdated{Steps: steps}, agent.TurnEnded{Status: agent.StatusDone})
	kept := func(s agent.Snapshot) bool {
		return s.Pinned && slices.Equal(s.Steps, steps) && s.Status == agent.StatusDone
	}
	h.session(id, kept)

	h.m.Close()
	h.open()
	h.session(id, kept)
	if err := h.m.Send(id, "resumed"); err != nil {
		t.Fatal(err)
	}
	if got := <-d.resumedEnv; !slices.Equal(got, env) {
		t.Fatalf("resumed with env %v, want %v", got, env)
	}
	s = <-d.started
	if got := <-s.sent; got != "resumed" {
		t.Fatalf("resumed agent got %q", got)
	}
}
