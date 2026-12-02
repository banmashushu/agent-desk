package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

// archivableDesk has an idle user session with an agent's session under
// it, each in a worktree that no longer exists on disk.
func archivableDesk(t *testing.T) (*Desk, *Demo, string, *[]gitx.Worktree) {
	t.Helper()
	demo := NewDemo(fixedNow)
	gone := t.TempDir()
	var restored []gitx.Worktree
	d := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{restored: &restored, discarded: &[]string{}})
	root, err := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/r", Title: "Root",
		Worktree: filepath.Join(gone, "root-wt"), Branch: "agent-desk/root", Base: "abc1234", Repo: "/r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/r", ParentID: root, Title: "Kid",
		Worktree: filepath.Join(gone, "kid-wt"), Branch: "agent-desk/kid", Base: "abc1234"}); err != nil {
		t.Fatal(err)
	}
	return d, demo, root, &restored
}

func TestArchivedSessionsComeBackWithTheirWorktrees(t *testing.T) {
	d, _, root, restored := archivableDesk(t)
	if err := d.Archive(root); err != nil {
		t.Fatal(err)
	}
	if byID(d.Sessions(), root).ID != "" || len(d.ArchivedSessions()) != 2 {
		t.Fatalf("archived = %+v", d.ArchivedSessions())
	}
	err := d.Unarchive(root)
	// The child has no repository to make its worktree from: it comes back
	// without one, and says so.
	if !errors.Is(err, ErrWorktreeNotRestored) {
		t.Fatalf("Unarchive = %v", err)
	}
	if len(*restored) != 1 || (*restored)[0].Branch != "agent-desk/root" || (*restored)[0].Repo != "/r" {
		t.Fatalf("restored = %+v", *restored)
	}
	if byID(d.Sessions(), root).ID == "" || len(d.ArchivedSessions()) != 0 {
		t.Fatal("the sessions did not come back")
	}
	before := len(*restored)
	if err := d.Unarchive(root); !errors.Is(err, session.ErrNotArchived) || len(*restored) != before {
		t.Fatalf("twice = %v, restored %d more", err, len(*restored)-before)
	}
}

func TestArchivingRefusesWhatItMustNot(t *testing.T) {
	d, demo, root, _ := archivableDesk(t)
	kid := ""
	for _, s := range demo.Sessions() {
		if s.ParentID == root {
			kid = s.ID
		}
	}
	// An idle child can be archived and restored on its own while its parent stays active.
	if err := d.Archive(kid); err != nil {
		t.Fatalf("archiving an idle child alone = %v", err)
	}
	if byID(d.Sessions(), root).ID == "" || byID(d.Sessions(), kid).ID != "" || len(d.ArchivedSessions()) != 1 {
		t.Fatalf("after child archive: sessions=%+v archived=%+v", d.Sessions(), d.ArchivedSessions())
	}
	if err := d.Unarchive(kid); err != nil && !errors.Is(err, ErrWorktreeNotRestored) {
		t.Fatalf("restoring an archived child alone = %v", err)
	}
	if byID(d.Sessions(), kid).ID == "" {
		t.Fatal("the child did not come back")
	}
	if err := d.Archive("nobody"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("nothing = %v", err)
	}
	if err := demo.Send(root, "work"); err != nil {
		t.Fatal(err)
	}
}

func TestArchivedSessionsWorktreesCanGo(t *testing.T) {
	demo := NewDemo(fixedNow)
	var discarded []string
	d := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{discarded: &discarded, entries: []gitx.Entry{
		entry("/wt/archived", false), entry("/wt/no-repo", false),
	}})
	a, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/wt/archived", Worktree: "/wt/archived", Repo: "/repo", Title: "Old"})
	b, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/wt/no-repo", Worktree: "/wt/no-repo", Title: "Older"})
	for _, id := range []string{a, b} {
		if err := d.Archive(id); err != nil {
			t.Fatal(err)
		}
	}
	list, err := d.Worktrees(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !list[0].Archived || !list[0].Unused() || list[0].Session != "Old" || list[1].Archived || list[1].Unused() {
		t.Fatalf("list = %+v", list)
	}
	if n, err := d.RemoveUnusedWorktrees(context.Background()); n != 1 || err != nil || discarded[0] != "/wt/archived (branch kept)" {
		t.Fatalf("removed %d (%v): %v", n, err, discarded)
	}
}

func TestSessionsAreRenamed(t *testing.T) {
	d, _, root, _ := archivableDesk(t)
	if err := d.Rename(root, "New name"); err != nil || byID(d.Sessions(), root).Title != "New name" {
		t.Fatalf("rename = %v, %+v", err, byID(d.Sessions(), root))
	}
	if err := d.Rename(root, "  "); !errors.Is(err, session.ErrBlankTitle) {
		t.Fatalf("blank = %v", err)
	}
	if err := d.Rename("nobody", "x"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("nobody = %v", err)
	}
}

func TestPermissionsChangeThroughTheDesk(t *testing.T) {
	d, _, root, _ := archivableDesk(t)
	if s := byID(d.Sessions(), root); s.Permission != agent.PermissionEdit {
		t.Fatalf("a Codex session starts at %q", s.Permission)
	}
	if err := d.SetPermission(root, agent.PermissionAsk); err != nil || byID(d.Sessions(), root).Permission != agent.PermissionAsk {
		t.Fatalf("SetPermission = %v", err)
	}
	if err := d.SetPermission(root, agent.PermissionPlan); err != nil || byID(d.Sessions(), root).Permission != agent.PermissionPlan {
		t.Fatalf("Codex in plan mode = %v", err)
	}
	if err := d.SetPermission(root, "bypassPermissions"); !errors.Is(err, session.ErrNoSuchPermission) {
		t.Fatalf("Codex with invalid permission = %v", err)
	}
	if err := d.SetPermission("nobody", agent.PermissionAsk); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("nobody = %v", err)
	}
}
