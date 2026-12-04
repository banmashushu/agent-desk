package view

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type settingsRig struct {
	core      *fakeCore
	m         *Model
	store     *config.Store
	locales   []string
	relaunchs int
}

func newSettingsRig(t *testing.T) *settingsRig {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &settingsRig{core: newFakeCore(), store: store}
	r.m = NewModel(r.core)
	r.m.background = func(f func()) { f() }
	r.m.post = func(f func()) { f() }
	r.m.UseSettings(Settings{
		Store:     store,
		InUse:     config.Tools{Claude: "/opt/bin/claude", Git: "/usr/bin/git"},
		Relaunch:  func() { r.relaunchs++ },
		Locale:    func() string { return "" },
		SetLocale: func(tag string) { r.locales = append(r.locales, tag) },
	})
	return r
}

func openSettingsPage(t *testing.T, r *settingsRig) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(r.m.Root, 1280, 2400) // tall enough for the whole page
	if err := tt.Click(locales.SettingsTitle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return tt
}

func TestTheSettingsPageOpensAndCloses(t *testing.T) {
	r := newSettingsRig(t)
	tt := openSettingsPage(t, r)
	for _, want := range []string{locales.SettingsGeneral(), locales.SettingsAgentsTitle(), locales.SettingsNewSessions(), locales.SettingsNotifications(),
		locales.SettingsWorktrees(), locales.SettingsWorktreesEmpty()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	// Expand Claude card to verify the in-use path is shown inside its unified profile drawer.
	if err := tt.Click(locales.SettingsAgentsConfigure() + " Claude"); err != nil {
		t.Fatalf("expand Claude card: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsToolInUse("/opt/bin/claude")) {
		t.Errorf("missing %q in expanded Claude drawer", locales.SettingsToolInUse("/opt/bin/claude"))
	}
	if err := tt.Click(locales.SettingsBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.settingsOpen || !tt.HasText("Refactored and tested.") {
		t.Fatal("back shows the session again")
	}
	r.m.OpenSettings()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if r.m.settingsOpen {
		t.Fatal("Escape closes the settings")
	}
}

func TestWithoutSettingsThereIsNoPage(t *testing.T) {
	m := NewModel(newFakeCore())
	m.OpenSettings()
	tt := newTester(t, m)
	if m.settingsOpen || tt.HasText(locales.SettingsGeneral()) {
		t.Fatal("a window without settings showed a page")
	}
}

func TestSwitchesAreKeptAtOnce(t *testing.T) {
	r := newSettingsRig(t)
	tt := openSettingsPage(t, r)
	for _, label := range []string{locales.SettingsWorktree(), locales.SettingsNotifyApprovals()} {
		flip(t, tt, label)
	}
	got := r.store.Get()
	if !got.Worktree || got.Notify.Approvals || !got.Notify.Finished {
		t.Fatalf("saved = %+v", got)
	}
}

func TestChoosingALanguageSwitchesIt(t *testing.T) {
	r := newSettingsRig(t)
	r.m.OpenSettings()
	r.m.settings.language = "zh-Hans"
	r.m.chooseLanguage("")
	r.m.chooseLanguage("zh-Hans") // no change, no call
	if len(r.locales) != 1 || r.locales[0] != "zh-Hans" {
		t.Fatalf("locales = %v", r.locales)
	}
	if opts := languageOptions(); len(opts) != 3 || opts[0].Value != "" {
		t.Fatalf("options = %+v", opts)
	}
}

func TestProgramPathsAreCheckedThenKept(t *testing.T) {
	r := newSettingsRig(t)
	tt := openSettingsPage(t, r)
	if err := tt.Click(locales.SettingsAgentsConfigure() + " Codex"); err != nil {
		t.Fatalf("expand Codex card: %v", err)
	}
	tt.Frame()
	clickRole(t, tt, ui.RoleTextField, "Codex")
	tt.Type("codex")
	if err := tt.Click(locales.SettingsToolSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsToolNotAbsolute()) || r.store.Get().Tools.Codex != "" {
		t.Fatalf("a relative path was kept: %+v", r.store.Get().Tools)
	}
	prog := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		prog += ".cmd"
	}
	os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755)
	r.m.settings.tools.Codex = prog
	if err := tt.Click(locales.SettingsToolSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.store.Get().Tools.Codex != prog || !tt.HasText(locales.SettingsRestartHint()) {
		t.Fatalf("saved = %+v", r.store.Get().Tools)
	}
	if err := tt.Click(locales.SettingsRestart()); err != nil {
		t.Fatal(err)
	}
	if r.relaunchs != 1 {
		t.Fatal("restart did not relaunch")
	}
}

func TestToolProblemsAreWorded(t *testing.T) {
	cases := map[error]string{
		config.ErrNotAbsolute: locales.SettingsToolNotAbsolute(),
		config.ErrNotFound:    locales.SettingsToolMissing(),
		config.ErrNotProgram:  locales.SettingsToolNotProgram(),
	}
	for err, want := range cases {
		if got := toolProblem(err); got != want {
			t.Errorf("toolProblem(%v) = %q", err, got)
		}
	}
}

func TestAFailedSaveSaysSo(t *testing.T) {
	r := newSettingsRig(t)
	r.m.settings.hooks.Store = failingStore{r.store}
	tt := openSettingsPage(t, r)
	flip(t, tt, locales.SettingsWorktree())
	tt.Frame()
	if !tt.HasText(locales.SettingsSaveFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
	r.m.saveTools()
	if r.m.settings.failure != locales.SettingsSaveFailed() {
		t.Fatal("a failed tools save is not reported")
	}
}

type failingStore struct{ *config.Store }

func (failingStore) Save(config.Settings) error { return errors.New("disk full") }

func wtInfo(path string, dirty bool, session string) app.WorktreeInfo {
	return app.WorktreeInfo{Entry: gitx.Entry{Worktree: gitx.Worktree{Path: path, Branch: "agent-desk/" + filepath.Base(path)}, Dirty: dirty}, SessionID: session, Session: session}
}

func TestUnusedWorktreesAreCleanedAfterAYes(t *testing.T) {
	r := newSettingsRig(t)
	stray := wtInfo("/wt/stray", false, "")
	stray.Stray = true
	r.core.worktrees = []app.WorktreeInfo{wtInfo("/wt/used", false, "Claude task"), wtInfo("/wt/dirty", true, ""), wtInfo("/wt/free", false, ""), stray}
	tt := openSettingsPage(t, r)
	for _, want := range []string{"used", "agent-desk/free", locales.SettingsWorktreeInUse("Claude task"), locales.SettingsWorktreeDirty(), locales.SettingsWorktreeUnused(), locales.SettingsWorktreeDetached()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	clean := locales.SettingsWorktreesClean("1")
	if err := tt.Click(clean); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if r.core.cleaned != 0 || !r.m.settings.confirmingClean {
		t.Fatal("cleaned without asking")
	}
	if err := tt.Click(locales.SettingsWorktreesConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if r.core.cleaned != 1 || len(r.m.settings.worktrees) != 3 {
		t.Fatalf("cleaned %d, left %+v", r.core.cleaned, r.m.settings.worktrees)
	}
	if !tt.HasText(locales.SettingsWorktreesCleaned("1")) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

func TestAFailedWorktreeReadSaysSo(t *testing.T) {
	r := newSettingsRig(t)
	r.core.wtErr = errors.New("git broke")
	tt := openSettingsPage(t, r)
	if !tt.HasText(locales.SettingsWorktreesReadFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
	r.core.worktrees = []app.WorktreeInfo{wtInfo("/wt/free", false, "")}
	r.m.cleanWorktrees()
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.SettingsWorktreesCleanFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

func TestNewSessionsStartFromTheSettings(t *testing.T) {
	r := newSettingsRig(t)
	next := r.store.Get()
	next.Worktree, next.CodexPermission, next.ClaudePermission = true, agent.PermissionAsk, agent.PermissionPlan
	r.store.Save(next)
	r.m.home = t.TempDir()
	r.m.openNewSession()
	if !r.m.newSession.worktree {
		t.Fatalf("form = %+v", r.m.newSession)
	}
	tt := newTester(t, r.m)
	if !tt.HasText(locales.PermissionAsk()) {
		t.Fatalf("the dialog shows Codex's default permission: %q", tt.Texts())
	}
	r.m.newSession.worktree = false
	r.m.createSession()
	r.m.openNewSession()
	r.m.newSession.worktree, r.m.newSession.provider = false, 1 // Claude
	r.m.createSession()
	r.m.openNewSession()
	r.m.newSession.permission, r.m.newSession.permissionOf = string(agent.PermissionEdit), agent.Claude
	r.m.newSession.provider = 1
	r.m.createSession()
	reqs := r.core.requests
	if len(reqs) != 3 || reqs[0].Permission != agent.PermissionAsk || reqs[0].Provider != agent.Codex ||
		reqs[1].Permission != agent.PermissionPlan || reqs[1].Provider != agent.Claude || reqs[2].Permission != agent.PermissionEdit {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestTheSettingsChooseEachAgentsStartingPermission(t *testing.T) {
	r := newSettingsRig(t)
	tt := openSettingsPage(t, r)
	// Installed built-ins show permission summaries on their cards and full pickers when expanded.
	if err := tt.Click(locales.SettingsAgentsConfigure() + " Codex"); err != nil {
		t.Fatalf("expand Codex: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SettingsAgentsConfigure() + " Claude"); err != nil {
		t.Fatalf("expand Claude: %v", err)
	}
	tt.Frame()
	for _, want := range []string{locales.SettingsCodexPermission(), locales.SettingsClaudePermission(), locales.PermissionEdit(), locales.PermissionAsk()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	// Uninstalled Antigravity folds into the "Not installed" drawer instead of cluttering active cards.
	if !tt.HasText(locales.SettingsAgentsNotInstalled("1")) {
		t.Errorf("expected uninstalled Antigravity folded into Not installed (1); texts = %q", tt.Texts())
	}
}

// flip clicks the switch labelled label.
func flip(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	clickRole(t, tt, ui.RoleSwitch, label)
	tt.Frame()
}

// clickRole clicks the element of role r labelled label.
func clickRole(t *testing.T, tt *ui.Tester, r ui.Role, label string) {
	t.Helper()
	el, ok := tt.AccessByRole(r, label)
	if !ok {
		t.Fatalf("no %v %q", r, label)
	}
	tt.ClickAt(el.Bounds.X+el.Bounds.W/2, el.Bounds.Y+el.Bounds.H/2)
}
