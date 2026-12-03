package view

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestDraftSessionInlineControlsAndMaterializeOnSend(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Codex, agent.Claude, agent.Antigravity}
	core.models = map[agent.Provider][]agent.Model{
		agent.Codex:       {{ID: "gpt-5", Name: "GPT-5", Efforts: []string{"low", "high"}}},
		agent.Claude:      {{ID: "claude-opus", Name: "Claude Opus", Efforts: []string{"medium", "max"}}},
		agent.Antigravity: {{ID: "gemini-3", Name: "Gemini 3", Efforts: []string{"low"}}},
	}

	dir := t.TempDir()
	m := NewModel(core)
	m.home = dir
	tt := newTester(t, m)

	// Opening draft in a project creates nothing on disk yet.
	m.openNewSessionAt(dir)
	tt.Frame()
	if len(core.control().created) != 0 {
		t.Fatalf("draft must not create session before send: %+v", core.control().created)
	}
	s, ok := m.Selected()
	if !ok || s.ID != draftSessionID || s.Provider != agent.Codex {
		t.Fatalf("selected = %+v (%v)", s, ok)
	}

	// Configure Codex-specific model, effort, fast tier, plan mode, and worktree.
	if err := m.chooseModel(s, "gpt-5"); err != nil {
		t.Fatal(err)
	}
	if err := m.chooseEffort(m.draftSnapshot(), "high"); err != nil {
		t.Fatal(err)
	}
	m.newSession.serviceTier = "fast"
	m.newSession.planMode = true
	if err := tt.Click(locales.NewSessionWorktree()); err != nil {
		t.Fatalf("click inline worktree toggle: %v", err)
	}
	tt.Frame()
	if !m.newSession.worktree {
		t.Fatal("expected inline worktree toggle to enable worktree")
	}

	// Switching agent inline to Claude resets Codex-only model, effort, and fast tier.
	if err := tt.Click(locales.NewSessionAgent() + " Claude"); err != nil {
		t.Fatalf("click inline Claude provider: %v", err)
	}
	tt.Frame()
	s, _ = m.Selected()
	if s.Provider != agent.Claude || s.ModelChoice != "" || s.Effort != "" || s.ServiceTier != "" {
		t.Fatalf("after switching to Claude, draft = %+v", s)
	}
	// PlanMode and Worktree survive provider switch.
	if !s.PlanMode || !m.newSession.worktree {
		t.Fatalf("expected PlanMode and Worktree preserved, plan=%v worktree=%v", s.PlanMode, m.newSession.worktree)
	}

	// Pick Claude model/effort/permission and attach a file, then send first message.
	if err := m.chooseModel(s, "claude-opus"); err != nil {
		t.Fatal(err)
	}
	if err := m.chooseEffort(m.draftSnapshot(), "max"); err != nil {
		t.Fatal(err)
	}
	m.setPermission(nil, m.draftSnapshot(), agent.PermissionAuto)
	m.attach(draftSessionID, []string{filepath.Join(dir, "main.go")})
	*m.draft(draftSessionID) = "Review architecture"
	m.newSession.worktree = false

	if err := m.sendComposed(draftSessionID); err != nil {
		t.Fatalf("sendComposed draft: %v", err)
	}
	tt.Frame()

	reqs := core.requests
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v, want 1", reqs)
	}
	got := reqs[0]
	if got.Provider != agent.Claude || got.Cwd != dir || got.Model != "claude-opus" ||
		got.Effort != "max" || got.ServiceTier != "" || !got.PlanMode || got.Permission != agent.PermissionAuto {
		t.Fatalf("unexpected materialized NewSessionRequest: %+v", got)
	}
	if len(core.sent) != 1 || core.sent[0].sessionID != "new-1" || core.sent[0].text != "Review architecture" || len(core.sent[0].files) != 1 {
		t.Fatalf("sent = %+v", core.sent)
	}
	if m.newSession.open {
		t.Fatal("draft should close after materialization")
	}
	if sel, _ := m.Selected(); sel.ID != "new-1" {
		t.Fatalf("selected = %q, want new-1", sel.ID)
	}
}

func TestDraftSessionWorktreeErrorKeepsPromptAndAttachments(t *testing.T) {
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
	*m.draft(draftSessionID) = "Fix bug in parser"
	m.attach(draftSessionID, []string{filepath.Join(dir, "parser.go")})

	err := m.sendComposed(draftSessionID)
	if !errors.Is(err, errDraftCreating) {
		t.Fatalf("expected errDraftCreating, got %v", err)
	}
	if !m.newSession.creating || len(jobs) != 1 {
		t.Fatalf("creating=%v jobs=%d", m.newSession.creating, len(jobs))
	}
	jobs[0]()
	posted[0]()

	if m.newSession.creating {
		t.Fatal("creating should clear on error")
	}
	if m.newSession.problem != locales.NewSessionNotRepo() {
		t.Fatalf("problem = %q, want %q", m.newSession.problem, locales.NewSessionNotRepo())
	}
	// Prompt and attachments must remain intact so user can turn off Worktree and retry.
	if *m.draft(draftSessionID) != "Fix bug in parser" || len(m.attached[draftSessionID]) != 1 {
		t.Fatalf("draft/attachments lost on worktree error: text=%q files=%v", *m.draft(draftSessionID), m.attached[draftSessionID])
	}

	// Disable worktree and retry -> succeeds cleanly.
	core.notRepo = false
	m.newSession.worktree = false
	if err := m.sendComposed(draftSessionID); err != nil {
		t.Fatalf("retry sendComposed: %v", err)
	}
	if len(core.sent) != 1 || core.sent[0].text != "Fix bug in parser" || len(core.sent[0].files) != 1 {
		t.Fatalf("retry sent = %+v", core.sent)
	}
}

func TestDraftSessionCloseAndEscapeLeaveNoGhostSession(t *testing.T) {
	core := newFakeCore()
	dir := t.TempDir()
	m := NewModel(core)
	m.home = dir
	tt := newTester(t, m)

	orig, _ := m.Selected()
	m.openNewSessionAt(dir)
	tt.Frame()
	if sel, _ := m.Selected(); sel.ID != draftSessionID {
		t.Fatalf("selected = %q, want draft", sel.ID)
	}

	// Pressing Escape in empty focused draft composer closes draft and restores previous session.
	if err := tt.Click(locales.DraftPlaceholder(providerName(agent.Codex))); err != nil {
		t.Fatalf("focus draft composer: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.newSession.open {
		t.Fatal("expected Escape in empty draft to close draft")
	}
	if sel, _ := m.Selected(); sel.ID != orig.ID {
		t.Fatalf("selected after Esc = %q, want %q", sel.ID, orig.ID)
	}
	if len(core.control().created) != 0 {
		t.Fatalf("closing draft must create 0 sessions, got %+v", core.control().created)
	}

	// Clicking Close button in draft header also restores previous session.
	m.openNewSessionAt(dir)
	tt.Frame()
	if err := tt.Click(locales.DraftClose()); err != nil {
		t.Fatalf("click close draft: %v", err)
	}
	tt.Frame()
	if m.newSession.open || len(core.control().created) != 0 {
		t.Fatalf("draft open=%v created=%v", m.newSession.open, core.control().created)
	}
}
