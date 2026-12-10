package view

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
)

func TestMainRelayCapsPendingAndDropsOldest(t *testing.T) {
	var r mainRelay
	unfollow := r.follow(func(fn func()) { fn() })
	unfollow()

	if !r.isFollowed() {
		t.Fatal("expected relay to remember it was followed after unfollow")
	}
	if r.tryRun(func() {}) {
		t.Fatal("tryRun should return false while no window is attached")
	}

	total := maxRelayPending + 25
	for i := 0; i < total; i++ {
		idx := i
		if !r.run(func() { _ = idx }) {
			t.Fatalf("run(%d) returned false after follow", i)
		}
	}

	r.mu.Lock()
	pendingLen := len(r.pending)
	r.mu.Unlock()
	if pendingLen != maxRelayPending {
		t.Fatalf("pending len = %d, want cap %d", pendingLen, maxRelayPending)
	}

	var ran []int
	var r2 mainRelay
	u2 := r2.follow(func(fn func()) { fn() })
	u2()
	for i := 0; i < total; i++ {
		idx := i
		r2.run(func() { ran = append(ran, idx) })
	}
	r2.follow(func(fn func()) { fn() })
	if len(ran) != maxRelayPending {
		t.Fatalf("drained count = %d, want %d", len(ran), maxRelayPending)
	}
	if ran[0] != total-maxRelayPending || ran[len(ran)-1] != total-1 {
		t.Fatalf("drained range = [%d..%d], want [%d..%d]", ran[0], ran[len(ran)-1], total-maxRelayPending, total-1)
	}
}

func TestInitWorkflowRunsDispatchesThroughFollowEvenAfterUseSettings(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}
	core := newFakeCore()
	m := NewModel(core)

	var sub func(wfengine.RunRecord)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Subscribe: func(fn func(wfengine.RunRecord)) func() {
				sub = fn
				return func() { sub = nil }
			},
		},
	})
	if sub == nil {
		t.Fatal("expected UseSettings to subscribe to workflow runs")
	}

	// Follow is called AFTER UseSettings, matching newShell -> openWindow order.
	var mu sync.Mutex
	var posted []func()
	unfollow := m.Follow(func(fn func()) {
		mu.Lock()
		posted = append(posted, fn)
		mu.Unlock()
	})

	// Emit from a background goroutine: MUST be queued to win.Update, never mutated directly.
	var bgDone sync.WaitGroup
	bgDone.Add(1)
	go func() {
		defer bgDone.Done()
		sub(wfengine.RunRecord{ID: "run-1", WorkflowName: "Deploy", Status: wfengine.RunRunning})
	}()
	bgDone.Wait()

	if len(m.wfCanvas.runs) != 0 {
		t.Fatalf("workflow subscriber mutated model directly on background goroutine: %+v", m.wfCanvas.runs)
	}
	mu.Lock()
	if len(posted) != 1 {
		mu.Unlock()
		t.Fatalf("posted count = %d, want 1", len(posted))
	}
	fn := posted[0]
	posted = nil
	mu.Unlock()

	fn()
	if len(m.wfCanvas.runs) != 1 || m.wfCanvas.runs[0].ID != "run-1" {
		t.Fatalf("runs after main-thread flush = %+v, want run-1", m.wfCanvas.runs)
	}

	// Close window (unfollow): background update must queue in relay, not run directly.
	unfollow()
	bgDone.Add(1)
	go func() {
		defer bgDone.Done()
		sub(wfengine.RunRecord{ID: "run-2", WorkflowName: "Test", Status: wfengine.RunDone})
	}()
	bgDone.Wait()
	if len(m.wfCanvas.runs) != 1 {
		t.Fatalf("closed-window workflow update ran on background goroutine: %+v", m.wfCanvas.runs)
	}

	// Reopen window: queued update flushes onto the new window's Update callback.
	var flushed int
	m.Follow(func(fn func()) {
		flushed++
		fn()
	})
	if flushed != 1 || len(m.wfCanvas.runs) != 2 {
		t.Fatalf("reopen flush = %d, runs = %+v, want 1 flush and 2 runs", flushed, m.wfCanvas.runs)
	}
}

func TestQuickAskDoesNotWedgeWhenMainWindowClosed(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.home = t.TempDir()

	// Main window opened and then closed: relay remembers followed, post is nil.
	mainPosted := 0
	unfollow := m.Follow(func(fn func()) {
		mainPosted++
		fn()
	})
	unfollow()

	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }

	var onMainCalls atomic.Int32
	m.quickAsk.runOnMain = func(fn func()) {
		onMainCalls.Add(1)
		fn()
	}

	var opened []string
	hooks := QuickAskHooks{
		OpenSession: func(id string) { opened = append(opened, id) },
	}
	m.PrepareQuickAsk()
	m.quickAsk.prompt = "Run tests"
	m.launchQuickAsk(hooks)
	if !m.quickAsk.launching {
		t.Fatal("expected launching = true while background send is in flight")
	}
	if len(pending) != 1 {
		t.Fatalf("background tasks = %d, want 1", len(pending))
	}

	pending[0]()
	if m.quickAsk.launching {
		t.Fatal("Quick Ask wedged at launching = true while main window was closed")
	}
	if onMainCalls.Load() != 1 {
		t.Fatalf("runOnMain calls = %d, want 1", onMainCalls.Load())
	}
	if len(opened) != 1 {
		t.Fatalf("opened sessions = %v, want 1", opened)
	}
	if mainPosted != 0 {
		t.Fatalf("closed main window should not receive posts, got %d", mainPosted)
	}
}

func TestRefreshPrunesGoneSessionTerminalsAndMaps(t *testing.T) {
	now := time.Now()
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "live", Title: "Live", Cwd: "/src/a", Provider: agent.Claude, UpdatedAt: now},
		{ID: "gone", Title: "Gone", Cwd: "/src/b", Provider: agent.Codex, UpdatedAt: now},
	})
	m := NewModel(core)

	var termCanceled, sugCanceled bool
	m.ptyTerms = map[string]*ptySessionState{
		"live": {tabs: []*ptyTab{{id: 1}}},
		"gone": {tabs: []*ptyTab{{id: 1}}},
	}
	m.terms = map[string]*termState{
		"live": {lines: []string{"ok"}},
		"gone": {lines: []string{"old"}, cancel: func() { termCanceled = true }},
	}
	m.patches = map[string]parsed{
		"live": {text: "diff live"},
		"gone": {text: "diff gone"},
	}
	m.suggestions = map[string]*sugState{
		"live": {text: "keep"},
		"gone": {text: "drop", cancel: func() { sugCanceled = true }},
	}
	m.diffComments = map[string][]diffComment{
		"live": {{ID: "c1", Body: "keep"}},
		"gone": {{ID: "c2", Body: "drop"}},
	}
	m.diffReviewed = map[string]map[string]bool{
		"live": {"a.go": true},
		"gone": {"b.go": true},
	}
	m.replyTranslations = map[string]*replyTranslation{
		rowKey("live", "i1"): {text: "keep"},
		rowKey("gone", "i2"): {text: "drop"},
	}
	m.replyAnnotations = map[string][]replyAnnotation{
		"live": {{id: "a1", note: "keep"}},
		"gone": {{id: "a2", note: "drop"}},
	}
	m.seen["live"] = now
	m.seen["gone"] = now
	m.historyIdx["live"] = 2
	m.historyIdx["gone"] = 3
	m.transcriptLimit = map[string]int{
		"live": 80,
		"gone": 120,
	}

	// Remove "gone" from core sessions and refresh.
	core.replace([]agent.Snapshot{
		{ID: "live", Title: "Live", Cwd: "/src/a", Provider: agent.Claude, UpdatedAt: now},
	})
	m.Refresh()

	if !termCanceled {
		t.Fatal("expected gone session term cancel func to be called")
	}
	if !sugCanceled {
		t.Fatal("expected gone session suggestion cancel func to be called")
	}
	if _, ok := m.ptyTerms["gone"]; ok {
		t.Fatal("expected gone ptyTerms entry pruned")
	}
	if _, ok := m.terms["gone"]; ok {
		t.Fatal("expected gone terms entry pruned")
	}
	if _, ok := m.patches["gone"]; ok {
		t.Fatal("expected gone patches entry pruned")
	}
	if _, ok := m.suggestions["gone"]; ok {
		t.Fatal("expected gone suggestions entry pruned")
	}
	if _, ok := m.diffComments["gone"]; ok {
		t.Fatal("expected gone diffComments entry pruned")
	}
	if _, ok := m.diffReviewed["gone"]; ok {
		t.Fatal("expected gone diffReviewed entry pruned")
	}
	if _, ok := m.replyTranslations[rowKey("gone", "i2")]; ok {
		t.Fatal("expected gone replyTranslations entry pruned")
	}
	if _, ok := m.replyAnnotations["gone"]; ok {
		t.Fatal("expected gone replyAnnotations entry pruned")
	}
	if _, ok := m.seen["gone"]; ok {
		t.Fatal("expected gone seen entry pruned")
	}
	if _, ok := m.historyIdx["gone"]; ok {
		t.Fatal("expected gone historyIdx entry pruned")
	}
	if _, ok := m.transcriptLimit["gone"]; ok {
		t.Fatal("expected gone transcriptLimit entry pruned")
	}

	// Live entries must remain intact.
	if _, ok := m.ptyTerms["live"]; !ok {
		t.Fatal("live ptyTerms entry should remain")
	}
	if _, ok := m.terms["live"]; !ok {
		t.Fatal("live terms entry should remain")
	}
	if _, ok := m.patches["live"]; !ok {
		t.Fatal("live patches entry should remain")
	}
	if _, ok := m.suggestions["live"]; !ok {
		t.Fatal("live suggestions entry should remain")
	}
	if _, ok := m.diffComments["live"]; !ok {
		t.Fatal("live diffComments entry should remain")
	}
	if _, ok := m.diffReviewed["live"]; !ok {
		t.Fatal("live diffReviewed entry should remain")
	}
	if _, ok := m.replyTranslations[rowKey("live", "i1")]; !ok {
		t.Fatal("live replyTranslations entry should remain")
	}
	if _, ok := m.replyAnnotations["live"]; !ok {
		t.Fatal("live replyAnnotations entry should remain")
	}
	if _, ok := m.seen["live"]; !ok {
		t.Fatal("live seen entry should remain")
	}
	if _, ok := m.historyIdx["live"]; !ok {
		t.Fatal("live historyIdx entry should remain")
	}
	if _, ok := m.transcriptLimit["live"]; !ok {
		t.Fatal("live transcriptLimit entry should remain")
	}
}

func TestOnWindowClosedStopsBackgroundWorkAndWebPreview(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)

	stopCh := make(chan struct{})
	m.gitTree.autoFetchStop = stopCh
	m.gitTree.autoFetching = true

	var searchCanceled, oauthCanceled bool
	m.codeSearch.cancel = func() { searchCanceled = true }
	m.codeSearch.running = true
	m.mcpMgr.oauthActive = true
	m.mcpMgr.oauthCancel = func() { oauthCanceled = true }

	fakeWeb := &fakeWebPreviewBrowser{}
	m.webPreview.browser = fakeWeb
	m.webPreview.active = true

	m.OnWindowClosed()

	select {
	case <-stopCh:
	default:
		t.Fatal("expected OnWindowClosed to close git auto-fetch stop channel")
	}
	if m.gitTree.autoFetchStop != nil || m.gitTree.autoFetching {
		t.Fatal("expected git auto-fetch state cleared")
	}
	if !searchCanceled || m.codeSearch.running || m.codeSearch.cancel != nil {
		t.Fatal("expected code search canceled and running cleared")
	}
	if !oauthCanceled || m.mcpMgr.oauthActive || m.mcpMgr.oauthCancel != nil {
		t.Fatal("expected MCP OAuth canceled")
	}
	if m.webPreview.active || len(fakeWeb.navigated) == 0 || fakeWeb.navigated[len(fakeWeb.navigated)-1] != "about:blank" {
		t.Fatalf("expected web preview closed and blanked, active=%v navigated=%v", m.webPreview.active, fakeWeb.navigated)
	}
}

func TestMCPServerCardDynamicButtonKeysAndModalCloseCancelsOAuth(t *testing.T) {
	m, tt, st := setupMCPModalTest(t)
	entry := config.MCPServerEntry{Name: "linear", URL: "https://mcp.linear.app/mcp"}
	if err := st.Upsert(agent.Claude, entry); err != nil {
		t.Fatal(err)
	}
	m.SetMCPOAuthRunner(func(ctx context.Context, provider agent.Provider, serverName string) error {
		<-ctx.Done()
		return ctx.Err()
	})
	m.OpenMCPManager()
	m.mcpMgr.tab = connectorsTabLocal
	tt.Frame()

	// Dynamic OAuth / Sync / Remove buttons all render cleanly with distinct keys
	// even as membership changes across frames.
	if err := st.Upsert(agent.Codex, entry); err != nil {
		t.Fatal(err)
	}
	m.reloadMCPConfigs()
	tt.Frame()

	// Active OAuth cancels when the modal closes.
	var oauthCanceled bool
	m.mcpMgr.oauthActive = true
	m.mcpMgr.oauthCancel = func() { oauthCanceled = true }
	m.mcpMgr.open = false
	tt.Frame()
	if !oauthCanceled || m.mcpMgr.oauthActive {
		t.Fatal("expected closing MCP modal to cancel active OAuth flow")
	}
}

func TestCodeSearchModalCloseStopsActiveSearch(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Demo", Cwd: t.TempDir(), Provider: agent.Claude},
	})
	m := NewModel(core)
	tt := newTester(t, m)
	m.OpenCodeSearch()
	var canceled bool
	m.codeSearch.cancel = func() { canceled = true }
	m.codeSearch.running = true
	tt.Frame()

	// Closing the modal via Escape must stop the active search.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.codeSearch.open {
		t.Fatal("expected Escape to close code search modal")
	}
	if !canceled || m.codeSearch.running || m.codeSearch.cancel != nil {
		t.Fatal("expected closing code search modal to stop active search")
	}
}
