package view

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// mergeCore has the Claude session with a finished agent in a worktree.
func mergeCore() *fakeCore {
	core := newFakeCore()
	core.replace(append(core.Sessions(), agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Parser", Provider: agent.Codex,
		Status: agent.StatusDone, Worktree: "/wt/kid", Branch: "agent-desk/parser", Base: "abc1234"}))
	core.changes = map[string]changes.Result{
		"kid": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "parser.go", Status: "modified", Added: 4, Deleted: 1},
					{Path: "parser_test.go", Status: "added", Added: 12},
				},
			},
		},
	}
	return core
}

func TestAnAgentsChangesMergeAfterAYes(t *testing.T) {
	core := mergeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.MergeChild() + " Parser"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(core.mergedIDs) != 0 || !tt.HasText(locales.MergeBody()) {
		t.Fatal("merged without asking")
	}
	if err := tt.Click(locales.MergeConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(core.mergedIDs) != 1 || core.mergedIDs[0] != "kid" || !tt.HasText(locales.Merged("2")) {
		t.Fatalf("merged %v, texts %q", core.mergedIDs, tt.Texts())
	}
}

func TestMergeProblemsAreSaid(t *testing.T) {
	cases := map[error]string{
		app.ErrMergeConflict:      locales.MergeFailed(),
		app.ErrNothingToMerge:     locales.MergeNothing(),
		errors.New("git is gone"): locales.MergeFailed(),
	}
	for err, want := range cases {
		core := mergeCore()
		core.mergeErr = err
		m := NewModel(core)
		k, _ := m.session("kid")
		m.merge(k)
		if len(m.toasts) != 1 || m.toasts[0].Title != want {
			t.Errorf("%v: toasts %+v", err, m.toasts)
		}
	}
}

func TestOnlyADoneAgentInAWorktreeOffersAMerge(t *testing.T) {
	core := mergeCore()
	sessions := core.Sessions()
	sessions[len(sessions)-1].Status = agent.StatusWorking
	core.replace(append(sessions, agent.Snapshot{ID: "shared", ParentID: "s-claude", Title: "Shared", Provider: agent.Codex, Status: agent.StatusDone}))
	m := NewModel(core)
	tt := newTester(t, m)
	if hasAccess(tt, locales.MergeChild()+" Parser") || hasAccess(tt, locales.MergeChild()+" Shared") {
		t.Fatal("a busy agent, or one without a worktree, offers a merge")
	}
}

func TestAMergeNoteSaysHowMuch(t *testing.T) {
	core := mergeCore()
	sessions := core.Sessions()
	sessions[0].Items = append(sessions[0].Items, agent.Item{ID: "mg", Kind: agent.ItemNote, Code: agent.NoteMerged, Title: "Parser", Text: "3", Ref: "kid"})
	core.replace(sessions)
	tt := newTester(t, NewModel(core))
	if !tt.HasText(locales.NoteMerged()) || !tt.HasText(locales.NoteMergedFiles("3")) {
		t.Fatalf("texts %q", tt.Texts())
	}
}
