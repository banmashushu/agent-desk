package view

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// A draft moved from a project that sets Auto to one that sets nothing
// starts with the global default, not with the first project's Auto; what
// the user chose themselves stays.
func TestADraftMovedToAnotherProjectTakesThatProjectsDefaults(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.CodexPermission, next.ClaudePermission, next.Worktree = agent.PermissionAsk, agent.PermissionAsk, false
	if err := r.store.Save(next); err != nil {
		t.Fatal(err)
	}
	envs, err := config.OpenEnvironments(filepath.Join(t.TempDir(), "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	projA, projB := t.TempDir(), t.TempDir()
	if _, err := envs.Save(config.Environment{Path: projA, Permission: agent.PermissionAuto, Provider: agent.Claude, Worktree: true}); err != nil {
		t.Fatal(err)
	}
	r.m.settings.hooks.Environments = envs
	r.core.providers = []agent.Provider{agent.Codex, agent.Claude}
	r.m.home = t.TempDir()

	r.m.openNewSessionAt(projA)
	if s := r.m.draftSnapshot(); s.Permission != agent.PermissionAuto || s.Provider != agent.Claude || !r.m.newSession.worktree {
		t.Fatalf("draft in A = %+v worktree=%v", s, r.m.newSession.worktree)
	}
	r.m.setDraftCwd(projB)
	if s := r.m.draftSnapshot(); s.Permission != agent.PermissionAsk || s.Provider != agent.Codex || r.m.newSession.worktree {
		t.Fatalf("draft moved to B kept A's defaults: %+v worktree=%v", s, r.m.newSession.worktree)
	}
	req, ok := r.m.sessionRequest()
	if !ok || req.Cwd != filepath.Clean(projB) || req.Permission != agent.PermissionAsk {
		t.Fatalf("request = %+v", req)
	}

	// Choices the user made stay with the draft.
	r.m.setDraftCwd(projA)
	r.m.setDraftProvider(0) // Codex
	r.m.newSession.permission, r.m.newSession.permissionOf = string(agent.PermissionEdit), agent.Codex
	r.m.setDraftCwd(projB)
	if s := r.m.draftSnapshot(); s.Provider != agent.Codex || s.Permission != agent.PermissionEdit {
		t.Fatalf("the user's choices were dropped: %+v", s)
	}
}

// What the user writes while the worktree for the first message is made is
// the new session's next draft, not wiped when the session is ready.
func TestADraftWrittenWhileTheWorktreeIsMadeIsKept(t *testing.T) {
	core := newFakeCore()
	dir := t.TempDir()
	var jobs, posted []func()
	m := NewModel(core)
	m.home = dir
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }

	m.openNewSessionAt(dir)
	m.newSession.worktree = true
	*m.draft(draftSessionID) = "first message"
	if err := m.sendComposed(draftSessionID); !errors.Is(err, errDraftCreating) {
		t.Fatalf("send = %v", err)
	}
	if got := *m.draft(draftSessionID); got != "" {
		t.Fatalf("the sent message stayed in the composer: %q", got)
	}
	next := filepath.Join(dir, "notes.txt")
	*m.draft(draftSessionID) = "second thought"
	m.attach(draftSessionID, []string{next})

	jobs[0]()
	posted[0]()

	sent := core.sent
	if len(sent) != 1 || sent[0].text != "first message" || len(sent[0].files) != 0 {
		t.Fatalf("sent = %+v", sent)
	}
	sel, _ := m.Selected()
	if sel.ID == draftSessionID || *m.draft(sel.ID) != "second thought" || len(m.attached[sel.ID]) != 1 || m.attached[sel.ID][0] != next {
		t.Fatalf("next draft in %q = %q files=%v", sel.ID, *m.draft(sel.ID), m.attached[sel.ID])
	}
}

// A failed worktree puts the first message back ahead of what the user
// wrote meanwhile.
func TestAFailedWorktreeGivesTheMessageBackBeforeTheNewDraft(t *testing.T) {
	core := newFakeCore()
	core.notRepo = true
	dir := t.TempDir()
	var jobs, posted []func()
	m := NewModel(core)
	m.home = dir
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }

	m.openNewSessionAt(dir)
	m.newSession.worktree = true
	*m.draft(draftSessionID) = "first"
	m.attach(draftSessionID, []string{filepath.Join(dir, "a.go")})
	if err := m.sendComposed(draftSessionID); !errors.Is(err, errDraftCreating) {
		t.Fatalf("send = %v", err)
	}
	*m.draft(draftSessionID) = "second"
	m.attach(draftSessionID, []string{filepath.Join(dir, "b.go")})
	jobs[0]()
	posted[0]()
	if got := *m.draft(draftSessionID); got != "first\n\nsecond" || len(m.attached[draftSessionID]) != 2 {
		t.Fatalf("draft = %q files = %v", got, m.attached[draftSessionID])
	}
}

// A second external new-session link keeps the draft the user wrote.
func TestALinkKeepsAHandWrittenDraft(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	home := t.TempDir()
	first, second := filepath.Join(home, "first"), filepath.Join(home, "second")
	for _, d := range []string{first, second} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.home = home
	m.OpenNewSessionDraft(first, "from link one")
	// Untouched link text may be replaced by the next link.
	m.OpenNewSessionDraft(first, "from link two")
	if got := *m.draft(draftSessionID); got != "from link two" {
		t.Fatalf("draft = %q", got)
	}
	*m.draft(draftSessionID) = "my own words"
	file := filepath.Join(home, "spec.md")
	m.attach(draftSessionID, []string{file})
	m.OpenNewSessionDraft(second, "from link three")
	if got := *m.draft(draftSessionID); got != "my own words\n\nfrom link three" {
		t.Fatalf("draft = %q", got)
	}
	if len(m.attached[draftSessionID]) != 1 || m.attached[draftSessionID][0] != file || m.newSession.cwd != second {
		t.Fatalf("files = %v cwd = %q", m.attached[draftSessionID], m.newSession.cwd)
	}
}
