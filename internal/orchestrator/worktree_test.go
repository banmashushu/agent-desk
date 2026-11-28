package orchestrator

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"agent-desk/internal/gitx"
)

type fakeWorktrees struct {
	err     error
	got     []string
	removed []string
	// during runs while the worktree is being cut.
	during func()
}

func (f *fakeWorktrees) Create(_ context.Context, dir, title string) (gitx.Worktree, error) {
	f.got = append(f.got, dir+"|"+title)
	if f.during != nil {
		f.during()
	}
	if f.err != nil {
		return gitx.Worktree{}, f.err
	}
	return gitx.Worktree{Repo: "/repo", Path: "/wt/repo-1", Cwd: "/wt/repo-1/pkg", Branch: "agent-desk/tests-1", Base: "0123456789abcdef", SourceDirty: true}, nil
}

func (f *fakeWorktrees) Remove(_ context.Context, wt gitx.Worktree) error {
	f.removed = append(f.removed, wt.Path)
	return errors.New("kept for the test")
}

func orchWithWorktrees(t *testing.T, wt Worktrees) (*Orchestrator, *fakeSessions) {
	t.Helper()
	f := newFake()
	return New(Options{Sessions: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: (&timers{}).after, Worktrees: wt}), f
}

func TestAChildWorksInItsOwnWorktree(t *testing.T) {
	wt := &fakeWorktrees{}
	o, f := orchWithWorktrees(t, wt)
	res, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "add tests", Title: "tests"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Worktree != "/wt/repo-1" || res.Branch != "agent-desk/tests-1" || !res.SourceDirty {
		t.Fatalf("result = %+v", res)
	}
	child := f.snaps[res.ID]
	if child.Cwd != "/wt/repo-1/pkg" || wt.got[0] != "/repo|tests" {
		t.Fatalf("child = %+v, asked %v", child, wt.got)
	}
	if d := f.deliveries(); !strings.Contains(d[0].text, "branch agent-desk/tests-1") || !strings.Contains(d[0].text, "0123456789") {
		t.Fatalf("task = %q", d[0].text)
	}
}

func TestOutsideARepositoryAChildSharesTheFolder(t *testing.T) {
	o, f := orchWithWorktrees(t, &fakeWorktrees{err: gitx.ErrNotRepo})
	res, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"})
	if err != nil || f.snaps[res.ID].Cwd != "/repo" || res.Worktree != "" {
		t.Fatalf("res = %+v, %v", res, err)
	}
}

func TestAWorktreeThatCannotBeMadeStopsTheChild(t *testing.T) {
	o, f := orchWithWorktrees(t, &fakeWorktrees{err: errors.New("disk full")})
	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"}); err == nil {
		t.Fatal("two agents must not end up editing one folder unasked")
	}
	if len(f.snaps) != 1 {
		t.Fatalf("no child is made: %d sessions", len(f.snaps))
	}
}

func TestARepositoryWithoutCommitsSharesTheFolder(t *testing.T) {
	o, f := orchWithWorktrees(t, &fakeWorktrees{err: gitx.ErrNoCommits})
	res, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"})
	if err != nil || f.snaps[res.ID].Cwd != "/repo" {
		t.Fatalf("res = %+v, %v", res, err)
	}
}

func TestAStopWhileTheWorktreeIsCutStartsNoChild(t *testing.T) {
	wt := &fakeWorktrees{}
	o, f := orchWithWorktrees(t, wt)
	wt.during = func() { o.Interrupted("root") } // the user presses stop meanwhile
	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"}); !errors.Is(err, ErrCallerStopped) {
		t.Fatalf("create = %v", err)
	}
	if len(f.snaps) != 1 || len(wt.removed) != 1 {
		t.Fatalf("sessions %d, removed %v", len(f.snaps), wt.removed)
	}
	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"}); !errors.Is(err, ErrCallerStopped) {
		t.Fatalf("a stopped session asks again = %v", err)
	}
	o.UserSent("root")
	wt.during = nil
	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"}); err != nil {
		t.Fatalf("after the user wrote: %v", err)
	}
}

func TestAChildThatCannotBeMadeGivesItsWorktreeBack(t *testing.T) {
	wt := &fakeWorktrees{}
	o, f := orchWithWorktrees(t, wt)
	f.createErr = errors.New("store full")
	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"}); err == nil {
		t.Fatal("create should fail")
	}
	if len(wt.removed) != 1 || wt.removed[0] != "/wt/repo-1" {
		t.Fatalf("removed = %v", wt.removed)
	}
}
