package view

import (
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const (
	paletteWidth      = 580
	paletteListHeight = 360
	maxPaletteResults = 24
)

type paletteKey string

type paletteState struct {
	open       bool
	query      string
	idx        int
	input      ui.Handle
	focusInput bool
}

type paletteItem struct {
	key      string
	title    string
	subtitle string
	badge    string
	icon     *ui.SVG
	run      func(c *ui.Context)
}

// OpenPalette opens the Cmd+K quick command & cross-session search palette.
func (m *Model) OpenPalette() {
	m.palette.open = true
	m.palette.query = ""
	m.palette.idx = 0
	m.palette.focusInput = true
}

func (m *Model) closePalette() {
	m.palette.open = false
	m.palette.query = ""
	m.palette.idx = 0
}

// paletteItemsCalls counts how many times paletteItems builds the palette
// row list (used by performance regression tests).
var paletteItemsCalls atomic.Int64

func (m *Model) paletteItems() []paletteItem {
	paletteItemsCalls.Add(1)
	q := strings.ToLower(strings.TrimSpace(m.palette.query))
	var actions, sessions, envs []paletteItem

	sel, hasSel := m.Selected()
	addAction := func(key, title, keywords string, icon *ui.SVG, run func(*ui.Context)) {
		if q == "" || strings.Contains(strings.ToLower(title+" "+keywords), q) {
			actions = append(actions, paletteItem{
				key: "act:" + key, title: title, badge: locales.PaletteAction(), icon: icon, run: run,
			})
		}
	}

	addAction("new", locales.NewSessionTitle(), "new session create", lucide.SquarePen(), func(*ui.Context) {
		m.openNewSession()
	})
	addAction("discussion", locales.DiscussionNavTitle(), "group discussion debate roundtable multi agent plan", lucide.MessagesSquare(), func(*ui.Context) {
		m.OpenDiscussion()
	})
	addAction("squads", locales.SquadsNavTitle(), "agent profiles squads team roles reviewer tester analyst", lucide.Users(), func(*ui.Context) {
		m.OpenSquads()
	})
	addAction("todos", locales.TodosNavTitle(), "todos inbox slack chat work items 待办 事项 收件箱 聊天 提取", lucide.ListTodo(), func(*ui.Context) {
		m.OpenTodos()
	})
	addAction("task-board", locales.TasksNavTitle(), "task board kanban dependencies todo review done", lucide.Kanban(), func(*ui.Context) {
		m.OpenTaskBoard()
	})
	addAction("import", locales.ImportButton(), "import cli terminal resume", lucide.FolderInput(), func(*ui.Context) {
		m.openImportDialog()
	})
	addAction("automations", locales.AutomationsTitle(), "automations cron schedule recurring background task", lucide.Clock(), func(*ui.Context) {
		m.OpenAutomations()
	})
	addAction("memory", locales.MemoryTitle(), "memory rules claude.md agents.md gemini.md distill knowledge", lucide.Brain(), func(*ui.Context) {
		m.OpenMemoryHub()
	})
	addAction("web-preview", locales.WebPreviewTitle(), "web preview browser localhost inspect dom element cookies auth key external", lucide.Globe(), func(*ui.Context) {
		m.OpenWebPreview()
	})
	addAction("analytics", locales.AnalyticsTitle(), "analytics usage tokens stats dashboard efficiency", lucide.BarChart3(), func(*ui.Context) {
		m.OpenAnalytics()
	})
	addAction("onboarding", locales.OnboardingMenu(), "onboarding guide tutorial getting started help 新手 指引 引导 教程 帮助", lucide.BookOpen(), func(*ui.Context) {
		m.OpenOnboarding()
	})
	if m.environments() != nil {
		addAction("env", locales.EnvAddTitle(), "project environment workspace folder", lucide.FolderPlus(), func(*ui.Context) {
			m.openNewEnvironment()
		})
	}
	if hasSel && len(sel.Items) > 0 {
		addAction("fork", locales.ForkSession(), "fork branch duplicate", lucide.GitFork(), func(*ui.Context) {
			m.forkSession(sel)
		})
		addAction("copy-md", locales.CopyMarkdown(), "copy markdown transcript md clipboard 复制 导出", lucide.Copy(), func(c *ui.Context) {
			m.copyTranscriptMarkdown(c, sel)
		})
		addAction("export", locales.ExportMarkdown(), "export markdown transcript save 导出", lucide.Download(), func(*ui.Context) {
			m.exportTranscript(sel)
		})
	}
	if hasSel {
		if sel.ID != "" {
			addAction("copy-id", locales.CopySessionID(), "copy session id uuid 复制 会话 id", lucide.Hash(), func(c *ui.Context) {
				m.copySessionID(c, sel)
			})
			if pid := strings.TrimSpace(sel.ProviderID); pid != "" && pid != sel.ID {
				addAction("copy-provider-id", locales.CopyProviderSessionID(), "copy provider thread resume id 引擎 会话 id", lucide.KeyRound(), func(c *ui.Context) {
					m.copyProviderSessionID(c, sel)
				})
			}
		}
		if sel.Cwd != "" {
			addAction("copy-cwd", locales.CopyFolderPath(), "copy folder path cwd directory 复制 目录 路径", lucide.Copy(), func(c *ui.Context) {
				m.copyFolderPath(c, sel)
			})
		}
		if _, _, hasAp := m.nextPendingApproval(); hasAp {
			addAction("approve-next", locales.MenuApproveNext(), "approve allow permit yes shortcut", lucide.Check(), func(*ui.Context) {
				m.ApproveNext()
			})
			addAction("deny-next", locales.MenuDenyNext(), "deny reject block no shortcut", lucide.X(), func(*ui.Context) {
				m.DenyNext()
			})
		}
		if m.prevSelected != "" && m.prevSelected != m.selected {
			addAction("last-session", locales.CmdLastSession(), "previous last back switch toggle session ctrl+tab", lucide.ArrowLeftRight(), func(*ui.Context) {
				m.SelectPreviousSession()
			})
		}
		addAction("companion", m.companionConfig().EffectiveName()+" ("+locales.CompanionSubtitle()+")", "dot companion assistant chief kun", lucide.Sparkles(), func(*ui.Context) {
			m.openCompanion()
		})
		addAction("skills-hub", locales.SkillsModalTitle(), "skills hub .agents claude codex", lucide.Sparkles(), func(*ui.Context) {
			m.OpenSkillsHub()
		})
		addAction("split", locales.MenuToggleSplit(), "split compare side by side dual pane", lucide.Columns2(), func(*ui.Context) {
			m.ToggleSplit()
		})
		if sel.Cwd != "" {
			ed := m.activeEditor()
			addAction("editor", locales.OpenInEditor(ed.Name), "ide editor goland cursor vscode zed open", lucide.CodeXml(), func(*ui.Context) {
				m.launchEditor(sel.Cwd)
			})
		}
		addAction("terminal", locales.TerminalTitle(), "terminal shell command runner drawer", lucide.SquareTerminal(), func(*ui.Context) {
			m.ToggleTerminal()
		})
		if sel.ParentID == "" {
			pinTitle := locales.PinSession()
			if sel.Pinned {
				pinTitle = locales.UnpinSession()
			}
			addAction("pin", pinTitle, "pin unpin star favorite", lucide.Pin(), func(*ui.Context) {
				m.togglePin(sel)
			})
		}
		addAction("compact", locales.SlashCompact(), "compact context summarize", lucide.Minimize2(), func(*ui.Context) {
			m.slashCompact(sel, "")
		})
		addAction("sync", locales.SyncSession(), "sync reload refresh cli history", lucide.RefreshCw(), func(*ui.Context) {
			m.syncSession(sel)
		})
		addAction("rules", locales.RulesTitle(filepath.Base(projectOf(sel))), "rules instructions agents.md claude.md gemini.md", lucide.FileText(), func(*ui.Context) {
			m.openProjectRules(projectOf(sel))
		})
		addAction("handoff", locales.HandoffTitle(), "handoff switch engine folder directory move transfer continue provider quota 接力 跨目录 切换", lucide.ArrowLeftRight(), func(*ui.Context) {
			m.openHandoffDialog(sel)
		})
		for _, sc := range m.projectScripts(sel) {
			cmd := sc.Command
			addAction("script:"+sc.Name+":"+cmd, locales.TerminalScriptsLabel()+": "+sc.Name, "script run "+sc.Name+" "+cmd, lucide.Play(), func(*ui.Context) {
				m.runQuickScript(sel, cmd)
			})
		}
		addAction("code-search", locales.CodeSearchTitle(), "search find grep ripgrep code project files regex", lucide.Search(), func(*ui.Context) {
			m.OpenCodeSearch()
		})
		addAction("git-tree", locales.GitTreeTitle(), "git tree branch checkout switch merge commit graph lazygit", lucide.GitBranch(), func(*ui.Context) {
			m.OpenGitTree()
		})
		addAction("github", locales.GhTitle(), "github issue pr review comments gh", lucide.GitPullRequest(), func(*ui.Context) {
			m.OpenGitHub()
		})
		if len(m.core.Providers()) >= 2 {
			addAction("workflow-canvas", locales.WfCanvasTitle(), "workflow canvas graph node roundtable discuss multi agent pipeline", lucide.Workflow(), func(*ui.Context) {
				m.OpenWorkflowCanvas()
			})
		}
		addAction("pr", locales.PrCreateTitle(), "pull request github pr", lucide.GitPullRequest(), func(*ui.Context) {
			m.openPRDialog(sel)
		})
	}
	// Searching all sessions needs no selected one: archived sessions are
	// searched even when no session is active.
	addAction("global-search", locales.GlobalSearchTitle(), "search all sessions global history archive find fulltext", lucide.Search(), func(*ui.Context) {
		m.OpenGlobalSearch()
	})
	addAction("mcp-manager", locales.McpManagerTitle(), "mcp server sync claude codex antigravity tools", lucide.Plug(), func(*ui.Context) {
		m.OpenMCPManager()
	})
	addAction("shortcuts", locales.ShortcutsTitle(), "keyboard shortcuts help keys", lucide.Keyboard(), func(*ui.Context) {
		m.OpenShortcuts()
	})
	addAction("overview", locales.OverviewTitle(), "overview agents tree", lucide.Network(), func(*ui.Context) {
		m.OpenOverview()
	})
	addAction("inbox", locales.InboxTitle(), "inbox approvals waiting", lucide.Inbox(), func(*ui.Context) {
		m.ToggleInbox()
	})
	if m.settings.hooks != nil {
		addAction("settings", locales.SettingsTitle(), "settings preferences config", lucide.Settings(), func(*ui.Context) {
			m.OpenSettings()
		})
		if m.settings.hooks.Relaunch != nil {
			addAction("relaunch", locales.AppRelaunch(), "restart relaunch reload rebuild app", lucide.RotateCw(), func(*ui.Context) {
				m.settings.hooks.Relaunch()
			})
		}
	}

	// Sessions (matching title, folder, provider, or transcript items).
	for _, s := range m.visibleSidebarSessions() {
		title := sessionTitle(s)
		proj := filepath.Base(projectOf(s))
		prov := providerName(s.Provider)
		sub := proj + " · " + prov
		if q != "" {
			headMatch := strings.Contains(strings.ToLower(title+" "+proj+" "+s.Cwd+" "+prov), q)
			snippet := ""
			if !headMatch {
				snippet = matchTranscriptSnippet(s, q)
				if snippet == "" {
					continue
				}
				sub = snippet
			}
		}
		sid := s.ID
		sessions = append(sessions, paletteItem{
			key:      "sess:" + sid,
			title:    title,
			subtitle: sub,
			badge:    sessionStatus(s),
			icon:     lucide.MessageSquare(),
			run: func(*ui.Context) {
				m.Select(sid)
				m.showSession()
			},
		})
	}

	// Saved Project Environments.
	if store := m.environments(); store != nil {
		for _, env := range store.List() {
			name := env.DisplayName()
			if q != "" && !strings.Contains(strings.ToLower(name+" "+env.Path), q) {
				continue
			}
			path := env.Path
			envs = append(envs, paletteItem{
				key:      "env:" + env.ID,
				title:    locales.SidebarNewInProject(name),
				subtitle: env.Path,
				badge:    locales.PaletteProject(),
				icon:     lucide.Folder(),
				run: func(*ui.Context) {
					m.openNewSessionAt(path)
				},
			})
		}
	}

	var out []paletteItem
	if q == "" {
		// Show sessions first when empty? Quick actions + recent sessions + projects.
		out = append(out, actions...)
		if len(sessions) > 8 {
			sessions = sessions[:8]
		}
		out = append(out, sessions...)
		out = append(out, envs...)
	} else {
		// When searching, prioritize matching sessions, then projects, then actions.
		out = append(out, sessions...)
		out = append(out, envs...)
		out = append(out, actions...)
	}
	if len(out) > maxPaletteResults {
		out = out[:maxPaletteResults]
	}
	return out
}

func matchTranscriptSnippet(s agent.Snapshot, q string) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
		it := s.Items[i]
		lower := strings.ToLower(it.Text)
		pos := strings.Index(lower, q)
		if pos < 0 {
			continue
		}
		// Build a short one-line excerpt around the match.
		text := strings.ReplaceAll(strings.TrimSpace(it.Text), "\n", " ")
		runes := []rune(text)
		start := 0
		if pos > 24 {
			start = len([]rune(it.Text[:pos])) - 16
			if start < 0 {
				start = 0
			}
			if start >= len(runes) {
				start = 0
			}
		}
		end := min(len(runes), start+72)
		excerpt := string(runes[start:end])
		if start > 0 {
			excerpt = "…" + excerpt
		}
		if end < len(runes) {
			excerpt += "…"
		}
		return excerpt
	}
	return ""
}

func (m *Model) paletteModal(c *ui.Context, tk *theme.Tokens) {
	if m.palette.open && m.palette.focusInput {
		m.palette.focusInput = false
		m.palette.input.Focus(c)
	}

	feedback.Modal(c, &m.palette.open, feedback.ModalProps{
		Title:    locales.PaletteTitle(),
		Width:    paletteWidth,
		NoFooter: true,
	}, func() {
		var items []paletteItem
		if m.palette.open {
			items = m.paletteItems()
		}
		items = linger(m, "palette-items", items, m.palette.open)
		if m.palette.idx >= len(items) || m.palette.idx < 0 {
			m.palette.idx = 0
		}
		ui.Column(c).Gap(10).Children(func() {
			prev := m.palette.query
			field.Input(c, &m.palette.query, field.InputProps{
				Placeholder: locales.PalettePlaceholder(),
				Variant:     field.InputFilled,
				Prefix:      lucide.Search(),
			}).Bind(&m.palette.input).Label(locales.PalettePlaceholder()).OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 {
					return false
				}
				m.palette.query = k.Text()
				curItems := m.paletteItems()
				switch k.Key {
				case ui.KeyDown:
					if len(curItems) > 0 {
						m.palette.idx = (m.palette.idx + 1) % len(curItems)
					}
					return true
				case ui.KeyUp:
					if len(curItems) > 0 {
						m.palette.idx = (m.palette.idx - 1 + len(curItems)) % len(curItems)
					}
					return true
				case ui.KeyEnter:
					if len(curItems) > 0 {
						idx := min(max(m.palette.idx, 0), len(curItems)-1)
						chosen := curItems[idx]
						m.closePalette()
						chosen.run(nil)
					}
					return true
				case ui.KeyEscape:
					m.closePalette()
					return true
				}
				return false
			})
			if m.palette.query != prev {
				m.palette.idx = 0
			}

			if len(items) == 0 {
				ui.Text(c, locales.PaletteEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
				return
			}
			ui.Scroll(c).MaxHeight(paletteListHeight).Gap(3).Children(func() {
				for i, it := range items {
					active := i == m.palette.idx
					row := ui.ButtonBase(c.Key(paletteKey(it.key))).Label(it.title).Row().
						Padding(7, 10).Gap(10).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
					if active {
						row.Background(tk.FillSecondary)
					} else if row.Hovered() {
						row.Background(tk.FillTertiary)
					}
					row.Children(func() {
						if it.icon != nil {
							ui.Icon(c, it.icon).FontSize(14).TextColor(tk.TextSecondary).Shrink(0)
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, it.title).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text).SingleLine()
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11).TextColor(tk.TextDescription).SingleLine()
							}
						})
						if it.badge != "" {
							display.Tag(c, it.badge, display.TagProps{Size: theme.Small}).Shrink(0)
						}
					})
					if row.Clicked() {
						m.closePalette()
						it.run(c)
					}
				}
			})
		})
	})
}
