package app

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type stagingWorktrees struct {
	fakeWorktrees
	calls *[]string
}

func (w stagingWorktrees) Stage(_ context.Context, dir string, paths []string) error {
	*w.calls = append(*w.calls, "stage "+dir+" "+paths[0])
	return w.err
}

func (w stagingWorktrees) Unstage(_ context.Context, dir string, paths []string) error {
	*w.calls = append(*w.calls, "unstage "+dir+" "+paths[0])
	return w.err
}

func (w stagingWorktrees) StagePatch(_ context.Context, dir, patch string) error {
	*w.calls = append(*w.calls, "stage-patch "+dir+" "+patch)
	return w.err
}

func (w stagingWorktrees) UnstagePatch(_ context.Context, dir, patch string) error {
	*w.calls = append(*w.calls, "unstage-patch "+dir+" "+patch)
	return w.err
}

func TestTheDeskStagesInTheSessionsFolder(t *testing.T) {
	demo := NewDemo(fixedNow)
	s := demo.Sessions()[0]
	var calls []string
	d := NewDesk(demo, nil).WithWorktrees(stagingWorktrees{calls: &calls})
	if err := d.StageFiles(s.ID, []string{"a.go"}); err != nil {
		t.Fatal(err)
	}
	if err := d.UnstageFiles(s.ID, []string{"b.go"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"stage " + s.Cwd + " a.go", "unstage " + s.Cwd + " b.go"}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %q, want %q", calls, want)
	}
	if err := d.StageFiles("nobody", []string{"a.go"}); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("an unknown session = %v", err)
	}
	boom := errors.New("boom")
	failing := NewDesk(demo, nil).WithWorktrees(stagingWorktrees{fakeWorktrees: fakeWorktrees{err: boom}, calls: &calls})
	if err := failing.UnstageFiles(s.ID, []string{"a.go"}); !errors.Is(err, boom) {
		t.Fatalf("a failure = %v", err)
	}
}

func TestStagingNeedsGit(t *testing.T) {
	demo := NewDemo(fixedNow)
	id := demo.Sessions()[0].ID
	if err := NewDesk(demo, nil).StageFiles(id, []string{"a"}); !errors.Is(err, ErrNoGit) {
		t.Fatalf("no git = %v", err)
	}
	if err := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{}).UnstageFiles(id, []string{"a"}); !errors.Is(err, ErrNoGit) {
		t.Fatalf("git that cannot stage = %v", err)
	}
	if demo.StageFiles(id, nil) != nil || demo.UnstageFiles(id, nil) != nil || demo.StageFiles("nobody", nil) == nil {
		t.Fatal("the demo stages wrongly")
	}
}

func TestHunkStagingOnDeskAndDemo(t *testing.T) {
	demo := NewDemo(fixedNow)
	s := demo.Sessions()[0]
	var calls []string
	d := NewDesk(demo, nil).WithWorktrees(stagingWorktrees{calls: &calls})

	var hs HunkStaging = d
	if err := hs.StagePatch(s.ID, "patch-1"); err != nil {
		t.Fatal(err)
	}
	if err := hs.UnstagePatch(s.ID, "patch-2"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"stage-patch " + s.Cwd + " patch-1",
		"unstage-patch " + s.Cwd + " patch-2",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %q, want %q", calls, want)
	}
	if err := d.StagePatch("nobody", "patch-1"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("unknown session = %v", err)
	}
	if err := NewDesk(demo, nil).StagePatch(s.ID, "patch-1"); !errors.Is(err, ErrNoGit) {
		t.Fatalf("no git = %v", err)
	}
	if err := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{}).UnstagePatch(s.ID, "patch-1"); !errors.Is(err, ErrNoGit) {
		t.Fatalf("worktrees without patch stager = %v", err)
	}
	boom := errors.New("apply failed")
	failing := NewDesk(demo, nil).WithWorktrees(stagingWorktrees{fakeWorktrees: fakeWorktrees{err: boom}, calls: &calls})
	if err := failing.StagePatch(s.ID, "patch-1"); !errors.Is(err, boom) {
		t.Fatalf("failing stage patch = %v", err)
	}

	var demoHS HunkStaging = demo
	if demoHS.StagePatch(s.ID, "p") != nil || demoHS.UnstagePatch(s.ID, "p") != nil {
		t.Fatal("demo HunkStaging failed on known session")
	}
	if !errors.Is(demoHS.StagePatch("nobody", "p"), ErrUnknownSession) {
		t.Fatal("demo HunkStaging accepted unknown session")
	}
}
