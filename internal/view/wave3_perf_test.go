package view

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type fakeDirInfo struct{ name string }

func (f fakeDirInfo) Name() string       { return f.name }
func (f fakeDirInfo) Size() int64        { return 0 }
func (f fakeDirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o755 }
func (f fakeDirInfo) ModTime() time.Time { return time.Time{} }
func (f fakeDirInfo) IsDir() bool        { return true }
func (f fakeDirInfo) Sys() any           { return nil }

func TestWave3PaletteClosedSkipsScanning(t *testing.T) {
	core := newFakeCore()
	core.sessions[1].Items = append(core.sessions[1].Items, agent.Item{
		ID:   "msg-needle",
		Kind: agent.ItemAgent,
		Text: "Investigated wave3-palette-needle-token in detail",
	})
	m := NewModel(core)
	tt := newTester(t, m)
	tt.Frame()
	baseTitleCount := countText(tt, locales.PaletteTitle())

	// Steady-state closed frames must never scan sessions or build palette rows.
	beforeClosed := paletteItemsCalls.Load()
	for range 5 {
		tt.Frame()
	}
	if got := paletteItemsCalls.Load() - beforeClosed; got != 0 {
		t.Fatalf("closed palette rebuilt items %d times over 5 frames, want 0", got)
	}

	// Opening the palette builds items and finds transcript matches.
	m.OpenPalette()
	m.palette.query = "wave3-palette-needle-token"
	beforeOpen := paletteItemsCalls.Load()
	tt.Frame()
	tt.Advance(time.Second)
	if paletteItemsCalls.Load() <= beforeOpen {
		t.Fatal("open palette did not build items")
	}
	if countText(tt, locales.PaletteTitle()) != baseTitleCount+1 || !tt.HasText("Codex task") {
		t.Fatalf("open palette missing expected match, titleCount=%d base=%d texts=%q",
			countText(tt, locales.PaletteTitle()), baseTitleCount, tt.Texts())
	}

	// Closing animates out without rescanning sessions, then stays idle at 0 scans.
	beforeClose := paletteItemsCalls.Load()
	m.closePalette()
	tt.Advance(30 * time.Millisecond)
	if countText(tt, locales.PaletteTitle()) != baseTitleCount+1 {
		t.Fatalf("palette did not animate out on close, titleCount=%d base=%d texts=%q",
			countText(tt, locales.PaletteTitle()), baseTitleCount, tt.Texts())
	}
	if got := paletteItemsCalls.Load() - beforeClose; got != 0 {
		t.Fatalf("closing palette rescanned items %d times during exit animation, want 0", got)
	}
	tt.Advance(time.Second)
	if countText(tt, locales.PaletteTitle()) != baseTitleCount {
		t.Fatalf("palette remained visible after exit animation, titleCount=%d base=%d",
			countText(tt, locales.PaletteTitle()), baseTitleCount)
	}

	afterSettled := paletteItemsCalls.Load()
	for range 5 {
		tt.Frame()
	}
	if got := paletteItemsCalls.Load() - afterSettled; got != 0 {
		t.Fatalf("settled closed palette rebuilt items %d times, want 0", got)
	}

	// Sibling dialog identity remains intact when palette is closed.
	m.OpenShortcuts()
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText(locales.ShortcutsTitle()) {
		t.Fatalf("sibling dialog (Shortcuts) failed to open, texts=%q", tt.Texts())
	}
}

func TestWave3ActiveEditorCachesProbes(t *testing.T) {
	prevStat := editorStatFn
	prevNow := editorNowFn
	invalidateEditorCache()
	defer func() {
		editorStatFn = prevStat
		editorNowFn = prevNow
		invalidateEditorCache()
	}()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	editorNowFn = func() time.Time { return now }

	home := filepath.Join(t.TempDir(), "fake-home")
	activeBundle := filepath.Join(home, "Applications", "Cursor.app")
	var statCalls atomic.Int64
	editorStatFn = func(p string) (os.FileInfo, error) {
		statCalls.Add(1)
		if p == activeBundle {
			return fakeDirInfo{name: filepath.Base(p)}, nil
		}
		return nil, os.ErrNotExist
	}

	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(newFakeCore())
	m.home = home
	m.UseSettings(Settings{Store: store})

	// First call probes filesystem and detects Cursor.
	if ed := m.activeEditor(); ed.ID != "cursor" {
		t.Fatalf("first activeEditor() = %+v, want cursor", ed)
	}
	afterFirst := statCalls.Load()
	if afterFirst == 0 {
		t.Fatal("expected initial probe to call stat")
	}

	// Repeated calls within TTL do zero filesystem I/O.
	for range 25 {
		if ed := m.activeEditor(); ed.ID != "cursor" {
			t.Fatalf("cached activeEditor() = %+v, want cursor", ed)
		}
	}
	if statCalls.Load() != afterFirst {
		t.Fatalf("cached calls issued %d extra stat calls, want 0", statCalls.Load()-afterFirst)
	}

	// Just before TTL expiry, still cached.
	now = now.Add(editorDetectCacheTTL - time.Second)
	if ed := m.activeEditor(); ed.ID != "cursor" {
		t.Fatalf("pre-expiry activeEditor() = %+v, want cursor", ed)
	}
	if statCalls.Load() != afterFirst {
		t.Fatalf("pre-expiry call issued %d extra stat calls, want 0", statCalls.Load()-afterFirst)
	}

	// After TTL expiry, cache refreshes and picks up a newly installed editor.
	activeBundle = filepath.Join(home, "Applications", "Zed.app")
	now = now.Add(2 * time.Second)
	if ed := m.activeEditor(); ed.ID != "zed" {
		t.Fatalf("post-expiry activeEditor() = %+v, want zed", ed)
	}
	afterExpiry := statCalls.Load()
	if afterExpiry <= afterFirst {
		t.Fatal("expected re-probe after TTL expiry")
	}

	// Explicit cache invalidation forces an immediate re-probe.
	invalidateEditorCache()
	activeBundle = filepath.Join(home, "Applications", "GoLand.app")
	if ed := m.activeEditor(); ed.ID != "goland" {
		t.Fatalf("post-invalidate activeEditor() = %+v, want goland", ed)
	}
	afterInvalidate := statCalls.Load()
	if afterInvalidate <= afterExpiry {
		t.Fatal("expected re-probe after invalidateEditorCache")
	}

	// Explicit user editor preference bypasses probing with zero stat calls.
	next := store.Get().Clone()
	next.Editor = "vscode"
	if err := store.Save(next); err != nil {
		t.Fatal(err)
	}
	if ed := m.activeEditor(); ed.ID != "vscode" {
		t.Fatalf("configured activeEditor() = %+v, want vscode", ed)
	}
	if statCalls.Load() != afterInvalidate {
		t.Fatalf("configured editor preference issued %d stat calls, want 0", statCalls.Load()-afterInvalidate)
	}
}

func TestWave3ArtifactPreviewCachesPathResolution(t *testing.T) {
	prevRoots := artifactExtraRoots
	prevEval := artifactEvalSymlinks
	prevStat := artifactStatFn
	prevNow := artifactNowFn
	invalidateArtifactPathCache()
	defer func() {
		artifactExtraRoots = prevRoots
		artifactEvalSymlinks = prevEval
		artifactStatFn = prevStat
		artifactNowFn = prevNow
		invalidateArtifactPathCache()
	}()

	root := t.TempDir()
	outsideDir := t.TempDir()
	artifactExtraRoots = []string{root}

	planPath := filepath.Join(root, "implementation_plan.md")
	outsidePath := filepath.Join(outsideDir, "README.md")
	if err := os.WriteFile(planPath, []byte("# Plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsidePath, []byte("# Outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	artifactNowFn = func() time.Time { return now }

	var evalCalls, statCalls atomic.Int64
	artifactEvalSymlinks = func(path string) (string, error) {
		evalCalls.Add(1)
		return filepath.EvalSymlinks(path)
	}
	artifactStatFn = func(name string) (os.FileInfo, error) {
		statCalls.Add(1)
		return os.Stat(name)
	}

	snap := agent.Snapshot{
		ID: "s-art",
		Items: []agent.Item{
			{ID: "t1", Kind: agent.ItemTool, Title: "Write " + planPath},
			{ID: "t2", Kind: agent.ItemTool, Title: "Read " + outsidePath},
			{ID: "t3", Kind: agent.ItemTool, Title: "Read /repo/main.go"},
		},
	}

	// First pass resolves and caches both positive and negative .md results.
	entries := buildTranscriptEntries(snap)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries (standalone plan + grouped 2 non-artifact tools), got %d", len(entries))
	}
	if entries[0].item.ID != "t1" {
		t.Fatalf("expected t1 standalone artifact entry, got %+v", entries[0])
	}
	firstEvals := evalCalls.Load()
	firstStats := statCalls.Load()
	if firstEvals == 0 || firstStats == 0 {
		t.Fatalf("expected initial syscalls, got eval=%d stat=%d", firstEvals, firstStats)
	}

	// Subsequent steady-state frames do ZERO EvalSymlinks / Stat calls.
	for range 10 {
		got := buildTranscriptEntries(snap)
		if len(got) != 2 || got[0].item.ID != "t1" {
			t.Fatalf("cached buildTranscriptEntries mismatch: %+v", got)
		}
		if _, ok := resolveAllowlistedArtifactPath(planPath); !ok {
			t.Fatal("cached resolveAllowlistedArtifactPath(planPath) returned false")
		}
		if _, ok := resolveAllowlistedArtifactPath(outsidePath); ok {
			t.Fatal("cached resolveAllowlistedArtifactPath(outsidePath) returned true")
		}
	}
	if evalCalls.Load() != firstEvals || statCalls.Load() != firstStats {
		t.Fatalf("steady-state cache hits performed syscalls: eval +%d, stat +%d",
			evalCalls.Load()-firstEvals, statCalls.Load()-firstStats)
	}

	// Deleting the file reflects once TTL expires.
	if err := os.Remove(planPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(artifactPathCacheTTL - time.Second)
	if _, ok := resolveAllowlistedArtifactPath(planPath); !ok {
		t.Fatal("expected cached positive result before TTL expiry")
	}
	now = now.Add(2 * time.Second)
	if _, ok := resolveAllowlistedArtifactPath(planPath); ok {
		t.Fatal("expected deleted artifact to resolve false after TTL expiry")
	}

	// Explicit OpenArtifactPreview bypasses stale negative cache for newly created files.
	walkthrough := filepath.Join(root, "walkthrough.md")
	if _, ok := resolveAllowlistedArtifactPath(walkthrough); ok {
		t.Fatal("expected missing walkthrough.md to resolve false")
	}
	if err := os.WriteFile(walkthrough, []byte("# Walkthrough\nAll done.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(newFakeCore())
	m.OpenArtifactPreview("s-claude", walkthrough)
	if !m.artifactPreview.open || m.artifactPreview.problem != "" || !strings.Contains(m.artifactPreview.content, "All done.") {
		t.Fatalf("OpenArtifactPreview did not refresh newly created file: %+v", m.artifactPreview)
	}

	// Cache size stays strictly bounded at artifactPathCacheMaxEntries.
	for i := range artifactPathCacheMaxEntries + 50 {
		now = now.Add(time.Millisecond)
		p := filepath.Join(root, fmt.Sprintf("missing-%04d.md", i))
		_, _ = resolveAllowlistedArtifactPath(p)
	}
	artifactPathMu.RLock()
	cacheLen := len(artifactPathCache)
	artifactPathMu.RUnlock()
	if cacheLen > artifactPathCacheMaxEntries {
		t.Fatalf("artifactPathCache grew to %d, exceeds max %d", cacheLen, artifactPathCacheMaxEntries)
	}
}

func TestWave3SidebarItemsMultiLevelTreeParity(t *testing.T) {
	now := time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)
	core := newFakeCore()

	// Build a multi-project, multi-level session forest:
	// - Project A: pinned idle root, root with busy great-grandchild (not archivable),
	//   plus 7 idle roots (exercises defaultProjectVisibleTrees cap + Show more).
	// - Project B: root with idle child + grandchild (archivable), waiting root (not archivable),
	//   and an orphaned busy child whose parent does not exist.
	// - Also verify cycle safety in buildBusyTreeIndex.
	sessions := []agent.Snapshot{
		{ID: "a-pin", Provider: agent.Claude, Cwd: "/proj-a", Title: "Pinned root", Pinned: true, Status: agent.StatusIdle, UpdatedAt: now.Add(-2 * time.Hour)},
		{ID: "a-deep", Provider: agent.Claude, Cwd: "/proj-a", Title: "Deep root", Status: agent.StatusIdle, UpdatedAt: now.Add(-5 * time.Minute)},
		{ID: "a-c1", ParentID: "a-deep", Provider: agent.Claude, Cwd: "/proj-a", Title: "Child 1", Status: agent.StatusIdle, UpdatedAt: now.Add(-4 * time.Minute)},
		{ID: "a-gc1", ParentID: "a-c1", Provider: agent.Claude, Cwd: "/proj-a", Title: "Grandchild 1", Status: agent.StatusIdle, UpdatedAt: now.Add(-3 * time.Minute)},
		{ID: "a-ggc1", ParentID: "a-gc1", Provider: agent.Claude, Cwd: "/proj-a", Title: "Great-grandchild 1", Status: agent.StatusWorking, UpdatedAt: now.Add(-1 * time.Minute)},
		{ID: "b-idle", Provider: agent.Codex, Cwd: "/proj-b", Title: "Idle tree root", Status: agent.StatusIdle, UpdatedAt: now.Add(-10 * time.Minute)},
		{ID: "b-c1", ParentID: "b-idle", Provider: agent.Codex, Cwd: "/proj-b", Title: "Idle child", Status: agent.StatusIdle, UpdatedAt: now.Add(-10 * time.Minute)},
		{ID: "b-gc1", ParentID: "b-c1", Provider: agent.Codex, Cwd: "/proj-b", Title: "Idle grandchild", Status: agent.StatusIdle, UpdatedAt: now.Add(-10 * time.Minute)},
		{ID: "b-wait", Provider: agent.Codex, Cwd: "/proj-b", Title: "Waiting root", Status: agent.StatusWaiting, Approvals: []agent.Approval{{ID: "ap1", Title: "Run test"}}, UpdatedAt: now.Add(-2 * time.Minute)},
		{ID: "b-orphan", ParentID: "missing-parent", Provider: agent.Codex, Cwd: "/proj-b", Title: "Orphan busy", Status: agent.StatusWorking, UpdatedAt: now.Add(-1 * time.Minute)},
	}
	for i := range 7 {
		sessions = append(sessions, agent.Snapshot{
			ID:        fmt.Sprintf("a-idle-%d", i),
			Provider:  agent.Claude,
			Cwd:       "/proj-a",
			Title:     fmt.Sprintf("Idle %d", i),
			Status:    agent.StatusIdle,
			UpdatedAt: now.Add(-time.Duration(20+i) * time.Minute),
		})
	}
	core.replace(sessions)

	// Verify buildBusyTreeIndex matches treeBusy for every single ID (and missing parent).
	busyIdx := buildBusyTreeIndex(sessions)
	for _, s := range sessions {
		if got, want := busyIdx[s.ID], treeBusy(sessions, s.ID); got != want {
			t.Fatalf("busyIdx[%q] = %v, want %v", s.ID, got, want)
		}
	}
	if busyIdx["missing-parent"] {
		t.Fatal("busyIdx should not mark non-existent missing-parent as busy")
	}
	if !busyIdx["a-deep"] || !busyIdx["a-c1"] || !busyIdx["a-gc1"] || !busyIdx["a-ggc1"] {
		t.Fatalf("expected busy great-grandchild to propagate up to root: %+v", busyIdx)
	}
	if busyIdx["b-idle"] {
		t.Fatal("idle tree b-idle must not be marked busy")
	}

	// Verify cycle safety in buildBusyTreeIndex.
	cyclic := []agent.Snapshot{
		{ID: "c1", ParentID: "c2", Status: agent.StatusIdle},
		{ID: "c2", ParentID: "c1", Status: agent.StatusWorking},
		{ID: "c3", ParentID: "c3", Status: agent.StatusWorking},
	}
	cycIdx := buildBusyTreeIndex(cyclic)
	if !cycIdx["c1"] || !cycIdx["c2"] || !cycIdx["c3"] {
		t.Fatalf("cyclic busy index mismatch: %+v", cycIdx)
	}

	// Verify sidebarItems in filterAll mode.
	m := NewModel(core)
	m.now = func() time.Time { return now }
	m.Select("a-pin")
	items := m.sidebarItems()

	projA := filepath.Clean("/proj-a")
	projB := filepath.Clean("/proj-b")
	var projAStats, projBStats projectGroupStats
	var deepItem sidebarItem
	var showMoreA int
	for _, it := range items {
		switch it.project {
		case projA:
			projAStats = it.projectStats
		case projB:
			projBStats = it.projectStats
		}
		if it.row.ID == "a-deep" {
			deepItem = it
		}
		if it.showMoreProject == projA {
			showMoreA = it.hiddenCount
		}
	}
	if projAStats.roots != 9 || projAStats.working != 1 || projAStats.archivable != 7 {
		t.Fatalf("proj-a stats = %+v, want roots=9 working=1 archivable=7", projAStats)
	}
	if slices.Contains(projAStats.archivableIDs, "a-deep") || slices.Contains(projAStats.archivableIDs, "a-pin") {
		t.Fatalf("proj-a archivableIDs should exclude busy-descendant root and pinned root: %v", projAStats.archivableIDs)
	}
	if deepItem.childTotal != 3 || deepItem.childBusy != 1 || !deepItem.childExpanded {
		t.Fatalf("a-deep item = childTotal:%d childBusy:%d expanded:%v, want 3, 1, true",
			deepItem.childTotal, deepItem.childBusy, deepItem.childExpanded)
	}
	if showMoreA != 2 {
		t.Fatalf("proj-a hiddenCount = %d, want 2 (7 idle roots capped at %d)", showMoreA, defaultProjectVisibleTrees)
	}
	if projBStats.roots != 3 || projBStats.waiting != 1 || projBStats.working != 1 || projBStats.archivable != 1 {
		t.Fatalf("proj-b stats = %+v, want roots=3 waiting=1 working=1 archivable=1", projBStats)
	}
	if !slices.Equal(projBStats.archivableIDs, []string{"b-idle"}) {
		t.Fatalf("proj-b archivableIDs = %v, want [b-idle]", projBStats.archivableIDs)
	}

	// Verify filterRecent preserves bucket order and multi-level child counts.
	m.sidebarFilter = filterRecent
	recentItems := m.sidebarItems()
	var sawActiveBucket, sawDeepInRecent bool
	for _, it := range recentItems {
		if it.timeBucket == "active" {
			sawActiveBucket = true
		}
		if it.row.ID == "a-deep" {
			sawDeepInRecent = true
			if it.childTotal != 3 || it.childBusy != 1 {
				t.Fatalf("recent a-deep = %+v", it)
			}
		}
	}
	if !sawActiveBucket || !sawDeepInRecent {
		t.Fatalf("filterRecent missing active bucket or deep tree: active=%v deep=%v", sawActiveBucket, sawDeepInRecent)
	}

	// Verify filterAttention still routes cleanly through sidebar_attention.go.
	m.sidebarFilter = filterAttention
	attnItems := m.sidebarItems()
	sawUrgent := false
	for _, it := range attnItems {
		if it.attentionSection == "urgent" {
			sawUrgent = true
		}
	}
	if !sawUrgent {
		t.Fatalf("filterAttention missing urgent section: %+v", attnItems)
	}

	// Parity check on a larger 200-session multi-level forest.
	var big []agent.Snapshot
	for r := range 40 {
		rootID := fmt.Sprintf("r-%d", r)
		proj := fmt.Sprintf("/big-proj-%d", r%5)
		big = append(big, agent.Snapshot{
			ID:        rootID,
			Provider:  agent.Claude,
			Cwd:       proj,
			Title:     rootID,
			Status:    agent.StatusIdle,
			UpdatedAt: now.Add(-time.Duration(r) * time.Minute),
		})
		parent := rootID
		for d := range 4 {
			cid := fmt.Sprintf("%s-d%d", rootID, d)
			st := agent.StatusIdle
			if r%4 == 0 && d == 3 {
				st = agent.StatusWorking
			}
			big = append(big, agent.Snapshot{
				ID:        cid,
				ParentID:  parent,
				Provider:  agent.Claude,
				Cwd:       proj,
				Title:     cid,
				Status:    st,
				UpdatedAt: now.Add(-time.Duration(r) * time.Minute),
			})
			parent = cid
		}
	}
	core.replace(big)
	m.Refresh()
	m.sidebarFilter = filterAll
	bigItems := m.sidebarItems()
	gotArch := map[string]bool{}
	for _, it := range bigItems {
		if it.project != "" {
			for _, id := range it.projectStats.archivableIDs {
				gotArch[id] = true
			}
		}
	}
	for _, s := range big {
		if s.ParentID != "" {
			continue
		}
		if got, want := gotArch[s.ID], m.archivableRoot(s); got != want {
			t.Fatalf("big forest archivable mismatch for %s: got %v, want %v", s.ID, got, want)
		}
	}
}

func TestWave3DiffModalCachesHighlightingAndInvalidates(t *testing.T) {
	invalidateDiffRenderCache()
	defer invalidateDiffRenderCache()

	patchV1 := strings.Join([]string{
		"diff --git a/service.go b/service.go",
		"--- a/service.go",
		"+++ b/service.go",
		"@@ -10,4 +10,4 @@ func run()",
		" package main",
		`-return fetchOld("alice", 10)`,
		`+return fetchNew("alice", 20)`,
		" // done",
	}, "\n") + "\n"

	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "service.go", Status: "modified", Added: 1, Deleted: 1}},
				Patch: patchV1,
			},
		},
	}

	m := NewModel(core)
	tt := newTester(t, m)

	// Side-by-side mode: 1 build on first frame, 0 rebuilds on subsequent frames.
	beforeSplit := diffRenderBuilds.Load()
	m.openDiffModal(core.changes["s-claude"].Changes.Files)
	tt.Frame()
	afterFirstFrame := diffRenderBuilds.Load()
	if afterFirstFrame-beforeSplit != 1 {
		t.Fatalf("first split diff frame performed %d builds, want 1", afterFirstFrame-beforeSplit)
	}
	for range 5 {
		tt.Frame()
	}
	if diffRenderBuilds.Load() != afterFirstFrame {
		t.Fatalf("steady-state split diff frames performed %d extra builds, want 0", diffRenderBuilds.Load()-afterFirstFrame)
	}
	if !tt.HasText(`return fetchNew("alice", 20)`) {
		t.Fatalf("split diff missing rendered line, texts=%q", tt.Texts())
	}

	// Unified mode: 1 build on mode switch, 0 rebuilds on subsequent frames.
	m.diffUnified = true
	tt.Frame()
	afterUnified := diffRenderBuilds.Load()
	if afterUnified-afterFirstFrame != 1 {
		t.Fatalf("switching to unified performed %d builds, want 1", afterUnified-afterFirstFrame)
	}
	for range 5 {
		tt.Frame()
	}
	if diffRenderBuilds.Load() != afterUnified {
		t.Fatalf("steady-state unified diff frames performed %d extra builds, want 0", diffRenderBuilds.Load()-afterUnified)
	}
	if !tt.HasText(`+return fetchNew("alice", 20)`) {
		t.Fatalf("unified diff missing rendered line, texts=%q", tt.Texts())
	}

	// Switching back to split hits cache with 0 rebuilds.
	m.diffUnified = false
	tt.Frame()
	if diffRenderBuilds.Load() != afterUnified {
		t.Fatalf("returning to split mode caused %d rebuilds, want 0", diffRenderBuilds.Load()-afterUnified)
	}

	// Content change invalidates cache and renders updated diff.
	patchV2 := strings.ReplaceAll(patchV1, "fetchNew", "fetchUpdated")
	core.changes["s-claude"] = changes.Result{
		State: changes.Ready,
		Changes: gitx.Changes{
			Files: []gitx.FileChange{{Path: "service.go", Status: "modified", Added: 1, Deleted: 1}},
			Patch: patchV2,
		},
	}
	tt.Frame()
	afterContentChange := diffRenderBuilds.Load()
	if afterContentChange-afterUnified != 1 {
		t.Fatalf("patch content change performed %d builds, want 1", afterContentChange-afterUnified)
	}
	if !tt.HasText(`return fetchUpdated("alice", 20)`) {
		t.Fatalf("updated diff content missing, texts=%q", tt.Texts())
	}

	// Theme change (Dark vs Light) invalidates cache and produces theme-specific span colors.
	ch := core.changes["s-claude"].Changes
	fc := ch.Files[0]
	darkCached := m.cachedDiffView("s-claude", ch, fc, theme.Dark(), true)
	afterDark := diffRenderBuilds.Load()
	lightCached := m.cachedDiffView("s-claude", ch, fc, theme.Light(), true)
	afterLight := diffRenderBuilds.Load()
	if afterLight-afterDark != 1 {
		t.Fatalf("theme change did not trigger cache rebuild: dark=%d light=%d", afterDark, afterLight)
	}
	// Repeating Dark hits cache.
	darkAgain := m.cachedDiffView("s-claude", ch, fc, theme.Dark(), true)
	if diffRenderBuilds.Load() != afterLight {
		t.Fatal("repeat Dark lookup missed cache")
	}
	if darkAgain != darkCached {
		t.Fatal("expected identical cached entry pointer for repeat Dark lookup")
	}
	// Verify highlighted spans actually differ in color between Dark and Light tokens.
	darkColor := darkCached.unified[2].spans[0].Color
	lightColor := lightCached.unified[2].spans[0].Color
	if darkColor == lightColor {
		t.Fatalf("expected distinct span colors for Dark (%+v) vs Light (%+v)", darkColor, lightColor)
	}

	// Cache size stays bounded at diffRenderCacheMaxEntries under churn.
	for i := range diffRenderCacheMaxEntries + 15 {
		name := fmt.Sprintf("file_%02d.go", i)
		p := fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -1,0 +1,1 @@\n+var x = %d\n", name, name, name, name, i)
		m.cachedDiffView("s-claude", gitx.Changes{
			Files: []gitx.FileChange{{Path: name, Status: "modified", Added: 1}},
			Patch: p,
		}, gitx.FileChange{Path: name}, theme.Dark(), i%2 == 0)
	}
	diffRenderMu.Lock()
	entriesLen := len(diffRenderEntries)
	diffRenderMu.Unlock()
	if entriesLen > diffRenderCacheMaxEntries {
		t.Fatalf("diffRenderEntries grew to %d, exceeds max %d", entriesLen, diffRenderCacheMaxEntries)
	}
}
