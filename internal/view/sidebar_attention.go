package view

import (
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type (
	attentionSectionKey string
	attentionWfKey      string
	projectArchivedKey  string
	archivedSessionKey  string
)

// archivedRootEntry is a top-level archived session grouped under its project
// directory, together with its archived sub-agent count.
type archivedRootEntry struct {
	snap   agent.Snapshot
	agents int
}

type archivedIndexCache struct {
	valid      bool
	includeWF  bool
	rawCount   int
	firstID    string
	lastID     string
	firstStamp time.Time
	lastStamp  time.Time
	groups     map[string][]archivedRootEntry
	order      []string
	hiddenWF   int
	wfRootIDs  []string
}

// archivedProjectOf returns the cleaned directory/repository path an archived
// session belongs to, or "" when neither Repo nor Cwd was recorded.
func archivedProjectOf(s agent.Snapshot) string {
	if r := strings.TrimSpace(s.Repo); r != "" {
		return filepath.Clean(r)
	}
	if d := strings.TrimSpace(s.Cwd); d != "" {
		return filepath.Clean(d)
	}
	return ""
}

// archivedByProject groups top-level archived sessions by project directory in
// O(A) time with per-frame caching. When includeWorkflow is false, internal
// workflow worker sessions (WorkflowRunID != "") are omitted so the user's
// archived history stays focused on direct conversations.
func (m *Model) archivedByProject(includeWorkflow bool) (groups map[string][]archivedRootEntry, order []string, hiddenWF int) {
	groups, order, hiddenWF, _ = m.archivedByProjectWithWF(includeWorkflow)
	return groups, order, hiddenWF
}

func (m *Model) archivedByProjectWithWF(includeWorkflow bool) (groups map[string][]archivedRootEntry, order []string, hiddenWF int, wfRootIDs []string) {
	archived := m.core.ArchivedSessions()
	n := len(archived)
	var firstID, lastID string
	var firstStamp, lastStamp time.Time
	if n > 0 {
		firstID, firstStamp = archived[0].ID, archived[0].UpdatedAt
		lastID, lastStamp = archived[n-1].ID, archived[n-1].UpdatedAt
	}
	if m.archivedCache.valid &&
		m.archivedCache.includeWF == includeWorkflow &&
		m.archivedCache.rawCount == n &&
		m.archivedCache.firstID == firstID &&
		m.archivedCache.lastID == lastID &&
		m.archivedCache.firstStamp.Equal(firstStamp) &&
		m.archivedCache.lastStamp.Equal(lastStamp) {
		return m.archivedCache.groups, m.archivedCache.order, m.archivedCache.hiddenWF, m.archivedCache.wfRootIDs
	}

	groups = map[string][]archivedRootEntry{}
	if n == 0 {
		m.archivedCache = archivedIndexCache{valid: true, includeWF: includeWorkflow, groups: groups}
		return groups, nil, 0, nil
	}
	archivedSet := make(map[string]bool, n)
	kids := make(map[string][]string, n)
	for _, s := range archived {
		archivedSet[s.ID] = true
		if s.ParentID != "" && s.ParentID != s.ID {
			kids[s.ParentID] = append(kids[s.ParentID], s.ID)
		}
	}
	descCount := make(map[string]int, n)
	var countDesc func(id string, visiting map[string]bool) int
	countDesc = func(id string, visiting map[string]bool) int {
		if c, ok := descCount[id]; ok {
			return c
		}
		if visiting[id] {
			return 0
		}
		visiting[id] = true
		total := 0
		for _, k := range kids[id] {
			total += 1 + countDesc(k, visiting)
		}
		delete(visiting, id)
		descCount[id] = total
		return total
	}
	visiting := map[string]bool{}
	for _, s := range archived {
		if s.ParentID != "" && archivedSet[s.ParentID] {
			continue
		}
		if isWorkflowWorkerSession(s) {
			wfRootIDs = append(wfRootIDs, s.ID)
			if !includeWorkflow {
				hiddenWF++
				continue
			}
		}
		proj := archivedProjectOf(s)
		if _, ok := groups[proj]; !ok {
			order = append(order, proj)
		}
		groups[proj] = append(groups[proj], archivedRootEntry{
			snap:   s,
			agents: countDesc(s.ID, visiting),
		})
	}
	for proj := range groups {
		slices.SortStableFunc(groups[proj], func(a, b archivedRootEntry) int {
			return b.snap.UpdatedAt.Compare(a.snap.UpdatedAt)
		})
	}
	slices.SortStableFunc(order, func(a, b string) int {
		if a == "" && b != "" {
			return 1
		}
		if a != "" && b == "" {
			return -1
		}
		var ta, tb time.Time
		if list := groups[a]; len(list) > 0 {
			ta = list[0].snap.UpdatedAt
		}
		if list := groups[b]; len(list) > 0 {
			tb = list[0].snap.UpdatedAt
		}
		return tb.Compare(ta)
	})
	m.archivedCache = archivedIndexCache{
		valid:      true,
		includeWF:  includeWorkflow,
		rawCount:   n,
		firstID:    firstID,
		lastID:     lastID,
		firstStamp: firstStamp,
		lastStamp:  lastStamp,
		groups:     groups,
		order:      order,
		hiddenWF:   hiddenWF,
		wfRootIDs:  wfRootIDs,
	}
	return groups, order, hiddenWF, wfRootIDs
}

// hydrateSidebarAttention restores persisted seen timestamps, manual follow-up
// flags, and auto-signal dismissals from settings.json on startup.
func (m *Model) hydrateSidebarAttention(cur config.Settings) {
	if len(cur.SidebarSeen) > 0 {
		m.seen = make(map[string]time.Time, len(cur.SidebarSeen))
		for id, ns := range cur.SidebarSeen {
			if id != "" && ns > 0 {
				m.seen[id] = time.Unix(0, ns)
			}
		}
		m.seeded = true
		if s, ok := m.Selected(); ok && !m.pageOpen() && !s.Status.Busy() {
			if !s.UpdatedAt.IsZero() && s.UpdatedAt.After(m.seen[s.ID]) {
				m.seen[s.ID] = s.UpdatedAt
			}
		}
	}
	m.followUp = make(map[string]bool, len(cur.SidebarFollowUp))
	for _, id := range cur.SidebarFollowUp {
		if id = strings.TrimSpace(id); id != "" {
			m.followUp[id] = true
		}
	}
	m.attentionDismissed = make(map[string]time.Time, len(cur.SidebarDismissed))
	for id, ns := range cur.SidebarDismissed {
		if id != "" && ns > 0 {
			m.attentionDismissed[id] = time.Unix(0, ns)
		}
	}
}

// saveSidebarAttention persists seen timestamps, follow-up flags, and
// dismissals for live sessions into settings.json.
func (m *Model) saveSidebarAttention() {
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return
	}
	live := make(map[string]bool, len(m.sessions))
	for _, s := range m.sessions {
		live[s.ID] = true
	}
	cur := m.settings.hooks.Store.Get()
	next := cur.Clone()

	if len(m.seen) > 0 {
		seenMap := make(map[string]int64, len(m.seen))
		for id, t := range m.seen {
			if live[id] && !t.IsZero() {
				seenMap[id] = t.UnixNano()
			}
		}
		if len(seenMap) > 0 {
			next.SidebarSeen = seenMap
		} else {
			next.SidebarSeen = nil
		}
	} else {
		next.SidebarSeen = nil
	}

	var followIDs []string
	for id, ok := range m.followUp {
		if ok && live[id] {
			followIDs = append(followIDs, id)
		}
	}
	sort.Strings(followIDs)
	next.SidebarFollowUp = followIDs

	if len(m.attentionDismissed) > 0 {
		disMap := make(map[string]int64, len(m.attentionDismissed))
		for id, t := range m.attentionDismissed {
			if live[id] && !t.IsZero() {
				disMap[id] = t.UnixNano()
			}
		}
		if len(disMap) > 0 {
			next.SidebarDismissed = disMap
		} else {
			next.SidebarDismissed = nil
		}
	} else {
		next.SidebarDismissed = nil
	}

	if !next.Equal(cur) {
		m.saveChoices(next)
	}
}

func attentionKindOrder(k attentionKind) int {
	switch k {
	case attnApproval:
		return 0
	case attnFailed:
		return 1
	case attnUnreadReply:
		return 2
	case attnFollowUp:
		return 3
	case attnDraft:
		return 4
	case attnSteps:
		return 5
	case attnPlan:
		return 6
	case attnWorktree:
		return 7
	default:
		return 8
	}
}

// attentionSidebarItems builds the two-tier "For me / 待处理" list:
//   - Tier 1 (Urgent): workflow runs waiting on human gate/approval + sessions
//     waiting on approvals, unread failures, or unread finished replies.
//   - Tier 2 (Follow-up): manually flagged "待继续" sessions + sessions with
//     unfinished drafts, incomplete steps, pending plans, or dirty worktrees.
func (m *Model) attentionSidebarItems(rows []sessionRow, searching bool) []sidebarItem {
	query := strings.ToLower(strings.TrimSpace(m.sidebarQuery))
	filterProject := ""
	if m.sidebarProject != "" && !searching {
		if slices.Contains(m.allSidebarProjects(), m.sidebarProject) {
			filterProject = m.sidebarProject
		} else {
			m.sidebarProject = ""
		}
	}

	// Collect actionable workflow runs for Tier 1.
	wfRuns := m.attentionWorkflowRuns()
	if query != "" {
		filtered := wfRuns[:0]
		for _, r := range wfRuns {
			if strings.Contains(strings.ToLower(r.DisplayTitle()+" "+r.WorkflowName+" "+r.Cwd), query) {
				filtered = append(filtered, r)
			}
		}
		wfRuns = filtered
	}

	type scoredRow struct {
		row  sessionRow
		info attentionInfo
	}
	var urgent, followUps []scoredRow
	hasUnread := false
	for _, r := range rows {
		if filterProject != "" && projectOf(r.Snapshot) != filterProject {
			continue
		}
		info := m.sessionAttention(r.Snapshot)
		if info.tier == attentionNone {
			// Kept session (the user clicked an unread item under filterAttention):
			// keep it visible under Tier 1 so it does not jump away mid-read.
			if r.ID == m.selected && m.filterKept == (keptRow{r.ID, filterAttention}) {
				urgent = append(urgent, scoredRow{row: r})
			}
			continue
		}
		if info.kind == attnUnreadReply || info.kind == attnFailed {
			hasUnread = true
		}
		if info.tier == attentionUrgent {
			urgent = append(urgent, scoredRow{row: r, info: info})
		} else {
			followUps = append(followUps, scoredRow{row: r, info: info})
		}
	}

	sortRows := func(list []scoredRow) {
		slices.SortStableFunc(list, func(a, b scoredRow) int {
			pa, pb := attentionKindOrder(a.info.kind), attentionKindOrder(b.info.kind)
			if pa != pb {
				return pa - pb
			}
			return b.row.UpdatedAt.Compare(a.row.UpdatedAt)
		})
	}
	sortRows(urgent)
	sortRows(followUps)

	var out []sidebarItem
	urgentTotal := len(wfRuns) + len(urgent)
	if urgentTotal > 0 {
		out = append(out, sidebarItem{
			attentionSection:          "urgent",
			attentionSectionLabel:     locales.AttentionSectionUrgent(),
			attentionSectionCount:     urgentTotal,
			attentionSectionUrgent:    true,
			attentionSectionHasUnread: hasUnread,
		})
		for i := range wfRuns {
			runCopy := wfRuns[i]
			out = append(out, sidebarItem{
				attentionWfRun: &runCopy,
			})
		}
		for _, sr := range urgent {
			row := sr.row
			row.depth = 0
			out = append(out, sidebarItem{
				row:              row,
				showProjectBadge: true,
				attentionInfo:    sr.info,
			})
		}
	}
	if len(followUps) > 0 {
		out = append(out, sidebarItem{
			attentionSection:      "followup",
			attentionSectionLabel: locales.AttentionSectionFollowUp(),
			attentionSectionCount: len(followUps),
		})
		for _, sr := range followUps {
			row := sr.row
			row.depth = 0
			out = append(out, sidebarItem{
				row:              row,
				showProjectBadge: true,
				attentionInfo:    sr.info,
			})
		}
	}
	return out
}

func (m *Model) attentionSectionHeading(c *ui.Context, tk *theme.Tokens, it sidebarItem) {
	dotColor := tk.Primary
	labelColor := tk.TextDescription
	if it.attentionSectionUrgent {
		dotColor = tk.WarningText
		labelColor = tk.Text
	}
	ui.Row(c).Padding(8, 6, 2, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		ui.Text(c, it.attentionSectionLabel).FontSize(11).FontWeight(600).TextColor(labelColor).SingleLine().Grow(1).MinWidth(0)
		if it.attentionSectionUrgent && it.attentionSectionHasUnread {
			btn := ui.ButtonBase(c.Key(attentionSectionKey("mark-all-read"))).Label(locales.AttentionMarkAllRead()).
				Row().Padding(1, 5).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if btn.Hovered() {
				btn.Background(tk.FillTertiary)
			}
			btn.Children(func() {
				ui.Text(c, locales.AttentionMarkAllRead()).FontSize(10).FontWeight(500).TextColor(tk.Primary).SingleLine()
			})
			if btn.Clicked() {
				m.markAllAttentionRead()
			}
		}
		ui.Text(c, strconv.Itoa(it.attentionSectionCount)).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
	})
}

func (m *Model) attentionWorkflowRow(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord) {
	selected := m.wfCanvas.open && m.wfCanvas.tab == wfTabRuns && m.wfCanvas.selectedRunID == r.ID
	done, total, _ := workflowRunProgress(r)
	approvals := m.workflowRunApprovals(r)
	title := r.DisplayTitle()
	reason := locales.AttentionReasonWfGate()
	if len(approvals) > 0 && r.Status != wfengine.RunWaitingGate {
		reason = locales.AttentionReasonApproval()
	}

	outer := ui.Row(c).Height(sidebarRowHeight(tk)).Padding(0, 6, 0, 6).Gap(6).
		AlignItems(ui.Center).Radius(tk.BorderRadius)
	if selected {
		outer.Background(tk.FillSecondary)
	} else if outer.Hovered() {
		outer.Background(tk.FillQuaternary)
	}
	outer.Children(func() {
		ui.Box(c).Size(2.5, 18).Radius(2).Background(tk.WarningText).Shrink(0)
		btn := ui.ButtonBase(c).Label("attention-wf " + title).Row().Grow(1).MinWidth(0).Height(sidebarRowHeight(tk)).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		btn.Children(func() {
			ui.Box(c).Size(22, 22).Shrink(0).Radius(6).Background(tk.WarningBg).Center().Children(func() {
				ui.Icon(c, lucide.Workflow()).FontSize(12).TextColor(tk.WarningText)
			})
			titleSize, subSize := sidebarRowText(tk)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(titleSize).FontWeight(500).TextColor(tk.Text).SingleLine()
				sub := fmtWfAttentionSub(r, done, total)
				ui.Text(c, sub).FontSize(subSize).TextColor(tk.TextDescription).SingleLine()
			})
			display.Tag(c, reason, display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
		})
		if btn.Clicked() {
			m.OpenWorkflowRun(r.ID)
		}
	})
}

func fmtWfAttentionSub(r wfengine.RunRecord, done, total int) string {
	parts := []string{locales.WfCanvasTitle()}
	if total > 0 {
		parts = append(parts, strconv.Itoa(done)+"/"+strconv.Itoa(total))
	}
	if r.Cwd != "" {
		parts = append(parts, filepath.Base(r.Cwd))
	}
	return strings.Join(parts, " · ")
}

func attentionReasonTag(c *ui.Context, tk *theme.Tokens, info attentionInfo) {
	if info.tier == attentionNone || info.label == "" {
		return
	}
	var bg, fg ui.Color
	switch info.kind {
	case attnApproval:
		bg, fg = tk.WarningBg, tk.WarningText
	case attnFailed:
		bg, fg = tk.ErrorBg, tk.ErrorText
	case attnUnreadReply:
		bg, fg = tk.PrimaryBg, tk.Primary
	case attnFollowUp:
		bg, fg = tk.PrimaryBg, tk.Primary
	default:
		bg, fg = tk.FillTertiary, tk.TextSecondary
	}
	ui.Row(c).Padding(1, 5).Radius(5).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, info.label).FontSize(9.5).FontWeight(600).TextColor(fg).SingleLine()
	})
}

func (m *Model) projectArchivedToggleRow(c *ui.Context, tk *theme.Tokens, it sidebarItem) {
	label := locales.SidebarProjectArchived(strconv.Itoa(it.archivedToggleCount))
	chev := lucide.ChevronRight()
	if it.archivedToggleExpanded {
		chev = lucide.ChevronDown()
	}
	btn := ui.ButtonBase(c).Label(label+" "+m.projectDisplayName(it.archivedToggleProject)).
		FillWidth().Row().Height(26).Padding(0, 10, 0, 18).Gap(6).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		ui.Icon(c, chev).FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
		ui.Icon(c, lucide.Archive()).FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
		ui.Text(c, label).FontSize(11).TextColor(tk.TextTertiary).SingleLine().Grow(1).MinWidth(0)
	})
	if btn.Clicked() {
		if m.expandedProjectArchived == nil {
			m.expandedProjectArchived = map[string]bool{}
		}
		m.expandedProjectArchived[it.archivedToggleProject] = !it.archivedToggleExpanded
	}
}

func (m *Model) projectArchivedSessionRow(c *ui.Context, tk *theme.Tokens, entry archivedRootEntry) {
	s := entry.snap
	title := sessionTitle(s)
	titleSize, subSize := sidebarRowText(tk)
	rowH := sidebarRowHeight(tk) - 4
	if rowH < 34 {
		rowH = 34
	}
	restoring := m.settings.restoring != ""
	previewing := m.previewArchived != nil && m.previewArchived.ID == s.ID && !m.pageOpen()
	outer := ui.Row(c).Height(rowH).Padding(0, 4, 0, 20).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadius)
	if previewing {
		outer.Background(tk.FillSecondary)
	} else if outer.Hovered() {
		outer.Background(tk.FillQuaternary)
	}
	outer.Children(func() {
		btn := ui.ButtonBase(c).Label(locales.SidebarArchivedOpen(title)).Row().Grow(1).MinWidth(0).Height(rowH).Gap(7).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).Disabled(restoring)
		btn.Children(func() {
			ui.Box(c).Size(18, 18).Shrink(0).Radius(5).Background(tk.FillTertiary).Center().Children(func() {
				ui.Icon(c, lucide.Archive()).FontSize(10.5).TextColor(tk.TextTertiary)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(titleSize - 0.5).TextColor(tk.TextDescription).SingleLine()
				detail := providerName(s.Provider)
				if entry.agents > 0 {
					detail += " · " + locales.SettingsArchivedAgents(strconv.Itoa(entry.agents))
				}
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, detail).Grow(1).MinWidth(0).FontSize(subSize - 0.5).TextColor(tk.TextTertiary).SingleLine()
					if !s.UpdatedAt.IsZero() {
						if age := formatRelativeAge(m.now().Sub(s.UpdatedAt)); age != "" {
							ui.Text(c, age).Font("monospace").FontSize(9.5).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
						}
					}
				})
			})
		})
		if btn.Clicked() {
			m.openArchivedPreview(s)
		}
		if outer.Hovered() {
			if action.ActionIcon(c.Key(menuKey{"arch-restore", s.ID}), lucide.ArchiveRestore(), small(locales.SettingsRestore())).
				Label(locales.SettingsRestore() + " " + s.ID).Disabled(restoring).Clicked() {
				m.restoreAndOpenArchived(s)
			}
			if action.ActionIcon(c.Key(menuKey{"arch-del", s.ID}), lucide.Trash2(), small(locales.SettingsDeleteArchived())).
				Label(locales.SettingsDeleteArchived() + " " + s.ID).Disabled(restoring).Clicked() {
				m.deleteArchived(s)
			}
		}
	})

	items := []overlay.MenuItem{
		{Key: "preview", Label: locales.SidebarArchivedPreview(), Icon: lucide.Eye()},
		{Key: "restore-open", Label: locales.SidebarRestoreAndOpen(), Icon: lucide.ArchiveRestore(), Disabled: restoring},
		{Key: "restore", Label: locales.SettingsRestore(), Icon: lucide.RotateCcw(), Disabled: restoring},
		{Divider: true},
		{Key: "delete", Label: locales.SettingsDeleteArchived(), Icon: lucide.Trash2(), Danger: true, Disabled: restoring},
	}
	switch overlay.ContextMenu(c.Key(menuKey{"sidebar-arch-ctx", s.ID}), outer, overlay.DropdownMenuProps{Items: items}) {
	case "preview":
		m.openArchivedPreview(s)
	case "restore-open":
		m.restoreAndOpenArchived(s)
	case "restore":
		m.restoreArchivedSession(s, false)
	case "delete":
		m.deleteArchived(s)
	}
}

type archivedSnapshotReader interface {
	ArchivedSnapshot(sessionID string) (agent.Snapshot, bool)
}

// openArchivedPreview opens an archived session in read-only preview mode so
// the user can inspect its transcript without restoring it to active sessions.
func (m *Model) openArchivedPreview(s agent.Snapshot) {
	m.showSession()
	snapCopy := s
	m.previewArchived = &snapCopy
	m.previewArchivedSeq++
	seq := m.previewArchivedSeq
	reader, ok := m.core.(archivedSnapshotReader)
	if !ok {
		m.previewArchivedLoading = false
		return
	}
	if m.post == nil || m.background == nil {
		if full, found := reader.ArchivedSnapshot(s.ID); found {
			m.previewArchived = &full
		}
		m.previewArchivedLoading = false
		return
	}
	m.previewArchivedLoading = true
	id := s.ID
	post := m.post
	m.background(func() {
		full, found := reader.ArchivedSnapshot(id)
		m.toMain(post, func() {
			if m.previewArchivedSeq != seq {
				return
			}
			m.previewArchivedLoading = false
			if found {
				m.previewArchived = &full
			}
		})
	})
}

func (m *Model) closeArchivedPreview() {
	m.previewArchived = nil
	m.previewArchivedLoading = false
}

// archivedPreviewContent renders an archived session in read-only peek mode:
// header with Restore/Delete/Close actions, full transcript, and a calm banner
// instead of an active composer.
func (m *Model) archivedPreviewContent(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	restoring := m.settings.restoring != ""
	ui.Column(c).Shrink(0).Children(func() {
		ui.Row(c).Height(46).PaddingX(18).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Archive()).FontSize(14).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, sessionTitle(s)).FontWeight(600).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
			display.Tag(c, locales.ArchivedPreviewBadge(), display.TagProps{Size: theme.Small}).Shrink(0)
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				providerAvatar(c, tk, s.Provider, agent.StatusIdle, 18)
				ui.Text(c, providerName(s.Provider)).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
			})
			if action.Button(c.Key(archivedSessionKey("preview-restore:"+s.ID)), locales.ArchivedPreviewRestore(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(restoring).Clicked() {
				m.restoreAndOpenArchived(s)
			}
			if action.ActionIcon(c.Key(archivedSessionKey("preview-del:"+s.ID)), lucide.Trash2(), small(locales.SettingsDeleteArchived())).
				Label(locales.SettingsDeleteArchived()).Disabled(restoring).Clicked() {
				m.deleteArchived(s)
			}
			if action.ActionIcon(c.Key(archivedSessionKey("preview-close:"+s.ID)), lucide.X(), small(locales.ChangesClose())).
				Label(locales.ChangesClose()).Clicked() {
				m.closeArchivedPreview()
			}
		})
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
	})

	if m.previewArchivedLoading && len(s.Items) == 0 {
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			spinningStepIcon(c, lucide.LoaderCircle(), 16, tk.Primary)
			ui.Text(c, locales.ArchivedPreviewLoading()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})
	} else {
		m.findBar(c, tk, s)
		m.transcriptView(c, tk, s)
	}

	ui.Row(c).Shrink(0).Padding(10, 18).Gap(10).AlignItems(ui.Center).
		Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Icon(c, lucide.Archive()).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, locales.ArchivedPreviewNotice()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Grow(1).MinWidth(0)
		if action.Button(c.Key(archivedSessionKey("preview-restore-foot:"+s.ID)), locales.ArchivedPreviewRestore(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Disabled(restoring).Clicked() {
			m.restoreAndOpenArchived(s)
		}
	})
}

func (m *Model) restoreAndOpenArchived(s agent.Snapshot) {
	m.restoreArchivedSession(s, true)
}

func (m *Model) restoreArchivedSession(s agent.Snapshot, openAfter bool) {
	if m.settings.restoring != "" {
		return
	}
	finish := func(err error) {
		m.settings.restoring = ""
		m.archivedCache = archivedIndexCache{}
		m.restored(s, err)
		if openAfter && (err == nil || errors.Is(err, app.ErrWorktreeNotRestored)) {
			m.previewArchived = nil
			m.previewArchivedLoading = false
			m.Select(s.ID)
			m.showSession()
		}
	}
	if m.post == nil || m.background == nil {
		m.settings.restoring = s.ID
		finish(m.core.Unarchive(s.ID))
		return
	}
	m.settings.restoring = s.ID
	core, post := m.core, m.post
	m.background(func() {
		err := core.Unarchive(s.ID)
		m.toMain(post, func() { finish(err) })
	})
}
