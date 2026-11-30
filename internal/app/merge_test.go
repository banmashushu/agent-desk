package app

import (
	"errors"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

func mergeDesk(t *testing.T) (*Desk, *Demo, string, *[]string) {
	t.Helper()
	demo := NewDemo(fixedNow)
	var log []string
	d := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{discarded: &log})
	parent, _ := demo.Create(session.Spec{Provider: agent.Claude, Cwd: "/repo", Title: "Parent"})
	return d, demo, parent, &log
}

func TestAnAgentsChangesMergeIntoItsParent(t *testing.T) {
	d, demo, parent, log := mergeDesk(t)
	kid, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/wt/kid/pkg", ParentID: parent, Title: "Parser",
		Worktree: "/wt/kid", Branch: "agent-desk/parser", Base: "abc1234", Repo: "/repo"})
	n, err := d.MergeChild(kid)
	if err != nil || n != 3 || (*log)[0] != "merged /wt/kid into /repo" {
		t.Fatalf("merge = %d, %v, %v", n, err, *log)
	}
	p := byID(d.Sessions(), parent)
	last := p.Items[len(p.Items)-1]
	if last.Code != agent.NoteMerged || last.Ref != kid || last.Text != "3" || last.Title != "Parser" {
		t.Fatalf("the parent keeps no note of the merge: %+v", last)
	}
}

func TestAMergeRefusesWhatItCannotDo(t *testing.T) {
	d, demo, parent, _ := mergeDesk(t)
	shared, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/repo", ParentID: parent})
	clash, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/wt/clash", ParentID: parent, Worktree: "/wt/clash", Base: "abc1234"})
	cases := map[string]error{"nobody": agent.ErrUnknownSession, shared: ErrNoWorktree, parent: ErrNoWorktree, clash: gitx.ErrMergeConflict}
	for id, want := range cases {
		if _, err := d.MergeChild(id); !errors.Is(err, want) {
			t.Errorf("MergeChild(%s) = %v, want %v", id, err, want)
		}
	}
	// While the agent, or its parent, works, nothing is merged.
	for _, busyID := range []string{clash, parent} {
		busy := NewDesk(busySource{demo, busyID}, nil).WithWorktrees(fakeWorktrees{discarded: &[]string{}})
		if _, err := busy.MergeChild(clash); !errors.Is(err, ErrBusy) {
			t.Errorf("with %s at work = %v", busyID, err)
		}
	}
	if _, err := NewDesk(demo, nil).MergeChild(clash); err == nil {
		t.Fatal("merged without git")
	}
}

// busySource shows one session of the demo at work.
type busySource struct {
	*Demo
	busy string
}

func (b busySource) Sessions() []agent.Snapshot {
	out := b.Demo.Sessions()
	for i := range out {
		if out[i].ID == b.busy {
			out[i].Status = agent.StatusWorking
		}
	}
	return out
}
