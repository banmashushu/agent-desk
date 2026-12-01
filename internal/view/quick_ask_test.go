package view

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// TestQuickAskIgnoresACancelledDialogsPermission keeps a permission picked
// in a new-session dialog that was then cancelled out of Quick Ask: Quick
// Ask starts its session with the settings' default for the agent.
func TestQuickAskIgnoresACancelledDialogsPermission(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.ClaudePermission = agent.PermissionPlan
	if err := r.store.Save(next); err != nil {
		t.Fatal(err)
	}
	r.core.providers = []agent.Provider{agent.Claude}
	r.m.home = t.TempDir()

	// The user picks a freer permission in the dialog, then cancels it.
	r.m.openNewSession()
	r.m.newSession.permission, r.m.newSession.permissionOf = string(agent.PermissionAuto), agent.Claude
	r.m.newSession.open = false

	r.m.PrepareQuickAsk()
	r.m.quickAsk.prompt = "Explain the build"
	r.m.launchQuickAsk(QuickAskHooks{})
	reqs := r.core.requests
	if len(reqs) != 1 || reqs[0].Provider != agent.Claude || reqs[0].Permission != agent.PermissionPlan {
		t.Fatalf("requests = %+v", reqs)
	}
}

// TestQuickAskWithoutSettingsUsesTheAgentsDefault falls back to the agent's
// own default when there are no settings, whatever a dialog left behind.
func TestQuickAskWithoutSettingsUsesTheAgentsDefault(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Codex}
	m := NewModel(core)
	m.home = t.TempDir()
	m.newSession.permission, m.newSession.permissionOf = string(agent.PermissionAuto), agent.Codex

	m.PrepareQuickAsk()
	m.quickAsk.prompt = "Explain the build"
	m.launchQuickAsk(QuickAskHooks{})
	if len(core.requests) != 1 || core.requests[0].Permission != agent.DefaultPermission(agent.Codex) {
		t.Fatalf("requests = %+v", core.requests)
	}
}

// TestQuickAskUsesTheProjectsPermission starts a Quick Ask in a saved
// project that sets Plan with Plan, not the settings' global default, as
// a new session made from the dialog for that folder would.
func TestQuickAskUsesTheProjectsPermission(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.ClaudePermission = agent.PermissionAsk
	if err := r.store.Save(next); err != nil {
		t.Fatal(err)
	}
	envs, err := config.OpenEnvironments(filepath.Join(t.TempDir(), "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	if _, err := envs.Save(config.Environment{Path: project, Permission: agent.PermissionPlan}); err != nil {
		t.Fatal(err)
	}
	r.m.settings.hooks.Environments = envs
	r.core.providers = []agent.Provider{agent.Claude}
	r.m.home = t.TempDir()

	r.m.PrepareQuickAsk()
	r.m.quickAsk.provider = agent.Claude
	r.m.quickAsk.cwd = project
	r.m.quickAsk.prompt = "Explain the build"
	r.m.launchQuickAsk(QuickAskHooks{})
	reqs := r.core.requests
	if len(reqs) != 1 || reqs[0].Permission != agent.PermissionPlan {
		t.Fatalf("requests = %+v", reqs)
	}
}

// TestAnEarlierQuickAskLeavesTheReopenedWindowAlone sends a prompt, closes
// and reopens the window before it lands, and types a second prompt: the
// first launch must not clear the new draft, close the window or jump to
// its session. Its session is still made, and a toast says so.
func TestAnEarlierQuickAskLeavesTheReopenedWindowAlone(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.home = t.TempDir()
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }
	var opened []string
	closes := 0
	hooks := QuickAskHooks{
		Close:       func() { closes++ },
		OpenSession: func(id string) { opened = append(opened, id) },
	}
	view := func(c *ui.Context) { m.QuickAskView(c, hooks) }

	m.PrepareQuickAsk()
	first := ui.NewTester(view, 640, 330)
	m.quickAsk.prompt = "First question"
	first.Frame()
	if err := first.Click(locales.QuickAskSend()); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("launches = %d", len(pending))
	}

	// The window is closed and opened again, and a second prompt typed.
	m.PrepareQuickAsk()
	second := ui.NewTester(view, 640, 330)
	second.Frame()
	second.Type("Second question")
	if m.quickAsk.prompt != "Second question" {
		t.Fatalf("draft = %q", m.quickAsk.prompt)
	}
	selected := m.selected

	pending[0]() // the first launch lands now
	second.Frame()
	firstID := m.sessions[0].ID // it shows in the sidebar
	if m.quickAsk.prompt != "Second question" || m.quickAsk.launching {
		t.Fatalf("the earlier launch touched the new draft: %q launching=%v", m.quickAsk.prompt, m.quickAsk.launching)
	}
	if len(opened) != 0 || closes != 0 || m.selected != selected {
		t.Fatalf("the earlier launch moved the window: opened=%v closes=%d selected=%q", opened, closes, m.selected)
	}
	if sent := core.sentMessages(); len(sent) != 1 || sent[0].text != "First question" {
		t.Fatalf("sent = %+v", sent)
	}
	if len(m.toasts) != 1 || m.toasts[0].Type != feedback.ToastSuccess {
		t.Fatalf("toasts = %+v", m.toasts)
	}

	// The second prompt still goes out and opens its own session.
	if err := second.Click(locales.QuickAskSend()); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("launches = %d", len(pending))
	}
	pending[1]()
	if len(opened) != 1 || opened[0] != m.sessions[0].ID || opened[0] == firstID || m.quickAsk.prompt != "" {
		t.Fatalf("opened=%v draft=%q", opened, m.quickAsk.prompt)
	}
}

// TestAFailedEarlierQuickAskSaysSoInAToast reports an earlier launch that
// failed after the window was reopened in a toast, not in the new window.
func TestAFailedEarlierQuickAskSaysSoInAToast(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.home = t.TempDir()
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }

	m.PrepareQuickAsk()
	m.quickAsk.prompt = "First question"
	m.launchQuickAsk(QuickAskHooks{})
	m.PrepareQuickAsk()
	m.quickAsk.prompt = "Second question"
	core.failControls(errors.New("the agent would not start"))
	pending[0]()
	if m.quickAsk.problem != "" || m.quickAsk.prompt != "Second question" {
		t.Fatalf("problem=%q draft=%q", m.quickAsk.problem, m.quickAsk.prompt)
	}
	if len(m.toasts) != 1 || m.toasts[0].Type != feedback.ToastError || m.toasts[0].Title != locales.NewSessionFailed() {
		t.Fatalf("toasts = %+v", m.toasts)
	}
}

// TestAQuickAskThatFailsAfterTheWindowClosedSaysSoInAToast shows a failed
// launch whose window was closed meanwhile, as with Escape right after
// Enter: the window's own error line is no longer on screen.
func TestAQuickAskThatFailsAfterTheWindowClosedSaysSoInAToast(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.home = t.TempDir()
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }

	m.PrepareQuickAsk()
	m.quickAsk.prompt = "First question"
	m.launchQuickAsk(QuickAskHooks{})
	m.QuickAskClosed()
	core.failControls(errors.New("the agent would not start"))
	pending[0]()
	if len(m.toasts) != 1 || m.toasts[0].Type != feedback.ToastError {
		t.Fatalf("toasts = %+v, problem = %q", m.toasts, m.quickAsk.problem)
	}
}
