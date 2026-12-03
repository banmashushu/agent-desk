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

// An external link never touches a draft the user is writing: its folder,
// agent, text and files stay, and the link's draft waits aside, in the
// link's own folder, for the user to switch to. Nothing is put together.
func TestALinkKeepsAHandWrittenDraftAndWaitsAside(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Codex, agent.Claude}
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
	if got := *m.draft(draftSessionID); got != "from link two" || len(m.draftStash) != 0 {
		t.Fatalf("draft = %q stash = %d", got, len(m.draftStash))
	}

	// The user writes their own draft, for Claude, with a file.
	*m.draft(draftSessionID) = "my own words"
	file := filepath.Join(home, "spec.md")
	m.attach(draftSessionID, []string{file})
	m.setDraftProvider(1)
	own := func() {
		t.Helper()
		if got := *m.draft(draftSessionID); got != "my own words" {
			t.Fatalf("own text = %q", got)
		}
		if len(m.attached[draftSessionID]) != 1 || m.attached[draftSessionID][0] != file {
			t.Fatalf("own files = %v", m.attached[draftSessionID])
		}
		if m.newSession.cwd != first || m.draftProvider() != agent.Claude {
			t.Fatalf("own cwd = %q agent = %q", m.newSession.cwd, m.draftProvider())
		}
	}

	// A link to another project.
	m.OpenNewSessionDraft(second, "from link three")
	own()
	// A link to the same project, and a bare one, which brings nothing.
	m.OpenNewSessionDraft(first, "from link four")
	m.OpenNewSessionDraft("", "")
	own()
	if len(m.draftStash) != 2 {
		t.Fatalf("stash = %+v", m.draftStash)
	}
	if d := m.draftStash[0]; d.form.cwd != second || d.content.text != "from link three" || len(d.content.files) != 0 {
		t.Fatalf("cross-project link draft = %+v", d)
	}
	if d := m.draftStash[1]; d.form.cwd != first || d.content.text != "from link four" || len(d.content.files) != 0 {
		t.Fatalf("same-project link draft = %+v", d)
	}
	// Sending now sends only the user's own draft, to its own folder.
	if req, ok := m.sessionRequest(); !ok || req.Cwd != filepath.Clean(first) || req.Provider != agent.Claude {
		t.Fatalf("request = %+v %v", req, ok)
	}

	// Switching shows the link's draft alone, and keeps the user's aside.
	m.switchDraft(0)
	if got := *m.draft(draftSessionID); got != "from link three" || len(m.attached[draftSessionID]) != 0 || m.newSession.cwd != second {
		t.Fatalf("switched to %q files=%v cwd=%q", got, m.attached[draftSessionID], m.newSession.cwd)
	}
	back := -1
	for i, d := range m.draftStash {
		if d.content.text == "my own words" {
			back = i
		}
	}
	if back < 0 || len(m.draftStash) != 2 {
		t.Fatalf("the user's draft was not kept aside: %+v", m.draftStash)
	}
	m.switchDraft(back)
	own()

	// Dropping one is the user's call.
	m.discardStashedDraft(0)
	if len(m.draftStash) != 1 {
		t.Fatalf("stash after discard = %+v", m.draftStash)
	}
}

// While a worktree session is being made, a link's draft waits aside and
// the draft being made stays as it was.
func TestALinkWhileCreatingWaitsAside(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	home := t.TempDir()
	other := filepath.Join(home, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	m.home = home
	m.openNewSessionAt(home)
	*m.draft(draftSessionID) = "being made"
	m.newSession.creating = true
	m.OpenNewSessionDraft(other, "later task")
	if *m.draft(draftSessionID) != "being made" || m.newSession.cwd != home || !m.newSession.creating {
		t.Fatalf("creating draft changed: %q %q", *m.draft(draftSessionID), m.newSession.cwd)
	}
	if len(m.draftStash) != 1 || m.draftStash[0].form.cwd != other || m.draftStash[0].form.creating {
		t.Fatalf("stash = %+v", m.draftStash)
	}
	m.switchDraft(0) // not while creating
	if *m.draft(draftSessionID) != "being made" || len(m.draftStash) != 1 {
		t.Fatal("switched away from a draft being made")
	}
}
