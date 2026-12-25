package view

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/dossier"
	"agent-desk/internal/tasks"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

type todosKey string

const (
	todosTabInbox   = 0
	todosTabToday   = 1
	todosTabActive  = 2
	todosTabDone    = 3
	todosTabReady   = 4
	todosTabIgnored = 5
)

// TodoSlackSyncFunc pulls and extracts actionable todo items via Claude's
// connected Slack MCP under a strict read-only tool gate.
type TodoSlackSyncFunc func(
	ctx context.Context,
	cfg todos.SlackSyncConfig,
	existingTitles []string,
	onProgress func(stage string),
) (todos.SyncResult, error)

// TodoSlackDiscoverFunc lists accessible Slack channels via Claude's Slack MCP.
type TodoSlackDiscoverFunc func(ctx context.Context, model string) (channels []string, connector string, err error)

// TodoPasteExtractFunc extracts actionable todo drafts from pasted chat text.
type TodoPasteExtractFunc func(ctx context.Context, rawText string) ([]todos.Item, error)

type todosPageState struct {
	open             bool
	seededInitial    bool
	consolidatedOnce bool
	tab              int
	catFilter        todos.Category // "" means all
	channelFilter    string         // "" means all channels/sources
	sortMode         todoSortMode
	groupMode        todoGroupMode
	batchMode        bool
	batchSelected    map[string]bool
	searchQuery      string
	quickAddTitle    string
	quickAddInput    ui.Handle
	selectedID       string
	editID           string
	editDraft        todos.Item
	editDueText      string
	newSubtaskText         string
	quickAddLink           string
	quickAddNotes          string
	quickAddProject        string
	quickAddProvider       agent.Provider
	quickAddPrio           todos.Priority
	quickAddWorktree       bool
	composerExpanded       bool
	composerPickingDir     bool
	pickingFolder          bool
	execMode               int
	followUpText           string
	followUpByID           map[string]string
	replyDraftText         string
	replyDraftByID         map[string]string
	draftingReply          map[string]bool
	resolvingLink          map[string]bool
	startingAgent          map[string]bool
	startingWorkflow       map[string]bool
	startingSquad          map[string]bool
	smartPlanByID          map[string]*dossier.ExecutionPlan
	smartPlanHint          string
	smartPlanHintByID      map[string]string
	smartPlanPlaybookByID  map[string]string
	planningByID           map[string]bool
	launchingPlanByID      map[string]bool
	dossierOpenByID        map[string]bool
	dossierTabByID         map[string]int
	dossierNewSource       string
	dossierNewDecision     string
	dossierExpandedArt     map[string]bool
	dossierMoveMenu        map[string]bool

	// Sync & AI drafter/link-resolver callbacks & live state.
	slackSyncFn     TodoSlackSyncFunc
	slackDiscoverFn TodoSlackDiscoverFunc
	pasteExtractFn  TodoPasteExtractFunc
	replyDraftFn    TodoReplyDraftFunc
	linkResolveFn   TodoLinkResolveFunc
	syncing         bool
	syncStage       string
	syncCancel      context.CancelFunc
	syncAuthProblem string

	// Modals.
	pasteOpen       bool
	pasteText       string
	pasteExtracting bool
	pasteBox        modalBoxSize

	slackCfgOpen        bool
	slackCfgDraft       todos.SlackSyncConfig
	slackLookbackStr    string
	slackDiscovering    bool
	slackDiscoverCancel context.CancelFunc
	slackCfgBox         modalBoxSize
}

// SetTodosStore attaches the persistent workbench todo store.
func (m *Model) SetTodosStore(st *todos.Store) {
	m.todosStore = st
}

// SetTodoSlackSyncer wires the background Claude Slack MCP sync and channel
// discovery callbacks.
func (m *Model) SetTodoSlackSyncer(syncFn TodoSlackSyncFunc, discoverFn TodoSlackDiscoverFunc) {
	m.todos.slackSyncFn = syncFn
	m.todos.slackDiscoverFn = discoverFn
}

// SetTodoPasteExtractor wires the AI chat-paste extraction callback.
func (m *Model) SetTodoPasteExtractor(fn TodoPasteExtractFunc) {
	m.todos.pasteExtractFn = fn
}

func (m *Model) todoStore() *todos.Store {
	if m.todosStore == nil {
		m.todosStore = todos.NewMemoryStore()
	}
	return m.todosStore
}

func (m *Model) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Model) todoSidebarBadge() int {
	c := m.todoStore().Counts(m.nowTime())
	if c.Inbox > 0 {
		return c.Inbox
	}
	return c.Today
}

// OpenTodos opens the full-screen Workbench Todos page.
func (m *Model) OpenTodos() {
	m.showSession()
	m.todos.open = true
	if len(m.mcpMgr.authStatus[agent.Claude]) == 0 {
		m.reloadMCPAuthStatus(agent.Claude)
	}
	if !m.todos.seededInitial {
		m.todos.seededInitial = true
		c := m.todoStore().Counts(m.nowTime())
		switch {
		case c.Inbox > 0:
			m.todos.tab = todosTabInbox
			for _, it := range m.todoStore().List() {
				if it.IsInbox() {
					if _, _, isSlack := todos.SlackChannelDisplay(it.Source); isSlack {
						m.todos.groupMode = todoGroupChannel
						break
					}
				}
			}
		case c.Today > 0:
			m.todos.tab = todosTabToday
		default:
			m.todos.tab = todosTabActive
		}
	}
	m.ensureTodoSelection()
	if !m.todos.consolidatedOnce && m.intakeEngine != nil {
		m.todos.consolidatedOnce = true
		m.autoConsolidateTodosAsync()
	}
}

// liveSlackConnectorStatus reports any detected Slack MCP connector in Claude
// (from live `claude mcp list` probe, running Claude sessions, or last sync).
func (m *Model) liveSlackConnectorStatus() (name string, status MCPAuthStatus) {
	if pm := m.mcpMgr.authStatus[agent.Claude]; pm != nil {
		// Prefer an already-connected Slack MCP entry.
		var fallbackName string
		var fallbackStatus MCPAuthStatus
		for k, info := range pm {
			if !strings.Contains(k, "slack") {
				continue
			}
			disp := strings.TrimSpace(info.DisplayName)
			if disp == "" {
				disp = k
			}
			if info.Status == MCPAuthConnected {
				return disp, MCPAuthConnected
			}
			if fallbackName == "" || (fallbackStatus == MCPAuthUnknown && info.Status != MCPAuthUnknown) {
				fallbackName = disp
				fallbackStatus = info.Status
			}
		}
		if fallbackName != "" {
			return fallbackName, fallbackStatus
		}
	}
	for _, s := range m.sessions {
		if s.Provider != agent.Claude {
			continue
		}
		for _, srv := range s.MCPServers {
			if !strings.Contains(strings.ToLower(srv.Name), "slack") {
				continue
			}
			info := mcpAuthInfoFromSessionStatus(srv.Status, srv.Error)
			return srv.Name, info.Status
		}
	}
	if last := strings.TrimSpace(m.todoStore().SlackConfig().LastConnector); last != "" {
		return last, MCPAuthConnected
	}
	return "", MCPAuthUnknown
}

func (m *Model) cancelTodoSync() {
	if m.todos.syncCancel != nil {
		m.todos.syncCancel()
		m.todos.syncCancel = nil
	}
	m.todos.syncing = false
	m.todos.syncStage = ""
	if m.todos.slackDiscoverCancel != nil {
		m.todos.slackDiscoverCancel()
		m.todos.slackDiscoverCancel = nil
	}
	m.todos.slackDiscovering = false
}

func (m *Model) selectTodoItem(it todos.Item) {
	m.todos.selectedID = it.ID
	m.todos.editID = it.ID
	m.todos.editDraft = it
	m.todos.editDraft.Checklist = slices.Clone(it.Checklist)
	if m.todos.editDraft.ProjectDir == "" {
		m.todos.editDraft.ProjectDir = m.defaultTodoProjectDir()
	}
	if m.todos.editDraft.Provider == "" {
		m.todos.editDraft.Provider = m.defaultTodoProvider()
	}
	if it.DueAt != nil && !it.DueAt.IsZero() {
		m.todos.editDueText = it.DueAt.In(time.Local).Format("2006-01-02 15:04")
	} else {
		m.todos.editDueText = ""
	}
	m.todos.newSubtaskText = ""
	m.todos.followUpText = m.todos.followUpByID[it.ID]
	m.todos.replyDraftText = m.todos.replyDraftByID[it.ID]
	m.todos.smartPlanHint = m.todos.smartPlanHintByID[it.ID]
	m.todos.dossierNewSource = ""
	m.todos.dossierNewDecision = ""
	if it.UnreadSignals > 0 {
		if cleared, err := m.todoStore().ClearUnreadSignals(it.ID); err == nil {
			m.todos.editDraft.UnreadSignals = cleared.UnreadSignals
		}
	}
	m.reloadTodoSmartPlan(it)
	switch {
	case it.LinkedSessionID != "":
		m.todos.execMode = todoExecAgent
	case it.LinkedWorkflowRunID != "":
		if m.todos.smartPlanByID[it.ID] != nil {
			m.todos.execMode = todoExecSmartPlan
		} else {
			m.todos.execMode = todoExecWorkflow
		}
	case it.SquadID != "":
		m.todos.execMode = todoExecSquad
	default:
		m.todos.execMode = todoExecSmartPlan
	}
}

func isNonGitWorktreeErr(err error) bool {
	return errors.Is(err, app.ErrNotRepo) || errors.Is(err, app.ErrNoCommits)
}

func (m *Model) defaultTodoProjectDir() string {
	if s, ok := m.Selected(); ok {
		if p := projectOf(s); p != "" && p != "." {
			return p
		}
	}
	if strings.TrimSpace(m.lastCwd) != "" {
		return m.lastCwd
	}
	for _, s := range m.sessions {
		if p := projectOf(s); p != "" && p != "." {
			return p
		}
	}
	return strings.TrimSpace(m.home)
}

func (m *Model) defaultTodoProvider() agent.Provider {
	if ps := m.core.Providers(); len(ps) > 0 {
		return ps[0]
	}
	return agent.Claude
}

func (m *Model) visibleTodosBeforeChannel(all []todos.Item) []todos.Item {
	now := m.nowTime()
	q := strings.ToLower(strings.TrimSpace(m.todos.searchQuery))
	var out []todos.Item
	for _, it := range all {
		switch m.todos.tab {
		case todosTabInbox:
			if !it.IsInbox() {
				continue
			}
		case todosTabToday:
			if !it.IsToday(now) {
				continue
			}
		case todosTabActive:
			if it.IsInbox() || it.IsDone() || it.IsIgnored() {
				continue
			}
		case todosTabDone:
			if !it.IsDone() {
				continue
			}
		case todosTabReady:
			if it.IsDone() || it.IsIgnored() || it.PrepStatus != todos.PrepReady || it.LinkedWorkflowRunID != "" || it.LinkedSessionID != "" {
				continue
			}
		case todosTabIgnored:
			if !it.IsIgnored() {
				continue
			}
		}
		if m.todos.catFilter != "" && it.Category != m.todos.catFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(it.Title + " " + it.Notes + " " + it.Source.ChannelName + " " + it.Source.SenderName + " " + it.Source.RawSnippet)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, it)
	}
	sortTodos(out, m.todos.sortMode, now)
	return out
}

func (m *Model) visibleTodos(all []todos.Item) []todos.Item {
	base := m.visibleTodosBeforeChannel(all)
	if m.todos.channelFilter == "" {
		return base
	}
	var out []todos.Item
	for _, it := range base {
		k, _, _ := todoSourceBucket(it.Source)
		if k == m.todos.channelFilter {
			out = append(out, it)
		}
	}
	return out
}

func (m *Model) baseTodosForCurrentTab() []todos.Item {
	if m.todos.tab == todosTabIgnored {
		return m.todoStore().IgnoredList()
	}
	return m.todoStore().List()
}

func (m *Model) ensureTodoSelection() {
	all := m.baseTodosForCurrentTab()
	vis := m.visibleTodos(all)
	if m.todos.selectedID != "" {
		for _, it := range vis {
			if it.ID == m.todos.selectedID {
				if m.todos.editID != it.ID {
					m.selectTodoItem(it)
				}
				return
			}
		}
	}
	if len(vis) > 0 {
		m.selectTodoItem(vis[0])
		return
	}
	m.todos.selectedID = ""
	m.todos.editID = ""
}

func (m *Model) todosPage(c *ui.Context, tk *theme.Tokens) {
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	st := m.todoStore()
	all := m.baseTodosForCurrentTab()
	now := m.nowTime()
	counts := st.Counts(now)
	slackCfg := st.SlackConfig()
	preChannel := m.visibleTodosBeforeChannel(all)
	channelBuckets := collectTodoChannelBuckets(preChannel)
	if m.todos.channelFilter != "" {
		stillPresent := false
		for _, b := range channelBuckets {
			if b.key == m.todos.channelFilter {
				stillPresent = true
				break
			}
		}
		if !stillPresent {
			m.todos.channelFilter = ""
		}
	}
	visible := m.visibleTodos(all)

	// Keep selected item synchronized if the underlying store changed.
	if m.todos.selectedID != "" {
		foundInVis := false
		for _, it := range visible {
			if it.ID == m.todos.selectedID {
				foundInVis = true
				break
			}
		}
		if !foundInVis {
			m.ensureTodoSelection()
			all = m.baseTodosForCurrentTab()
			visible = m.visibleTodos(all)
		}
	} else if len(visible) > 0 {
		m.selectTodoItem(visible[0])
	}

	// Keyboard shortcut: N focuses quick-add input when no modal/input owns focus.
	if !m.todos.pasteOpen && !m.todos.slackCfgOpen && !m.newSession.open && !m.palette.open && !c.FocusTakesText() {
		if c.Shortcut(0, ui.KeyN) {
			m.todos.quickAddInput.Focus(c)
		}
	}

	ui.Box(c).Grow(1).Basis(0).MinWidth(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
			Border(1, edge).Clip().Children(func() {
			// 1. Page Header.
			m.todosHeaderBar(c, tk, slackCfg)
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// Optional corrupt-file or Slack MCP auth guidance banners.
			if st.ReadErr() != nil {
				m.todosCorruptBanner(c, tk)
			}
			if m.todos.syncAuthProblem != "" {
				m.todosAuthProblemBanner(c, tk)
			}

			// 2. Tabs + Category/Channel Filters + Search + Sort/Group/Batch.
			m.todosFilterToolbar(c, tk, counts, channelBuckets)
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			if m.todos.batchMode {
				m.todosBatchToolbar(c, tk, visible)
			}

			// 3. AI-First & Link-Aware Composer bar (shown on Inbox / Today / Active / Ready tabs).
			if m.todos.tab != todosTabDone && m.todos.tab != todosTabIgnored {
				m.todosComposerBar(c, tk)
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
			}

			// 4. Master-Detail body.
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				// Left column: Todo / Inbox cards.
				ui.Column(c).Grow(3).Basis(0).MinWidth(300).MinHeight(0).Children(func() {
					if len(visible) == 0 {
						m.todosEmptyState(c, tk)
						return
					}
					groups := m.groupVisibleTodos(visible)
					ui.Scroll(c.Key(todosKey("list-scroll"))).Grow(1).Basis(0).MinHeight(0).Padding(12).Gap(8).Children(func() {
						renderItem := func(item todos.Item) {
							if item.IsInbox() {
								m.todoInboxCard(c.Key(todosKey("inbox:"+item.ID)), tk, item)
							} else {
								m.todoListRow(c.Key(todosKey("row:"+item.ID)), tk, item, now)
							}
						}
						if len(groups) > 0 {
							for _, sec := range groups {
								ui.Column(c.Key(todosKey("grp:"+sec.key))).Gap(6).Children(func() {
									m.todoSectionHeaderRow(c, tk, sec)
									for _, item := range sec.items {
										renderItem(item)
									}
								})
							}
						} else {
							if m.todos.channelFilter != "" && len(visible) >= 2 {
								_, chTitle, _ := todoSourceBucket(visible[0].Source)
								m.todoSectionHeaderRow(c, tk, todoGroupSection{
									key:   "flt:" + m.todos.channelFilter,
									title: chTitle,
									items: visible,
								})
							}
							for _, item := range visible {
								renderItem(item)
							}
						}
					})
				})

				ui.Box(c).Width(1).Background(tk.BorderSecondary)

				// Right column: Detail inspector & AI Agent / Task Board linkage.
				ui.Column(c).Grow(2).Basis(0).MinWidth(320).MaxWidth(480).MinHeight(0).Background(tk.FillQuaternary).Children(func() {
					sel, ok := st.ByID(m.todos.selectedID)
					if !ok {
						ui.Column(c).Fill().Center().Padding(24).Children(func() {
							ui.Icon(c, lucide.ListTodo()).FontSize(24).TextColor(tk.TextTertiary)
							ui.Box(c).Height(8)
							ui.Text(c, locales.TodosSelectHint()).FontSize(12.5).TextColor(tk.TextDescription)
						})
						return
					}
					m.todoDetailPanel(c, tk, sel)
				})
			})
		})
	})
}

func (m *Model) todosHeaderBar(c *ui.Context, tk *theme.Tokens, slackCfg todos.SlackSyncConfig) {
	ui.Row(c).Shrink(0).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, lucide.ListTodo()).FontSize(16).TextColor(tk.Primary).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			connName, connStatus := m.liveSlackConnectorStatus()
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.TodosPageTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
				if connName != "" {
					tagCol := display.TagColor(display.TagProcessing)
					tagLabel := connName
					switch connStatus {
					case MCPAuthConnected:
						tagCol = display.TagSuccess
						tagLabel = connName + " · " + locales.ConnectorsConnected()
					case MCPAuthNeedsAuth:
						tagCol = display.TagWarning
						tagLabel = connName + " · " + locales.ConnectorsOAuthNeedsAuth()
					case MCPAuthFailed:
						tagCol = display.TagError
					}
					display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagCol}).Shrink(0)
				} else if m.mcpMgr.loadingAuth[agent.Claude] {
					display.Tag(c, locales.ConnectorsOAuthChecking(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
				}
				if !slackCfg.LastSyncedAt.IsZero() {
					tsLabel := locales.TodosLastSynced(slackCfg.LastSyncedAt.In(time.Local).Format("15:04"))
					ui.Text(c, tsLabel).FontSize(11).TextColor(tk.TextTertiary).SingleLine()
				}
			})
			ui.Text(c, locales.TodosPageDesc()).FontSize(11.5).TextColor(tk.TextDescription).SingleLine()
		})

		// Extract from pasted chat button.
		if action.Button(c.Key(todosKey("hdr-paste")), locales.TodosPasteOpen(), action.ButtonProps{
			Size: theme.Small,
		}).Shrink(0).Clicked() {
			m.OpenTodosPasteModal()
		}

		// Slack settings button.
		if action.Button(c.Key(todosKey("hdr-slack-cfg")), locales.TodosSyncSettings(), action.ButtonProps{
			Size: theme.Small,
		}).Shrink(0).Clicked() {
			m.OpenTodosSlackSettings()
		}

		// Primary Sync Slack button (via Claude Slack MCP).
		syncLabel := locales.TodosSyncSlack()
		if m.todos.syncing {
			if m.todos.syncStage != "" {
				syncLabel = locales.TodosSyncStage(m.todos.syncStage)
			} else {
				syncLabel = locales.TodosSyncingSlack()
			}
		}
		if action.Button(c.Key(todosKey("hdr-sync")), syncLabel, action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Disabled(m.todos.syncing || m.todos.slackSyncFn == nil).Shrink(0).Clicked() {
			m.TriggerSlackTodoSync(false)
		}

		if action.ActionIcon(c.Key(todosKey("hdr-close")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
			m.todos.open = false
		}
	})
}

func (m *Model) todosCorruptBanner(c *ui.Context, tk *theme.Tokens) {
	ui.Row(c).Shrink(0).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(tk.FillQuaternary).Children(func() {
		ui.Icon(c, lucide.TriangleAlert()).FontSize(13).TextColor(tk.ErrorText).Shrink(0)
		ui.Text(c, locales.TodosCorruptBanner()).Grow(1).FontSize(12).TextColor(tk.ErrorText)
		if action.Button(c.Key(todosKey("corrupt-reload")), locales.TodosReloadDisk(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			if err := m.todoStore().Reload(); err == nil {
				m.todos.editID = ""
				m.ensureTodoSelection()
			}
		}
	})
	ui.Box(c).Height(1).Background(tk.BorderSecondary)
}

func (m *Model) todosAuthProblemBanner(c *ui.Context, tk *theme.Tokens) {
	ui.Row(c).Shrink(0).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(tk.FillQuaternary).Children(func() {
		ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(tk.WarningText).Shrink(0)
		ui.Text(c, m.todos.syncAuthProblem).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text)
		if action.Button(c.Key(todosKey("open-mcp-hub")), locales.TodosOpenMCPHub(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Shrink(0).Clicked() {
			m.OpenMCPManager()
		}
		if action.ActionIcon(c.Key(todosKey("dismiss-auth-err")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
			m.todos.syncAuthProblem = ""
		}
	})
	ui.Box(c).Height(1).Background(tk.BorderSecondary)
}

func (m *Model) todosFilterToolbar(c *ui.Context, tk *theme.Tokens, counts todos.Counts, channelBuckets []todoChannelBucketInfo) {
	ui.Column(c).Shrink(0).Padding(8, 16).Gap(8).Children(func() {
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			readyCount := m.readyForApprovalCount()
			tabs := []struct {
				idx   int
				label string
			}{
				{todosTabReady, locales.TodosTabReady(strconv.Itoa(readyCount))},
				{todosTabInbox, locales.TodosTabInbox(strconv.Itoa(counts.Inbox))},
				{todosTabToday, locales.TodosTabToday(strconv.Itoa(counts.Today))},
				{todosTabActive, locales.TodosTabAll(strconv.Itoa(counts.Active))},
				{todosTabDone, locales.TodosTabDone(strconv.Itoa(counts.Done))},
				{todosTabIgnored, locales.TodosTabIgnored(strconv.Itoa(counts.Ignored))},
			}
			for _, tb := range tabs {
				v := action.Default
				if m.todos.tab == tb.idx {
					v = action.Primary
				}
				if action.Button(c.Key(todosKey("tab:"+strconv.Itoa(tb.idx))), tb.label, action.ButtonProps{
					Size:    theme.Small,
					Variant: v,
				}).Shrink(0).Clicked() {
					m.todos.tab = tb.idx
					m.ensureTodoSelection()
				}
			}

			ui.Spacer(c)

			if m.todos.tab == todosTabInbox && counts.Inbox > 0 {
				if action.Button(c.Key(todosKey("approve-all")), locales.TodosApproveAll(strconv.Itoa(counts.Inbox)), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					if n, err := m.todoStore().ApproveAll(); err == nil && n > 0 {
						m.todos.tab = todosTabActive
						m.todos.editID = ""
						m.ensureTodoSelection()
						m.toast(feedback.ToastProps{Title: locales.TodosApprovedAllToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
					}
				}
			}
			if m.todos.tab == todosTabDone && counts.Done > 0 {
				if action.Button(c.Key(todosKey("clear-done")), locales.TodosClearDone(strconv.Itoa(counts.Done)), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					if n, err := m.clearCompletedTodoCases(); err == nil && n > 0 {
						m.ensureTodoSelection()
						m.toast(feedback.ToastProps{Title: locales.TodosClearedDoneToast(strconv.Itoa(n)), Type: feedback.ToastInfo})
					}
				}
			}
			if m.todos.tab == todosTabIgnored && counts.Ignored > 0 {
				if action.Button(c.Key(todosKey("clear-ignored")), locales.TodosClearIgnored(strconv.Itoa(counts.Ignored)), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					if n, err := m.clearIgnoredTodoCases(); err == nil && n > 0 {
						m.ensureTodoSelection()
						m.toast(feedback.ToastProps{Title: locales.TodosClearedIgnoredToast(strconv.Itoa(n)), Type: feedback.ToastInfo})
					}
				}
			}

			ui.Box(c).Width(210).Children(func() {
				field.Input(c.Key(todosKey("search")), &m.todos.searchQuery, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TodosSearchPlaceholder(),
				}).Label(locales.TodosSearchPlaceholder())
			})
		})

		// Category filter chips.
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			cats := []struct {
				cat   todos.Category
				label string
			}{
				{"", locales.TodosCatAll()},
				{todos.CategoryDev, locales.TodosCatDev()},
				{todos.CategoryReview, locales.TodosCatReview()},
				{todos.CategoryComm, locales.TodosCatComm()},
				{todos.CategoryMeeting, locales.TodosCatMeeting()},
				{todos.CategoryOps, locales.TodosCatOps()},
				{todos.CategoryGeneral, locales.TodosCatGeneral()},
			}
			for _, entry := range cats {
				catVal := entry.cat
				active := m.todos.catFilter == catVal
				pill := ui.ButtonBase(c.Key(todosKey("cat:"+string(catVal)))).Label(entry.label).
					Row().Height(22).Padding(0, 8).AlignItems(ui.Center).Radius(11).Cursor(ui.CursorPointer).Shrink(0)
				if active {
					pill.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
				} else if pill.Hovered() {
					pill.Background(tk.FillTertiary)
				} else {
					pill.Background(tk.FillQuaternary)
				}
				pill.Children(func() {
					col := tk.TextSecondary
					if active {
						col = tk.PrimaryText
					}
					ui.Text(c, entry.label).FontSize(11).TextColor(col).SingleLine()
				})
				if pill.Clicked() {
					m.todos.catFilter = catVal
					m.ensureTodoSelection()
				}
			}

			ui.Spacer(c)

			chGroupVar := action.Default
			if m.todos.groupMode == todoGroupChannel {
				chGroupVar = action.Primary
			}
			if action.Button(c.Key(todosKey("group-channel-tog")), locales.TodosChannelGroupToggle(), action.ButtonProps{
				Size:    theme.Small,
				Variant: chGroupVar,
			}).Shrink(0).Clicked() {
				if m.todos.groupMode == todoGroupChannel {
					m.todos.groupMode = todoGroupNone
				} else {
					m.todos.groupMode = todoGroupChannel
				}
			}

			if action.Button(c.Key(todosKey("sort-cycle")), todosSortLabel(m.todos.sortMode), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.todos.sortMode = (m.todos.sortMode + 1) % 4
			}
			if action.Button(c.Key(todosKey("group-cycle")), todosGroupLabel(m.todos.groupMode), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.todos.groupMode = (m.todos.groupMode + 1) % 5
			}
			batchLbl := locales.TodosBatchMode()
			batchVar := action.Default
			if m.todos.batchMode {
				batchLbl = locales.TodosBatchExit()
				batchVar = action.Primary
			}
			if action.Button(c.Key(todosKey("batch-tog")), batchLbl, action.ButtonProps{
				Size:    theme.Small,
				Variant: batchVar,
			}).Shrink(0).Clicked() {
				m.todos.batchMode = !m.todos.batchMode
				if !m.todos.batchMode && m.todos.batchSelected != nil {
					clear(m.todos.batchSelected)
				}
			}
		})

		// Dynamic Slack Channel / External Source category chips row.
		if shouldShowTodoChannelFilterBar(channelBuckets) {
			m.todosChannelFilterRow(c, tk, channelBuckets)
		}
	})
}

func (m *Model) todosEmptyState(c *ui.Context, tk *theme.Tokens) {
	msg := locales.TodosEmptyActive()
	switch m.todos.tab {
	case todosTabInbox:
		msg = locales.TodosEmptyInbox()
	case todosTabToday:
		msg = locales.TodosEmptyToday()
	case todosTabDone:
		msg = locales.TodosEmptyDone()
	case todosTabReady:
		msg = locales.TodosEmptyReady()
	case todosTabIgnored:
		msg = locales.TodosEmptyIgnored()
	}
	ui.Column(c).Fill().Center().Padding(32).Gap(10).Children(func() {
		ui.Icon(c, lucide.CheckCheck()).FontSize(26).TextColor(tk.TextTertiary)
		ui.Text(c, msg).FontSize(12.5).TextColor(tk.TextDescription)
	})
}

func (m *Model) todoInboxCard(c *ui.Context, tk *theme.Tokens, it todos.Item) {
	selected := m.todos.selectedID == it.ID
	borderCol := tk.BorderSecondary
	bg := tk.BgContainer
	if selected {
		borderCol = tk.Primary
		bg = tk.PrimaryBg
	}

	card := ui.Column(c).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Background(bg).Border(1, borderCol).Cursor(ui.CursorPointer)
	card.Children(func() {
		// Provenance + Category/Priority tags.
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if m.todos.batchMode {
				m.todoBatchCheckButton(c.Key(todosKey("bchk:"+it.ID)), tk, it)
			}
			display.Tag(c, todoSourceBadgeText(it.Source), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
			display.Tag(c, todoCategoryLabel(it.Category), display.TagProps{Size: theme.Small})
			display.Tag(c, todoPriorityLabel(it.Priority), display.TagProps{Size: theme.Small, Color: todoPriorityTagColor(it.Priority)})
			if it.DueAt != nil && !it.DueAt.IsZero() {
				ui.Text(c, locales.TodosDuePrefix(it.DueAt.In(time.Local).Format("01-02 15:04"))).FontSize(11).TextColor(tk.TextDescription)
			}
		})

		ui.Text(c, it.Title).FontSize(13.5).FontWeight(600).TextColor(tk.Text)
		if snippet := firstNonEmptyStr(it.Source.RawSnippet, it.Notes); snippet != "" {
			ui.Text(c, truncateSingleLine(snippet, 140)).FontSize(12).TextColor(tk.TextSecondary)
		}

		// Triage actions (AI-first: 1-click Accept & Run AI).
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Padding(2, 0, 0, 0).Children(func() {
			if action.Button(c.Key(todosKey("accrun:"+it.ID)), locales.TodosApproveAndRun(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				if updated, err := m.todoStore().Approve(it.ID, true); err == nil {
					m.selectTodoItem(updated)
					m.dispatchTodoDefaultAI(updated.ID)
					m.ensureTodoSelection()
				}
			}
			if action.Button(c.Key(todosKey("acc:"+it.ID)), locales.TodosApprove(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				if updated, err := m.todoStore().Approve(it.ID, false); err == nil {
					m.selectTodoItem(updated)
					m.ensureTodoSelection()
				}
			}
			if action.Button(c.Key(todosKey("acctoday:"+it.ID)), locales.TodosApproveToday(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				if updated, err := m.todoStore().Approve(it.ID, true); err == nil {
					m.selectTodoItem(updated)
					m.ensureTodoSelection()
				}
			}
			if action.Button(c.Key(todosKey("ign:"+it.ID)), locales.TodosIgnore(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.ignoreTodoCase(it.ID)
			}
		})
	})
	if card.Clicked() {
		m.selectTodoItem(it)
	}
}

func (m *Model) todoListRow(c *ui.Context, tk *theme.Tokens, it todos.Item, now time.Time) {
	selected := m.todos.selectedID == it.ID
	borderCol := tk.BorderSecondary
	bg := tk.BgContainer
	if selected {
		borderCol = tk.Primary
		bg = tk.PrimaryBg
	}

	row := ui.Row(c).Label("Todo: "+it.Title).Padding(10, 12).Gap(10).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Background(bg).Border(1, borderCol).Cursor(ui.CursorPointer)
	row.Children(func() {
		if m.todos.batchMode {
			m.todoBatchCheckButton(c.Key(todosKey("bchk:"+it.ID)), tk, it)
		}
		// Check / Complete / Restore toggle button.
		chkTip := locales.TodosMarkDone()
		if it.IsIgnored() {
			chkTip = locales.TodosRestoreBtn()
		} else if it.IsDone() {
			chkTip = locales.TodosMarkTodo()
		}
		chkBtn := ui.ButtonBase(c.Key(todosKey("chk:"+it.ID))).Label(chkTip).
			Row().Size(22, 22).Center().Radius(11).Cursor(ui.CursorPointer).Shrink(0)
		hoveredChk := chkBtn.Hovered()
		if hoveredChk {
			chkBtn.Background(tk.FillTertiary)
		}
		chkIcon := lucide.Circle()
		chkCol := tk.TextTertiary
		if it.IsIgnored() {
			chkIcon = lucide.EyeOff()
			if hoveredChk {
				chkIcon = lucide.RotateCcw()
				chkCol = tk.Primary
			}
		} else if it.IsDone() {
			chkIcon = lucide.CircleCheck()
			chkCol = tk.Success
		} else if hoveredChk {
			chkIcon = lucide.CircleCheck()
			chkCol = tk.Success
		} else if it.Status == todos.StatusDoing {
			chkIcon = lucide.CircleDot()
			chkCol = tk.Primary
		}
		chkBtn.Children(func() {
			ui.Icon(c, chkIcon).FontSize(15).TextColor(chkCol)
		})
		overlay.Tooltip(c, chkBtn, chkTip, overlay.TooltipProps{})
		if chkBtn.Clicked() {
			if it.IsIgnored() {
				m.restoreTodoCase(it.ID)
			} else {
				next := todos.StatusDone
				if it.IsDone() {
					next = todos.StatusTodo
				}
				if updated, err := m.todoStore().SetStatus(it.ID, next); err == nil {
					if m.todos.selectedID == it.ID {
						m.selectTodoItem(updated)
					}
				}
			}
		}

		// Main text + metadata badges.
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				// Priority dot.
				ui.Box(c).Size(7, 7).Radius(4).Background(todoPriorityDotColor(tk, it.Priority)).Shrink(0)
				titleCol := tk.Text
				if it.IsDone() || it.IsIgnored() {
					titleCol = tk.TextTertiary
				}
				ui.Text(c, it.Title).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(titleCol).SingleLine()
			})

			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if it.IsIgnored() {
					display.Tag(c, locales.TodosStatusIgnored(), display.TagProps{Size: theme.Small})
				} else if it.Status == todos.StatusDoing {
					display.Tag(c, locales.TodosStatusDoing(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				}
				if !it.IsDone() && !it.IsIgnored() && it.LinkedWorkflowRunID == "" && it.LinkedSessionID == "" {
					switch it.PrepStatus {
					case todos.PrepPrepping:
						display.Tag(c, locales.TodosPrepPreppingBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					case todos.PrepReady:
						display.Tag(c, locales.TodosPrepReadyBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
					case todos.PrepFailed:
						display.Tag(c, locales.TodosPrepFailedBadge(), display.TagProps{Size: theme.Small, Color: display.TagError})
					}
				}
				if it.UnreadSignals > 0 && !it.IsDone() {
					display.Tag(c, locales.TodosUnreadSignalsBadge(strconv.Itoa(it.UnreadSignals)), display.TagProps{Size: theme.Small, Color: display.TagWarning})
				}
				if srcN := m.dossierSourceCount(it); srcN > 1 {
					display.Tag(c, locales.TodosSourcesCountBadge(strconv.Itoa(srcN)), display.TagProps{Size: theme.Small})
				}
				if m.todos.resolvingLink[it.ID] {
					display.Tag(c, locales.TodosResolvingLink(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				}
				display.Tag(c, todoCategoryLabel(it.Category), display.TagProps{Size: theme.Small})
				if it.PinnedToday && !it.IsDone() {
					display.Tag(c, locales.TodosTodayBadge(), display.TagProps{Size: theme.Small, Color: display.TagWarning})
				}
				if (it.Source.Platform != "" && it.Source.Platform != todos.PlatformManual) || strings.TrimSpace(it.Source.Permalink) != "" {
					if link := strings.TrimSpace(it.Source.Permalink); link != "" && m.openExternal != nil {
						srcChip := ui.ButtonBase(c.Key(todosKey("row-link:"+it.ID))).Label(locales.TodosOpenLink() + ": " + todoSourceBadgeText(it.Source)).
							Row().Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).
							Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
						if srcChip.Hovered() {
							srcChip.Background(tk.FillTertiary)
						}
						srcChip.Children(func() {
							ui.Icon(c, lucide.ExternalLink()).FontSize(10).TextColor(tk.Primary).Shrink(0)
							ui.Text(c, todoSourceBadgeText(it.Source)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
						})
						overlay.Tooltip(c, srcChip, locales.TodosOpenLink(), overlay.TooltipProps{})
						if srcChip.Clicked() {
							_ = m.openExternal(link)
						}
					} else {
						display.Tag(c, todoSourceBadgeText(it.Source), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					}
				}
				if doneSub, totalSub := it.ChecklistProgress(); totalSub > 0 {
					ui.Text(c, strconv.Itoa(doneSub)+"/"+strconv.Itoa(totalSub)).FontSize(11).TextColor(tk.TextDescription)
				}
				if it.DueAt != nil && !it.DueAt.IsZero() {
					dueStr := it.DueAt.In(time.Local).Format("01-02 15:04")
					if !it.IsDone() && !it.IsIgnored() && it.DueAt.Before(now) {
						ui.Text(c, locales.TodosOverduePrefix(dueStr)).FontSize(11).FontWeight(500).TextColor(tk.ErrorText)
					} else {
						ui.Text(c, locales.TodosDuePrefix(dueStr)).FontSize(11).TextColor(tk.TextDescription)
					}
				}
				if it.LinkedWorkflowRunID != "" {
					if run, ok := m.workflowRunByID(it.LinkedWorkflowRunID); ok {
						m.todoLinkedWorkflowChip(c.Key(todosKey("row-wf:"+it.ID)), tk, run)
					}
				}
				if it.LinkedSessionID != "" {
					if snap, ok := m.taskSessionSnapshot(it.LinkedSessionID); ok {
						m.todoLinkedSessionChip(c.Key(todosKey("row-sess:"+it.ID)), tk, snap)
					}
				}
			})
		})

		// 1-click Restore/Delete on Ignored rows, or Approve/Run AI, Ignore, & Pin to Today on active rows.
		if it.IsIgnored() {
			if action.Button(c.Key(todosKey("row-restore:"+it.ID)), locales.TodosRestoreBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Label(locales.TodosRestoreBtn() + " " + it.Title).Shrink(0).Clicked() {
				m.restoreTodoCase(it.ID)
			}
			if action.ActionIcon(c.Key(todosKey("row-del-ign:"+it.ID)), lucide.Trash2(), small(locales.TodosDelete())).
				Label(locales.TodosDelete() + " " + it.Title).Shrink(0).Clicked() {
				m.deleteTodoCase(it.ID)
			}
		} else if !it.IsDone() {
			if it.LinkedSessionID == "" && it.LinkedWorkflowRunID == "" {
				if it.PrepStatus == todos.PrepReady || m.todos.tab == todosTabReady {
					if action.Button(c.Key(todosKey("row-approve:"+it.ID)), locales.TodosApproveAndExecuteBtn(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Shrink(0).Clicked() {
						m.selectTodoItem(it)
						if m.todos.smartPlanByID[it.ID] != nil && m.hasHeadlessWorkflowEngine() {
							m.launchTodoSmartPlan(it.ID)
						} else {
							m.dispatchTodoDefaultAI(it.ID)
						}
					}
					if action.Button(c.Key(todosKey("row-ign:"+it.ID)), locales.TodosIgnore(), action.ButtonProps{
						Size: theme.Small,
					}).Label(locales.TodosIgnore() + " " + it.Title).Shrink(0).Clicked() {
						m.ignoreTodoCase(it.ID)
					}
				} else {
					launchingRow := m.todos.startingAgent[it.ID] || m.todos.startingWorkflow[it.ID] || m.todos.startingSquad[it.ID]
					runBtn := ui.ButtonBase(c.Key(todosKey("row-ai:"+it.ID))).Label(locales.TodosRowRunAI() + ": " + it.Title).
						Row().Height(24).Padding(0, 8).Gap(4).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Border(1, tk.PrimaryBorder).Cursor(ui.CursorPointer).Shrink(0).Disabled(launchingRow)
					if runBtn.Hovered() {
						runBtn.Background(tk.PrimaryBg)
					} else {
						runBtn.Background(tk.FillQuaternary)
					}
					runBtn.Children(func() {
						ui.Icon(c, lucide.Bot()).FontSize(11).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, locales.TodosRowRunAI()).FontSize(11).FontWeight(500).TextColor(tk.PrimaryText).SingleLine()
					})
					if runBtn.Clicked() {
						m.selectTodoItem(it)
						m.dispatchTodoDefaultAI(it.ID)
					}
				}
			}

			pinTip := locales.TodosPinToday()
			starCol := tk.TextTertiary
			if it.PinnedToday {
				pinTip = locales.TodosUnpinToday()
				starCol = tk.Warning
			}
			pinBtn := ui.ButtonBase(c.Key(todosKey("pin:"+it.ID))).Label(pinTip).
				Row().Size(24, 24).Center().Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
			if pinBtn.Hovered() {
				pinBtn.Background(tk.FillTertiary)
			}
			pinBtn.Children(func() {
				ui.Icon(c, lucide.Sun()).FontSize(13).TextColor(starCol)
			})
			overlay.Tooltip(c, pinBtn, pinTip, overlay.TooltipProps{})
			if pinBtn.Clicked() {
				if updated, err := m.todoStore().TogglePinnedToday(it.ID); err == nil && m.todos.selectedID == it.ID {
					m.todos.editDraft.PinnedToday = updated.PinnedToday
					m.todos.editDraft.Status = updated.Status
				}
			}
		}
	})
	if row.Clicked() {
		m.selectTodoItem(it)
	}
}

func (m *Model) todoDetailPanel(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	if m.todos.editID != live.ID {
		m.selectTodoItem(live)
	}
	d := &m.todos.editDraft
	providers := m.core.Providers()
	if d.Provider != "" && !slices.Contains(providers, d.Provider) {
		providers = append(slices.Clone(providers), d.Provider)
	}

	ui.Scroll(c.Key(todosKey("detail-scroll:"+live.ID))).Grow(1).Basis(0).MinHeight(0).Padding(12).Gap(9).Children(func() {
		if live.IsIgnored() {
			ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.EyeOff()).FontSize(13).TextColor(tk.TextSecondary).Shrink(0)
					ui.Text(c, locales.TodosStatusIgnored()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
				})
				ui.Text(c, locales.TodosIgnoredBannerDesc()).FontSize(11.5).TextColor(tk.TextDescription)
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					if action.Button(c.Key(todosKey("dt-restore:"+live.ID)), locales.TodosRestoreBtn(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Clicked() {
						m.restoreTodoCase(live.ID)
					}
					if action.Button(c.Key(todosKey("dt-del-top:"+live.ID)), locales.TodosDelete(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.deleteTodoCase(live.ID)
					}
				})
			})
		} else {
			// 1. AI Execution, Workflow, Squad & Task Board Linkage card (AI-First: top of inspector).
			m.todoDispatchCard(c, tk, live, providers)
		}

		// 1b. Living Task Dossier Inspector (multi-source links, facts/hypotheses/decisions, versioned artifacts, memory candidates).
		m.todoDossierCard(c, tk, live)

		// 2. Reference Link & Original Chat Context card (editable URL + 1-click AI Resolve & Open).
		m.todoSourceAndLinkCard(c, tk, live)

		// 2b. Same-channel sibling Slack todos card (1-click Merge In / Merge All).
		if !live.IsIgnored() {
			m.todoSameChannelSiblingsCard(c, tk, live)
		}

		// 3. Editable fields: Title, Notes, Status, Category, Priority, Due Date.
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldTitle())
			titleIn := field.Input(c.Key(todosKey("dt-title:"+live.ID)), &d.Title, field.InputProps{
				Size: theme.Small,
			}).Label(locales.TodosFieldTitle())
			if titleIn.Submitted() && strings.TrimSpace(d.Title) != "" {
				m.saveSelectedTodoDetail()
			}
		})

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldNotes())
			field.TextArea(c.Key(todosKey("dt-notes:"+live.ID)), &d.Notes, field.TextAreaProps{
				MinRows:     2,
				MaxRows:     7,
				Placeholder: locales.TodosFieldNotesPlaceholder(),
			}).Label(locales.TodosFieldNotes())
		})

		// Status pills (persist immediately on click).
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldStatus())
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				statuses := []struct {
					st    todos.Status
					label string
				}{
					{todos.StatusInbox, locales.TodosStatusInbox()},
					{todos.StatusTodo, locales.TodosStatusTodo()},
					{todos.StatusDoing, locales.TodosStatusDoing()},
					{todos.StatusDone, locales.TodosStatusDone()},
					{todos.StatusIgnored, locales.TodosStatusIgnored()},
				}
				for _, entry := range statuses {
					stVal := entry.st
					v := action.Default
					if d.Status == stVal {
						v = action.Primary
					}
					if action.Button(c.Key(todosKey("dt-st:"+string(stVal))), entry.label, action.ButtonProps{
						Size:    theme.Small,
						Variant: v,
					}).Label(locales.TodosFieldStatus() + ": " + entry.label).Clicked() {
						d.Status = stVal
						m.persistTodoDraftField(live.ID)
					}
				}
			})
		})

		// Category & Priority pills (persist immediately on click).
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldCategory())
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for _, cat := range []todos.Category{
					todos.CategoryDev, todos.CategoryReview, todos.CategoryComm,
					todos.CategoryMeeting, todos.CategoryOps, todos.CategoryGeneral,
				} {
					catVal := cat
					v := action.Default
					if d.Category == catVal {
						v = action.Primary
					}
					if action.Button(c.Key(todosKey("dt-cat:"+string(catVal))), todoCategoryLabel(catVal), action.ButtonProps{
						Size:    theme.Small,
						Variant: v,
					}).Clicked() {
						d.Category = catVal
						m.persistTodoDraftField(live.ID)
					}
				}
			})
		})

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldPriority())
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for _, pr := range []todos.Priority{todos.PriorityHigh, todos.PriorityMedium, todos.PriorityLow} {
					pVal := pr
					v := action.Default
					if d.Priority == pVal {
						v = action.Primary
					}
					if action.Button(c.Key(todosKey("dt-prio:"+string(pVal))), todoPriorityLabel(pVal), action.ButtonProps{
						Size:    theme.Small,
						Variant: v,
					}).Clicked() {
						d.Priority = pVal
						m.persistTodoDraftField(live.ID)
					}
				}
				choice.Checkbox(c.Key(todosKey("dt-today:"+live.ID)), &d.PinnedToday, locales.TodosTodayBadge(), choice.CheckboxProps{}).
					OnClick(func() {
						m.persistTodoDraftField(live.ID)
					})
			})
		})

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldDue())
			dueIn := field.Input(c.Key(todosKey("dt-due:"+live.ID)), &m.todos.editDueText, field.InputProps{
				Size:        theme.Small,
				Placeholder: "2026-12-18 18:00",
			}).Label(locales.TodosFieldDue())
			if dueIn.Submitted() && strings.TrimSpace(d.Title) != "" {
				m.saveSelectedTodoDetail()
			}
			m.todoQuickDuePresetsRow(c, tk, live)
		})

		// Save & Delete row.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c.Key(todosKey("dt-save:"+live.ID)), locales.TodosSaveChanges(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(strings.TrimSpace(d.Title) == "").Clicked() {
				m.saveSelectedTodoDetail()
			}
			if action.Button(c.Key(todosKey("dt-del:"+live.ID)), locales.TodosDelete(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.deleteTodoCase(live.ID)
				return
			}
		})

		// 3. Checklist subtasks.
		doneSub, totalSub := live.ChecklistProgress()
		ui.Column(c).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
			Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
			ui.Text(c, locales.TodosFieldChecklist(strconv.Itoa(doneSub), strconv.Itoa(totalSub))).
				FontSize(12).FontWeight(600).TextColor(tk.Text)
			for _, sub := range live.Checklist {
				subItem := sub
				ui.Row(c.Key(todosKey("sub:"+subItem.ID))).Gap(6).AlignItems(ui.Center).Children(func() {
					subIcon := lucide.Square()
					subCol := tk.TextDescription
					if subItem.Done {
						subIcon = lucide.SquareCheck()
						subCol = tk.Success
					}
					tBtn := ui.ButtonBase(c.Key(todosKey("sub-tog:"+subItem.ID))).Label(subItem.Title).
						Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					tBtn.Children(func() {
						ui.Icon(c, subIcon).FontSize(13).TextColor(subCol).Shrink(0)
						txtCol := tk.Text
						if subItem.Done {
							txtCol = tk.TextTertiary
						}
						ui.Text(c, subItem.Title).Grow(1).MinWidth(0).FontSize(12).TextColor(txtCol)
					})
					if tBtn.Clicked() {
						if updated, err := m.todoStore().ToggleSubTask(live.ID, subItem.ID); err == nil {
							m.todos.editDraft.Checklist = slices.Clone(updated.Checklist)
						}
					}
					if action.ActionIcon(c.Key(todosKey("sub-del:"+subItem.ID)), lucide.X(), small(locales.TodosDelete())).Clicked() {
						if updated, err := m.todoStore().DeleteSubTask(live.ID, subItem.ID); err == nil {
							m.todos.editDraft.Checklist = slices.Clone(updated.Checklist)
						}
					}
				})
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					in := field.Input(c.Key(todosKey("sub-add:"+live.ID)), &m.todos.newSubtaskText, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.TodosAddSubtaskPlaceholder(),
					}).Label(locales.TodosAddSubtaskPlaceholder())
					if in.Submitted() && strings.TrimSpace(m.todos.newSubtaskText) != "" {
						if updated, err := m.todoStore().AddSubTask(live.ID, m.todos.newSubtaskText); err == nil {
							m.todos.editDraft.Checklist = slices.Clone(updated.Checklist)
							m.todos.newSubtaskText = ""
						}
					}
				})
				if action.Button(c.Key(todosKey("sub-add-btn:"+live.ID)), "+", action.ButtonProps{
					Size: theme.Small,
				}).Disabled(strings.TrimSpace(m.todos.newSubtaskText) == "").Shrink(0).Clicked() {
					if updated, err := m.todoStore().AddSubTask(live.ID, m.todos.newSubtaskText); err == nil {
						m.todos.editDraft.Checklist = slices.Clone(updated.Checklist)
						m.todos.newSubtaskText = ""
					}
				}
			})
		})

		// 5. Communication Reply Draft card.
		m.todoReplyDraftCard(c, tk, live)
	})
}

func normalizeDraftLinkSource(src *todos.Source) {
	link := strings.TrimSpace(src.Permalink)
	src.Permalink = link
	if link == "" {
		return
	}
	parsed := todos.ParseInputWithLink("", link)
	if !parsed.HasLink {
		return
	}
	if src.Platform == "" || src.Platform == todos.PlatformManual || src.Platform == todos.PlatformLink {
		src.Platform = parsed.Platform
	}
	if strings.TrimSpace(src.ChannelName) == "" && parsed.RefLabel != "" {
		src.ChannelName = parsed.RefLabel
	}
}

func (m *Model) persistTodoDraftField(todoID string) {
	live, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	d := m.todos.editDraft
	if strings.TrimSpace(d.Title) == "" {
		d.Title = live.Title
	} else {
		d.Title = strings.TrimSpace(d.Title)
	}
	d.ID = live.ID
	d.Checklist = slices.Clone(live.Checklist)
	d.LinkedSessionID = live.LinkedSessionID
	d.LinkedWorkflowRunID = live.LinkedWorkflowRunID
	d.LinkedTaskID = live.LinkedTaskID
	normalizeDraftLinkSource(&d.Source)
	if parsed := parseTodoDueInput(m.todos.editDueText); parsed != nil || strings.TrimSpace(m.todos.editDueText) == "" {
		d.DueAt = parsed
	} else {
		d.DueAt = live.DueAt
	}
	saved, err := m.todoStore().Save(d)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.todos.editID = saved.ID
	m.todos.editDraft = saved
	m.todos.editDraft.Checklist = slices.Clone(saved.Checklist)
	if m.todos.editDraft.ProjectDir == "" {
		m.todos.editDraft.ProjectDir = m.defaultTodoProjectDir()
	}
	if m.todos.editDraft.Provider == "" {
		m.todos.editDraft.Provider = m.defaultTodoProvider()
	}
}

func (m *Model) saveSelectedTodoDetail() {
	d := m.todos.editDraft
	d.Title = strings.TrimSpace(d.Title)
	if d.Title == "" {
		return
	}
	if live, ok := m.todoStore().ByID(d.ID); ok {
		d.Checklist = slices.Clone(live.Checklist)
		d.LinkedSessionID = live.LinkedSessionID
		d.LinkedWorkflowRunID = live.LinkedWorkflowRunID
		d.LinkedTaskID = live.LinkedTaskID
	}
	d.DueAt = parseTodoDueInput(m.todos.editDueText)
	normalizeDraftLinkSource(&d.Source)
	saved, err := m.todoStore().Save(d)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.selectTodoItem(saved)
	m.toast(feedback.ToastProps{Title: locales.TodosSavedToast(), Type: feedback.ToastSuccess})
}

func (m *Model) chooseTodoProjectFolder() {
	if m.pickFolder == nil || m.todos.pickingFolder {
		return
	}
	m.todos.pickingFolder = true
	pick := m.pickFolder
	if m.post == nil {
		path, err := pick()
		m.todos.pickingFolder = false
		if err == nil && path != "" {
			m.todos.editDraft.ProjectDir = path
		}
		return
	}
	post := m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.todos.pickingFolder = false
			if err != nil {
				slog.Warn("todo folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.todos.editDraft.ProjectDir = path
			}
		})
	})
}

func (m *Model) dispatchTodoToAgent(todoID string) {
	if m.todos.startingAgent == nil {
		m.todos.startingAgent = map[string]bool{}
	}
	if m.todos.startingAgent[todoID] {
		return
	}
	// Persist any pending edits in the inspector first.
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		d := m.todos.editDraft
		if live, ok := m.todoStore().ByID(todoID); ok {
			d.Checklist = slices.Clone(live.Checklist)
			d.LinkedSessionID = live.LinkedSessionID
			d.LinkedWorkflowRunID = live.LinkedWorkflowRunID
			d.LinkedTaskID = live.LinkedTaskID
		}
		d.DueAt = parseTodoDueInput(m.todos.editDueText)
		_, _ = m.todoStore().Save(d)
	}
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	cwd := strings.TrimSpace(it.ProjectDir)
	if cwd == "" {
		cwd = m.defaultTodoProjectDir()
	}
	if cwd == "" {
		m.toast(feedback.ToastProps{Title: locales.TodosNeedProjectToast(), Type: feedback.ToastWarning})
		return
	}
	prov := it.Provider
	if prov == "" {
		prov = m.defaultTodoProvider()
	}
	prompt := it.BuildAgentPrompt()
	extraEnv, setupScript := m.projectAndAccountEnv(cwd, prov)
	model := m.defaultModelIn(prov, cwd)
	perm := m.defaultPermissionIn(prov, cwd)

	m.todos.startingAgent[todoID] = true
	run := func() (string, bool, error) {
		req := app.NewSessionRequest{
			Provider:    prov,
			Cwd:         cwd,
			Model:       model,
			Permission:  perm,
			Worktree:    it.Worktree,
			Env:         extraEnv,
			SetupScript: setupScript,
		}
		fellBackNoWT := false
		id, err := m.core.NewSession(req)
		if err != nil && req.Worktree && isNonGitWorktreeErr(err) {
			req.Worktree = false
			fellBackNoWT = true
			id, err = m.core.NewSession(req)
		}
		if err != nil {
			return "", false, err
		}
		_ = m.core.Rename(id, it.Title)
		if err := m.core.Send(id, prompt); err != nil {
			slog.Warn("todo agent send failed", "todo", it.ID, "error", err)
		}
		return id, fellBackNoWT, nil
	}
	finish := func(sessionID string, fellBackNoWT bool, err error) {
		delete(m.todos.startingAgent, todoID)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if fellBackNoWT {
			if cur, ok := m.todoStore().ByID(todoID); ok && cur.Worktree {
				cur.Worktree = false
				_, _ = m.todoStore().Save(cur)
			}
		}
		updated, lerr := m.todoStore().LinkSession(todoID, sessionID)
		if lerr == nil && m.todos.selectedID == todoID {
			m.selectTodoItem(updated)
		}
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.TodosAgentLaunchedToast(it.Title), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		sid, fellBack, err := run()
		finish(sid, fellBack, err)
		return
	}
	post := m.post
	m.background(func() {
		sid, fellBack, err := run()
		m.toMain(post, func() { finish(sid, fellBack, err) })
	})
}

func (m *Model) promoteTodoToTaskBoard(todoID string) {
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		d := m.todos.editDraft
		if live, ok := m.todoStore().ByID(todoID); ok {
			d.Checklist = slices.Clone(live.Checklist)
			d.LinkedSessionID = live.LinkedSessionID
			d.LinkedWorkflowRunID = live.LinkedWorkflowRunID
			d.LinkedTaskID = live.LinkedTaskID
		}
		d.DueAt = parseTodoDueInput(m.todos.editDueText)
		_, _ = m.todoStore().Save(d)
	}
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	cwd := strings.TrimSpace(it.ProjectDir)
	if cwd == "" {
		cwd = m.defaultTodoProjectDir()
	}
	prov := it.Provider
	if prov == "" {
		prov = m.defaultTodoProvider()
	}
	created, err := m.taskStore().Save(tasks.Task{
		Title:         it.Title,
		Description:   it.BuildAgentPrompt(),
		ProjectDir:    cwd,
		Provider:      prov,
		WorkflowID:    it.WorkflowID,
		WorkflowRunID: it.LinkedWorkflowRunID,
		Worktree:      it.Worktree,
		Status:        tasks.StatusTodo,
		SessionID:     it.LinkedSessionID,
	})
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	if updated, lerr := m.todoStore().LinkTask(todoID, created.ID); lerr == nil && m.todos.selectedID == todoID {
		m.selectTodoItem(updated)
	}
	m.toast(feedback.ToastProps{Title: locales.TodosPromotedBoardToast(it.Title), Type: feedback.ToastSuccess})
}

// TriggerSlackTodoSync runs an incremental Slack MCP sync in the background.
// When quiet is true (used by background auto-sync timers), "up to date" toasts
// are suppressed so the user is only notified when new drafts arrive.
func (m *Model) TriggerSlackTodoSync(quiet bool) {
	if m.todos.syncing || m.todos.slackSyncFn == nil {
		return
	}
	st := m.todoStore()
	cfg := st.SlackConfig()
	var openHints, doneSlackHints []string
	for _, it := range st.List() {
		hint := todos.FormatExistingSyncHint(it)
		if hint == "" {
			continue
		}
		if !it.IsDone() {
			openHints = append(openHints, hint)
			continue
		}
		if it.Source.Platform == todos.PlatformSlack {
			doneSlackHints = append(doneSlackHints, hint)
		}
	}
	existingTitles := append(openHints, doneSlackHints...)
	ignoredSince := m.nowTime().Add(-168 * time.Hour)
	existingTitles = append(existingTitles, st.IgnoredSyncHints(ignoredSince, 30)...)

	ctx, cancel := context.WithCancel(context.Background())
	m.todos.syncing = true
	m.todos.syncStage = ""
	m.todos.syncCancel = cancel
	if !quiet {
		m.todos.syncAuthProblem = ""
	}
	syncFn := m.todos.slackSyncFn

	applyResult := func(res todos.SyncResult, err error) {
		m.todos.syncing = false
		m.todos.syncStage = ""
		m.todos.syncCancel = nil
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			switch {
			case errors.Is(err, todos.ErrClaudeMissing):
				m.todos.syncAuthProblem = locales.TodosErrClaudeMissing()
			case errors.Is(err, todos.ErrSlackMCPNotConfigured):
				m.todos.syncAuthProblem = locales.TodosErrSlackNotConfigured()
			case errors.Is(err, todos.ErrSlackMCPNeedsAuth):
				m.todos.syncAuthProblem = locales.TodosErrSlackNeedsAuth()
			}
			if !quiet {
				desc := err.Error()
				if m.todos.syncAuthProblem != "" {
					desc = m.todos.syncAuthProblem
				}
				m.toast(feedback.ToastProps{
					Title:       locales.TodosSyncFailedToast(),
					Description: desc,
					Type:        feedback.ToastError,
				})
			}
			return
		}
		m.todos.syncAuthProblem = ""
		_ = st.RecordSlackSync(res.SyncedAt, res.Connector)
		if len(res.Channels) > 0 {
			_ = st.SetKnownChannels(res.Channels)
		}
		if m.intakeEngine != nil {
			if len(res.Items) == 0 {
				if !quiet {
					m.toast(feedback.ToastProps{
						Title: locales.TodosSyncUpToDateToast(),
						Type:  feedback.ToastInfo,
					})
				}
				return
			}
			m.ingestTodoItemsViaIntakeAsync(res.Items, func(created, merged int) {
				m.autoConsolidateTodosAsync()
				if created+merged > 0 {
					if m.todos.open {
						if m.todos.tab == todosTabInbox || m.todos.tab == todosTabDone || m.todos.tab == todosTabReady || m.todos.tab == todosTabIgnored {
							m.todos.tab = todosTabActive
						}
					}
					m.ensureTodoSelection()
					m.toast(feedback.ToastProps{
						Title: m.formatIntakeSyncToast(created, merged),
						Type:  feedback.ToastSuccess,
					})
					return
				}
				if !quiet {
					m.toast(feedback.ToastProps{
						Title: locales.TodosSyncUpToDateToast(),
						Type:  feedback.ToastInfo,
					})
				}
			})
			return
		}
		added, _, ierr := st.IngestDrafts(res.Items)
		if ierr != nil {
			if !quiet {
				m.toast(feedback.ToastProps{Title: locales.TodosSyncFailedToast(), Description: ierr.Error(), Type: feedback.ToastError})
			}
			return
		}
		if added > 0 {
			if m.todos.open {
				m.todos.tab = todosTabInbox
			}
			if m.todos.groupMode == todoGroupNone {
				m.todos.groupMode = todoGroupChannel
			}
			m.ensureTodoSelection()
			m.toast(feedback.ToastProps{
				Title: locales.TodosSyncAddedToast(strconv.Itoa(added)),
				Type:  feedback.ToastSuccess,
			})
			return
		}
		if !quiet {
			m.toast(feedback.ToastProps{
				Title: locales.TodosSyncUpToDateToast(),
				Type:  feedback.ToastInfo,
			})
		}
	}

	if m.post == nil {
		res, err := syncFn(ctx, cfg, existingTitles, func(stage string) {
			m.todos.syncStage = stage
		})
		applyResult(res, err)
		return
	}
	post := m.post
	m.background(func() {
		res, err := syncFn(ctx, cfg, existingTitles, func(stage string) {
			m.toMain(post, func() {
				if m.todos.syncing {
					m.todos.syncStage = stage
				}
			})
		})
		m.toMain(post, func() { applyResult(res, err) })
	})
}

func todoCategoryLabel(cat todos.Category) string {
	switch cat {
	case todos.CategoryDev:
		return locales.TodosCatDev()
	case todos.CategoryReview:
		return locales.TodosCatReview()
	case todos.CategoryComm:
		return locales.TodosCatComm()
	case todos.CategoryMeeting:
		return locales.TodosCatMeeting()
	case todos.CategoryOps:
		return locales.TodosCatOps()
	default:
		return locales.TodosCatGeneral()
	}
}

func todoPriorityLabel(p todos.Priority) string {
	switch p {
	case todos.PriorityHigh:
		return locales.TodosPrioHigh()
	case todos.PriorityLow:
		return locales.TodosPrioLow()
	default:
		return locales.TodosPrioMedium()
	}
}

func todoPriorityTagColor(p todos.Priority) display.TagColor {
	switch p {
	case todos.PriorityHigh:
		return display.TagError
	case todos.PriorityMedium:
		return display.TagProcessing
	default:
		return ""
	}
}

func todoPriorityDotColor(tk *theme.Tokens, p todos.Priority) ui.Color {
	switch p {
	case todos.PriorityHigh:
		return tk.Error
	case todos.PriorityMedium:
		return tk.Primary
	default:
		return tk.TextTertiary
	}
}

func todoSourceBadgeText(src todos.Source) string {
	var parts []string
	platLabel := todoPlatformDisplayName(src.Platform)
	if src.Platform == "" || src.Platform == todos.PlatformManual {
		if strings.TrimSpace(src.Permalink) != "" {
			platLabel = locales.TodosSourceLink()
		}
	}
	parts = append(parts, platLabel)
	if ch := strings.TrimSpace(src.ChannelName); ch != "" && !strings.EqualFold(ch, platLabel) {
		parts = append(parts, ch)
	}
	if sender := strings.TrimPrefix(strings.TrimSpace(src.SenderName), "@"); sender != "" {
		chClean := strings.TrimPrefix(strings.TrimSpace(src.ChannelName), "@")
		if !strings.EqualFold(chClean, sender) {
			parts = append(parts, "@"+sender)
		}
	}
	return strings.Join(parts, " · ")
}

func todoLinkedSessionLabel(snap agent.Snapshot) string {
	prov := strings.TrimSpace(providerName(snap.Provider))
	if prov == "" {
		prov = "Agent"
	}
	switch snap.Status {
	case agent.StatusDone:
		return locales.TodosLinkedSessionReplied(prov)
	case agent.StatusWorking:
		return locales.TodosLinkedSessionStatus(prov, locales.StatusWorking())
	case agent.StatusWaiting:
		return locales.TodosLinkedSessionStatus(prov, locales.StatusWaiting())
	case agent.StatusFailed:
		return locales.TodosLinkedSessionStatus(prov, locales.StatusFailed())
	case agent.StatusInterrupted:
		return locales.TodosLinkedSessionStatus(prov, locales.StatusInterrupted())
	default:
		return locales.TodosLinkedSessionStatus(prov, locales.StatusIdle())
	}
}

func (m *Model) todoLinkedSessionChip(c *ui.Context, tk *theme.Tokens, snap agent.Snapshot) {
	lbl := todoLinkedSessionLabel(snap)
	bg := tk.FillQuaternary
	hoverBg := tk.FillTertiary
	border := tk.BorderSecondary
	txtCol := tk.TextSecondary
	switch snap.Status {
	case agent.StatusWorking:
		bg = tk.PrimaryBg
		hoverBg = tk.PrimaryBg
		border = tk.PrimaryBorder
		txtCol = tk.PrimaryText
	case agent.StatusWaiting:
		border = tk.Warning
		txtCol = tk.WarningText
	case agent.StatusFailed:
		border = tk.Error
		txtCol = tk.ErrorText
	}

	chip := ui.ButtonBase(c).Label(lbl).
		Row().Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Border(1, border).Cursor(ui.CursorPointer).Shrink(0)
	if chip.Hovered() {
		chip.Background(hoverBg)
	} else {
		chip.Background(bg)
	}
	chip.Children(func() {
		if snap.Status == agent.StatusWorking {
			spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
		} else {
			ui.Icon(c, lucide.Bot()).FontSize(11).TextColor(txtCol).Shrink(0)
		}
		ui.Text(c, lbl).FontSize(11).TextColor(txtCol).SingleLine()
	})
	overlay.Tooltip(c, chip, locales.TodosOpenLinkedSession(), overlay.TooltipProps{})
	if chip.Clicked() {
		m.showSession()
		m.Select(snap.ID)
	}
}

func parseTodoDueInput(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04",
		"2006-01-02 15:04:05",
		time.RFC3339,
		"2006-01-02T15:04",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return &t
		}
	}
	if d, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		t := time.Date(d.Year(), d.Month(), d.Day(), 18, 0, 0, 0, time.Local)
		return &t
	}
	return nil
}

func truncateSingleLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func firstNonEmptyStr(ss ...string) string {
	for _, s := range ss {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}
