package view

import (
	"context"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

const (
	defaultProjectVisibleTrees = 5
	recentActivityWindow       = 30 * time.Minute
)

// freshnessTier classifies how recently a session actually ran, powering both
// the cross-project "Recent" timeline buckets and per-row visual contrast.
type freshnessTier int

const (
	freshActive freshnessTier = iota
	freshJustRan
	freshToday
	freshYesterday
	freshStale
	freshNeverRun
)

// projectKey keys a project's heading in the sidebar.
type projectKey string

// timeBucketKey keys a chronological section heading in the Recent view.
type timeBucketKey string

// projectMoreKey keys a project's "Show N more…" row in the sidebar.
type projectMoreKey string

// projectGroupStats summarizes the sessions inside one project group for
// collapsed badges and bulk-archive actions.
type projectGroupStats struct {
	roots      int
	working    int
	waiting    int
	recent     int
	archived   int
	archivable int
	// archivableIDs are the top-level sessions the group shows that its
	// "Archive finished" action archives: exactly the ones archivable counts.
	archivableIDs []string
	// messyTitleIDs are top-level sessions with raw URLs or overly long titles
	// eligible for batch AI title tidying.
	messyTitleIDs []string
}

// sidebarItem is one virtualized row of the sidebar: a project heading, a
// time-bucket heading (in Recent view), a session row (with optional sub-agent
// fold badge and project pill), or a "Show N more…" row.
type sidebarItem struct {
	project                   string
	projectStats              projectGroupStats
	timeBucket                string
	timeBucketLabel           string
	timeBucketCount           int
	timeBucketTier            freshnessTier
	attentionSection          string
	attentionSectionLabel     string
	attentionSectionCount     int
	attentionSectionUrgent    bool
	attentionSectionHasUnread bool
	attentionWfRun            *wfengine.RunRecord
	attentionInfo             attentionInfo
	showMoreProject           string
	hiddenCount               int
	archivedToggleProject     string
	archivedToggleCount       int
	archivedToggleExpanded    bool
	archivedEntry             *archivedRootEntry
	row                       sessionRow
	showProjectBadge          bool
	childTotal                int
	childBusy                 int
	childExpanded             bool
}

type projectTree struct {
	root     sessionRow
	children []sessionRow
}

// projectOf is the project a session works on: the repository its own
// worktree was cut from, or its folder. Headings show its last element.
func projectOf(s agent.Snapshot) string {
	if s.Repo != "" {
		return filepath.Clean(s.Repo)
	}
	return filepath.Clean(s.Cwd)
}

func (m *Model) projectDisplayName(project string) string {
	if env, ok := m.environmentFor(project); ok {
		return env.DisplayName()
	}
	return filepath.Base(project)
}

// loadSidebarProjects hydrates persisted folded and pinned project maps from
// settings.json when settings are attached.
func (m *Model) loadSidebarProjects() {
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return
	}
	cur := m.settings.hooks.Store.Get()
	m.foldedProjects = make(map[string]bool, len(cur.SidebarFoldedProjects))
	for _, p := range cur.SidebarFoldedProjects {
		if p = strings.TrimSpace(p); p != "" {
			m.foldedProjects[filepath.Clean(p)] = true
		}
	}
	m.pinnedProjects = make(map[string]bool, len(cur.SidebarPinnedProjects))
	for _, p := range cur.SidebarPinnedProjects {
		if p = strings.TrimSpace(p); p != "" {
			m.pinnedProjects[filepath.Clean(p)] = true
		}
	}
	if cur.SidebarViewMode == "recent" {
		m.sidebarFilter = filterRecent
	}
	m.hydrateSidebarAttention(cur)
}

func (m *Model) setSidebarFilter(idx int) {
	m.sidebarFilter = idx
	if idx != filterAll && idx != filterRecent {
		return
	}
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return
	}
	mode := ""
	if idx == filterRecent {
		mode = "recent"
	}
	cur := m.settings.hooks.Store.Get()
	if cur.SidebarViewMode == mode {
		return
	}
	next := cur.Clone()
	next.SidebarViewMode = mode
	m.saveChoices(next)
}

// saveSidebarProjects persists folded and pinned project paths to settings.json.
func (m *Model) saveSidebarProjects() {
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return
	}
	cur := m.settings.hooks.Store.Get()
	next := cur.Clone()
	next.SidebarFoldedProjects = sortedTrueKeys(m.foldedProjects)
	next.SidebarPinnedProjects = sortedTrueKeys(m.pinnedProjects)
	if !next.Equal(cur) {
		m.saveChoices(next)
	}
}

func sortedTrueKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v && k != "" {
			out = append(out, filepath.Clean(k))
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (m *Model) setProjectFolded(project string, folded bool) {
	if m.foldedProjects == nil {
		m.foldedProjects = map[string]bool{}
	}
	clean := filepath.Clean(project)
	if folded {
		m.foldedProjects[clean] = true
	} else {
		delete(m.foldedProjects, clean)
	}
	m.saveSidebarProjects()
}

func (m *Model) toggleProjectPinned(project string) {
	if m.pinnedProjects == nil {
		m.pinnedProjects = map[string]bool{}
	}
	clean := filepath.Clean(project)
	if m.pinnedProjects[clean] {
		delete(m.pinnedProjects, clean)
	} else {
		m.pinnedProjects[clean] = true
	}
	m.saveSidebarProjects()
}

func (m *Model) collapseOtherProjects(keep string) {
	keep = filepath.Clean(keep)
	if m.foldedProjects == nil {
		m.foldedProjects = map[string]bool{}
	}
	for _, p := range m.allSidebarProjects() {
		if p == keep {
			delete(m.foldedProjects, p)
		} else {
			m.foldedProjects[p] = true
		}
	}
	m.saveSidebarProjects()
}

func (m *Model) setAllProjectsFolded(folded bool) {
	if m.foldedProjects == nil {
		m.foldedProjects = map[string]bool{}
	}
	if !folded {
		clear(m.foldedProjects)
	} else {
		for _, p := range m.allSidebarProjects() {
			m.foldedProjects[p] = true
		}
	}
	m.saveSidebarProjects()
}

// archiveCompletedInProject archives the sessions ids names, the ones the
// project's menu counted under the sidebar's search and filter, each only if
// it may still be archived as it is now: still a top-level session of the
// project, not pinned, not the personal assistant, its tree not at work.
// Sessions the menu did not count, filtered out or hidden, are never touched.
func (m *Model) archiveCompletedInProject(project string, ids []string) {
	clean := filepath.Clean(project)
	for _, id := range ids {
		s, ok := m.session(id)
		if !ok || isDraftSession(s.ID) || projectOf(s) != clean || !m.archivableRoot(s) {
			continue
		}
		m.archive(s)
	}
}

// buildBusyTreeIndex computes in O(N) the set of session IDs whose subtree
// (the session itself or any descendant in sessions) is currently AtWork.
// When no session is busy it returns nil with zero heap allocations.
func buildBusyTreeIndex(sessions []agent.Snapshot) map[string]bool {
	anyBusy := false
	for i := range sessions {
		if sessions[i].AtWork() {
			anyBusy = true
			break
		}
	}
	if !anyBusy {
		return nil
	}
	parent := make(map[string]string, len(sessions))
	for i := range sessions {
		s := &sessions[i]
		if s.ID == "" {
			continue
		}
		if s.ParentID != "" && s.ParentID != s.ID {
			parent[s.ID] = s.ParentID
		} else {
			parent[s.ID] = ""
		}
	}
	busy := make(map[string]bool)
	for i := range sessions {
		if !sessions[i].AtWork() || sessions[i].ID == "" {
			continue
		}
		for cur := sessions[i].ID; cur != "" && !busy[cur]; {
			p, ok := parent[cur]
			if !ok {
				break
			}
			busy[cur] = true
			cur = p
		}
	}
	return busy
}

// archivableRoot reports whether a project's "Archive finished" may put s
// away: a top-level session, not pinned, not the personal assistant, and
// nothing in its tree at work.
func (m *Model) archivableRoot(s agent.Snapshot) bool {
	if s.ParentID != "" || s.Pinned {
		return false
	}
	if comp := m.companionSessionID(); comp != "" && s.ID == comp {
		return false
	}
	return !treeBusy(m.sessions, s.ID)
}

func (m *Model) archivableRootWith(s agent.Snapshot, compID string, busyTrees map[string]bool) bool {
	if s.ParentID != "" || s.Pinned {
		return false
	}
	if compID != "" && s.ID == compID {
		return false
	}
	return !busyTrees[s.ID]
}

// allSidebarProjects returns all known project folders currently represented by
// active sessions or saved environments, pinned projects first.
func (m *Model) allSidebarProjects() []string {
	var order []string
	seen := map[string]bool{}
	compID := m.companionSessionID()
	for _, r := range treeRows(m.visibleSidebarSessions()) {
		if r.depth != 0 {
			continue
		}
		if compID != "" && r.ID == compID {
			continue
		}
		p := projectOf(r.Snapshot)
		if p != "" && !seen[p] {
			seen[p] = true
			order = append(order, p)
		}
	}
	if envs := m.environments(); envs != nil {
		for _, env := range envs.List() {
			p := filepath.Clean(env.Path)
			if p != "" && !seen[p] {
				seen[p] = true
				order = append(order, p)
			}
		}
	}
	_, archOrder, _ := m.archivedByProject(false)
	for _, p := range archOrder {
		if p != "" && !seen[p] {
			seen[p] = true
			order = append(order, p)
		}
	}
	return m.sortPinnedProjects(order)
}

func (m *Model) sortPinnedProjects(order []string) []string {
	if len(m.pinnedProjects) == 0 || len(order) < 2 {
		return order
	}
	var pinned, rest []string
	for _, p := range order {
		if m.pinnedProjects[p] {
			pinned = append(pinned, p)
		} else {
			rest = append(rest, p)
		}
	}
	if len(pinned) == 0 || len(rest) == 0 {
		return order
	}
	return append(pinned, rest...)
}

// shownRows are the sidebar's sessions in the order it shows them.
func (m *Model) shownRows() []sessionRow {
	var out []sessionRow
	for _, it := range m.sidebarItems() {
		if it.row.ID != "" && !isDraftSession(it.row.ID) {
			out = append(out, it.row)
		}
	}
	return out
}

func partitionTrees(rows []sessionRow) []projectTree {
	if len(rows) == 0 {
		return nil
	}
	rootCount := 0
	for i := range rows {
		if rows[i].depth == 0 || i == 0 {
			rootCount++
		}
	}
	trees := make([]projectTree, 0, rootCount)
	for i := 0; i < len(rows); {
		j := i + 1
		for j < len(rows) && rows[j].depth != 0 {
			j++
		}
		var children []sessionRow
		if j > i+1 {
			children = rows[i+1 : j]
		}
		trees = append(trees, projectTree{
			root:     rows[i],
			children: children,
		})
		i = j
	}
	return trees
}

func (m *Model) treeExpanded(rootID string, children []sessionRow, searching bool) bool {
	if len(children) == 0 {
		return false
	}
	if searching || m.sidebarFilter != filterAll {
		return true
	}
	// The session shown, or in the split, is always listed: a tree folded
	// by hand opens while one of its sessions is open, and folds again,
	// as it was set, once the user moves elsewhere.
	for _, ch := range children {
		if ch.ID == m.selected || (m.splitID != "" && ch.ID == m.splitID) {
			return true
		}
	}
	if ov, ok := m.childTreeOverride[rootID]; ok {
		return ov
	}
	for _, ch := range children {
		if ch.Status.Busy() {
			return true
		}
	}
	return false
}

func (m *Model) treeMustStayVisible(t projectTree) bool {
	if isDraftSession(t.root.ID) || t.root.Pinned {
		return true
	}
	check := func(s agent.Snapshot) bool {
		return s.Status.Busy() || len(s.Approvals) > 0 || s.ID == m.selected || (m.splitID != "" && s.ID == m.splitID) || m.unread(s) || m.needsUser(s)
	}
	if check(t.root.Snapshot) {
		return true
	}
	for _, ch := range t.children {
		if check(ch.Snapshot) {
			return true
		}
	}
	return false
}

func hasSessionRun(s agent.Snapshot) bool {
	return s.Status != agent.StatusIdle || len(s.Items) > 0 || s.Usage.Input > 0 || s.Usage.Output > 0 || s.Usage.Work > 0 || s.BackgroundRunning() > 0
}

func isSameLocalDay(a, b time.Time) bool {
	ay, am, ad := a.In(b.Location()).Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func sessionFreshness(s agent.Snapshot, now time.Time) freshnessTier {
	if s.AtWork() || len(s.Approvals) > 0 {
		return freshActive
	}
	if !hasSessionRun(s) {
		return freshNeverRun
	}
	if s.UpdatedAt.IsZero() {
		return freshStale
	}
	if now.Sub(s.UpdatedAt) <= recentActivityWindow {
		return freshJustRan
	}
	if isSameLocalDay(s.UpdatedAt, now) {
		return freshToday
	}
	if isSameLocalDay(s.UpdatedAt, now.AddDate(0, 0, -1)) {
		return freshYesterday
	}
	return freshStale
}

func treeLastActiveAt(t projectTree) time.Time {
	best := t.root.UpdatedAt
	for _, ch := range t.children {
		if ch.UpdatedAt.After(best) {
			best = ch.UpdatedAt
		}
	}
	return best
}

func treeFreshness(t projectTree, now time.Time) freshnessTier {
	best := sessionFreshness(t.root.Snapshot, now)
	for _, ch := range t.children {
		if tier := sessionFreshness(ch.Snapshot, now); tier < best {
			best = tier
		}
	}
	return best
}

func treeActivePriority(t projectTree) int {
	best := activePriority(t.root.Snapshot)
	for _, ch := range t.children {
		if p := activePriority(ch.Snapshot); p < best {
			best = p
		}
	}
	return best
}

func (m *Model) computeProjectStats(rows []sessionRow) projectGroupStats {
	return m.computeProjectStatsWith(rows, m.now(), m.companionSessionID(), buildBusyTreeIndex(m.sessions))
}

func (m *Model) computeProjectStatsWith(rows []sessionRow, now time.Time, compID string, busyTrees map[string]bool) projectGroupStats {
	var st projectGroupStats
	for _, r := range rows {
		if isDraftSession(r.ID) {
			continue
		}
		if r.depth == 0 {
			st.roots++
			if sessionFreshness(r.Snapshot, now) == freshJustRan {
				st.recent++
			}
			if m.archivableRootWith(r.Snapshot, compID, busyTrees) {
				st.archivable++
				st.archivableIDs = append(st.archivableIDs, r.ID)
			}
			if len(r.Items) > 0 && isMessySessionTitle(r.Title) {
				st.messyTitleIDs = append(st.messyTitleIDs, r.ID)
			}
		}
		if len(r.Approvals) > 0 || r.Status == agent.StatusWaiting {
			st.waiting++
		} else if r.Status == agent.StatusWorking {
			st.working++
		}
	}
	return st
}

// sidebarItems groups the sidebar's rows by project (pinned projects first,
// then activity order), or flattens them into chronological activity buckets
// across all projects when filterRecent is active.
func (m *Model) sidebarItems() []sidebarItem {
	rows := m.sidebarRows()
	searching := strings.TrimSpace(m.sidebarQuery) != ""
	if m.sidebarFilter == filterRecent {
		return m.recentSidebarItems(rows, searching)
	}
	if m.sidebarFilter == filterAttention {
		return m.attentionSidebarItems(rows, searching)
	}
	var archByProj map[string][]archivedRootEntry
	var archOrder []string
	if m.sidebarFilter == filterAll {
		archByProj, archOrder, _ = m.archivedByProject(false)
	}
	statsCompID := m.companionSessionID()
	compID := ""
	if !searching && m.sidebarFilter == filterAll {
		compID = statsCompID
	}
	var order []string
	groups := map[string][]sessionRow{}
	project := ""
	skipComp := false
	for _, r := range rows {
		if r.depth == 0 {
			skipComp = compID != "" && r.ID == compID
			project = projectOf(r.Snapshot)
		}
		if skipComp {
			continue
		}
		if _, ok := groups[project]; !ok {
			order = append(order, project)
		}
		groups[project] = append(groups[project], r)
	}
	if !searching && m.sidebarFilter == filterAll {
		if envs := m.environments(); envs != nil {
			for _, env := range envs.List() {
				clean := filepath.Clean(env.Path)
				if _, ok := groups[clean]; !ok {
					order = append(order, clean)
					groups[clean] = nil
				}
			}
		}
		if m.newSession.open && m.selected == draftSessionID {
			if dp := strings.TrimSpace(m.newSession.cwd); dp != "" {
				clean := filepath.Clean(dp)
				draftRow := sessionRow{Snapshot: m.draftSnapshot()}
				if _, ok := groups[clean]; !ok {
					order = append([]string{clean}, order...)
				}
				groups[clean] = append([]sessionRow{draftRow}, groups[clean]...)
			}
		}
	}
	if m.sidebarFilter == filterAll {
		q := strings.ToLower(strings.TrimSpace(m.sidebarQuery))
		for _, p := range archOrder {
			if p == "" {
				continue
			}
			if _, ok := groups[p]; ok {
				continue
			}
			if !searching {
				order = append(order, p)
				groups[p] = nil
				continue
			}
			for _, entry := range archByProj[p] {
				if strings.Contains(strings.ToLower(sessionTitle(entry.snap)), q) ||
					strings.Contains(strings.ToLower(entry.snap.Cwd), q) {
					order = append(order, p)
					groups[p] = nil
					break
				}
			}
		}
	}
	order = m.sortPinnedProjects(order)

	// Optional single-project filter from the top dropdown. It holds while
	// the project is one the dropdown offers: a filter or search that only
	// finds nothing in it shows nothing (the empty state), not another
	// project, and keeps the choice for when matches come back.
	if m.sidebarProject != "" && !searching {
		switch {
		case slices.Contains(order, m.sidebarProject):
			order = []string{m.sidebarProject}
		case slices.Contains(m.allSidebarProjects(), m.sidebarProject):
			order = nil
		default:
			m.sidebarProject = ""
		}
	}

	now := m.now()
	busyTrees := buildBusyTreeIndex(m.sessions)
	query := strings.ToLower(strings.TrimSpace(m.sidebarQuery))
	out := make([]sidebarItem, 0, len(rows)+len(order))
	for _, p := range order {
		sortedRows := sortPinnedTrees(groups[p])
		stats := m.computeProjectStatsWith(sortedRows, now, statsCompID, busyTrees)
		var archList []archivedRootEntry
		if m.sidebarFilter == filterAll && len(archByProj[p]) > 0 {
			for _, entry := range archByProj[p] {
				if query == "" || strings.Contains(strings.ToLower(sessionTitle(entry.snap)), query) ||
					strings.Contains(strings.ToLower(entry.snap.Cwd), query) {
					archList = append(archList, entry)
				}
			}
			stats.archived = len(archList)
		}
		if p != "" {
			out = append(out, sidebarItem{project: p, projectStats: stats})
			if !searching && m.sidebarProject == "" && m.foldedProjects[p] {
				continue
			}
		}
		trees := partitionTrees(sortedRows)
		capIdle := !searching && m.sidebarFilter == filterAll && !m.expandedProjectAll[p]
		idleShown := 0
		hiddenTrees := 0
		for _, t := range trees {
			if capIdle && !m.treeMustStayVisible(t) {
				if idleShown >= defaultProjectVisibleTrees {
					hiddenTrees++
					continue
				}
				idleShown++
			}
			childBusy := 0
			for _, ch := range t.children {
				if ch.Status.Busy() {
					childBusy++
				}
			}
			expanded := m.treeExpanded(t.root.ID, t.children, searching)
			out = append(out, sidebarItem{
				row:           t.root,
				childTotal:    len(t.children),
				childBusy:     childBusy,
				childExpanded: expanded,
			})
			if expanded {
				for _, ch := range t.children {
					out = append(out, sidebarItem{row: ch})
				}
			}
		}
		if hiddenTrees > 0 {
			out = append(out, sidebarItem{showMoreProject: p, hiddenCount: hiddenTrees})
		}
		if len(archList) > 0 {
			archExpanded := searching || m.expandedProjectArchived[p]
			out = append(out, sidebarItem{
				archivedToggleProject:  p,
				archivedToggleCount:    len(archList),
				archivedToggleExpanded: archExpanded,
			})
			if archExpanded {
				for i := range archList {
					entryCopy := archList[i]
					out = append(out, sidebarItem{archivedEntry: &entryCopy})
				}
			}
		}
	}
	return out
}

// sortPinnedTrees places pinned top-level sessions (together with their child
// subtrees) before unpinned ones while preserving activity order within each.
func sortPinnedTrees(rows []sessionRow) []sessionRow {
	var pinned, rest []sessionRow
	inPinned := false
	for _, r := range rows {
		if r.depth == 0 {
			inPinned = r.Pinned
		}
		if inPinned {
			pinned = append(pinned, r)
		} else {
			rest = append(rest, r)
		}
	}
	if len(pinned) == 0 || len(rest) == 0 {
		return rows
	}
	return append(pinned, rest...)
}

// recentSidebarItems returns a cross-project flat chronological timeline
// bucketed by activity recency (Active now, Just ran, Today, Yesterday,
// Earlier, Not started), showing each session's project badge inline.
func (m *Model) recentSidebarItems(rows []sessionRow, searching bool) []sidebarItem {
	compID := ""
	if !searching {
		compID = m.companionSessionID()
	}
	trees := partitionTrees(rows)
	filterProject := ""
	if m.sidebarProject != "" && !searching {
		if slices.Contains(m.allSidebarProjects(), m.sidebarProject) {
			filterProject = m.sidebarProject
		} else {
			m.sidebarProject = ""
		}
	}

	type recentTree struct {
		tree           projectTree
		lastActiveAt   time.Time
		activePriority int
	}
	now := m.now()
	var buckets [6][]recentTree
	for _, t := range trees {
		if compID != "" && t.root.ID == compID {
			continue
		}
		if filterProject != "" && projectOf(t.root.Snapshot) != filterProject {
			continue
		}
		tier := treeFreshness(t, now)
		rt := recentTree{
			tree:         t,
			lastActiveAt: treeLastActiveAt(t),
		}
		if tier == freshActive {
			rt.activePriority = treeActivePriority(t)
		}
		buckets[tier] = append(buckets[tier], rt)
	}

	slices.SortStableFunc(buckets[freshActive], func(a, b recentTree) int {
		if a.activePriority != b.activePriority {
			return a.activePriority - b.activePriority
		}
		return b.lastActiveAt.Compare(a.lastActiveAt)
	})
	for tier := freshJustRan; tier <= freshNeverRun; tier++ {
		slices.SortStableFunc(buckets[tier], func(a, b recentTree) int {
			return b.lastActiveAt.Compare(a.lastActiveAt)
		})
	}

	meta := []struct {
		tier  freshnessTier
		key   string
		label string
	}{
		{freshActive, "active", locales.SidebarRecentActive()},
		{freshJustRan, "just-ran", locales.SidebarRecentJustRan()},
		{freshToday, "today", locales.SidebarRecentToday()},
		{freshYesterday, "yesterday", locales.SidebarRecentYesterday()},
		{freshStale, "earlier", locales.SidebarRecentEarlier()},
		{freshNeverRun, "never-run", locales.SidebarRecentNeverRun()},
	}

	out := make([]sidebarItem, 0, len(rows)+len(meta)+1)
	if !searching && m.newSession.open && m.selected == draftSessionID {
		out = append(out, sidebarItem{row: sessionRow{Snapshot: m.draftSnapshot()}})
	}
	for _, b := range meta {
		list := buckets[b.tier]
		if len(list) == 0 {
			continue
		}
		out = append(out, sidebarItem{
			timeBucket:      b.key,
			timeBucketLabel: b.label,
			timeBucketCount: len(list),
			timeBucketTier:  b.tier,
		})
		for _, rt := range list {
			t := rt.tree
			childBusy := 0
			for _, ch := range t.children {
				if ch.Status.Busy() {
					childBusy++
				}
			}
			expanded := m.treeExpanded(t.root.ID, t.children, searching)
			out = append(out, sidebarItem{
				row:              t.root,
				showProjectBadge: true,
				childTotal:       len(t.children),
				childBusy:        childBusy,
				childExpanded:    expanded,
			})
			if expanded {
				for _, ch := range t.children {
					out = append(out, sidebarItem{row: ch, showProjectBadge: true})
				}
			}
		}
	}
	return out
}

func (it sidebarItem) key() any {
	if it.attentionSection != "" {
		return attentionSectionKey(it.attentionSection)
	}
	if it.attentionWfRun != nil {
		return attentionWfKey(it.attentionWfRun.ID)
	}
	if it.archivedToggleProject != "" {
		return projectArchivedKey(it.archivedToggleProject)
	}
	if it.archivedEntry != nil {
		return archivedSessionKey(it.archivedEntry.snap.ID)
	}
	if it.showMoreProject != "" {
		return projectMoreKey(it.showMoreProject)
	}
	if it.timeBucket != "" {
		return timeBucketKey(it.timeBucket)
	}
	if it.row.ID == "" {
		return projectKey(it.project)
	}
	return sessionKey(it.row.ID)
}

func projectTagColor(name, project string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "blue":
		return ui.RGB(59, 130, 246)
	case "green":
		return ui.RGB(34, 197, 94)
	case "amber":
		return ui.RGB(245, 158, 11)
	case "purple":
		return ui.RGB(168, 85, 247)
	case "rose":
		return ui.RGB(244, 63, 94)
	case "teal":
		return ui.RGB(20, 184, 166)
	case "cyan":
		return ui.RGB(6, 182, 212)
	}
	palette := []ui.Color{
		ui.RGB(59, 130, 246),
		ui.RGB(16, 185, 129),
		ui.RGB(245, 158, 11),
		ui.RGB(139, 92, 246),
		ui.RGB(236, 72, 153),
		ui.RGB(20, 184, 166),
	}
	var h uint32 = 2166136261
	for i := 0; i < len(project); i++ {
		h ^= uint32(project[i])
		h *= 16777619
	}
	return palette[int(h)%len(palette)]
}

func formatRelativeAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	default:
		days := int(d / (24 * time.Hour))
		if days > 99 {
			return "99d+"
		}
		return strconv.Itoa(days) + "d"
	}
}

// projectHeading names a project above its sessions, collapses/expands the
// group on click (persisted to settings.json), displays collapsed activity
// badges, offers quick rules/env/+ buttons, and a right-click context menu.
func (m *Model) projectHeading(c *ui.Context, tk *theme.Tokens, project string, stats projectGroupStats) {
	name := m.projectDisplayName(project)
	folded := m.foldedProjects[project] && m.sidebarProject == ""
	pinned := m.pinnedProjects[project]
	colorName := ""
	if env, ok := m.environmentFor(project); ok {
		colorName = env.Color
	}
	dotColor := projectTagColor(colorName, project)

	row := ui.Row(c).Padding(8, 4, 2, 4).Gap(2).AlignItems(ui.Center).Radius(tk.BorderRadiusSM)
	row.Children(func() {
		toggle := ui.ButtonBase(c).Label(name).Row().Grow(1).MinWidth(0).Gap(5).Padding(2, 4).
			AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
		toggle.Children(func() {
			chevron := lucide.ChevronDown()
			if folded {
				chevron = lucide.ChevronRight()
			}
			ui.Icon(c, chevron).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			if pinned {
				ui.Icon(c, lucide.Pin()).FontSize(11).TextColor(tk.Primary).Shrink(0)
			}
			ui.Text(c, name).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.TextDescription).SingleLine()
			if stats.waiting > 0 {
				ui.Row(c).Padding(1, 5).Radius(8).Background(tk.WarningBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, strconv.Itoa(stats.waiting)).FontSize(10).FontWeight(600).TextColor(tk.WarningText).SingleLine()
				})
			} else if stats.working > 0 {
				ui.Row(c).Gap(3).Padding(1, 5).Radius(8).Background(tk.PrimaryBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(tk.Primary).Shrink(0)
					ui.Text(c, strconv.Itoa(stats.working)).FontSize(10).FontWeight(600).TextColor(tk.Primary).SingleLine()
				})
			} else if stats.recent > 0 {
				ui.Row(c).Gap(3).Padding(1, 5).Radius(8).Background(tk.SuccessBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(tk.SuccessText).Shrink(0)
					ui.Text(c, strconv.Itoa(stats.recent)).FontSize(10).FontWeight(600).TextColor(tk.SuccessText).SingleLine()
				})
			} else if folded && stats.roots > 0 {
				ui.Text(c, strconv.Itoa(stats.roots)).FontSize(10.5).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
			}
		})
		if toggle.Clicked() {
			m.setProjectFolded(project, !folded)
		}

		// Keep action icons whisper-quiet when idle and bright on hover so
		// narrow sidebars prioritize project names over icon clutter.
		actionsOpacity := float32(0.18)
		if row.Hovered() {
			actionsOpacity = 1
		}
		ui.Row(c).Gap(1).AlignItems(ui.Center).Opacity(actionsOpacity).Shrink(0).Children(func() {
			rulesLabel := locales.RulesOpen(name)
			if action.ActionIcon(c, lucide.FileText(), small(rulesLabel)).Label(rulesLabel).Clicked() {
				m.openProjectRules(project)
			}
			if m.environments() != nil {
				cfgLabel := locales.EnvConfigure(name)
				if action.ActionIcon(c, lucide.SlidersHorizontal(), small(cfgLabel)).Label(cfgLabel).Clicked() {
					m.openEnvironmentFor(project)
				}
			}
			addLabel := locales.SidebarNewInProject(name)
			if action.ActionIcon(c, lucide.Plus(), small(addLabel)).Label(addLabel).Clicked() {
				m.openNewSessionAt(project)
			}
		})
	})

	// Right-click context menu for project management.
	pinLabel, pinIcon := locales.SidebarPinProject(), lucide.Pin()
	if pinned {
		pinLabel, pinIcon = locales.SidebarUnpinProject(), lucide.PinOff()
	}
	focusLabel := locales.SidebarFocusProject()
	if m.sidebarProject == project {
		focusLabel = locales.SidebarAllProjects(strconv.Itoa(len(m.allSidebarProjects())))
	}
	menuItems := []overlay.MenuItem{
		{Key: "pin", Label: pinLabel, Icon: pinIcon},
		{Key: "focus", Label: focusLabel, Icon: lucide.FolderOpen()},
		{Key: "collapse-others", Label: locales.SidebarCollapseOthers(), Icon: lucide.ChevronsDownUp()},
		{Key: "collapse-all", Label: locales.SidebarCollapseAll(), Icon: lucide.ChevronsDownUp()},
		{Key: "expand-all", Label: locales.SidebarExpandAll(), Icon: lucide.ChevronsUpDown()},
	}
	if m.retitleSession != nil {
		menuItems = append(menuItems,
			overlay.MenuItem{Divider: true},
			overlay.MenuItem{
				Key:      "retitle-project",
				Label:    locales.SidebarBatchRetitle(strconv.Itoa(len(stats.messyTitleIDs))),
				Icon:     lucide.Sparkles(),
				Disabled: len(stats.messyTitleIDs) == 0 || m.batchRetitling[project],
			},
		)
	}
	if stats.archived > 0 {
		archLabel := locales.SidebarShowProjectArchived(strconv.Itoa(stats.archived))
		if m.expandedProjectArchived[project] {
			archLabel = locales.SidebarHideProjectArchived()
		}
		menuItems = append(menuItems, overlay.MenuItem{
			Key:   "toggle-archived",
			Label: archLabel,
			Icon:  lucide.Archive(),
		})
	}
	menuItems = append(menuItems,
		overlay.MenuItem{Divider: true},
		overlay.MenuItem{
			Key:      "archive-done",
			Label:    locales.SidebarArchiveProjectDone(strconv.Itoa(stats.archivable)),
			Icon:     lucide.Archive(),
			Danger:   true,
			Disabled: stats.archivable == 0,
		},
	)
	switch overlay.ContextMenu(c.Key(menuKey{"project-ctx", project}), row, overlay.DropdownMenuProps{Items: menuItems}) {
	case "pin":
		m.toggleProjectPinned(project)
	case "focus":
		if m.sidebarProject == project {
			m.sidebarProject = ""
		} else {
			m.sidebarProject = project
		}
	case "collapse-others":
		m.collapseOtherProjects(project)
	case "collapse-all":
		m.setAllProjectsFolded(true)
	case "expand-all":
		m.setAllProjectsFolded(false)
	case "toggle-archived":
		if m.expandedProjectArchived == nil {
			m.expandedProjectArchived = map[string]bool{}
		}
		next := !m.expandedProjectArchived[project]
		m.expandedProjectArchived[project] = next
		if next && m.foldedProjects[project] {
			m.setProjectFolded(project, false)
		}
	case "retitle-project":
		m.batchRetitleProject(project, stats.messyTitleIDs)
	case "archive-done":
		m.archiveCompletedInProject(project, stats.archivableIDs)
	}
}

// SetRetitleSession registers the background AI helper that generates a concise
// topic title for an existing session.
func (m *Model) SetRetitleSession(fn func(ctx context.Context, sessionID string) (string, error)) {
	m.retitleSession = fn
}

// isMessySessionTitle reports whether title looks like a raw URL or an overly
// long/truncated prompt that benefits from AI title tidying.
func isMessySessionTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.Contains(low, "://") {
		return true
	}
	if strings.HasSuffix(t, "…") || strings.HasSuffix(t, "...") {
		return true
	}
	return len([]rune(t)) > 24
}

func (m *Model) retitleSessionWithAI(s agent.Snapshot) {
	if m.retitleSession == nil || s.ID == "" || m.retitling[s.ID] {
		return
	}
	fn := m.retitleSession
	finish := func(title string, err error) {
		delete(m.retitling, s.ID)
		if err != nil {
			m.toast(feedback.ToastProps{
				Title:       locales.SidebarRetitleFailed(),
				Description: err.Error(),
				Type:        feedback.ToastError,
			})
			return
		}
		m.Refresh()
		m.toast(feedback.ToastProps{
			Title: locales.SidebarRetitleDone(title),
			Type:  feedback.ToastSuccess,
		})
	}
	if m.retitling == nil {
		m.retitling = map[string]bool{}
	}
	m.retitling[s.ID] = true
	if m.post == nil || m.background == nil {
		title, err := fn(context.Background(), s.ID)
		finish(title, err)
		return
	}
	post := m.post
	id := s.ID
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		title, err := fn(ctx, id)
		cancel()
		m.toMain(post, func() { finish(title, err) })
	})
}

func (m *Model) batchRetitleProject(project string, ids []string) {
	if m.retitleSession == nil || len(ids) == 0 {
		m.toast(feedback.ToastProps{Title: locales.SidebarBatchRetitleNone(), Type: feedback.ToastInfo})
		return
	}
	if m.batchRetitling[project] {
		return
	}
	if m.batchRetitling == nil {
		m.batchRetitling = map[string]bool{}
	}
	m.batchRetitling[project] = true
	targets := slices.Clone(ids)
	fn := m.retitleSession
	m.toast(feedback.ToastProps{
		Title: locales.SidebarBatchRetitleRunning(strconv.Itoa(len(targets))),
		Type:  feedback.ToastInfo,
	})
	finish := func(updated int) {
		delete(m.batchRetitling, project)
		m.Refresh()
		if updated > 0 {
			m.toast(feedback.ToastProps{
				Title: locales.SidebarBatchRetitleDone(strconv.Itoa(updated)),
				Type:  feedback.ToastSuccess,
			})
		} else {
			m.toast(feedback.ToastProps{
				Title: locales.SidebarRetitleFailed(),
				Type:  feedback.ToastWarning,
			})
		}
	}
	if m.post == nil || m.background == nil {
		updated := 0
		for _, id := range targets {
			if _, err := fn(context.Background(), id); err == nil {
				updated++
			}
		}
		finish(updated)
		return
	}
	post := m.post
	m.background(func() {
		updated := 0
		for _, id := range targets {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			_, err := fn(ctx, id)
			cancel()
			if err == nil {
				updated++
				m.toMain(post, func() { m.Refresh() })
			}
		}
		m.toMain(post, func() { finish(updated) })
	})
}

func (m *Model) recentBucketHeading(c *ui.Context, tk *theme.Tokens, it sidebarItem) {
	dotColor := tk.TextTertiary
	labelColor := tk.TextDescription
	switch it.timeBucketTier {
	case freshActive:
		dotColor = tk.Primary
		labelColor = tk.Primary
	case freshJustRan:
		dotColor = tk.SuccessText
		labelColor = tk.SuccessText
	}
	ui.Row(c).Padding(8, 8, 2, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		ui.Text(c, it.timeBucketLabel).FontSize(11).FontWeight(600).TextColor(labelColor).SingleLine().Grow(1).MinWidth(0)
		ui.Text(c, strconv.Itoa(it.timeBucketCount)).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
	})
}

func (m *Model) projectShowMoreRow(c *ui.Context, tk *theme.Tokens, project string, hidden int) {
	label := locales.SidebarShowMore(strconv.Itoa(hidden))
	btn := ui.ButtonBase(c).Label(label).FillWidth().Row().Height(28).Padding(0, 10, 0, 22).Gap(6).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, label).FontSize(11.5).TextColor(tk.TextDescription).SingleLine()
	})
	if btn.Clicked() {
		if m.expandedProjectAll == nil {
			m.expandedProjectAll = map[string]bool{}
		}
		m.expandedProjectAll[project] = true
	}
}
