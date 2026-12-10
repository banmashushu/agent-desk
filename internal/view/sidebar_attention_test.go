package view

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestTwoTierAttentionClassificationDismissAndSignals(t *testing.T) {
	now := time.Now()
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s-active", Title: "Current chat", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
		{ID: "s-old-fail", Title: "Old failure", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusFailed, UpdatedAt: now.Add(-24 * time.Hour)},
		{ID: "s-stopped", Title: "Stopped by me", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusInterrupted, UpdatedAt: now},
		{ID: "s-empty", Title: "Fresh idle", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusIdle, UpdatedAt: now},
		{ID: "s-rep-kid", ParentID: "s-active", Reporting: true, Title: "Auto report kid", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusWorking, UpdatedAt: now},
		{ID: "s-steps", Title: "Halfway steps", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-time.Hour),
			Steps: []agent.Step{{Title: "Step 1", Status: agent.StepDone}, {Title: "Step 2", Status: agent.StepInProgress}}},
		{ID: "s-plan", Title: "Plan waiting", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, PlanMode: true, UpdatedAt: now.Add(-2 * time.Hour),
			Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Here is the plan"}}},
		{ID: "s-wt", Title: "Dirty worktree", Cwd: "/wt/feat", Repo: "/src/shop", Worktree: "/wt/feat", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now.Add(-3 * time.Hour),
			Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Edited files"}}},
		{ID: "s-other", Title: "Other project", Cwd: "/src/blog", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now.Add(-4 * time.Hour),
			Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Blog done"}}},
	})
	core.changes = map[string]changes.Result{
		"s-wt": {
			State:   changes.Ready,
			Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "main.go"}}},
		},
	}

	m := NewModel(core)
	m.Select("s-active")

	// Historical seeded failure must NOT be stuck in "For me".
	if info := m.sessionAttention(mustSnap(t, m, "s-old-fail")); info.tier != attentionNone {
		t.Fatalf("seeded historical failure should not need attention, got %+v", info)
	}

	// Simulate updates after startup:
	// - s-stopped becomes interrupted (must NOT trigger unread)
	// - s-rep-kid finishes reporting (must NOT trigger unread)
	// - s-other finishes with a new reply (MUST trigger urgent unread)
	// - s-old-fail fails again newly (MUST trigger urgent failed until seen)
	ss := core.Sessions()
	later := now.Add(time.Minute)
	for i := range ss {
		switch ss[i].ID {
		case "s-stopped":
			ss[i].UpdatedAt = later
		case "s-rep-kid":
			ss[i].Status = agent.StatusDone
			ss[i].UpdatedAt = later
		case "s-other":
			ss[i].UpdatedAt = later
		case "s-old-fail":
			ss[i].UpdatedAt = later
		}
	}
	core.replace(ss)
	m.Refresh()

	if m.needsUser(mustSnap(t, m, "s-stopped")) {
		t.Fatal("interrupted session should not trigger attention")
	}
	if m.needsUser(mustSnap(t, m, "s-empty")) {
		t.Fatal("never-run idle session should not trigger attention")
	}
	if m.needsUser(mustSnap(t, m, "s-rep-kid")) {
		t.Fatal("reporting child finishing normally should not trigger attention")
	}
	if got := m.sessionAttention(mustSnap(t, m, "s-other")); got.tier != attentionUrgent || got.kind != attnUnreadReply {
		t.Fatalf("s-other attention = %+v, want urgent unread reply", got)
	}
	if got := m.sessionAttention(mustSnap(t, m, "s-old-fail")); got.tier != attentionUrgent || got.kind != attnFailed {
		t.Fatalf("newly failed session attention = %+v, want urgent failed", got)
	}

	// Opening the newly failed session clears its urgent failed state once left.
	m.Select("s-old-fail")
	m.Select("s-active")
	if m.needsUser(mustSnap(t, m, "s-old-fail")) {
		t.Fatal("failed session should clear from For me once viewed")
	}

	// Tier 2 signals: steps, plan, dirty worktree, unsent draft, manual follow-up.
	if got := m.sessionAttention(mustSnap(t, m, "s-steps")); got.tier != attentionFollowUp || got.kind != attnSteps {
		t.Fatalf("s-steps = %+v, want follow-up steps", got)
	}
	if got := m.sessionAttention(mustSnap(t, m, "s-plan")); got.tier != attentionFollowUp || got.kind != attnPlan {
		t.Fatalf("s-plan = %+v, want follow-up plan", got)
	}
	if got := m.sessionAttention(mustSnap(t, m, "s-wt")); got.tier != attentionFollowUp || got.kind != attnWorktree {
		t.Fatalf("s-wt = %+v, want follow-up worktree", got)
	}
	*m.draft("s-active") = "half written follow up"
	if got := m.sessionAttention(mustSnap(t, m, "s-active")); got.tier != attentionFollowUp || got.kind != attnDraft {
		t.Fatalf("s-active with draft = %+v, want follow-up draft", got)
	}

	// Dismissing an automatic follow-up hides it until the session updates again.
	m.dismissAttention(mustSnap(t, m, "s-steps"))
	if m.needsUser(mustSnap(t, m, "s-steps")) {
		t.Fatal("dismissed steps session should leave For me")
	}
	// Manual follow-up overrides dismissal and survives viewing other sessions.
	m.toggleFollowUp("s-steps")
	if got := m.sessionAttention(mustSnap(t, m, "s-steps")); got.tier != attentionFollowUp || got.kind != attnFollowUp {
		t.Fatalf("manual follow-up = %+v, want follow-up", got)
	}

	// Unread while a full-page view (Settings) is open still notifies for the selected session.
	*m.draft("s-active") = ""
	m.settingsOpen = true
	ss = core.Sessions()
	for i := range ss {
		if ss[i].ID == "s-active" {
			ss[i].UpdatedAt = later.Add(time.Minute)
		}
	}
	core.replace(ss)
	m.Refresh()
	if !m.unread(mustSnap(t, m, "s-active")) {
		t.Fatal("selected session finishing while settings page is open must count as unread")
	}
	m.settingsOpen = false
	m.Refresh()
	if m.unread(mustSnap(t, m, "s-active")) {
		t.Fatal("closing settings page should mark the viewed session read")
	}

	// Workflow run waiting at human gate surfaces in Tier 1 and counts under project scope.
	m.wfCanvas.runs = []wfengine.RunRecord{
		{ID: "run-gate", WorkflowName: "Release", Task: "Approve deploy", Cwd: "/src/shop", Status: wfengine.RunWaitingGate},
	}
	m.sidebarFilter = filterAttention
	m.sidebarProject = filepath.Clean("/src/shop")
	attnShop, _ := m.sidebarFilterCounts()
	items := m.sidebarItems()
	var sawGate, sawBlog bool
	for _, it := range items {
		if it.attentionWfRun != nil && it.attentionWfRun.ID == "run-gate" {
			sawGate = true
		}
		if it.row.ID == "s-other" {
			sawBlog = true
		}
	}
	if !sawGate {
		t.Fatal("waiting workflow gate run missing from For me list")
	}
	if sawBlog {
		t.Fatal("project filter /src/shop should exclude /src/blog sessions from For me")
	}
	// s-steps (manual follow-up), s-plan, s-wt + run-gate = 4 in /src/shop
	if attnShop != 4 {
		t.Fatalf("shop attention count = %d, want 4", attnShop)
	}

	// Mark all read clears unread replies without clearing manual follow-ups.
	m.sidebarProject = ""
	m.markAllAttentionRead()
	if m.needsUser(mustSnap(t, m, "s-other")) {
		t.Fatal("markAllAttentionRead should clear unread reply s-other")
	}
	if !m.needsUser(mustSnap(t, m, "s-steps")) {
		t.Fatal("markAllAttentionRead should keep manual follow-up s-steps")
	}
}

func TestAttentionStatePersistsAcrossRestart(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}
	now := time.Now().Truncate(time.Microsecond)
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "One", Cwd: "/src/a", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
		{ID: "s2", Title: "Two", Cwd: "/src/a", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now},
	})

	m1 := NewModel(core)
	m1.UseSettings(Settings{Store: store, Locale: func() string { return "en" }})
	m1.Select("s1")
	m1.toggleFollowUp("s2")
	// Persist s1 seen at now, then simulate s2 updating while closed or unread.
	m1.markSeen("s1", now)

	ss := core.Sessions()
	ss[1].UpdatedAt = now.Add(2 * time.Minute)
	core.replace(ss)

	// Reopen a fresh Model with the same persisted Settings store.
	m2 := NewModel(core)
	m2.UseSettings(Settings{Store: store, Locale: func() string { return "en" }})
	if !m2.followUp["s2"] {
		t.Fatal("manual follow-up flag did not persist across restart")
	}
	if !m2.unread(mustSnap(t, m2, "s2")) {
		t.Fatal("unread status for s2 did not survive restart")
	}
	if m2.unread(mustSnap(t, m2, "s1")) {
		t.Fatal("already-seen s1 should remain read after restart")
	}
}

func TestSidebarAndSettingsArchivedGroupedByDirectory(t *testing.T) {
	now := time.Now()
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "a-live", Title: "Shop live", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
	})
	core.archived = []agent.Snapshot{
		{
			ID: "a-arch-1", Title: "Shop archived fix", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now.Add(-time.Hour),
			Items: []agent.Item{{ID: "i1", Kind: agent.ItemAgent, Text: "Fixed the checkout rounding bug"}},
		},
		{ID: "a-arch-kid", ParentID: "a-arch-1", Title: "Shop kid", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-time.Hour)},
		{ID: "b-arch-1", Title: "Blog archived post", Cwd: "/src/blog", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-2 * time.Hour)},
		{ID: "wf-arch-1", Title: "[WF] Node", Cwd: "/src/shop", WorkflowRunID: "run-1", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now.Add(-30 * time.Minute)},
	}

	m := NewModel(core)
	m.post = func(fn func()) { fn() }
	m.background = func(fn func()) { fn() }

	// Both /src/shop (active + archived) and /src/blog (archived-only directory) appear.
	projs := m.allSidebarProjects()
	if !slices.Contains(projs, filepath.Clean("/src/shop")) || !slices.Contains(projs, filepath.Clean("/src/blog")) {
		t.Fatalf("allSidebarProjects = %v, want both /src/shop and /src/blog", projs)
	}

	// Before expanding, each directory shows its collapsed Archived (1) toggle and hides workflow worker wf-arch-1.
	items := m.sidebarItems()
	shopToggleCount := 0
	blogToggleCount := 0
	for _, it := range items {
		if it.archivedToggleProject == filepath.Clean("/src/shop") {
			shopToggleCount = it.archivedToggleCount
		}
		if it.archivedToggleProject == filepath.Clean("/src/blog") {
			blogToggleCount = it.archivedToggleCount
		}
		if it.archivedEntry != nil {
			t.Fatalf("archived entries should be collapsed by default, got %+v", it.archivedEntry)
		}
	}
	if shopToggleCount != 1 || blogToggleCount != 1 {
		t.Fatalf("archived toggle counts shop=%d blog=%d, want 1 and 1 (wf worker excluded)", shopToggleCount, blogToggleCount)
	}

	// Expanding /src/shop's archived drawer reveals only /src/shop's archived root session.
	m.expandedProjectArchived[filepath.Clean("/src/shop")] = true
	var expandedIDs []string
	for _, it := range m.sidebarItems() {
		if it.archivedEntry != nil {
			expandedIDs = append(expandedIDs, it.archivedEntry.snap.ID)
		}
	}
	if !slices.Equal(expandedIDs, []string{"a-arch-1"}) {
		t.Fatalf("expanded /src/shop archived IDs = %v, want [a-arch-1]", expandedIDs)
	}

	// Clicking an archived session opens read-only preview first without restoring it.
	tt := newTester(t, m)
	tt.Frame()
	if err := tt.Click(locales.SidebarArchivedOpen("Shop archived fix")); err != nil {
		t.Fatalf("click archived row: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if m.previewArchived == nil || m.previewArchived.ID != "a-arch-1" {
		t.Fatalf("expected read-only preview for a-arch-1, got %+v", m.previewArchived)
	}
	if inSnapshotList(core.Sessions(), "a-arch-1") {
		t.Fatalf("archived session should not be restored merely by previewing")
	}
	for _, want := range []string{locales.ArchivedPreviewBadge(), "Fixed the checkout rounding bug", locales.ArchivedPreviewRestore()} {
		if !tt.HasText(want) {
			t.Errorf("archived preview missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Clicking Restore inside the read-only preview restores and selects it.
	if err := tt.Click(locales.ArchivedPreviewRestore()); err != nil {
		t.Fatalf("click restore in preview: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if m.previewArchived != nil {
		t.Fatalf("preview should close after restore, got %+v", m.previewArchived)
	}
	if m.selected != "a-arch-1" || !inSnapshotList(core.Sessions(), "a-arch-1") {
		t.Fatalf("expected a-arch-1 restored and selected, got selected=%q live=%v", m.selected, core.Sessions())
	}

	// Settings -> Archived groups remaining archived sessions by directory,
	// offers workflow worker toggle, and supports 1-click clearing all workflow archives.
	r := newSettingsRig(t)
	r.core.archived = []agent.Snapshot{
		{ID: "s-arch", Title: "Alpha task", Cwd: "/src/alpha", Provider: agent.Codex, UpdatedAt: now},
		{ID: "b-arch", Title: "Beta task", Cwd: "/src/beta", Provider: agent.Claude, UpdatedAt: now.Add(-time.Hour)},
		{ID: "w-arch", Title: "[WF] Hidden worker", Cwd: "/src/alpha", WorkflowRunID: "run-9", Provider: agent.Codex, UpdatedAt: now},
	}
	stt := openSettingsPage(t, r)
	for _, want := range []string{"alpha", "beta", "Alpha task", "Beta task", locales.SettingsArchivedShowWF("1"), locales.SettingsArchivedClearWF("1")} {
		if !stt.HasText(want) {
			t.Errorf("settings archived missing %q; texts=%q", want, stt.Texts())
		}
	}
	if stt.HasText("[WF] Hidden worker") {
		t.Fatal("workflow worker should be hidden by default in settings archived")
	}
	if err := stt.Click(locales.SettingsArchivedClearWF("1")); err != nil {
		t.Fatalf("click clear workflow archives: %v; texts=%q", err, stt.Texts())
	}
	stt.Frame()
	if len(r.core.archived) != 2 {
		t.Fatalf("expected only workflow archive removed, remaining=%+v", r.core.archived)
	}
	for _, s := range r.core.archived {
		if s.ID == "w-arch" {
			t.Fatal("workflow archive w-arch should have been deleted")
		}
	}
}

func TestWorkflowWorkerSessionsHiddenFromOverviewPaletteAndTray(t *testing.T) {
	now := time.Now()
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "user-1", Title: "Direct chat", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
		{ID: "wf-1", Title: "[WF] Hidden step", Cwd: "/src/shop", WorkflowRunID: "run-1", WorkflowNodeID: "n1", Provider: agent.Codex, Status: agent.StatusWorking, UpdatedAt: now},
	})
	m := NewModel(core)

	// Tray top sessions exclude workflow workers.
	top := trayTopSessions(core.Sessions(), 6)
	if len(top) != 1 || top[0].ID != "user-1" {
		t.Fatalf("trayTopSessions = %+v, want only user-1", top)
	}

	// Palette excludes workflow workers.
	items := m.paletteItems()
	for _, it := range items {
		if it.key == "sess:wf-1" {
			t.Fatal("palette should exclude workflow worker session wf-1")
		}
	}

	// Overview excludes workflow workers.
	m.overviewOpen = true
	m.overviewAll = true
	tt := newTester(t, m)
	tt.Frame()
	if tt.HasText("[WF] Hidden step") {
		t.Fatal("overview should exclude workflow worker session")
	}
}

func mustSnap(t *testing.T, m *Model, id string) agent.Snapshot {
	t.Helper()
	s, ok := m.session(id)
	if !ok {
		t.Fatalf("session %q not found", id)
	}
	return s
}
