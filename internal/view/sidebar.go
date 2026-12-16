package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/buildinfo"
	"agent-desk/locales"
)

func (m *Model) sidebar(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.sidebarWidth, &m.sidebarOpen, layout.DraggablePanelProps{
		Placement: layout.Left,
		MinSize:   220,
		MaxSize:   400,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		ui.Column(c).Fill().TextColor(tk.TextSecondary).Children(func() {
			// Pinned personal assistant ("Dot") at the top of the sidebar.
			m.sidebarCompanion(c, tk)
			// Codex-style compact navigation rail for primary feature hubs.
			m.sidebarNav(c, tk)
			ui.Box(c).Height(1).Margin(4, 10).Background(tk.BorderSecondary)

			ui.Row(c).Padding(4, 8, 4, 12).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.SidebarSessions()).Grow(1).FontSize(tk.FontSizeSM).
					FontWeight(500).TextColor(tk.TextDescription)
				if projects := m.allSidebarProjects(); len(projects) >= 2 && m.sidebarProject == "" && m.sidebarFilter != filterRecent {
					anyExpanded := false
					for _, p := range projects {
						if !m.foldedProjects[p] {
							anyExpanded = true
							break
						}
					}
					if anyExpanded {
						if action.ActionIcon(c, lucide.ChevronsDownUp(), small(locales.SidebarCollapseAll())).Label(locales.SidebarCollapseAll()).Clicked() {
							m.setAllProjectsFolded(true)
						}
					} else {
						if action.ActionIcon(c, lucide.ChevronsUpDown(), small(locales.SidebarExpandAll())).Label(locales.SidebarExpandAll()).Clicked() {
							m.setAllProjectsFolded(false)
						}
					}
				}
				if action.ActionIcon(c, lucide.Search(), small(locales.GlobalSearchTitle())).Label(locales.GlobalSearchOpen()).Clicked() {
					m.OpenGlobalSearch()
				}
				if m.environments() != nil {
					if action.ActionIcon(c, lucide.FolderPlus(), small(locales.EnvAddTitle())).Label(locales.EnvAddTitle()).Clicked() {
						m.openNewEnvironment()
					}
				}
				if action.ActionIcon(c, lucide.FolderInput(), small(locales.ImportButton())).Label(locales.ImportButton()).Clicked() {
					m.openImportDialog()
				}
				if action.ActionIcon(c, lucide.SquarePen(), small(locales.SidebarNewSession())).Clicked() {
					m.openNewSession()
				}
			})
			m.sidebarTools(c, tk)
			m.sidebarActiveSection(c, tk)
			// Rows read this build's sessions, never a later Refresh's.
			items := m.sidebarItems()
			if len(items) == 0 && (len(m.sessions) > 0 || len(m.wfCanvas.runs) > 0) {
				ui.Text(c, locales.SidebarNoMatch()).Padding(12).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			}
			m.sessionList.Key = func(i int) any { return items[i].key() }
			ui.List(c, &m.sessionList, len(items), func(i int) {
				if items[i].attentionSection != "" {
					m.attentionSectionHeading(c, tk, items[i])
					return
				}
				if items[i].attentionWfRun != nil {
					m.attentionWorkflowRow(c, tk, *items[i].attentionWfRun)
					return
				}
				if items[i].archivedToggleProject != "" {
					m.projectArchivedToggleRow(c, tk, items[i])
					return
				}
				if items[i].archivedEntry != nil {
					m.projectArchivedSessionRow(c, tk, *items[i].archivedEntry)
					return
				}
				if items[i].showMoreProject != "" {
					m.projectShowMoreRow(c, tk, items[i].showMoreProject, items[i].hiddenCount)
					return
				}
				if items[i].timeBucket != "" {
					m.recentBucketHeading(c, tk, items[i])
					return
				}
				if items[i].row.ID == "" {
					m.projectHeading(c, tk, items[i].project, items[i].projectStats)
					return
				}
				m.sessionRow(c, tk, items[i])
			}).Grow(1).Basis(0).PaddingX(4).Gap(2)

			// Pinned footer for Analytics & Settings (like Codex / Claude Desktop).
			m.sidebarFooter(c, tk)
		})
	})
}

func (m *Model) isNavCollapsed() bool {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		return m.settings.hooks.Store.Get().NavCollapsed
	}
	return m.navCollapsed
}

func (m *Model) toggleNavCollapsed() {
	next := !m.isNavCollapsed()
	m.navCollapsed = next
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		cur := m.settings.hooks.Store.Get()
		cur.NavCollapsed = next
		m.saveChoices(cur)
	}
}

func (m *Model) sidebarNav(c *ui.Context, tk *theme.Tokens) {
	collapsed := m.isNavCollapsed()
	draftCount := m.activeProjectDraftCount()
	type navEntry struct {
		icon   *ui.SVG
		label  string
		active bool
		badge  int
		click  func()
	}
	entries := []navEntry{
		{
			icon: lucide.MessagesSquare(), label: locales.DiscussionNavTitle(), active: m.discussion.open,
			click: func() {
				if m.discussion.open {
					m.discussion.open = false
				} else {
					m.OpenDiscussion()
				}
			},
		},
		{
			icon: lucide.Users(), label: locales.SquadsNavTitle(), active: m.squads.open,
			click: func() {
				if m.squads.open {
					m.squads.open = false
				} else {
					m.OpenSquads()
				}
			},
		},
		{
			icon: lucide.ListTodo(), label: locales.TodosNavTitle(), active: m.todos.open, badge: m.todoSidebarBadge(),
			click: func() {
				if m.todos.open {
					m.todos.open = false
				} else {
					m.OpenTodos()
				}
			},
		},
		{
			icon: lucide.Kanban(), label: locales.TasksNavTitle(), active: m.taskBoard.open,
			click: func() {
				if m.taskBoard.open {
					m.taskBoard.open = false
				} else {
					m.OpenTaskBoard()
				}
			},
		},
		{
			icon: lucide.Workflow(), label: locales.WfCanvasOpen(), active: m.wfCanvas.open, badge: m.activeWorkflowRunCount(),
			click: func() {
				if m.wfCanvas.open {
					m.wfCanvas.open = false
				} else {
					m.OpenWorkflowCanvas()
				}
			},
		},
		{icon: lucide.Clock(), label: locales.AutomationsTitle(), active: m.autoDlg.open, click: m.OpenAutomations},
		{icon: lucide.Plug(), label: locales.McpManagerOpen(), active: m.mcpMgr.open, click: m.OpenMCPManager},
		{icon: lucide.Sparkles(), label: locales.SkillsNavTitle(), active: m.skillsDlg.open, click: m.OpenSkillsHub},
		{icon: lucide.Brain(), label: locales.MemoryTitle(), active: m.memDlg.open, badge: draftCount, click: m.OpenMemoryHub},
		{
			icon: lucide.Network(), label: locales.OverviewTitle(), active: m.overviewOpen,
			click: func() {
				if m.overviewOpen {
					m.overviewOpen = false
				} else {
					m.OpenOverview()
				}
			},
		},
	}

	ui.Column(c).Padding(2, 6, 2, 6).Gap(2).Shrink(0).Children(func() {
		ui.Row(c).Padding(2, 4, 2, 6).Gap(2).AlignItems(ui.Center).Children(func() {
			toggleTip := locales.SidebarNavCollapse()
			chevron := lucide.ChevronDown()
			if collapsed {
				toggleTip = locales.SidebarNavExpand()
				chevron = lucide.ChevronRight()
			}
			toggle := ui.ButtonBase(c.Key(activeStripKey("nav-toggle"))).Label(toggleTip).
				Row().Gap(4).AlignItems(ui.Center).Padding(2, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if toggle.Hovered() {
				toggle.Background(tk.FillQuaternary)
			}
			toggle.Children(func() {
				ui.Icon(c, chevron).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, locales.SidebarWorkspace()).FontSize(11).FontWeight(500).TextColor(tk.TextDescription).SingleLine()
			})
			if toggle.Clicked() {
				m.toggleNavCollapsed()
			}
			ui.Spacer(c)
		})
		if collapsed {
			ui.Row(c).Wrap().Gap(2).Padding(2, 4, 2, 6).AlignItems(ui.Center).Children(func() {
				for idx, e := range entries {
					btn := ui.ButtonBase(c.Key(activeStripKey("nav-mini:"+strconv.Itoa(idx)))).Label(e.label).
						Row().Size(26, 26).Center().Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
					if e.active {
						btn.Background(tk.PrimaryBg)
					} else if btn.Hovered() {
						btn.Background(tk.FillQuaternary)
					}
					btn.Children(func() {
						col := tk.TextDescription
						if e.active {
							col = tk.Primary
						}
						ui.Icon(c, e.icon).FontSize(13).TextColor(col).Shrink(0)
						if e.badge > 0 {
							ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).Radius(3).Background(tk.Primary)
						}
					})
					overlay.Tooltip(c, btn, e.label, overlay.TooltipProps{})
					if btn.Clicked() {
						e.click()
					}
				}
			})
			return
		}
		// Compact 2-column grid of sleek 26px workspace pills frees ~150px for
		// the session list while keeping every tool label and badge visible.
		ui.Column(c).Gap(3).Padding(0, 2).Children(func() {
			for i := 0; i < len(entries); i += 2 {
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					for j := i; j < min(i+2, len(entries)); j++ {
						e := entries[j]
						if sidebarCompactNavPill(c.Key(activeStripKey("nav-pill:"+strconv.Itoa(j))), tk, e.icon, e.label, e.active, e.badge) {
							e.click()
						}
					}
					if i+1 == len(entries) {
						ui.Box(c).Grow(1).Basis(0)
					}
				})
			}
		})
	})
}

func sidebarCompactNavPill(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, active bool, badge int) bool {
	btn := ui.ButtonBase(c).Label(label).Row().Grow(1).Basis(0).MinWidth(0).Height(26).Padding(0, 7).Gap(6).
		AlignItems(ui.Center).Justify(ui.Start).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if active {
		btn.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
	} else {
		btn.Background(tk.FillQuaternary)
		if btn.Hovered() {
			btn.Background(tk.FillTertiary)
		}
	}
	btn.Children(func() {
		iconCol := tk.TextDescription
		txtCol := tk.TextSecondary
		if active {
			iconCol = tk.Primary
			txtCol = tk.PrimaryText
		}
		ui.Icon(c, icon).FontSize(12).TextColor(iconCol).Shrink(0)
		t := ui.Text(c, label).Grow(1).MinWidth(0).FontSize(11.5).TextColor(txtCol).SingleLine()
		if active {
			t.FontWeight(600)
		}
		if badge > 0 {
			ui.Row(c).Padding(0, 4).Height(15).Radius(8).Background(tk.Primary).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, strconv.Itoa(badge)).FontSize(9.5).FontWeight(600).TextColor(tk.BgContainer).SingleLine()
			})
		}
	})
	overlay.Tooltip(c, btn, label, overlay.TooltipProps{})
	return btn.Clicked()
}

func (m *Model) sidebarFooter(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Shrink(0).Padding(4, 6, 6, 6).Gap(4).Children(func() {
		ui.Box(c).Height(1).Margin(0, 4).Background(tk.BorderSecondary)
		ver := buildinfo.Current().Label()
		ui.Row(c).FillWidth().Gap(2).Padding(0, 2).AlignItems(ui.Center).Children(func() {
			verBtn := ui.ButtonBase(c).Label(ver).Row().Grow(1).MinWidth(0).Height(26).Gap(6).Padding(0, 6).
				AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if verBtn.Hovered() {
				verBtn.Background(tk.FillQuaternary)
			}
			verBtn.Children(func() {
				ui.Text(c, ver).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).SingleLine()
				if m.updateCheck.hasUpdate && m.updateCheck.latest != "" {
					ui.Text(c, "↑ "+m.updateCheck.latest).Font("monospace").FontSize(10).FontWeight(600).TextColor(tk.Primary).SingleLine().Shrink(0)
				}
			})
			if verBtn.Clicked() && m.settings.hooks != nil {
				m.OpenSettings()
			}
			if sidebarFooterIconBtn(c.Key(activeStripKey("footer-analytics")), tk, lucide.BarChart3(), locales.AnalyticsTitle(), m.analyticsDlg.open) {
				m.OpenAnalytics()
			}
			if sidebarFooterIconBtn(c.Key(activeStripKey("footer-onboarding")), tk, lucide.BookOpen(), locales.OnboardingOpen(), m.onboarding.open) {
				m.OpenOnboarding()
			}
		})
	})
}

func sidebarFooterIconBtn(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, active bool) bool {
	btn := ui.ButtonBase(c).Label(label).Row().Size(26, 26).Center().
		Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
	if active {
		btn.Background(tk.PrimaryBg)
	} else if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		col := tk.TextDescription
		if active {
			col = tk.Primary
		}
		ui.Icon(c, icon).FontSize(13).TextColor(col).Shrink(0)
	})
	overlay.Tooltip(c, btn, label, overlay.TooltipProps{})
	return btn.Clicked()
}

// sidebarRowText is the size of a session row's title and of the line
// under it: a step under the interface's body and small text, 13 and 11 at
// the default 14, so they follow the interface's text size as it is set.
func sidebarRowText(tk *theme.Tokens) (title, sub float32) {
	return tk.FontSize - 1, tk.FontSizeSM - 1
}

// sidebarRowHeight is a session row's height: 42 at the default text size,
// growing with larger text so its two lines still fit.
func sidebarRowHeight(tk *theme.Tokens) float32 {
	title, sub := sidebarRowText(tk)
	return 42 + max(0, title+sub-24)*1.4
}

func (m *Model) draftSidebarRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	titleSize, subSize := sidebarRowText(tk)
	rowH := sidebarRowHeight(tk)
	outer := ui.Row(c).Height(rowH).Padding(0, 6, 0, 6).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadius).Background(tk.FillSecondary)
	outer.Children(func() {
		ui.Box(c).Size(2.5, 18).Radius(2).Background(tk.Primary).Shrink(0)
		row := ui.ButtonBase(c).Label(locales.NewSessionTitle()).Row().Grow(1).MinWidth(0).Height(rowH).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		row.Children(func() {
			providerAvatar(c, tk, s.Provider, agent.StatusIdle, 22)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, locales.NewSessionTitle()).FontSize(titleSize).FontWeight(500).TextColor(tk.Text).SingleLine()
				sub := providerName(s.Provider)
				if m.newSession.worktree {
					sub += " · " + locales.DraftWorktreeShort()
				}
				ui.Text(c, sub).FontSize(subSize).TextColor(tk.TextDescription).SingleLine()
			})
		})
		if row.Clicked() {
			m.selected = draftSessionID
			m.showSession()
			m.focusComposer = true
		}
		if outer.Hovered() && !m.newSession.creating {
			if action.ActionIcon(c.Key(menuKey{"draft-row-close", draftSessionID}), lucide.X(), small(locales.DraftClose())).
				Label(locales.DraftClose()).Clicked() {
				m.closeDraftSession()
			}
		}
	})
}

func (m *Model) sessionRow(c *ui.Context, tk *theme.Tokens, it sidebarItem) {
	r := it.row
	s := r.Snapshot
	if isDraftSession(s.ID) {
		m.draftSidebarRow(c, tk, s)
		return
	}
	active := s.ID == m.selected
	inSplit := m.splitID != "" && s.ID == m.splitID
	title := sessionTitle(s)
	// A child sits under its parent, indented a step for each level.
	// The row reads as its title, and says when it has news.
	name := title
	if m.unread(s) {
		name += ", " + locales.SessionUnread()
	}
	titleSize, subSize := sidebarRowText(tk)
	rowH := sidebarRowHeight(tk)
	now := m.now()
	tier := sessionFreshness(s, now)
	outer := ui.Row(c).Height(rowH).Padding(0, 4, 0, 6+float32(r.depth)*14).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadius)
	if active {
		outer.Background(tk.FillSecondary)
	} else if inSplit {
		outer.Background(tk.FillTertiary)
	} else if outer.Hovered() {
		outer.Background(tk.FillQuaternary)
	}
	outer.Children(func() {
		if active {
			ui.Box(c).Size(2.5, 18).Radius(2).Background(tk.Primary).Shrink(0)
		} else if tier == freshJustRan {
			barColor := tk.SuccessText
			if s.Status == agent.StatusFailed {
				barColor = tk.ErrorText
			}
			ui.Box(c).Size(2, 14).Radius(1).Background(barColor).Shrink(0)
		}
		row := ui.ButtonBase(c).Label(name).Row().Grow(1).MinWidth(0).Height(rowH).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		row.Children(func() {
			providerAvatar(c, tk, s.Provider, avatarStatus(s), 22)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				text := tk.TextSecondary
				switch {
				case active || tier == freshJustRan:
					text = tk.Text
				case tier == freshYesterday || tier == freshStale || tier == freshNeverRun:
					text = tk.TextDescription
				}
				projBadge := ""
				if it.showProjectBadge {
					projBadge = projectOf(s)
				}
				renderTitle := func(grow bool) {
					label := ui.Text(c, title).FontSize(titleSize).TextColor(text).SingleLine()
					if active || tier == freshJustRan {
						label.FontWeight(500)
					}
					if m.unread(s) {
						label.FontWeight(600).TextColor(tk.Text)
					}
					if grow {
						label.Grow(1).MinWidth(0)
					}
				}
				if projBadge != "" {
					colorName := ""
					if env, ok := m.environmentFor(projBadge); ok {
						colorName = env.Color
					}
					dotColor := projectTagColor(colorName, projBadge)
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						renderTitle(true)
						ui.Row(c).Gap(4).Padding(1, 5).Radius(4).Background(tk.FillTertiary).
							Border(1, tk.BorderSecondary).AlignItems(ui.Center).MaxWidth(96).Shrink(0).Children(func() {
							ui.Box(c).Size(5, 5).Radius(3).Background(dotColor).Shrink(0)
							ui.Text(c, m.projectDisplayName(projBadge)).FontSize(10).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
						})
					})
				} else {
					renderTitle(false)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					subColor := tk.TextDescription
					if tier == freshYesterday || tier == freshStale || tier == freshNeverRun {
						subColor = tk.TextTertiary
					}
					ui.Text(c, providerName(s.Provider)+" · "+sessionStatus(s)).
						Grow(1).MinWidth(0).FontSize(subSize).TextColor(subColor).SingleLine()
					switch tier {
					case freshNeverRun:
						ui.Text(c, locales.SidebarRecentNeverRun()).FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
					case freshJustRan:
						if !s.UpdatedAt.IsZero() {
							if age := formatRelativeAge(now.Sub(s.UpdatedAt)); age != "" {
								pillBg, pillText := tk.SuccessBg, tk.SuccessText
								if s.Status == agent.StatusFailed {
									pillBg, pillText = tk.ErrorBg, tk.ErrorText
								}
								ui.Row(c).Padding(0, 5).Radius(6).Background(pillBg).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, age).Font("monospace").FontSize(10).FontWeight(600).TextColor(pillText).SingleLine()
								})
							}
						}
					default:
						if !s.UpdatedAt.IsZero() {
							if age := formatRelativeAge(now.Sub(s.UpdatedAt)); age != "" {
								ageColor := tk.TextTertiary
								switch tier {
								case freshActive:
									ageColor = tk.Primary
									if len(s.Approvals) > 0 || s.Status == agent.StatusWaiting {
										ageColor = tk.WarningText
									}
								case freshToday:
									ageColor = tk.TextDescription
								}
								ui.Text(c, age).Font("monospace").FontSize(10).TextColor(ageColor).SingleLine().Shrink(0)
							}
						}
					}
				})
			})
			if it.attentionInfo.tier != attentionNone {
				attentionReasonTag(c, tk, it.attentionInfo)
				if len(s.Approvals) > 1 {
					waitingTag(c, s)
				}
			} else {
				waitingTag(c, s)
			}
			if inSplit {
				ui.Icon(c, lucide.Columns2()).FontSize(12).TextColor(tk.Primary).Shrink(0)
			}
			if m.unread(s) && it.attentionInfo.tier == attentionNone {
				ui.Box(c).Size(8, 8).Radius(4).Background(tk.Primary).Shrink(0)
			}
			if m.followUp[s.ID] && it.attentionInfo.tier == attentionNone && !outer.Hovered() {
				ui.Icon(c, lucide.Bookmark()).FontSize(11).TextColor(tk.Primary).Shrink(0)
			}
		})
		if row.Clicked() {
			if m.splitID == s.ID {
				if isDraftSession(m.selected) {
					m.splitID = ""
				} else {
					m.splitID = m.selected
				}
			}
			m.Select(s.ID)
			m.showSession()
		}
		if outer.Hovered() {
			if m.sidebarFilter == filterAttention && it.attentionInfo.kind != attnApproval {
				if action.ActionIcon(c.Key(menuKey{"dismiss-attn", s.ID}), lucide.Check(), small(locales.AttentionDismiss())).Label(locales.AttentionDismiss() + " " + s.ID).Clicked() {
					m.dismissAttention(s)
				}
			} else if s.ParentID == "" {
				fuLabel := locales.AttentionMarkFollowUp()
				if m.followUp[s.ID] {
					fuLabel = locales.AttentionClearFollowUp()
				}
				if action.ActionIcon(c.Key(menuKey{"follow-up", s.ID}), lucide.Bookmark(), small(fuLabel)).Label(fuLabel + " " + s.ID).Clicked() {
					m.toggleFollowUp(s.ID)
				}
			}
			if !active {
				if action.ActionIcon(c.Key(menuKey{"split", s.ID}), lucide.Columns2(), small(locales.SplitOpenHere())).Label(locales.SplitOpenHere() + " " + s.ID).Clicked() {
					m.OpenSplit(s.ID)
				}
			}
			if !treeBusy(m.sessions, s.ID) {
				if action.ActionIcon(c.Key(menuKey{"archive", s.ID}), lucide.Archive(), small(locales.ArchiveSession())).Label(locales.ArchiveSession() + " " + s.ID).Clicked() {
					m.archive(s)
				}
			}
		}
		if it.childTotal > 0 {
			chev := lucide.ChevronRight()
			if it.childExpanded {
				chev = lucide.ChevronDown()
			}
			countText := strconv.Itoa(it.childTotal)
			pillBg := tk.FillTertiary
			pillText := tk.TextDescription
			if it.childBusy > 0 {
				countText = strconv.Itoa(it.childBusy) + "/" + strconv.Itoa(it.childTotal)
				pillBg = tk.PrimaryBg
				pillText = tk.Primary
			}
			kidToggle := ui.ButtonBase(c.Key(menuKey{"kids", s.ID})).
				Label(locales.SidebarChildrenToggle()+" "+s.ID).
				Row().Gap(2).Padding(2, 5).Radius(8).Background(pillBg).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if kidToggle.Hovered() {
				kidToggle.Background(tk.FillSecondary)
			}
			kidToggle.Children(func() {
				ui.Icon(c, chev).FontSize(10).TextColor(pillText).Shrink(0)
				ui.Text(c, countText).FontSize(10).FontWeight(600).TextColor(pillText).SingleLine()
			})
			if kidToggle.Clicked() {
				if m.childTreeOverride == nil {
					m.childTreeOverride = map[string]bool{}
				}
				m.childTreeOverride[s.ID] = !it.childExpanded
			}
		}
		if s.Pinned {
			pinIcon := lucide.Pin()
			if outer.Hovered() {
				pinIcon = lucide.PinOff()
			}
			if action.ActionIcon(c.Key(menuKey{"pin", s.ID}), pinIcon, small(locales.UnpinSession())).Label(locales.UnpinSession() + " " + s.ID).Clicked() {
				m.togglePin(s)
			}
		}
	})

	// Right-click Context Menu on sidebar session row.
	var items []overlay.MenuItem
	if !active {
		items = append(items, overlay.MenuItem{Key: "split", Label: locales.SplitOpenHere(), Icon: lucide.Columns2()})
	}
	if s.ParentID == "" {
		pinIcon, pinLabel := lucide.Pin(), locales.PinSession()
		if s.Pinned {
			pinIcon, pinLabel = lucide.PinOff(), locales.UnpinSession()
		}
		items = append(items, overlay.MenuItem{Key: "pin", Label: pinLabel, Icon: pinIcon})
		fuLabel := locales.AttentionMarkFollowUp()
		if m.followUp[s.ID] {
			fuLabel = locales.AttentionClearFollowUp()
		}
		items = append(items, overlay.MenuItem{Key: "follow-up", Label: fuLabel, Icon: lucide.Bookmark()})
	}
	if !s.Status.Busy() && hasSessionRun(s) && !m.unread(s) && s.Status != agent.StatusInterrupted {
		items = append(items, overlay.MenuItem{Key: "mark-unread", Label: locales.AttentionMarkUnread(), Icon: lucide.CircleDot()})
	}
	if m.needsUser(s) && len(s.Approvals) == 0 && s.Status != agent.StatusWaiting {
		items = append(items, overlay.MenuItem{Key: "dismiss-attention", Label: locales.AttentionDismiss(), Icon: lucide.Check()})
	}
	if len(s.Items) > 0 {
		if m.retitleSession != nil {
			items = append(items, overlay.MenuItem{
				Key:      "retitle-ai",
				Label:    locales.SidebarRetitleAI(),
				Icon:     lucide.Sparkles(),
				Disabled: m.retitling[s.ID],
			})
		}
		items = append(items,
			overlay.MenuItem{Key: "handoff", Label: locales.HandoffAction(), Icon: lucide.ArrowLeftRight()},
			overlay.MenuItem{Key: "fork", Label: locales.ForkSession(), Icon: lucide.GitFork()},
			overlay.MenuItem{Key: "copy-md", Label: locales.CopyMarkdown(), Icon: lucide.Copy()},
			overlay.MenuItem{Key: "export", Label: locales.ExportMarkdown(), Icon: lucide.Download()},
		)
	}
	if s.ID != "" {
		items = append(items, overlay.MenuItem{Key: "copy-id", Label: locales.CopySessionID(), Icon: lucide.Hash()})
		if pid := strings.TrimSpace(s.ProviderID); pid != "" && pid != s.ID {
			items = append(items, overlay.MenuItem{Key: "copy-provider-id", Label: locales.CopyProviderSessionID(), Icon: lucide.KeyRound()})
		}
	}
	if s.Cwd != "" {
		if len(items) > 0 {
			items = append(items, overlay.MenuItem{Divider: true})
		}
		ed := m.activeEditor()
		items = append(items,
			overlay.MenuItem{Key: "git-tree", Label: locales.GitTreeTitle(), Icon: lucide.GitBranch()},
			overlay.MenuItem{Key: "ide", Label: locales.OpenInEditor(ed.Name), Icon: lucide.CodeXml()},
			overlay.MenuItem{Key: "finder", Label: locales.RevealFolder(), Icon: lucide.FolderOpen()},
			overlay.MenuItem{Key: "term", Label: locales.OpenTerminal(), Icon: lucide.SquareTerminal()},
			overlay.MenuItem{Key: "copy-cwd", Label: locales.CopyFolderPath(), Icon: lucide.Copy()},
		)
	}
	if len(items) > 0 {
		items = append(items, overlay.MenuItem{Divider: true})
	}
	items = append(items, overlay.MenuItem{
		Key:      "archive",
		Label:    locales.ArchiveSession(),
		Icon:     lucide.Archive(),
		Danger:   true,
		Disabled: treeBusy(m.sessions, s.ID),
	})
	switch overlay.ContextMenu(c.Key(menuKey{"sidebar-ctx", s.ID}), outer, overlay.DropdownMenuProps{Items: items}) {
	case "split":
		m.OpenSplit(s.ID)
	case "pin":
		m.togglePin(s)
	case "follow-up":
		m.toggleFollowUp(s.ID)
	case "mark-unread":
		m.markUnread(s)
	case "dismiss-attention":
		m.dismissAttention(s)
	case "retitle-ai":
		m.retitleSessionWithAI(s)
	case "handoff":
		m.openHandoffDialog(s)
	case "fork":
		m.forkSession(s)
	case "copy-md":
		m.copyTranscriptMarkdown(c, s)
	case "export":
		m.exportTranscript(s)
	case "copy-id":
		m.copySessionID(c, s)
	case "copy-provider-id":
		m.copyProviderSessionID(c, s)
	case "git-tree":
		m.Select(s.ID)
		m.showSession()
		m.OpenGitTree()
	case "ide":
		m.launchEditor(s.Cwd)
	case "finder":
		m.reveal(s.Cwd)
	case "term":
		m.openExternalTerminal(s.Cwd)
	case "copy-cwd":
		m.copyFolderPath(c, s)
	case "archive":
		m.archive(s)
	}
}

// sidebarTools narrow the sessions: a search, and whose turn it is.
func (m *Model) sidebarTools(c *ui.Context, tk *theme.Tokens) {
	if len(m.sessions) == 0 && len(m.wfCanvas.runs) == 0 && len(m.core.ArchivedSessions()) == 0 {
		return
	}
	attention, running := m.sidebarFilterCounts()
	recent := m.sidebarRecentCount()
	ui.Column(c).Shrink(0).Padding(0, 8, 6, 8).Gap(6).Children(func() {
		field.Input(c, &m.sidebarQuery, field.InputProps{
			Placeholder: locales.SidebarSearch(), Size: theme.Small, Variant: field.InputFilled, Prefix: lucide.Search(),
		}).Label(locales.SidebarSearch())
		if projects := m.allSidebarProjects(); len(projects) >= 2 || m.sidebarProject != "" {
			opts := make([]pickOption, 0, len(projects)+1)
			opts = append(opts, pickOption{
				Value: "",
				Label: locales.SidebarAllProjects(strconv.Itoa(len(projects))),
			})
			for _, p := range projects {
				opts = append(opts, pickOption{
					Value: p,
					Label: m.projectDisplayName(p),
				})
			}
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					picker(c, &m.sidebarProject, opts, pickerProps{Small: true, Filled: true}).
						Label(locales.SidebarProjectFilter())
				})
				if m.sidebarProject != "" {
					if action.ActionIcon(c.Key(activeStripKey("proj-clear")), lucide.X(), small(locales.SidebarAllProjects(strconv.Itoa(len(projects))))).
						Label(locales.SidebarAllProjects(strconv.Itoa(len(projects)))).Clicked() {
						m.sidebarProject = ""
					}
				}
			})
		}
		ui.Row(c).Padding(2).Gap(2).Radius(tk.BorderRadius).Background(tk.FillQuaternary).
			AlignItems(ui.Center).Children(func() {
			tabs := []struct {
				idx   int
				label string
				count int
			}{
				{filterAll, locales.SidebarFilterAll(), 0},
				{filterRecent, locales.SidebarFilterRecent(), recent},
				{filterAttention, locales.SidebarFilterAttention(), attention},
				{filterRunning, locales.SidebarFilterRunning(), running},
			}
			for _, tb := range tabs {
				active := m.sidebarFilter == tb.idx
				btn := ui.ButtonBase(c.Key(activeStripKey("flt:" + strconv.Itoa(tb.idx)))).Label(tb.label).
					Row().Grow(1).Basis(0).Height(24).Gap(3).Justify(ui.Center).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
				if active {
					btn.Background(tk.BgContainer).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
				} else if btn.Hovered() {
					btn.Background(tk.FillTertiary)
				}
				btn.Children(func() {
					col := tk.TextSecondary
					if active {
						col = tk.Text
					}
					txt := ui.Text(c, tb.label).FontSize(11.5).TextColor(col).SingleLine()
					if active {
						txt.FontWeight(500)
					}
					if tb.count > 0 {
						badgeCol := tk.TextDescription
						switch tb.idx {
						case filterRunning:
							badgeCol = tk.Primary
						case filterRecent:
							badgeCol = tk.SuccessText
						case filterAttention:
							badgeCol = tk.WarningText
						}
						ui.Text(c, strconv.Itoa(tb.count)).FontSize(10).FontWeight(600).TextColor(badgeCol).SingleLine().Shrink(0)
					}
				})
				if btn.Clicked() {
					m.setSidebarFilter(tb.idx)
				}
			}
		})
	})
}
