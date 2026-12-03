package view

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// waitingCore has the Codex session waiting on a command approval.
func waitingCore() *fakeCore {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[1] = sessions[1].WithStatus(agent.StatusWaiting, time.Time{}).WithApproval(agent.Approval{
		ID: "a1", Kind: agent.ApprovalCommand, Title: "rm -rf build", Detail: "clean the build",
		Options: []agent.Decision{agent.Allow, agent.DenyAndStop},
	})
	core.replace(sessions)
	return core
}

func TestApprovalCardAnswersWithTheClickedDecision(t *testing.T) {
	core := waitingCore()
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	for _, want := range []string{locales.ApprovalCommand(), "rm -rf build", "clean the build", locales.ApprovalAllow(), locales.ApprovalDenyStop()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if hasExactText(tt, locales.ApprovalDeny()) || hasExactText(tt, locales.ApprovalAllowSession()) {
		t.Error("shows decisions the request does not offer")
	}
	if err := tt.Click(locales.ApprovalDenyStop()); err != nil {
		t.Fatal(err)
	}
	got := core.control().responses
	if len(got) != 1 || got[0] != (response{"s-codex", "a1", agent.DenyAndStop}) {
		t.Fatalf("responses = %+v", got)
	}
}

func TestApprovalFailureIsShown(t *testing.T) {
	core := waitingCore()
	core.failControls(errors.New("token=secret"))
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	if err := tt.Click(locales.ApprovalAllow()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.ApprovalFailed()) || tt.HasText("token=secret") {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

func TestStopButtonInterruptsABusySession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	if tt.HasText(locales.ComposerStop()) {
		t.Fatal("an idle session has no stop button")
	}
	m.Select("s-codex")
	tt.Frame()
	if err := tt.Click(locales.ComposerStop()); err != nil {
		t.Fatal(err)
	}
	if got := core.control().interrupts; len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("interrupts = %v", got)
	}
}

func TestNewSessionDialogCreatesASession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	dir := t.TempDir()
	m.home = dir
	tt := newTester(t, m)
	if err := tt.Click(locales.SidebarNewSession()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Codex") || !tt.HasText("Claude") || !tt.HasText(locales.DraftWorktreeShort()) {
		t.Fatalf("draft composer texts = %q", tt.Texts())
	}
	// Opening a draft does not materialize a session until the first message is sent.
	if got := core.control().created; len(got) != 0 {
		t.Fatalf("draft should not create session prematurely: %+v", got)
	}
	if s, ok := m.Selected(); !ok || s.ID != draftSessionID {
		t.Fatalf("selected = %q (%v), want draft", s.ID, ok)
	}
	*m.draft(draftSessionID) = "hello world"
	if err := m.sendComposed(draftSessionID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got := core.control().created
	if len(got) != 1 || got[0] != (created{agent.Codex, dir, ""}) {
		t.Fatalf("created = %+v", got)
	}
	if s, _ := m.Selected(); s.ID != "new-1" {
		t.Fatalf("selected = %q", s.ID)
	}
	if len(core.sent) != 1 || core.sent[0].sessionID != "new-1" || core.sent[0].text != "hello world" {
		t.Fatalf("sent = %+v", core.sent)
	}
	if m.newSession.open {
		t.Fatal("the draft closes once the session exists")
	}
}

func TestNewSessionRefusesAMissingFolder(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.openNewSession()
	m.newSession.cwd = "relative/path"
	if m.createSession() {
		t.Fatal("a relative folder is refused")
	}
	m.newSession.cwd = t.TempDir() + "/missing"
	if m.createSession() || m.newSession.problem != locales.NewSessionFolderInvalid() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
	if len(core.control().created) != 0 {
		t.Fatal("nothing should be created")
	}
	core.failControls(errors.New("boom"))
	m.newSession.cwd = t.TempDir()
	if m.createSession() || m.newSession.problem != locales.NewSessionFailed() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
}

func TestNewSessionOffersOnlyAvailableAgents(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.home = t.TempDir()
	m.openNewSession()
	if !m.createSession() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
	if got := core.control().created; got[0].provider != agent.Claude {
		t.Fatalf("created = %+v", got)
	}
	core.providers = []agent.Provider{}
	m.openNewSession()
	if m.createSession() || m.newSession.problem != locales.NewSessionNoAgents() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
}

func TestChoosingAFolderFillsItIn(t *testing.T) {
	m := NewModel(newFakeCore())
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.pickFolder = func() (string, error) { return "/picked", nil }
	m.openNewSession()
	m.chooseFolder()
	if m.newSession.cwd != "/picked" || m.newSession.picking {
		t.Fatalf("form = %+v", m.newSession)
	}
	m.pickFolder = func() (string, error) { return "", nil }
	m.chooseFolder()
	if m.newSession.cwd != "/picked" {
		t.Fatal("canceling the picker keeps the folder")
	}
}

func TestNotesAreWordedByCode(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0] = sessions[0].
		WithItem(agent.Item{ID: "n1", Kind: agent.ItemNote, Code: agent.NoteDisconnected}).
		WithItem(agent.Item{ID: "n2", Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "usage limit reached"}).
		WithItem(agent.Item{ID: "n3", Kind: agent.ItemNote, Code: agent.NoteSendFailed}).
		WithItem(agent.Item{ID: "n4", Kind: agent.ItemNote, Code: agent.NoteNotSent})
	core.replace(sessions)
	tt := newTester(t, NewModel(core))
	for _, want := range []string{locales.NoteDisconnected(), locales.NoteAgentError(), "usage limit reached", locales.NoteSendFailed(), locales.NoteNotSent()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestFollowCoalescesChanges(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var timers []func()
	m.after = func(d time.Duration, f func()) {
		if d != coalesceDelay {
			t.Errorf("delay = %v", d)
		}
		timers = append(timers, f)
	}
	posts := 0
	cancel := m.Follow(func(fn func()) { posts++; fn() })
	defer cancel()
	for i := 0; i < 5; i++ {
		core.changed()
	}
	if len(timers) != 1 || posts != 0 {
		t.Fatalf("timers = %d, posts = %d", len(timers), posts)
	}
	timers[0]()
	if posts != 1 {
		t.Fatalf("posts = %d", posts)
	}
	core.changed()
	if len(timers) != 2 {
		t.Fatal("a change after the frame schedules another")
	}
}

// hasExactText reports whether some text on screen is exactly s; HasText
// also matches longer texts holding s.
func hasExactText(tt *ui.Tester, s string) bool {
	for _, text := range tt.Texts() {
		if text == s {
			return true
		}
	}
	return false
}

func TestApprovalCardListsTheAccessItGrants(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[1] = sessions[1].WithStatus(agent.StatusWaiting, time.Time{}).WithApproval(agent.Approval{
		ID: "p1", Kind: agent.ApprovalPermissions,
		Access:  []agent.Access{{Kind: agent.AccessNetwork}, {Kind: agent.AccessWrite, Path: "/"}},
		Options: []agent.Decision{agent.Allow, agent.Deny},
	}).WithApproval(agent.Approval{
		ID: "p2", Kind: agent.ApprovalTerminalInput, Title: "python3", Options: []agent.Decision{agent.Deny}, Partial: true,
	})
	core.replace(sessions)
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	for _, want := range []string{
		locales.ApprovalAlsoGrants(), locales.AccessNetwork(), locales.AccessWrite("/"),
		locales.ApprovalTerminalInput(), locales.ApprovalUnreadable(),
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestAnsweringASettledApprovalIsNotAnError(t *testing.T) {
	core := waitingCore()
	core.failControls(agent.ErrNoApproval)
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	if err := tt.Click(locales.ApprovalAllow()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(locales.ApprovalFailed()) {
		t.Fatal("an approval that no longer waits needs no error")
	}
}

func TestAWorktreeOutsideARepositoryIsExplained(t *testing.T) {
	core := newFakeCore()
	core.notRepo = true
	m := NewModel(core)
	m.home = t.TempDir()
	m.openNewSession()
	m.newSession.worktree = true
	if m.createSession() || m.newSession.problem != locales.NewSessionNotRepo() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
	m.newSession.worktree = false
	if !m.createSession() {
		t.Fatalf("without a worktree it starts: %q", m.newSession.problem)
	}
}

func TestAWorktreeSessionIsMadeOffTheMainThread(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.home = t.TempDir()
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	m.openNewSession()
	m.newSession.worktree = true
	if !m.createSession() || !m.newSession.creating || len(jobs) != 1 {
		t.Fatalf("creating = %v, jobs %d", m.newSession.creating, len(jobs))
	}
	tt := newTester(t, m)
	if !tt.HasText(locales.NewSessionCreating()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
	if !m.createSession() || len(jobs) != 1 {
		t.Fatal("a second click makes no second session")
	}
	jobs[0]()
	if len(posted) != 1 || !m.newSession.creating {
		t.Fatal("the result comes back on the main thread")
	}
	posted[0]()
	if m.newSession.open || m.newSession.creating || m.selected == "s-codex" {
		t.Fatalf("form = %+v, selected %q", m.newSession, m.selected)
	}
}

func TestCreateProblemsAreWorded(t *testing.T) {
	cases := map[error]string{
		app.ErrNotRepo:          locales.NewSessionNotRepo(),
		app.ErrNoCommits:        locales.NewSessionNoCommits(),
		errors.New("disk full"): locales.NewSessionFailed(),
	}
	for err, want := range cases {
		if got := createProblem(err); got != want {
			t.Errorf("%v = %q", err, got)
		}
	}
}
