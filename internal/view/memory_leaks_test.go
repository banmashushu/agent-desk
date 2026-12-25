package view

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"agent-desk/internal/agent"
	"agent-desk/internal/checks"
	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestFileIndexCapAndPrune(t *testing.T) {
	core := newFakeCore()
	keepDir := filepath.Join(t.TempDir(), "keep")
	core.sessions = []agent.Snapshot{
		{ID: "s-keep", Provider: agent.Claude, Cwd: keepDir},
	}
	m := NewModel(core)
	m.listFiles = func(dir string) []string { return []string{"a.go"} }

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }

	// Populate 20 distinct cwds; oldest 4 should be evicted as new keys arrive.
	dirs := make([]string, 20)
	for i := range dirs {
		dirs[i] = filepath.Join("/tmp/file-index-cap", fmt.Sprintf("d%02d", i))
		now = now.Add(time.Second)
		m.workspaceFiles(dirs[i])
	}
	if len(m.fileIndex) != maxFileIndexCwds {
		t.Fatalf("expected fileIndex capped at %d, got %d", maxFileIndexCwds, len(m.fileIndex))
	}
	for i := 0; i < 4; i++ {
		if _, ok := m.fileIndex[filepath.Clean(dirs[i])]; ok {
			t.Fatalf("expected oldest dir %s evicted from fileIndex", dirs[i])
		}
	}
	for i := 4; i < len(dirs); i++ {
		if _, ok := m.fileIndex[filepath.Clean(dirs[i])]; !ok {
			t.Fatalf("expected recent dir %s kept in fileIndex", dirs[i])
		}
	}

	// Add the active session's cwd and verify Refresh prunes inactive cwds.
	now = now.Add(time.Second)
	m.workspaceFiles(keepDir)
	m.Refresh()

	if len(m.fileIndex) != 1 {
		t.Fatalf("expected only active cwd in fileIndex after Refresh, got %d (%v)", len(m.fileIndex), m.fileIndex)
	}
	if _, ok := m.fileIndex[filepath.Clean(keepDir)]; !ok {
		t.Fatalf("expected active cwd %s kept in fileIndex", keepDir)
	}
}

func TestFileTreeDirCacheCapAndPrune(t *testing.T) {
	base := t.TempDir()
	keepDir := filepath.Join(base, "keep")
	goneDir := filepath.Join(base, "gone")
	if err := os.MkdirAll(keepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(goneDir, 0o755); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s-keep", Provider: agent.Claude, Cwd: keepDir},
	}
	m := NewModel(core)

	// Populate 70 distinct subdirs; dirCache should stay capped at 64.
	for i := 0; i < 70; i++ {
		rel := fmt.Sprintf("sub-%02d", i)
		m.cachedTreeDir(keepDir, rel)
	}
	if len(m.fileTree.dirCache) != maxFileTreeDirCache {
		t.Fatalf("expected fileTree.dirCache capped at %d, got %d", maxFileTreeDirCache, len(m.fileTree.dirCache))
	}
	// Oldest 6 entries should be evicted.
	for i := 0; i < 6; i++ {
		k := filepath.Clean(keepDir) + "\x00" + fmt.Sprintf("sub-%02d", i) + "\x000"
		if _, ok := m.fileTree.dirCache[k]; ok {
			t.Fatalf("expected oldest dirCache key %q evicted", k)
		}
	}

	// Add stale cwd entries to dirCache and expanded, then Refresh.
	m.cachedTreeDir(goneDir, "")
	m.fileTree.expanded = map[string]bool{
		filepath.Clean(keepDir) + "\x00src": true,
		filepath.Clean(goneDir) + "\x00pkg": true,
	}
	m.Refresh()

	gonePrefix := filepath.Clean(goneDir) + "\x00"
	for k := range m.fileTree.dirCache {
		if k == gonePrefix+"\x000" {
			t.Fatalf("expected stale dirCache key %q pruned", k)
		}
	}
	if m.fileTree.expanded[filepath.Clean(goneDir)+"\x00pkg"] {
		t.Fatalf("expected stale fileTree.expanded entry pruned")
	}
	if !m.fileTree.expanded[filepath.Clean(keepDir)+"\x00src"] {
		t.Fatalf("expected active fileTree.expanded entry preserved")
	}
}

func TestChromePreviewCloseClearsBitmapAndRefreshPrunes(t *testing.T) {
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "sess-live", Title: "Live", Provider: agent.Claude, Status: agent.StatusWorking},
		{ID: "sess-gone", Title: "Gone", Provider: agent.Codex, Status: agent.StatusWorking},
	}
	m := NewModel(core)
	m.Select("sess-live")
	m.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-live", Host: "live.test", PNG: previewPNG(t)})
	m.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-gone", Host: "gone.test", PNG: previewPNG(t)})
	m.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "", Host: "global.test", PNG: previewPNG(t)})

	if m.chromePreview.bySession["sess-live"].img == nil {
		t.Fatal("expected decoded bitmap before close")
	}

	// Render and click PiP close button -> visible=false and img=nil.
	tt := ui.NewTester(m.Root, 1280, 800)
	tt.Frame()
	if err := tt.Click(locales.ChromePreviewClose()); err != nil {
		t.Fatalf("click chrome preview close: %v", err)
	}
	tt.Frame()

	liveEntry := m.chromePreview.bySession["sess-live"]
	if liveEntry == nil || liveEntry.visible {
		t.Fatalf("expected live preview hidden after close, got %+v", liveEntry)
	}
	if liveEntry.img != nil {
		t.Fatalf("expected live preview bitmap cleared on close, got %T", liveEntry.img)
	}

	// Remove sess-gone and Refresh -> pruned from bySession; live and sessionless remain.
	core.sessions = core.sessions[:1]
	m.Refresh()

	if _, ok := m.chromePreview.bySession["sess-gone"]; ok {
		t.Fatal("expected gone session pruned from chromePreview.bySession")
	}
	if _, ok := m.chromePreview.bySession["sess-live"]; !ok {
		t.Fatal("expected live session kept in chromePreview.bySession")
	}
	if _, ok := m.chromePreview.bySession[""]; !ok {
		t.Fatal("expected sessionless fallback entry kept in chromePreview.bySession")
	}
}

func TestChecksPruneCancelCapAndWindowClosed(t *testing.T) {
	base := t.TempDir()
	keepDir := filepath.Join(base, "keep")
	goneDir := filepath.Join(base, "gone")
	_ = os.MkdirAll(keepDir, 0o755)
	_ = os.MkdirAll(goneDir, 0o755)

	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s-keep", Provider: agent.Claude, Cwd: keepDir},
		{ID: "s-gone", Provider: agent.Codex, Cwd: goneDir},
	}
	m := NewModel(core)
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }

	// Cap m.checks.discovered at 16 cwds.
	for i := 0; i < 20; i++ {
		dir := filepath.Join(base, fmt.Sprintf("proj-%02d", i))
		_ = os.MkdirAll(dir, 0o755)
		now = now.Add(time.Second)
		m.discoverChecks(agent.Snapshot{ID: "s-keep", Cwd: dir})
	}
	if len(m.checks.discovered) != maxChecksDiscoveredCwds {
		t.Fatalf("expected checks.discovered capped at %d, got %d", maxChecksDiscoveredCwds, len(m.checks.discovered))
	}

	// Seed active & orphaned session checks with cancel funcs.
	now = now.Add(time.Second)
	m.discoverChecks(agent.Snapshot{ID: "s-keep", Cwd: keepDir})
	m.discoverChecks(agent.Snapshot{ID: "s-gone", Cwd: goneDir})

	keepCancelled := false
	goneCancelled := false
	goneRunAllCancelled := false

	keepSt := m.checksStateFor("s-keep", keepDir)
	keepSt.cancels["c1"] = func() { keepCancelled = true }
	keepSt.results["c1"] = checks.CheckResult{Status: checks.StatusRunning}

	goneSt := m.checksStateFor("s-gone", goneDir)
	goneSt.cancels["c2"] = func() { goneCancelled = true }
	goneSt.runAllCancel = func() { goneRunAllCancelled = true }
	goneSt.results["c2"] = checks.CheckResult{Status: checks.StatusRunning}

	// Drop s-gone and Refresh.
	core.sessions = core.sessions[:1]
	m.Refresh()

	if !goneCancelled || !goneRunAllCancelled {
		t.Fatalf("expected orphaned checks cancelled on Refresh (item=%v runAll=%v)", goneCancelled, goneRunAllCancelled)
	}
	if _, ok := m.checks.sessions["s-gone"]; ok {
		t.Fatal("expected orphaned s-gone removed from checks.sessions")
	}
	if keepCancelled {
		t.Fatal("active session check should not be cancelled on Refresh")
	}
	if len(m.checks.discovered) != 1 {
		t.Fatalf("expected only active cwd in checks.discovered after Refresh, got %d", len(m.checks.discovered))
	}
	if _, ok := m.checks.discovered[keepDir]; !ok {
		t.Fatalf("expected keepDir retained in checks.discovered")
	}

	// Closing the window must cancel all remaining active checks.
	m.OnWindowClosed()
	if !keepCancelled {
		t.Fatal("expected active session check cancelled on OnWindowClosed")
	}
}

func TestRefreshPrunesPerSessionAndRowKeyMaps(t *testing.T) {
	base := t.TempDir()
	keepDir := filepath.Join(base, "keep")
	goneDir := filepath.Join(base, "gone")
	_ = os.MkdirAll(keepDir, 0o755)
	_ = os.MkdirAll(goneDir, 0o755)

	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s-live", Provider: agent.Claude, Cwd: keepDir},
		{ID: "s-helper-live", Provider: agent.Claude, Cwd: keepDir},
	}
	m := NewModel(core)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }

	// Populate scriptCache beyond 16 dirs to verify cap.
	for i := 0; i < 20; i++ {
		dir := filepath.Join(base, fmt.Sprintf("sc-%02d", i))
		now = now.Add(time.Second)
		m.detectedScripts(dir)
	}
	if len(m.scriptCache) != maxScriptCacheDirs {
		t.Fatalf("expected scriptCache capped at %d, got %d", maxScriptCacheDirs, len(m.scriptCache))
	}
	now = now.Add(time.Second)
	m.detectedScripts(keepDir)
	m.detectedScripts(goneDir)

	liveDraft := "live"
	goneDraft := "gone"
	retainedDraft := "keep archived draft"
	emptyDraft := "   "

	m.composerBound = map[string]*string{"s-live": &liveDraft, "s-gone": &goneDraft}
	m.composerLast = map[string]string{"s-live": "a", "s-gone": "b"}
	m.pendingDraft = map[string]string{"s-live": "a", "s-gone": "b"}
	m.historySaved = map[string]string{"s-live": "a", "s-gone": "b"}
	m.searched = map[string]searchHit{"s-live": {query: "q"}, "s-gone": {query: "q"}}
	m.forwardMsgQuery = map[string]string{
		"s-live/m1": "q",
		"s-gone/m1": "q",
		"s-gone":    "q",
	}
	m.contextMenuOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.plusOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.sessionMenuOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.crossReviewOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.moveDraftOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.moveDraftQuery = map[string]string{"s-live": "x", "s-gone": "y"}
	m.delegateOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.delegating = map[string]bool{"s-live": true, "s-gone": true}
	m.snippetOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.modelMenuOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.scheduleMenuOpen = map[string]bool{"s-live": true, "s-gone": true}
	m.quotaPromptDismissed = map[string]int{"s-live": 1, "s-gone": 2}
	m.quotaAutoFailoverDone = map[string]int{"s-live": 1, "s-gone": 2}
	m.turnStarted = map[string]time.Time{"s-live": now, "s-gone": now}
	m.editResend = map[string]bool{"s-live": true, "s-gone": true}
	m.historyEdits = map[string]historyEdit{"s-live": undoEdit, "s-gone": redoEdit}
	m.transcriptHold = map[string]int{"s-live": 10, "s-gone": 20}
	m.transcriptFound = map[string]bool{"s-live": true, "s-gone": true}
	m.foldedChildren = map[string]bool{"s-live": true, "bg:s-live": true, "s-gone": true, "bg:s-gone": true}
	m.foldedSteps = map[string]bool{"s-live": true, "s-gone": true}
	m.composerTargets = map[string]composerTarget{"s-live": {workflow: "w"}, "s-gone": {workflow: "w"}}
	m.childTreeOverride = map[string]bool{"s-live": true, "s-gone": true}
	m.followUp = map[string]bool{"s-live": true, "s-gone": true}
	m.attentionDismissed = map[string]time.Time{"s-live": now, "s-gone": now}
	m.retitling = map[string]bool{"s-live": true, "s-gone": true}
	m.batchRetitling = map[string]bool{keepDir: true, goneDir: true}
	m.changesFolded = map[string]map[string]bool{"s-live": {"g": true}, "s-gone": {"g": true}}
	m.diffFolded = map[string]map[string]bool{"s-live": {"f": true}, "s-gone": {"f": true}}
	m.helper.sessions = map[string]string{keepDir: "s-helper-live", goneDir: "s-helper-gone"}

	// Drafts & undonePastes: s-archived-kept has non-empty draft so undonePastes stays;
	// s-gone-empty has no draft/pastedBlocks so undonePastes is pruned.
	m.drafts["s-archived-kept"] = &retainedDraft
	m.drafts["s-gone-empty"] = &emptyDraft
	m.undonePastes = map[string][]pastedBlock{
		"s-live":          {{ID: "pb-1", Text: "live"}},
		"s-archived-kept": {{ID: "pb-2", Text: "kept"}},
		"s-gone-empty":    {{ID: "pb-3", Text: "pruned"}},
	}

	// Row-keyed and prefix-keyed maps.
	m.replyAnnotateDraft = map[string]string{"s-live/i1": "ok", "s-gone/i1": "stale"}
	m.replyAnnotateExcerpt = map[string]string{"s-live/i1": "ok", "s-gone/i1": "stale"}
	m.replyAnnotateOpen = map[string]bool{"s-live/i1": true, "s-gone/i1": true}
	m.forwardMsgOpen = map[string]bool{"s-live/i1": true, "s-gone/i1": true}
	m.thinkingDur = map[string]time.Duration{"s-live/i1": time.Second, "s-gone/i1": time.Second}
	m.thinkingStart = map[string]time.Time{"s-live/i1": now, "s-gone/i1": now}
	m.dismissedAsyncQ = map[string]bool{"async:s-live/i1": true, "async:s-gone/i1": true}
	m.questions = map[string]*questionDraft{
		"approval-1":      {},
		"async:s-live/i1": {},
		"async:s-gone/i1": {},
	}
	m.openFiles = map[string]bool{
		"s-live\x00unstaged\x00a.go": true,
		"s-gone\x00unstaged\x00b.go": true,
	}

	m.Refresh()

	// Assert gone keys pruned and live keys retained across all maps.
	if len(m.composerBound) != 1 || m.composerBound["s-live"] == nil {
		t.Fatalf("composerBound not pruned: %v", m.composerBound)
	}
	if len(m.composerLast) != 1 || m.composerLast["s-live"] != "a" {
		t.Fatalf("composerLast not pruned: %v", m.composerLast)
	}
	if len(m.pendingDraft) != 1 || m.pendingDraft["s-live"] != "a" {
		t.Fatalf("pendingDraft not pruned: %v", m.pendingDraft)
	}
	if len(m.historySaved) != 1 || len(m.searched) != 1 || len(m.forwardMsgQuery) != 1 {
		t.Fatalf("historySaved/searched/forwardMsgQuery not pruned: %d %d %d", len(m.historySaved), len(m.searched), len(m.forwardMsgQuery))
	}
	if len(m.contextMenuOpen) != 1 || len(m.plusOpen) != 1 || len(m.sessionMenuOpen) != 1 || len(m.crossReviewOpen) != 1 {
		t.Fatalf("menu maps not pruned")
	}
	if len(m.moveDraftOpen) != 1 || len(m.moveDraftQuery) != 1 || len(m.delegateOpen) != 1 || len(m.delegating) != 1 {
		t.Fatalf("move/delegate maps not pruned")
	}
	if len(m.snippetOpen) != 1 || len(m.modelMenuOpen) != 1 || len(m.scheduleMenuOpen) != 1 {
		t.Fatalf("snippet/model/schedule maps not pruned")
	}
	if len(m.quotaPromptDismissed) != 1 || len(m.quotaAutoFailoverDone) != 1 || len(m.turnStarted) != 1 {
		t.Fatalf("quota/turn maps not pruned")
	}
	if len(m.editResend) != 1 || len(m.historyEdits) != 1 || len(m.transcriptHold) != 1 || len(m.transcriptFound) != 1 {
		t.Fatalf("edit/transcript maps not pruned")
	}
	if len(m.foldedChildren) != 2 || !m.foldedChildren["s-live"] || !m.foldedChildren["bg:s-live"] {
		t.Fatalf("foldedChildren not properly pruned: %v", m.foldedChildren)
	}
	if len(m.foldedSteps) != 1 || len(m.composerTargets) != 1 || len(m.childTreeOverride) != 1 {
		t.Fatalf("foldedSteps/composerTargets/childTreeOverride not pruned")
	}
	if len(m.followUp) != 1 || len(m.attentionDismissed) != 1 || len(m.retitling) != 1 || len(m.batchRetitling) != 1 {
		t.Fatalf("attention/retitle maps not pruned: follow=%v dis=%v ret=%v batch=%v", m.followUp, m.attentionDismissed, m.retitling, m.batchRetitling)
	}
	if len(m.changesFolded) != 1 || len(m.diffFolded) != 1 {
		t.Fatalf("changesFolded/diffFolded not pruned")
	}
	if len(m.helper.sessions) != 1 || m.helper.sessions[keepDir] != "s-helper-live" {
		t.Fatalf("helper.sessions not pruned: %v", m.helper.sessions)
	}
	if _, ok := m.undonePastes["s-gone-empty"]; ok {
		t.Fatalf("expected s-gone-empty undonePastes pruned")
	}
	if _, ok := m.undonePastes["s-archived-kept"]; !ok {
		t.Fatalf("expected s-archived-kept undonePastes retained alongside non-empty archived draft")
	}
	if _, ok := m.undonePastes["s-live"]; !ok {
		t.Fatalf("expected s-live undonePastes retained")
	}
	if len(m.replyAnnotateDraft) != 1 || len(m.replyAnnotateExcerpt) != 1 || len(m.replyAnnotateOpen) != 1 {
		t.Fatalf("replyAnnotate maps not pruned")
	}
	if len(m.forwardMsgOpen) != 1 || len(m.thinkingDur) != 1 || len(m.thinkingStart) != 1 {
		t.Fatalf("forwardMsgOpen/thinking maps not pruned")
	}
	if len(m.dismissedAsyncQ) != 1 || !m.dismissedAsyncQ["async:s-live/i1"] {
		t.Fatalf("dismissedAsyncQ not pruned: %v", m.dismissedAsyncQ)
	}
	if _, ok := m.questions["async:s-gone/i1"]; ok {
		t.Fatalf("expected async:s-gone/i1 pruned from questions")
	}
	if _, ok := m.questions["async:s-live/i1"]; !ok {
		t.Fatalf("expected async:s-live/i1 retained in questions")
	}
	if _, ok := m.questions["approval-1"]; !ok {
		t.Fatalf("expected non-async approval-1 retained in questions")
	}
	if len(m.openFiles) != 1 || !m.openFiles["s-live\x00unstaged\x00a.go"] {
		t.Fatalf("openFiles not pruned: %v", m.openFiles)
	}
	if len(m.scriptCache) != 1 {
		t.Fatalf("expected only active dir in scriptCache after Refresh, got %d (%v)", len(m.scriptCache), m.scriptCache)
	}
}

func TestReplyAnnotateCancelClearsDraft(t *testing.T) {
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{
			ID:       "s1",
			Provider: agent.Claude,
			Status:   agent.StatusDone,
			Items: []agent.Item{
				{ID: "a1", Kind: agent.ItemAgent, Text: "Line one of reply"},
			},
		},
	}
	m := NewModel(core)
	m.Select("s1")
	key := rowKey("s1", "a1")
	m.replyAnnotateOpen = map[string]bool{key: true}
	m.replyAnnotateDraft = map[string]string{key: "unsent draft note"}
	m.replyAnnotateExcerpt = map[string]string{key: "Line one"}

	tt := ui.NewTester(m.Root, 1280, 800)
	tt.Frame()
	if err := tt.Click(locales.ScheduleCancel()); err != nil {
		t.Fatalf("click ann-cancel: %v", err)
	}
	tt.Frame()

	if _, ok := m.replyAnnotateDraft[key]; ok {
		t.Fatal("expected ann-cancel to delete replyAnnotateDraft[key]")
	}
	if _, ok := m.replyAnnotateExcerpt[key]; ok {
		t.Fatal("expected ann-cancel to delete replyAnnotateExcerpt[key]")
	}
	if m.replyAnnotateOpen[key] {
		t.Fatal("expected ann-cancel to delete replyAnnotateOpen[key]")
	}
}

func TestDeleteArchivedAndClearWorkflowArchivesPurgeDraftState(t *testing.T) {
	core := newFakeCore()
	s1 := agent.Snapshot{ID: "arch-1", Title: "Arch 1", Provider: agent.Claude}
	s2 := agent.Snapshot{ID: "arch-wf", Title: "WF Arch", Provider: agent.Codex, WorkflowRunID: "run-1"}
	core.archived = []agent.Snapshot{s1, s2}
	m := NewModel(core)

	seed := func(id string) {
		txt := "draft " + id
		bound := txt
		m.drafts[id] = &txt
		m.attached[id] = []string{"/tmp/f.txt"}
		m.pastedBlocks[id] = []pastedBlock{{ID: "p1", Text: "big"}}
		if m.undonePastes == nil {
			m.undonePastes = map[string][]pastedBlock{}
		}
		m.undonePastes[id] = []pastedBlock{{ID: "p2", Text: "undone"}}
		if m.composerBound == nil {
			m.composerBound = map[string]*string{}
		}
		m.composerBound[id] = &bound
		if m.composerLast == nil {
			m.composerLast = map[string]string{}
		}
		m.composerLast[id] = txt
		if m.pendingDraft == nil {
			m.pendingDraft = map[string]string{}
		}
		m.pendingDraft[id] = txt
	}
	assertPurged := func(id string) {
		t.Helper()
		if _, ok := m.drafts[id]; ok {
			t.Fatalf("drafts[%s] not purged", id)
		}
		if _, ok := m.attached[id]; ok {
			t.Fatalf("attached[%s] not purged", id)
		}
		if _, ok := m.pastedBlocks[id]; ok {
			t.Fatalf("pastedBlocks[%s] not purged", id)
		}
		if _, ok := m.undonePastes[id]; ok {
			t.Fatalf("undonePastes[%s] not purged", id)
		}
		if _, ok := m.composerBound[id]; ok {
			t.Fatalf("composerBound[%s] not purged", id)
		}
		if _, ok := m.composerLast[id]; ok {
			t.Fatalf("composerLast[%s] not purged", id)
		}
		if _, ok := m.pendingDraft[id]; ok {
			t.Fatalf("pendingDraft[%s] not purged", id)
		}
	}

	seed(s1.ID)
	seed(s2.ID)

	m.deleteArchived(s1)
	assertPurged(s1.ID)
	if _, ok := m.drafts[s2.ID]; !ok {
		t.Fatal("deleting s1 should not purge s2")
	}

	m.clearWorkflowArchives([]string{s2.ID})
	assertPurged(s2.ID)
}

func TestCodePreviewDraftsCappedAt16(t *testing.T) {
	m := NewModel(newFakeCore())

	for i := 0; i < 20; i++ {
		p := fmt.Sprintf("/tmp/code-preview/file-%02d.go", i)
		buf := editor.NewBuffer("package main\n")
		buf.Set(fmt.Sprintf("package main\n// edited %d\n", i))
		m.codePreview = codePreviewState{
			fullPath: p,
			base:     "package main\n",
			buf:      buf,
		}
		if !m.keepCodePreviewDraft() {
			t.Fatalf("expected draft kept for %s", p)
		}
	}

	if len(m.codePreviewDrafts) != maxCodePreviewDrafts {
		t.Fatalf("expected codePreviewDrafts capped at %d, got %d", maxCodePreviewDrafts, len(m.codePreviewDrafts))
	}
	for i := 0; i < 4; i++ {
		p := fmt.Sprintf("/tmp/code-preview/file-%02d.go", i)
		if _, ok := m.codePreviewDrafts[p]; ok {
			t.Fatalf("expected oldest codePreviewDraft %s evicted", p)
		}
	}
	for i := 4; i < 20; i++ {
		p := fmt.Sprintf("/tmp/code-preview/file-%02d.go", i)
		if _, ok := m.codePreviewDrafts[p]; !ok {
			t.Fatalf("expected recent codePreviewDraft %s retained", p)
		}
	}
}

func TestWorkflowCanvasRunsCapAndPrune(t *testing.T) {
	m := NewModel(newFakeCore())
	seedRunMaps := func(runID string) {
		if m.wfCanvas.inspectedNode == nil {
			m.wfCanvas.inspectedNode = map[string]string{}
		}
		if m.wfCanvas.runPanX == nil {
			m.wfCanvas.runPanX = map[string]float32{}
			m.wfCanvas.runPanY = map[string]float32{}
			m.wfCanvas.runPanManual = map[string]bool{}
		}
		if m.wfCanvas.gateNotes == nil {
			m.wfCanvas.gateNotes = map[string]*string{}
		}
		if m.wfCanvas.expandedOutputs == nil {
			m.wfCanvas.expandedOutputs = map[string]bool{}
		}
		if m.wfCanvas.expandedStepLogs == nil {
			m.wfCanvas.expandedStepLogs = map[string]bool{}
		}
		if m.wfCanvas.stepLogScroll == nil {
			m.wfCanvas.stepLogScroll = map[string]*ui.ScrollState{}
		}
		note := "note-" + runID
		m.wfCanvas.inspectedNode[runID] = "n1"
		m.wfCanvas.runPanX[runID] = 10
		m.wfCanvas.runPanY[runID] = 20
		m.wfCanvas.runPanManual[runID] = true
		m.wfCanvas.gateNotes[runID+"\x00n1"] = &note
		m.wfCanvas.expandedOutputs[runID+"\x00n1"] = true
		m.wfCanvas.expandedStepLogs[runID+"\x00n1"] = true
		m.wfCanvas.stepLogScroll[runID+"\x00n1"] = &ui.ScrollState{}
	}
	assertRunMapsCleared := func(runID string) {
		t.Helper()
		if _, ok := m.wfCanvas.inspectedNode[runID]; ok {
			t.Fatalf("inspectedNode[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.runPanX[runID]; ok {
			t.Fatalf("runPanX[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.runPanY[runID]; ok {
			t.Fatalf("runPanY[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.runPanManual[runID]; ok {
			t.Fatalf("runPanManual[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.gateNotes[runID+"\x00n1"]; ok {
			t.Fatalf("gateNotes[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.expandedOutputs[runID+"\x00n1"]; ok {
			t.Fatalf("expandedOutputs[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.expandedStepLogs[runID+"\x00n1"]; ok {
			t.Fatalf("expandedStepLogs[%s] not pruned", runID)
		}
		if _, ok := m.wfCanvas.stepLogScroll[runID+"\x00n1"]; ok {
			t.Fatalf("stepLogScroll[%s] not pruned", runID)
		}
	}

	// Upsert 105 runs -> oldest 5 (run-000..run-004) trimmed and their maps pruned.
	for i := 0; i < 105; i++ {
		id := fmt.Sprintf("run-%03d", i)
		st := wfengine.RunDone
		if i == 104 {
			st = wfengine.RunRunning
		}
		seedRunMaps(id)
		m.upsertWorkflowRun(wfengine.RunRecord{
			ID:     id,
			Status: st,
			Graph:  config.WorkflowGraph{ID: "wf"},
		})
	}
	if len(m.wfCanvas.runs) != maxWorkflowCanvasRuns {
		t.Fatalf("expected wfCanvas.runs capped at %d, got %d", maxWorkflowCanvasRuns, len(m.wfCanvas.runs))
	}
	for i := 0; i < 5; i++ {
		assertRunMapsCleared(fmt.Sprintf("run-%03d", i))
	}

	// deleteWorkflowRun prunes maps for deleted run.
	m.deleteWorkflowRun("run-103")
	assertRunMapsCleared("run-103")

	// clearFinishedWorkflowRuns prunes maps for all finished runs, keeping running run-104.
	m.clearFinishedWorkflowRuns()
	assertRunMapsCleared("run-102")
	if len(m.wfCanvas.runs) != 1 || m.wfCanvas.runs[0].ID != "run-104" {
		t.Fatalf("expected only running run-104 remaining, got %d", len(m.wfCanvas.runs))
	}
	if m.wfCanvas.inspectedNode["run-104"] != "n1" || !m.wfCanvas.expandedOutputs["run-104\x00n1"] {
		t.Fatalf("expected running run-104 maps preserved")
	}
}

func TestClosedModalsReleasePayloads(t *testing.T) {
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s1", Provider: agent.Claude, Status: agent.StatusDone},
	}
	m := NewModel(core)
	m.Select("s1")

	// Seed closed artifactPreview and pastePreview payloads and diffPatchLast globals.
	m.artifactPreview = artifactPreviewState{open: false, content: "huge artifact body"}
	m.pastePreview = pastePreviewState{open: false, text: "huge pasted text"}
	m.diffOpen = false
	_ = diffPatchHash("raw-patch-body", "staged-body", "unstaged-body")
	diffRenderMu.Lock()
	if diffPatchLastRaw == "" || diffPatchLastStaged == "" || diffPatchLastUnst == "" {
		diffRenderMu.Unlock()
		t.Fatal("expected diffPatchLast strings populated before frame")
	}
	diffRenderMu.Unlock()

	tt := ui.NewTester(m.Root, 1280, 800)
	tt.Frame()

	if m.artifactPreview.content != "" {
		t.Fatalf("expected closed artifactPreview.content cleared, got %q", m.artifactPreview.content)
	}
	if m.pastePreview.text != "" {
		t.Fatalf("expected closed pastePreview.text cleared, got %q", m.pastePreview.text)
	}
	diffRenderMu.Lock()
	raw, staged, unst := diffPatchLastRaw, diffPatchLastStaged, diffPatchLastUnst
	diffRenderMu.Unlock()
	if raw != "" || staged != "" || unst != "" {
		t.Fatalf("expected closed diffModal to clear diffPatchLast strings, got raw=%q staged=%q unst=%q", raw, staged, unst)
	}
}
