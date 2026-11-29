package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

func entry(path string, dirty bool) gitx.Entry {
	return gitx.Entry{Worktree: gitx.Worktree{Repo: "/repo", Path: path, Branch: "agent-desk/x"}, Dirty: dirty}
}

func TestWorktreesNameTheSessionWorkingInEach(t *testing.T) {
	demo := NewDemo(fixedNow)
	var discarded []string
	wts := fakeWorktrees{discarded: &discarded, entries: []gitx.Entry{
		entry("/wt/r-1", false), entry("/wt/free", false), entry("/wt/dirty", true), entry("/wt/stuck", false),
	}}
	d := NewDesk(demo, nil).WithWorktrees(wts)
	id, err := d.NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/repo/sub", Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	list, err := d.Worktrees(context.Background())
	if err != nil || len(list) != 4 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].SessionID != id || list[0].Unused() || !list[1].Unused() || list[2].Unused() {
		t.Fatalf("list = %+v", list)
	}
	removed, err := d.RemoveUnusedWorktrees(context.Background())
	if removed != 1 || err == nil || len(discarded) != 1 || discarded[0] != "/wt/free" {
		t.Fatalf("removed %d (%v), discarded %v", removed, err, discarded)
	}
}

func TestWorktreesInUseFreshOrStrayAreKept(t *testing.T) {
	demo := NewDemo(fixedNow)
	var discarded []string
	stray := entry("/wt/stray", false)
	stray.Stray = true
	fresh := entry("/wt/fresh", false)
	fresh.Modified = time.Now()
	d := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{discarded: &discarded, entries: []gitx.Entry{
		entry("/wt/by-hand", false), stray, fresh, entry("/wt/by-hand-2", false),
	}})
	if _, err := d.NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/wt/by-hand/pkg"}); err != nil {
		t.Fatal(err)
	}
	list, _ := d.Worktrees(context.Background())
	if list[0].Unused() || list[0].SessionID == "" || list[1].Unused() || list[2].Unused() || !list[2].Fresh || !list[3].Unused() {
		t.Fatalf("list = %+v", list)
	}
	if removed, err := d.RemoveUnusedWorktrees(context.Background()); removed != 1 || err != nil || discarded[0] != "/wt/by-hand-2" {
		t.Fatalf("removed %d (%v): %v", removed, err, discarded)
	}
}

func TestWorktreesWithoutGitAreNone(t *testing.T) {
	d := NewDesk(NewDemo(fixedNow), nil)
	if list, err := d.Worktrees(context.Background()); list != nil || err != nil {
		t.Fatalf("list = %v, %v", list, err)
	}
	failing := d.WithWorktrees(fakeWorktrees{listErr: errors.New("unreadable")})
	if _, err := failing.Worktrees(context.Background()); err == nil {
		t.Fatal("a failed listing hid its error")
	}
	if _, err := failing.RemoveUnusedWorktrees(context.Background()); err == nil {
		t.Fatal("removed after a failed listing")
	}
}

func TestANewSessionCanAskBeforeEveryChange(t *testing.T) {
	d := NewDesk(NewDemo(fixedNow), nil)
	id, err := d.NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/r", Permission: agent.PermissionAsk})
	if err != nil {
		t.Fatal(err)
	}
	if s := byID(d.Sessions(), id); s.Permission != agent.PermissionAsk {
		t.Fatalf("session = %+v", s)
	}
}
