package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

// The places fakeWorktrees keeps nothing: placeWorktrees does.
func (f fakeWorktrees) MarkArchived(context.Context, gitx.Worktree, string) error { return nil }
func (f fakeWorktrees) ArchivedPlace(context.Context, string, string) (gitx.Place, bool, error) {
	return gitx.Place{}, false, nil
}
func (f fakeWorktrees) ForgetArchived(context.Context, string, string) error { return nil }

// placeWorktrees keeps where each archived session's worktree stood, as the
// worktree is at place when it is archived.
type placeWorktrees struct {
	fakeWorktrees
	place gitx.Place

	mu        sync.Mutex
	kept      map[string]gitx.Place
	forgotten []string
}

func (p *placeWorktrees) MarkArchived(_ context.Context, wt gitx.Worktree, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kept[key] = p.place
	return nil
}

func (p *placeWorktrees) ArchivedPlace(_ context.Context, _, key string) (gitx.Place, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pl, ok := p.kept[key]
	return pl, ok, nil
}

func (p *placeWorktrees) ForgetArchived(_ context.Context, _, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.kept, key)
	p.forgotten = append(p.forgotten, key)
	return nil
}

// A session moved its worktree to branch feature: brought back, the
// worktree is made again on feature, not on the branch it was cut on.
func TestAnArchivedSessionComesBackOnTheBranchItWasOn(t *testing.T) {
	for _, tc := range []struct {
		name         string
		place        gitx.Place
		branch, base string
		shown        string
	}{
		{"branch", gitx.Place{Branch: "feature", Head: "beef1234"}, "feature", "abc1234", "feature"},
		{"detached", gitx.Place{Head: "cafe1234"}, "", "cafe1234", "agent-desk/moved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			demo := NewDemo(fixedNow)
			var restored []gitx.Worktree
			wts := &placeWorktrees{fakeWorktrees: fakeWorktrees{restored: &restored, discarded: &[]string{}},
				place: tc.place, kept: map[string]gitx.Place{}}
			d := NewDesk(demo, nil).WithWorktrees(wts)
			wtPath := filepath.Join(t.TempDir(), "moved")
			if err := os.Mkdir(wtPath, 0o700); err != nil {
				t.Fatal(err)
			}
			id, err := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/r", Title: "Moved",
				Worktree: wtPath, Branch: "agent-desk/moved", Base: "abc1234", Repo: "/r"})
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Archive(id); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(wtPath); err != nil { // cleaned while archived
				t.Fatal(err)
			}
			if err := d.Unarchive(id); err != nil {
				t.Fatal(err)
			}
			if len(restored) != 1 || restored[0].Branch != tc.branch || restored[0].Base != tc.base {
				t.Fatalf("restored = %+v", restored)
			}
			if len(wts.kept) != 0 || len(wts.forgotten) != 1 {
				t.Fatalf("places kept %v, forgotten %v", wts.kept, wts.forgotten)
			}
			for _, s := range demo.Sessions() {
				if s.ID == id && s.Branch != tc.shown {
					t.Fatalf("session branch = %q, want %q", s.Branch, tc.shown)
				}
			}
		})
	}
}

// A session whose archiving failed leaves no place behind.
func TestAFailedArchiveKeepsNoPlace(t *testing.T) {
	demo := NewDemo(fixedNow)
	wts := &placeWorktrees{fakeWorktrees: fakeWorktrees{discarded: &[]string{}}, kept: map[string]gitx.Place{}}
	d := NewDesk(demo, nil).WithWorktrees(wts)
	dir := t.TempDir()
	id, _ := demo.Create(session.Spec{Provider: agent.Codex, Cwd: dir, Worktree: dir, Repo: "/repo"})
	src := &slowArchive{Demo: demo, fail: true}
	d.sessions = src
	if err := d.Archive(id); err == nil {
		t.Fatal("archived")
	}
	if len(wts.kept) != 0 || len(wts.forgotten) != 1 || d.archiving.len() != 0 {
		t.Fatalf("left behind: places %v (forgotten %v), archiving %d", wts.kept, wts.forgotten, d.archiving.len())
	}
}

// slowArchive is a session source whose archived sessions show up a while
// after Archive returns, as the session manager's do: their agents stop
// and write themselves down in the background.
type slowArchive struct {
	*Demo
	hide atomic.Bool
	fail bool
}

func (s *slowArchive) Archive(id string) error {
	if s.fail {
		return session.ErrBusy
	}
	return s.Demo.Archive(id)
}

func (s *slowArchive) Archived() []agent.Snapshot {
	if s.hide.Load() {
		return nil
	}
	return s.Demo.Archived()
}

// Cleaning while a session is being archived, when it is neither listed nor
// yet archived, leaves its worktree and branch alone.
func TestCleaningWhileArchivingKeepsTheWorktree(t *testing.T) {
	demo := NewDemo(fixedNow)
	src := &slowArchive{Demo: demo}
	var discarded []string
	d := NewDesk(src, nil).WithWorktrees(fakeWorktrees{discarded: &discarded, entries: []gitx.Entry{entry("/wt/a", false)}})
	id, err := demo.Create(session.Spec{Provider: agent.Codex, Cwd: "/wt/a", Worktree: "/wt/a", Repo: "/repo", Title: "A"})
	if err != nil {
		t.Fatal(err)
	}
	src.hide.Store(true)
	if err := d.Archive(id); err != nil {
		t.Fatal(err)
	}
	list, err := d.Worktrees(context.Background())
	if err != nil || len(list) != 1 || list[0].SessionID != id || list[0].Unused() {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if n, err := d.RemoveUnusedWorktrees(context.Background()); n != 0 || err != nil || len(discarded) != 0 {
		t.Fatalf("removed %d (%v): %v", n, err, discarded)
	}
	// Once it is archived, its worktree goes and its branch stays.
	src.hide.Store(false)
	if n, err := d.RemoveUnusedWorktrees(context.Background()); n != 1 || err != nil || discarded[0] != "/wt/a (branch kept)" {
		t.Fatalf("removed %d (%v): %v", n, err, discarded)
	}
	if d.archiving.len() != 0 {
		t.Fatalf("still archiving %d", d.archiving.len())
	}
}
