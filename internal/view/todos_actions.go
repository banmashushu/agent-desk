package view

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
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
	"agent-desk/internal/config"
	"agent-desk/internal/intake"
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

// TodoReplyDraftFunc generates a concise, ready-to-send chat reply draft for a
// todo item from its original context and any linked Agent/Workflow summary.
type TodoReplyDraftFunc func(ctx context.Context, item todos.Item, agentSummary string) (string, error)

// TodoLinkResolveFunc inspects an external work link (Jira, GitHub PR/Issue,
// Slack thread, Confluence, Linear, Notion, Feishu, or web URL) in read-only
// mode and returns enriched todo metadata (title, notes, checklist, category).
type TodoLinkResolveFunc func(ctx context.Context, rawURL string, userHint string) (todos.Item, error)

type todoSortMode int

const (
	todoSortDefault todoSortMode = iota
	todoSortPriority
	todoSortDue
	todoSortUpdated
)

type todoGroupMode int

const (
	todoGroupNone todoGroupMode = iota
	todoGroupPriority
	todoGroupProject
	todoGroupCategory
	todoGroupChannel
)

const (
	todoExecSmartPlan = 0
	todoExecAgent     = 1
	todoExecWorkflow  = 2
	todoExecSquad     = 3
)

type todoGroupSection struct {
	key   string
	title string
	items []todos.Item
}

// SetTodoReplyDrafter wires the background AI communication reply drafter.
func (m *Model) SetTodoReplyDrafter(fn TodoReplyDraftFunc) {
	m.todos.replyDraftFn = fn
}

// SetTodoLinkResolver wires the background read-only URL metadata resolver.
func (m *Model) SetTodoLinkResolver(fn TodoLinkResolveFunc) {
	m.todos.linkResolveFn = fn
}

func (m *Model) knownTodoProjectDirs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == "." || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}
	add(m.defaultTodoProjectDir())
	for _, s := range m.sessions {
		add(projectOf(s))
	}
	for _, it := range m.todoStore().List() {
		add(it.ProjectDir)
	}
	return out
}

func (m *Model) effectiveComposerProjectDir() string {
	if p := strings.TrimSpace(m.todos.quickAddProject); p != "" {
		return p
	}
	return m.defaultTodoProjectDir()
}

func (m *Model) effectiveComposerProvider() agent.Provider {
	if m.todos.quickAddProvider != "" {
		return m.todos.quickAddProvider
	}
	return m.defaultTodoProvider()
}

func (m *Model) chooseComposerProjectFolder() {
	if m.pickFolder == nil || m.todos.composerPickingDir {
		return
	}
	m.todos.composerPickingDir = true
	pick := m.pickFolder
	if m.post == nil {
		path, err := pick()
		m.todos.composerPickingDir = false
		if err == nil && path != "" {
			m.todos.quickAddProject = path
		}
		return
	}
	post := m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.todos.composerPickingDir = false
			if err == nil && path != "" {
				m.todos.quickAddProject = path
			}
		})
	})
}

func (m *Model) todosComposerBar(c *ui.Context, tk *theme.Tokens) {
	if m.todos.quickAddPrio == "" {
		m.todos.quickAddPrio = todos.PriorityMedium
	}

	parsed := todos.ParseInputWithLink(m.todos.quickAddTitle, m.todos.quickAddLink)
	canCreate := strings.TrimSpace(m.todos.quickAddTitle) != "" || strings.TrimSpace(m.todos.quickAddLink) != ""
	projDir := m.effectiveComposerProjectDir()
	prov := m.effectiveComposerProvider()
	providers := m.core.Providers()

	ui.Column(c).Shrink(0).Padding(10, 16).Gap(8).Background(tk.FillQuaternary).Children(func() {
		// Primary composer row: smart task/link input + project/engine quick pills + Add / Add & Run AI.
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			leadIcon := lucide.Sparkles()
			if parsed.HasLink {
				leadIcon = lucide.Link()
			}
			ui.Icon(c, leadIcon).FontSize(14).TextColor(tk.Primary).Shrink(0)

			ui.Box(c).Grow(1).MinWidth(220).Children(func() {
				in := field.Input(c.Key(todosKey("quick-add")), &m.todos.quickAddTitle, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TodosComposerPlaceholder(),
				}).Bind(&m.todos.quickAddInput).Label(locales.TodosComposerPlaceholder())
				if in.Submitted() && canCreate {
					runNow := c.Modifiers()&ui.Super != 0
					m.createTodoFromComposer(runNow)
				}
			})

			// Quick project switcher pill.
			projLbl := locales.TodosProjectNone()
			if projDir != "" {
				projLbl = m.projectDisplayName(projDir)
			}
			projBtn := ui.ButtonBase(c.Key(todosKey("qa-proj-pill"))).Label("Project: "+projLbl).
				Row().Height(24).Padding(0, 8).Gap(4).AlignItems(ui.Center).
				Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
			if projBtn.Hovered() {
				projBtn.Background(tk.FillTertiary)
			} else {
				projBtn.Background(tk.BgContainer)
			}
			projBtn.Children(func() {
				ui.Icon(c, lucide.Folder()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, projLbl).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine().MaxWidth(120)
			})
			if projBtn.Clicked() {
				dirs := m.knownTodoProjectDirs()
				if len(dirs) > 1 {
					idx := slices.Index(dirs, projDir)
					m.todos.quickAddProject = dirs[(idx+1)%len(dirs)]
				} else if m.pickFolder != nil {
					m.chooseComposerProjectFolder()
				} else {
					m.todos.composerExpanded = true
				}
			}

			// Quick AI provider switcher pill.
			if len(providers) > 0 {
				provLbl := providerName(prov)
				provBtn := ui.ButtonBase(c.Key(todosKey("qa-prov-pill"))).Label("Engine: "+provLbl).
					Row().Height(24).Padding(0, 8).Gap(4).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
				if provBtn.Hovered() {
					provBtn.Background(tk.FillTertiary)
				} else {
					provBtn.Background(tk.BgContainer)
				}
				provBtn.Children(func() {
					ui.Icon(c, lucide.Bot()).FontSize(11).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, provLbl).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine()
				})
				if provBtn.Clicked() {
					idx := slices.Index(providers, prov)
					m.todos.quickAddProvider = providers[(idx+1)%len(providers)]
				}
			}

			// Expand / collapse link & extra instructions drawer.
			expLbl := locales.TodosComposerExpand()
			if m.todos.composerExpanded {
				expLbl = locales.TodosComposerCollapse()
			}
			if action.Button(c.Key(todosKey("qa-expand")), expLbl, action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.todos.composerExpanded = !m.todos.composerExpanded
			}

			// Secondary: Add Todo Only.
			if action.Button(c.Key(todosKey("quick-add-btn")), locales.TodosAddOnlyBtn(), action.ButtonProps{
				Size: theme.Small,
			}).Disabled(!canCreate).Shrink(0).Clicked() {
				m.createTodoFromComposer(false)
			}

			// Primary AI-First CTA: Add & Run AI immediately.
			if action.Button(c.Key(todosKey("quick-add-run-btn")), locales.TodosAddAndRunBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(!canCreate).Shrink(0).Clicked() {
				m.createTodoFromComposer(true)
			}
		})

		// Live link recognition badge whenever a URL is pasted in main input or link box.
		if parsed.HasLink {
			refText := todoPlatformDisplayName(parsed.Platform)
			if parsed.RefLabel != "" && !strings.EqualFold(parsed.RefLabel, refText) {
				refText += " · " + parsed.RefLabel
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(4, 8).Radius(tk.BorderRadiusSM).
				Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder).Children(func() {
				ui.Icon(c, lucide.Link()).FontSize(11).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.TodosLinkDetectedBadge(refText)).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.PrimaryText).SingleLine()
			})
		}

		// Optional expanded link + AI instructions + project/priority bar.
		if m.todos.composerExpanded {
			ui.Column(c).Gap(6).Padding(8, 10).Radius(tk.BorderRadius).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Column(c).Gap(3).Children(func() {
					formLabel(c, tk, locales.TodosFieldLink())
					linkIn := field.Input(c.Key(todosKey("qa-link")), &m.todos.quickAddLink, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.TodosFieldLinkPlaceholder(),
					}).Label(locales.TodosFieldLink())
					if linkIn.Submitted() && canCreate {
						m.createTodoFromComposer(c.Modifiers()&ui.Super != 0)
					}
				})

				ui.Column(c).Gap(3).Children(func() {
					field.TextArea(c.Key(todosKey("qa-notes")), &m.todos.quickAddNotes, field.TextAreaProps{
						MinRows:     2,
						MaxRows:     4,
						Placeholder: locales.TodosComposerNotesPlaceholder(),
					}).Label(locales.TodosComposerNotesPlaceholder())
				})

				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					if m.todos.quickAddProject == "" && projDir != "" {
						m.todos.quickAddProject = projDir
					}
					ui.Box(c).Width(240).Children(func() {
						field.Input(c.Key(todosKey("qa-proj-input")), &m.todos.quickAddProject, field.InputProps{
							Size:        theme.Small,
							Placeholder: locales.TodosProjectNone(),
						}).Label(locales.TodosFieldProject())
					})
					if m.pickFolder != nil {
						if action.Button(c.Key(todosKey("qa-proj-pick")), locales.NewSessionChoose(), action.ButtonProps{
							Size: theme.Small,
						}).Disabled(m.todos.composerPickingDir).Clicked() {
							m.chooseComposerProjectFolder()
						}
					}
					for _, pr := range []todos.Priority{todos.PriorityHigh, todos.PriorityMedium, todos.PriorityLow} {
						pVal := pr
						v := action.Default
						if m.todos.quickAddPrio == pVal {
							v = action.Primary
						}
						if action.Button(c.Key(todosKey("qa-prio:"+string(pVal))), todoPriorityLabel(pVal), action.ButtonProps{
							Size:    theme.Small,
							Variant: v,
						}).Clicked() {
							m.todos.quickAddPrio = pVal
						}
					}
					choice.Checkbox(c.Key(todosKey("qa-wt")), &m.todos.quickAddWorktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{})
				})
			})
		}
	})
}

func (m *Model) createTodoFromComposer(runAI bool) {
	parsed := todos.ParseInputWithLink(m.todos.quickAddTitle, m.todos.quickAddLink)
	title := strings.TrimSpace(firstNonEmptyStr(parsed.RemainingText, parsed.FallbackTitle))
	if title == "" {
		return
	}
	cwd := strings.TrimSpace(m.effectiveComposerProjectDir())
	if runAI && cwd == "" {
		m.toast(feedback.ToastProps{Title: locales.TodosNeedProjectToast(), Type: feedback.ToastWarning})
		m.todos.composerExpanded = true
		return
	}
	prov := m.effectiveComposerProvider()
	prio := m.todos.quickAddPrio
	if prio == "" {
		prio = todos.PriorityMedium
	}
	cat := m.todos.catFilter
	if cat == "" {
		if parsed.HasLink {
			cat = parsed.SuggestedCategory
		} else if cwd != "" && cwd != strings.TrimSpace(m.home) {
			cat = todos.CategoryDev
		} else {
			cat = todos.CategoryGeneral
		}
	}
	notes := strings.TrimSpace(m.todos.quickAddNotes)
	src := todos.Source{Platform: todos.PlatformManual}
	if parsed.HasLink {
		src = todos.Source{
			Platform:    parsed.Platform,
			ChannelName: parsed.RefLabel,
			Permalink:   parsed.URL,
		}
	}

	pinToday := m.todos.tab == todosTabToday
	if m.intakeEngine != nil {
		// Keep user notes separate from external raw snippet when an external link
		// is present so PrepCase still hydrates the linked Jira/Confluence/GitHub item.
		rawSnippet := notes
		if parsed.HasLink {
			rawSnippet = ""
		}
		sig := intake.Signal{
			Title:       m.todos.quickAddTitle,
			Notes:       notes,
			Platform:    src.Platform,
			ChannelName: src.ChannelName,
			Permalink:   src.Permalink,
			RawSnippet:  rawSnippet,
			ProjectDir:  cwd,
			Provider:    prov,
			Worktree:    m.todos.quickAddWorktree,
			PinnedToday: pinToday,
			Priority:    prio,
			Category:    cat,
		}
		m.todos.quickAddTitle = ""
		m.todos.quickAddLink = ""
		m.todos.quickAddNotes = ""
		m.ingestSignalViaIntake(sig, func(res intake.IngestResult) {
			if runAI {
				m.dispatchTodoDefaultAI(res.Case.ID)
			}
		})
		return
	}

	saved, err := m.todoStore().Save(todos.Item{
		Title:       title,
		Notes:       notes,
		Status:      todos.StatusTodo,
		Category:    cat,
		Priority:    prio,
		PinnedToday: pinToday,
		ProjectDir:  cwd,
		Provider:    prov,
		Worktree:    m.todos.quickAddWorktree,
		Source:      src,
	})
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}

	userHint := strings.TrimSpace(firstNonEmptyStr(parsed.RemainingText, notes))
	m.todos.quickAddTitle = ""
	m.todos.quickAddLink = ""
	m.todos.quickAddNotes = ""
	if m.todos.tab == todosTabInbox {
		m.todos.tab = todosTabActive
	}
	m.selectTodoItem(saved)

	if parsed.HasLink {
		m.resolveTodoLinkAsync(saved.ID, parsed.URL, userHint, false)
	}
	if runAI {
		m.dispatchTodoDefaultAI(saved.ID)
	}
}

func (m *Model) dispatchTodoDefaultAI(todoID string) {
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	if it.WorkflowID != "" && m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Start != nil {
		m.dispatchTodoToWorkflow(todoID)
		return
	}
	if it.SquadID != "" && len(m.profiles().Squads()) > 0 {
		m.dispatchTodoToSquad(todoID)
		return
	}
	m.dispatchTodoToAgent(todoID)
}

func (m *Model) resolveTodoLinkAsync(todoID, rawURL, userHint string, explicit bool) {
	parsed := todos.ParseInputWithLink(userHint, rawURL)
	if !parsed.HasLink || m.todos.linkResolveFn == nil {
		return
	}
	if m.todos.resolvingLink == nil {
		m.todos.resolvingLink = map[string]bool{}
	}
	if m.todos.resolvingLink[todoID] {
		return
	}
	m.todos.resolvingLink[todoID] = true
	fn := m.todos.linkResolveFn

	apply := func(resolved todos.Item, err error) {
		delete(m.todos.resolvingLink, todoID)
		if err != nil {
			if explicit {
				m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			}
			return
		}
		cur, ok := m.todoStore().ByID(todoID)
		if !ok {
			return
		}
		if strings.TrimSpace(resolved.Title) != "" && (explicit || todos.IsPlaceholderLinkTitle(cur.Title, parsed)) {
			cur.Title = strings.TrimSpace(resolved.Title)
		}
		if resNotes := strings.TrimSpace(resolved.Notes); resNotes != "" {
			if strings.TrimSpace(cur.Notes) == "" {
				cur.Notes = resNotes
			} else if !strings.Contains(cur.Notes, resNotes) {
				cur.Notes = strings.TrimSpace(cur.Notes) + "\n\n" + resNotes
			}
		}
		if len(cur.Checklist) == 0 && len(resolved.Checklist) > 0 {
			cur.Checklist = resolved.Checklist
		}
		if (cur.Category == "" || cur.Category == todos.CategoryGeneral) && resolved.Category != "" {
			cur.Category = resolved.Category
		}
		if resolved.Priority != "" && cur.Priority == todos.PriorityMedium {
			cur.Priority = resolved.Priority
		}
		cur.Source.Permalink = firstNonEmptyStr(resolved.Source.Permalink, cur.Source.Permalink, parsed.URL)
		if resolved.Source.Platform != "" && resolved.Source.Platform != todos.PlatformManual {
			cur.Source.Platform = resolved.Source.Platform
		} else if cur.Source.Platform == "" || cur.Source.Platform == todos.PlatformManual {
			cur.Source.Platform = parsed.Platform
		}
		cur.Source.Connector = firstNonEmptyStr(resolved.Source.Connector, cur.Source.Connector)
		cur.Source.ChannelName = firstNonEmptyStr(resolved.Source.ChannelName, cur.Source.ChannelName, parsed.RefLabel)
		cur.Source.SenderName = firstNonEmptyStr(resolved.Source.SenderName, cur.Source.SenderName)
		cur.Source.RawSnippet = firstNonEmptyStr(resolved.Source.RawSnippet, cur.Source.RawSnippet)

		saved, serr := m.todoStore().Save(cur)
		if serr != nil {
			return
		}
		// If linked session still bears the placeholder URL/key title, update its title too.
		if saved.LinkedSessionID != "" && saved.Title != "" {
			if snap, hasSess := m.taskSessionSnapshot(saved.LinkedSessionID); hasSess && todos.IsPlaceholderLinkTitle(snap.Title, parsed) {
				_ = m.core.Rename(saved.LinkedSessionID, saved.Title)
			}
		}
		if m.todos.selectedID == todoID {
			m.selectTodoItem(saved)
		}
		if explicit {
			m.toast(feedback.ToastProps{
				Title: locales.TodosLinkResolvedToast(truncateSingleLine(saved.Title, 44)),
				Type:  feedback.ToastSuccess,
			})
		}
	}

	if m.post == nil {
		res, err := fn(context.Background(), parsed.URL, userHint)
		apply(res, err)
		return
	}
	post := m.post
	m.background(func() {
		res, err := fn(context.Background(), parsed.URL, userHint)
		m.toMain(post, func() { apply(res, err) })
	})
}

func (m *Model) todoSourceAndLinkCard(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	d := &m.todos.editDraft
	link := strings.TrimSpace(d.Source.Permalink)
	resolving := m.todos.resolvingLink[live.ID]
	resLbl := locales.TodosResolveLinkBtn()
	if resolving {
		resLbl = locales.TodosResolvingLink()
	}

	ui.Column(c).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			icon := lucide.Link()
			title := locales.TodosFieldLink()
			if live.Source.Platform != "" && live.Source.Platform != todos.PlatformManual && live.Source.Platform != todos.PlatformLink {
				icon = lucide.MessageSquareQuote()
				title = locales.TodosSourceCardTitle()
			}
			ui.Icon(c, icon).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, title).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()

			if link != "" && m.todos.linkResolveFn != nil {
				if action.Button(c.Key(todosKey("resolve-link:"+live.ID)), resLbl, action.ButtonProps{
					Size: theme.Small,
				}).Disabled(resolving).Shrink(0).Clicked() {
					m.persistTodoDraftField(live.ID)
					m.resolveTodoLinkAsync(live.ID, link, "", true)
				}
			}
			if link != "" && m.openExternal != nil {
				openLbl := locales.TodosOpenLink()
				if live.Source.Platform == todos.PlatformSlack {
					openLbl = locales.TodosOpenInSlack()
				}
				if action.Button(c.Key(todosKey("open-link:"+live.ID)), openLbl, action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					_ = m.openExternal(link)
				}
			}
		})

		if live.Source.Platform != "" && live.Source.Platform != todos.PlatformManual {
			ui.Text(c, todoSourceBadgeText(live.Source)).FontSize(11).TextColor(tk.TextDescription)
		}

		linkIn := field.Input(c.Key(todosKey("dt-link:"+live.ID)), &d.Source.Permalink, field.InputProps{
			Size:        theme.Small,
			Placeholder: locales.TodosFieldLinkPlaceholder(),
		}).Label(locales.TodosFieldLink())
		if linkIn.Submitted() {
			m.persistTodoDraftField(live.ID)
			if newLink := strings.TrimSpace(d.Source.Permalink); newLink != "" {
				m.resolveTodoLinkAsync(live.ID, newLink, "", false)
			}
		}

		if live.Source.RawSnippet != "" {
			ui.Text(c, live.Source.RawSnippet).FontSize(12).TextColor(tk.TextSecondary).Selectable()
		}
	})
}

func todoPlatformDisplayName(p todos.Platform) string {
	switch p {
	case todos.PlatformSlack:
		return locales.TodosSourceSlack()
	case todos.PlatformPaste:
		return locales.TodosSourcePaste()
	case todos.PlatformChat:
		return locales.TodosSourceChat()
	case todos.PlatformJira:
		return locales.TodosSourceJira()
	case todos.PlatformConfluence:
		return locales.TodosSourceConfluence()
	case todos.PlatformGitHub:
		return locales.TodosSourceGitHub()
	case todos.PlatformLinear:
		return locales.TodosSourceLinear()
	case todos.PlatformNotion:
		return locales.TodosSourceNotion()
	case todos.PlatformLink:
		return locales.TodosSourceLink()
	case todos.PlatformManual, "":
		return locales.TodosSourceManual()
	default:
		return string(p)
	}
}

// OpenTodoByID opens the Workbench Todos page and focuses a specific todo item
// (used by desktop due-date reminder notification clicks and deep jumps).
func (m *Model) OpenTodoByID(todoID string) {
	m.OpenTodos()
	it, ok := m.todoStore().ByID(strings.TrimSpace(todoID))
	if !ok {
		return
	}
	now := m.nowTime()
	switch {
	case it.IsIgnored():
		m.todos.tab = todosTabIgnored
	case it.IsInbox():
		m.todos.tab = todosTabInbox
	case it.IsDone():
		m.todos.tab = todosTabDone
	case it.IsToday(now):
		m.todos.tab = todosTabToday
	default:
		m.todos.tab = todosTabActive
	}
	if m.todos.catFilter != "" && m.todos.catFilter != it.Category {
		m.todos.catFilter = ""
	}
	if m.todos.channelFilter != "" {
		if k, _, _ := todoSourceBucket(it.Source); k != m.todos.channelFilter {
			m.todos.channelFilter = ""
		}
	}
	m.todos.searchQuery = ""
	m.selectTodoItem(it)
}

// createTodoFromChatItem converts any user prompt or assistant reply in a chat
// session into an active Todo item linked back to the originating conversation.
func (m *Model) createTodoFromChatItem(s agent.Snapshot, it agent.Item) {
	var cleaned string
	sender := providerName(s.Provider)
	if it.Kind == agent.ItemUser {
		cleaned = strings.TrimSpace(cleanUserBubbleText(it.Text))
		sender = "me"
	} else {
		cleaned = strings.TrimSpace(cleanReplyPlainText(it.Text))
	}
	if cleaned == "" {
		return
	}
	title := deriveTodoTitleFromMessage(cleaned)
	if title == "" {
		return
	}
	notes := ""
	if cleaned != title {
		notes = cleaned
	}
	cwd := projectOf(s)
	cat := todos.CategoryGeneral
	if cwd != "" {
		cat = todos.CategoryDev
	}
	prov := s.Provider
	if prov == "" {
		prov = m.defaultTodoProvider()
	}
	saved, err := m.todoStore().Save(todos.Item{
		Title:           title,
		Notes:           notes,
		Status:          todos.StatusTodo,
		Category:        cat,
		Priority:        todos.PriorityMedium,
		ProjectDir:      cwd,
		Provider:        prov,
		Worktree:        false,
		LinkedSessionID: s.ID,
		Source: todos.Source{
			Platform:    todos.PlatformChat,
			ChannelName: sessionTitle(s),
			SenderName:  sender,
			RawSnippet:  truncateSingleLine(cleaned, 240),
		},
	})
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.TodosAddedFromChatToast(truncateSingleLine(saved.Title, 44)),
		Type:  feedback.ToastSuccess,
	})
}

func deriveTodoTitleFromMessage(text string) string {
	for _, rawLine := range strings.Split(text, "\n") {
		ln := strings.TrimSpace(rawLine)
		if ln == "" || strings.HasPrefix(ln, "```") || strings.HasPrefix(ln, "~~~") {
			continue
		}
		for {
			prev := ln
			ln = strings.TrimSpace(ln)
			ln = strings.TrimLeft(ln, "#>-*• ")
			for _, pfx := range []string{"[ ] ", "[x] ", "[X] "} {
				if strings.HasPrefix(ln, pfx) {
					ln = strings.TrimSpace(ln[len(pfx):])
				}
			}
			ln = strings.Trim(ln, "*_` ")
			if ln == prev {
				break
			}
		}
		if ln == "" {
			continue
		}
		return truncateSingleLine(ln, 72)
	}
	return truncateSingleLine(text, 72)
}

func todosSortLabel(mode todoSortMode) string {
	switch mode {
	case todoSortPriority:
		return locales.TodosSortPriority()
	case todoSortDue:
		return locales.TodosSortDue()
	case todoSortUpdated:
		return locales.TodosSortUpdated()
	default:
		return locales.TodosSortDefault()
	}
}

func todosGroupLabel(mode todoGroupMode) string {
	switch mode {
	case todoGroupPriority:
		return locales.TodosGroupPriority()
	case todoGroupProject:
		return locales.TodosGroupProject()
	case todoGroupCategory:
		return locales.TodosGroupCategory()
	case todoGroupChannel:
		return locales.TodosGroupChannel()
	default:
		return locales.TodosGroupNone()
	}
}

type todoChannelBucketInfo struct {
	key     string
	label   string
	isSlack bool
	count   int
}

func todoSourceBucket(src todos.Source) (key string, label string, isSlack bool) {
	if k, lbl, ok := todos.SlackChannelDisplay(src); ok {
		return k, lbl, true
	}
	plat := src.Platform
	if plat == "" {
		plat = todos.PlatformManual
	}
	return "plat:" + string(plat), todoPlatformDisplayName(plat), false
}

func collectTodoChannelBuckets(items []todos.Item) []todoChannelBucketInfo {
	if len(items) == 0 {
		return nil
	}
	byKey := make(map[string]*todoChannelBucketInfo)
	var list []*todoChannelBucketInfo
	for _, it := range items {
		k, lbl, isSlack := todoSourceBucket(it.Source)
		b, ok := byKey[k]
		if !ok {
			b = &todoChannelBucketInfo{key: k, label: lbl, isSlack: isSlack}
			byKey[k] = b
			list = append(list, b)
		}
		b.count++
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].isSlack != list[j].isSlack {
			return list[i].isSlack
		}
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return strings.ToLower(list[i].label) < strings.ToLower(list[j].label)
	})
	out := make([]todoChannelBucketInfo, len(list))
	for i, b := range list {
		out[i] = *b
	}
	return out
}

func shouldShowTodoChannelFilterBar(buckets []todoChannelBucketInfo) bool {
	if len(buckets) >= 2 {
		return true
	}
	return len(buckets) == 1 && buckets[0].isSlack
}

func (m *Model) todosChannelFilterRow(c *ui.Context, tk *theme.Tokens, buckets []todoChannelBucketInfo) {
	ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		allActive := m.todos.channelFilter == ""
		allPill := ui.ButtonBase(c.Key(todosKey("ch-flt:__all__"))).Label(locales.TodosChannelAll()).
			Row().Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(11).Cursor(ui.CursorPointer).Shrink(0)
		if allActive {
			allPill.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
		} else if allPill.Hovered() {
			allPill.Background(tk.FillTertiary)
		} else {
			allPill.Background(tk.FillQuaternary)
		}
		allPill.Children(func() {
			col := tk.TextSecondary
			if allActive {
				col = tk.PrimaryText
			}
			ui.Text(c, locales.TodosChannelAll()).FontSize(11).TextColor(col).SingleLine()
		})
		if allPill.Clicked() {
			m.todos.channelFilter = ""
			m.ensureTodoSelection()
		}

		for _, b := range buckets {
			bucket := b
			active := m.todos.channelFilter == bucket.key
			chipText := bucket.label + " (" + strconv.Itoa(bucket.count) + ")"
			pill := ui.ButtonBase(c.Key(todosKey("ch-flt:"+bucket.key))).Label(chipText).
				Row().Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).Radius(11).Cursor(ui.CursorPointer).Shrink(0)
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
				icon := lucide.Layers()
				if strings.HasPrefix(bucket.label, "#") {
					icon = lucide.Hash()
				} else if strings.HasPrefix(bucket.label, "@") {
					icon = lucide.AtSign()
				} else if bucket.isSlack {
					icon = lucide.MessageSquare()
				}
				ui.Icon(c, icon).FontSize(10).TextColor(col).Shrink(0)
				ui.Text(c, chipText).FontSize(11).TextColor(col).SingleLine()
			})
			if pill.Clicked() {
				if active {
					m.todos.channelFilter = ""
				} else {
					m.todos.channelFilter = bucket.key
				}
				m.ensureTodoSelection()
			}
		}
	})
}

func (m *Model) mergeTodoIDs(ids []string, runAI bool) {
	if len(ids) < 2 {
		return
	}
	if m.todos.editID != "" && slices.Contains(ids, m.todos.editID) && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(m.todos.editID)
	}
	var (
		merged todos.Item
		err    error
	)
	if m.intakeEngine != nil {
		merged, err = m.intakeEngine.MergeCases(ids)
	} else {
		merged, err = m.todoStore().MergeItems(ids)
	}
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	if runAI && merged.IsInbox() {
		if approved, aerr := m.todoStore().Approve(merged.ID, true); aerr == nil {
			merged = approved
		}
	}
	if m.todos.batchSelected != nil {
		clear(m.todos.batchSelected)
	}
	if runAI && m.todos.tab == todosTabInbox && !merged.IsInbox() {
		m.todos.tab = todosTabToday
	}
	m.selectTodoItem(merged)
	m.ensureTodoSelection()
	m.toast(feedback.ToastProps{
		Title: locales.TodosMergedToast(strconv.Itoa(len(ids)), truncateSingleLine(merged.Title, 36)),
		Type:  feedback.ToastSuccess,
	})
	if runAI {
		m.dispatchTodoDefaultAI(merged.ID)
	} else if m.intakeEngine != nil {
		m.triggerCasePrepAsync(merged.ID)
	}
}

func (m *Model) todoSectionHeaderRow(c *ui.Context, tk *theme.Tokens, sec todoGroupSection) {
	countStr := strconv.Itoa(len(sec.items))
	secIDs := make([]string, len(sec.items))
	hasInbox := false
	allDone := true
	for i, it := range sec.items {
		secIDs[i] = it.ID
		if it.IsInbox() {
			hasInbox = true
		}
		if !it.IsDone() {
			allDone = false
		}
	}

	ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Padding(4, 6).Radius(tk.BorderRadiusSM).
		Background(tk.FillQuaternary).Children(func() {
		icon := lucide.FolderKanban()
		if strings.HasPrefix(sec.title, "#") {
			icon = lucide.Hash()
		} else if strings.HasPrefix(sec.title, "@") {
			icon = lucide.AtSign()
		}
		ui.Icon(c, icon).FontSize(12).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, sec.title).FontSize(12).FontWeight(600).TextColor(tk.Text)
		ui.Text(c, "("+countStr+")").FontSize(11).TextColor(tk.TextTertiary)

		ui.Spacer(c)

		if len(sec.items) >= 2 {
			if hasInbox {
				if action.Button(c.Key(todosKey("grp-acc:"+sec.key)), locales.TodosApproveGroupBtn(countStr), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TodosApproveGroupBtn(countStr) + ": " + sec.title).Shrink(0).Clicked() {
					if n, err := m.todoStore().BatchApprove(secIDs, false); err == nil && n > 0 {
						m.todos.editID = ""
						m.ensureTodoSelection()
						m.toast(feedback.ToastProps{Title: locales.TodosApprovedAllToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
					}
				}
			}
			if action.Button(c.Key(todosKey("grp-merge:"+sec.key)), locales.TodosMergeBtn(countStr), action.ButtonProps{
				Size: theme.Small,
			}).Label(locales.TodosMergeBtn(countStr) + ": " + sec.title).Shrink(0).Clicked() {
				m.mergeTodoIDs(secIDs, false)
			}
			if !allDone {
				if action.Button(c.Key(todosKey("grp-mergerun:"+sec.key)), locales.TodosMergeAndRunBtn(), action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Label(locales.TodosMergeAndRunBtn() + ": " + sec.title).Shrink(0).Clicked() {
					m.mergeTodoIDs(secIDs, true)
				}
			}
		}
	})
}

func (m *Model) todoSameChannelSiblingsCard(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	if live.IsDone() {
		return
	}
	chKey, chLabel, isSlack := todos.SlackChannelDisplay(live.Source)
	if !isSlack {
		return
	}
	var siblings []todos.Item
	for _, it := range m.todoStore().List() {
		if it.ID == live.ID || it.IsDone() {
			continue
		}
		if k, _, ok := todos.SlackChannelDisplay(it.Source); ok && k == chKey {
			siblings = append(siblings, it)
		}
	}
	if len(siblings) == 0 {
		return
	}

	allMergeIDs := make([]string, 0, len(siblings)+1)
	allMergeIDs = append(allMergeIDs, live.ID)
	for _, sib := range siblings {
		allMergeIDs = append(allMergeIDs, sib.ID)
	}

	ui.Column(c).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			icon := lucide.Hash()
			if strings.HasPrefix(chLabel, "@") {
				icon = lucide.AtSign()
			}
			ui.Icon(c, icon).FontSize(12).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.TodosSameChannelCardTitle(chLabel, strconv.Itoa(len(siblings)))).
				Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()

			if action.Button(c.Key(todosKey("sib-merge-all:"+live.ID)), locales.TodosMergeAllChannel(strconv.Itoa(len(allMergeIDs))), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.mergeTodoIDs(allMergeIDs, false)
			}
		})

		limit := min(len(siblings), 6)
		for _, sib := range siblings[:limit] {
			sibItem := sib
			ui.Row(c.Key(todosKey("sib-row:"+sibItem.ID))).Gap(6).AlignItems(ui.Center).
				Padding(4, 6).Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).Children(func() {
				if sibItem.IsInbox() {
					display.Tag(c, locales.TodosStatusInbox(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				} else if sibItem.Status == todos.StatusDoing {
					display.Tag(c, locales.TodosStatusDoing(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				}
				tBtn := ui.ButtonBase(c.Key(todosKey("sib-jump:"+sibItem.ID))).Label("Sibling: " + sibItem.Title).
					Row().Grow(1).MinWidth(0).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				tBtn.Children(func() {
					ui.Text(c, sibItem.Title).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.Text).SingleLine()
				})
				if tBtn.Clicked() {
					m.OpenTodoByID(sibItem.ID)
				}

				if action.Button(c.Key(todosKey("sib-merge:"+sibItem.ID)), locales.TodosMergeIntoCurrent(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TodosMergeIntoCurrent() + ": " + sibItem.Title).Shrink(0).Clicked() {
					m.mergeTodoIDs([]string{live.ID, sibItem.ID}, false)
				}
			})
		}
	})
}

func todoPriorityRank(p todos.Priority) int {
	switch p {
	case todos.PriorityHigh:
		return 0
	case todos.PriorityMedium:
		return 1
	default:
		return 2
	}
}

func sortTodos(items []todos.Item, mode todoSortMode, now time.Time) {
	if len(items) <= 1 {
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch mode {
		case todoSortPriority:
			ra, rb := todoPriorityRank(a.Priority), todoPriorityRank(b.Priority)
			if ra != rb {
				return ra < rb
			}
			return compareTodoDueAsc(a, b)
		case todoSortDue:
			if aHas, bHas := a.DueAt != nil && !a.DueAt.IsZero(), b.DueAt != nil && !b.DueAt.IsZero(); aHas != bHas {
				return aHas
			} else if aHas && bHas && !a.DueAt.Equal(*b.DueAt) {
				return a.DueAt.Before(*b.DueAt)
			}
			return todoPriorityRank(a.Priority) < todoPriorityRank(b.Priority)
		case todoSortUpdated:
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				return a.UpdatedAt.After(b.UpdatedAt)
			}
			return false
		default:
			// Smart default: items with unread newly-synced signals first, then
			// Doing/Today items on Active views, then Priority, then Due date.
			aUnread := !a.IsDone() && a.UnreadSignals > 0
			bUnread := !b.IsDone() && b.UnreadSignals > 0
			if aUnread != bUnread {
				return aUnread
			}
			aFocus := !a.IsDone() && (a.Status == todos.StatusDoing || a.IsToday(now))
			bFocus := !b.IsDone() && (b.Status == todos.StatusDoing || b.IsToday(now))
			if aFocus != bFocus {
				return aFocus
			}
			ra, rb := todoPriorityRank(a.Priority), todoPriorityRank(b.Priority)
			if ra != rb {
				return ra < rb
			}
			return compareTodoDueAsc(a, b)
		}
	})
}

func compareTodoDueAsc(a, b todos.Item) bool {
	aHas := a.DueAt != nil && !a.DueAt.IsZero()
	bHas := b.DueAt != nil && !b.DueAt.IsZero()
	if aHas != bHas {
		return aHas
	}
	if aHas && bHas && !a.DueAt.Equal(*b.DueAt) {
		return a.DueAt.Before(*b.DueAt)
	}
	return false
}

func (m *Model) groupVisibleTodos(items []todos.Item) []todoGroupSection {
	if m.todos.groupMode == todoGroupNone || len(items) == 0 {
		return nil
	}
	var order []string
	byKey := map[string]*todoGroupSection{}
	add := func(key, title string, it todos.Item) {
		sec, ok := byKey[key]
		if !ok {
			sec = &todoGroupSection{key: key, title: title}
			byKey[key] = sec
			order = append(order, key)
		}
		sec.items = append(sec.items, it)
	}

	switch m.todos.groupMode {
	case todoGroupPriority:
		for _, p := range []todos.Priority{todos.PriorityHigh, todos.PriorityMedium, todos.PriorityLow} {
			for _, it := range items {
				if it.Priority == p {
					add("prio:"+string(p), todoPriorityLabel(p), it)
				}
			}
		}
	case todoGroupCategory:
		for _, cat := range []todos.Category{
			todos.CategoryDev, todos.CategoryReview, todos.CategoryComm,
			todos.CategoryMeeting, todos.CategoryOps, todos.CategoryGeneral,
		} {
			for _, it := range items {
				if it.Category == cat {
					add("cat:"+string(cat), todoCategoryLabel(cat), it)
				}
			}
		}
	case todoGroupProject:
		for _, it := range items {
			dir := strings.TrimSpace(it.ProjectDir)
			if dir == "" {
				add("proj:_none", locales.TodosGroupNoProject(), it)
			} else {
				add("proj:"+dir, m.projectDisplayName(dir), it)
			}
		}
	case todoGroupChannel:
		// Order groups so Slack channels/DMs with the most items come first,
		// followed by other external platforms and manual items.
		buckets := collectTodoChannelBuckets(items)
		for _, b := range buckets {
			for _, it := range items {
				if k, _, _ := todoSourceBucket(it.Source); k == b.key {
					add("ch:"+b.key, b.label, it)
				}
			}
		}
	}

	out := make([]todoGroupSection, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

func (m *Model) selectedBatchTodoIDs(visible []todos.Item) []string {
	if len(m.todos.batchSelected) == 0 {
		return nil
	}
	var ids []string
	for _, it := range visible {
		if m.todos.batchSelected[it.ID] {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func (m *Model) toggleBatchTodoID(id string) {
	if m.todos.batchSelected == nil {
		m.todos.batchSelected = map[string]bool{}
	}
	if m.todos.batchSelected[id] {
		delete(m.todos.batchSelected, id)
	} else {
		m.todos.batchSelected[id] = true
	}
}

func (m *Model) todoBatchCheckButton(c *ui.Context, tk *theme.Tokens, it todos.Item) {
	checked := m.todos.batchSelected[it.ID]
	icon := lucide.Square()
	col := tk.TextTertiary
	if checked {
		icon = lucide.SquareCheck()
		col = tk.Primary
	}
	btn := ui.ButtonBase(c).Label("Select: "+it.Title).
		Row().Size(22, 22).Center().Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
	if btn.Hovered() {
		btn.Background(tk.FillTertiary)
	}
	btn.Children(func() {
		ui.Icon(c, icon).FontSize(14).TextColor(col)
	})
	if btn.Clicked() {
		m.toggleBatchTodoID(it.ID)
	}
}

func (m *Model) todosBatchToolbar(c *ui.Context, tk *theme.Tokens, visible []todos.Item) {
	selectedIDs := m.selectedBatchTodoIDs(visible)
	selCount := len(selectedIDs)

	ui.Row(c).Shrink(0).Padding(8, 16).Gap(6).Wrap().AlignItems(ui.Center).Background(tk.PrimaryBg).Children(func() {
		ui.Text(c, locales.TodosBatchSelectedCount(strconv.Itoa(selCount))).
			FontSize(12).FontWeight(600).TextColor(tk.PrimaryText).Shrink(0)

		if action.Button(c.Key(todosKey("batch-all")), locales.TodosBatchSelectAll(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(len(visible) == 0).Clicked() {
			if m.todos.batchSelected == nil {
				m.todos.batchSelected = map[string]bool{}
			}
			for _, it := range visible {
				m.todos.batchSelected[it.ID] = true
			}
		}
		if selCount > 0 {
			if action.Button(c.Key(todosKey("batch-clear")), locales.TodosBatchClearSel(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				clear(m.todos.batchSelected)
			}
		}

		ui.Spacer(c)

		if selCount >= 2 {
			if action.Button(c.Key(todosKey("batch-merge")), locales.TodosMergeBtn(strconv.Itoa(selCount)), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.mergeTodoIDs(selectedIDs, false)
			}
			if action.Button(c.Key(todosKey("batch-merge-run")), locales.TodosMergeAndRunBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				m.mergeTodoIDs(selectedIDs, true)
			}
		}

		if action.Button(c.Key(todosKey("batch-run-ai")), locales.TodosBatchRunAI(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Disabled(selCount == 0).Clicked() {
			launched := 0
			for _, id := range selectedIDs {
				it, ok := m.todoStore().ByID(id)
				if !ok || it.IsDone() || it.IsIgnored() || it.LinkedSessionID != "" || it.LinkedWorkflowRunID != "" {
					continue
				}
				m.dispatchTodoDefaultAI(id)
				launched++
			}
			clear(m.todos.batchSelected)
			if launched > 0 {
				m.toast(feedback.ToastProps{Title: locales.TodosBatchLaunchedAIToast(strconv.Itoa(launched)), Type: feedback.ToastSuccess})
			}
		}

		if action.Button(c.Key(todosKey("batch-done")), locales.TodosBatchComplete(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(selCount == 0).Clicked() {
			if n, err := m.todoStore().BatchSetStatus(selectedIDs, todos.StatusDone); err == nil {
				clear(m.todos.batchSelected)
				m.todos.editID = ""
				m.ensureTodoSelection()
				if n > 0 {
					m.toast(feedback.ToastProps{Title: locales.TodosBatchUpdatedToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
				}
			}
		}
		if action.Button(c.Key(todosKey("batch-todo")), locales.TodosBatchReopen(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(selCount == 0).Clicked() {
			if n, err := m.todoStore().BatchSetStatus(selectedIDs, todos.StatusTodo); err == nil {
				clear(m.todos.batchSelected)
				m.todos.editID = ""
				m.ensureTodoSelection()
				if n > 0 {
					m.toast(feedback.ToastProps{Title: locales.TodosBatchUpdatedToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
				}
			}
		}
		if action.Button(c.Key(todosKey("batch-today")), locales.TodosBatchPinToday(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(selCount == 0).Clicked() {
			if n, err := m.todoStore().BatchSetPinnedToday(selectedIDs, true); err == nil {
				clear(m.todos.batchSelected)
				m.todos.editID = ""
				m.ensureTodoSelection()
				if n > 0 {
					m.toast(feedback.ToastProps{Title: locales.TodosBatchUpdatedToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
				}
			}
		}
		if action.Button(c.Key(todosKey("batch-high")), locales.TodosBatchHighPrio(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(selCount == 0).Clicked() {
			if n, err := m.todoStore().BatchSetPriority(selectedIDs, todos.PriorityHigh); err == nil {
				clear(m.todos.batchSelected)
				m.todos.editID = ""
				m.ensureTodoSelection()
				if n > 0 {
					m.toast(feedback.ToastProps{Title: locales.TodosBatchUpdatedToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
				}
			}
		}
		if action.Button(c.Key(todosKey("batch-del")), locales.TodosBatchDelete(), action.ButtonProps{
			Size: theme.Small,
		}).Disabled(selCount == 0).Clicked() {
			if n, err := m.batchDeleteTodoCases(selectedIDs); err == nil {
				clear(m.todos.batchSelected)
				m.todos.editID = ""
				m.ensureTodoSelection()
				if n > 0 {
					m.toast(feedback.ToastProps{Title: locales.TodosBatchDeletedToast(strconv.Itoa(n)), Type: feedback.ToastInfo})
				}
			}
		}
	})
	ui.Box(c).Height(1).Background(tk.BorderSecondary)
}

func computeQuickDueTime(preset string, now time.Time) time.Time {
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	localNow := now.In(loc)
	y, mo, d := localNow.Date()
	switch preset {
	case "tomorrow":
		base := time.Date(y, mo, d, 18, 0, 0, 0, loc).AddDate(0, 0, 1)
		return base
	case "friday":
		wd := localNow.Weekday()
		daysUntilFri := (int(time.Friday) - int(wd) + 7) % 7
		cand := time.Date(y, mo, d, 18, 0, 0, 0, loc).AddDate(0, 0, daysUntilFri)
		if !cand.After(localNow) {
			cand = cand.AddDate(0, 0, 7)
		}
		return cand
	default: // "today"
		today18 := time.Date(y, mo, d, 18, 0, 0, 0, loc)
		if today18.After(localNow.Add(15 * time.Minute)) {
			return today18
		}
		// Already near or past 18:00 today: schedule 2 hours out (capped at 23:59 today).
		later := localNow.Add(2 * time.Hour).Truncate(15 * time.Minute)
		eod := time.Date(y, mo, d, 23, 59, 0, 0, loc)
		if later.After(eod) {
			return eod
		}
		return later
	}
}

func (m *Model) todoQuickDuePresetsRow(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	now := m.nowTime()
	ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		presets := []struct {
			key   string
			label string
		}{
			{"today", locales.TodosDueTodayPreset()},
			{"tomorrow", locales.TodosDueTomorrowPreset()},
			{"friday", locales.TodosDueFridayPreset()},
		}
		for _, p := range presets {
			pkey := p.key
			if action.Button(c.Key(todosKey("due-pre:"+pkey)), p.label, action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				due := computeQuickDueTime(pkey, now)
				m.todos.editDueText = due.In(time.Local).Format("2006-01-02 15:04")
				m.persistTodoDraftField(live.ID)
			}
		}
		if (live.DueAt != nil && !live.DueAt.IsZero()) || strings.TrimSpace(m.todos.editDueText) != "" {
			if action.Button(c.Key(todosKey("due-clear")), locales.TodosDueClearPreset(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.todos.editDueText = ""
				m.persistTodoDraftField(live.ID)
			}
		}
	})
	_ = tk
}

func todoLatestSessionSummaryText(snap agent.Snapshot) string {
	for i := len(snap.Items) - 1; i >= 0; i-- {
		it := snap.Items[i]
		if it.Kind != agent.ItemAgent {
			continue
		}
		cleaned := strings.TrimSpace(cleanReplyPlainText(it.Text))
		if cleaned == "" {
			continue
		}
		lines := strings.Split(cleaned, "\n")
		var kept []string
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			kept = append(kept, t)
			if len(kept) >= 4 {
				break
			}
		}
		joined := strings.Join(kept, "\n")
		if r := []rune(joined); len(r) > 260 {
			return string(r[:260]) + "…"
		}
		return joined
	}
	if snap.Live != nil {
		if txt := strings.TrimSpace(snap.Live.Text); txt != "" {
			return truncateSingleLine(txt, 180)
		}
		if title := strings.TrimSpace(snap.Live.Title); title != "" {
			return title
		}
	}
	return ""
}

func (m *Model) todoExecutionSummaryForReply(it todos.Item) string {
	// Prefer structured TaskDossier deliverables & confirmed facts when available.
	if did := strings.TrimSpace(it.DossierID); did != "" {
		if d, ok, err := m.dossiers().Get(did); err == nil && ok {
			var parts []string
			for _, f := range d.Facts.ConfirmedFacts {
				if stmt := strings.TrimSpace(f.Statement); stmt != "" {
					parts = append(parts, "Confirmed: "+stmt)
				}
			}
			for _, a := range d.ActiveArtifacts() {
				if sum := strings.TrimSpace(a.Summary); sum != "" {
					parts = append(parts, fmt.Sprintf("[%s] %s", a.Kind, sum))
				}
			}
			if len(parts) > 0 {
				return truncateSingleLine(strings.Join(parts, " | "), 480)
			}
		}
	}
	if snap, ok := m.taskSessionSnapshot(it.LinkedSessionID); ok {
		if sum := todoLatestSessionSummaryText(snap); sum != "" {
			return sum
		}
	}
	if it.LinkedWorkflowRunID != "" {
		if run, ok := m.workflowRunByID(it.LinkedWorkflowRunID); ok {
			ordered := workflowRunOrderedNodes(run.Graph)
			for i := len(ordered) - 1; i >= 0; i-- {
				st := run.Nodes[ordered[i].ID]
				if st != nil && strings.TrimSpace(st.Output) != "" {
					return truncateSingleLine(st.Output, 320)
				}
			}
		}
	}
	return ""
}

func (m *Model) sendTodoSessionFollowUp(todoID, sessionID string) {
	msg := strings.TrimSpace(m.todos.followUpText)
	if msg == "" || sessionID == "" {
		return
	}
	if err := m.core.Send(sessionID, msg); err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.todos.followUpText = ""
	if m.todos.followUpByID != nil {
		delete(m.todos.followUpByID, todoID)
	}
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.TodosFollowUpSentToast(), Type: feedback.ToastSuccess})
}

func (m *Model) todoLinkedSessionDetailCard(c *ui.Context, tk *theme.Tokens, live todos.Item, snap agent.Snapshot) {
	ui.Column(c).Gap(6).Padding(8, 10).Radius(tk.BorderRadiusSM).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		// Top row: clickable session chip + title.
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			m.todoLinkedSessionChip(c.Key(todosKey("dt-sess-chip:"+live.ID)), tk, snap)
			ui.Text(c, sessionTitle(snap)).Grow(1).MinWidth(0).FontSize(11.5).FontWeight(500).TextColor(tk.Text).SingleLine()
		})

		// Git branch / ahead-behind / worktree / steps telemetry badges.
		branch := strings.TrimSpace(snap.Branch)
		var ahead, behind int
		if b, ah, bh := m.liveBranchInfo(snap); b != "" {
			branch, ahead, behind = b, ah, bh
		}
		doneSteps := 0
		for _, st := range snap.Steps {
			if st.Status == agent.StepDone {
				doneSteps++
			}
		}
		if branch != "" || snap.Worktree != "" || len(snap.Steps) > 0 {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if branch != "" {
					branchTxt := branch
					if ahead > 0 {
						branchTxt += " ↑" + strconv.Itoa(ahead)
					}
					if behind > 0 {
						branchTxt += " ↓" + strconv.Itoa(behind)
					}
					ui.Row(c).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
						Background(tk.BgContainer).Border(1, tk.BorderSecondary).Shrink(0).Children(func() {
						ui.Icon(c, lucide.GitBranch()).FontSize(10).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, branchTxt).FontSize(11).TextColor(tk.TextSecondary).SingleLine().MaxWidth(180)
					})
				}
				if snap.Worktree != "" {
					display.Tag(c, "Worktree", display.TagProps{Size: theme.Small})
				}
				if len(snap.Steps) > 0 {
					display.Tag(c, locales.StepsProgress(strconv.Itoa(doneSteps), strconv.Itoa(len(snap.Steps))), display.TagProps{
						Size: theme.Small,
					})
				}
			})
		}

		// Latest Agent Output summary excerpt.
		if summary := todoLatestSessionSummaryText(snap); summary != "" {
			ui.Column(c).Gap(2).Padding(6, 8).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, locales.TodosSessionSummaryLabel()).FontSize(10.5).FontWeight(600).TextColor(tk.TextTertiary)
				ui.Text(c, summary).FontSize(11.5).TextColor(tk.TextSecondary).Selectable()
			})
		}

		// Inline quick follow-up input right inside the Todo inspector.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				fuIn := field.Input(c.Key(todosKey("dt-fu:"+live.ID)), &m.todos.followUpText, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TodosFollowUpPlaceholder(),
				}).Label(locales.TodosFollowUpPlaceholder())
				if m.todos.followUpByID == nil {
					m.todos.followUpByID = map[string]string{}
				}
				m.todos.followUpByID[live.ID] = m.todos.followUpText
				if fuIn.Submitted() && strings.TrimSpace(m.todos.followUpText) != "" && !snap.Status.Busy() {
					m.sendTodoSessionFollowUp(live.ID, snap.ID)
				}
			})
			if action.Button(c.Key(todosKey("dt-fu-send:"+live.ID)), locales.TodosFollowUpSend(), action.ButtonProps{
				Size: theme.Small,
			}).Disabled(strings.TrimSpace(m.todos.followUpText) == "" || snap.Status.Busy()).Shrink(0).Clicked() {
				m.sendTodoSessionFollowUp(live.ID, snap.ID)
			}
		})
	})
}

func (m *Model) generateTodoReplyDraft(todoID string) {
	if m.todos.draftingReply == nil {
		m.todos.draftingReply = map[string]bool{}
	}
	if m.todos.draftingReply[todoID] {
		return
	}
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	summary := m.todoExecutionSummaryForReply(it)
	fn := m.todos.replyDraftFn
	apply := func(draft string, err error) {
		delete(m.todos.draftingReply, todoID)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if strings.TrimSpace(draft) == "" {
			draft = todos.BuildReplyDraftFallback(it, summary)
		}
		if m.todos.replyDraftByID == nil {
			m.todos.replyDraftByID = map[string]string{}
		}
		m.todos.replyDraftByID[todoID] = draft
		if m.todos.selectedID == todoID {
			m.todos.replyDraftText = draft
		}
	}

	if fn == nil {
		apply(todos.BuildReplyDraftFallback(it, summary), nil)
		return
	}
	m.todos.draftingReply[todoID] = true
	if m.post == nil {
		out, err := fn(context.Background(), it, summary)
		apply(out, err)
		return
	}
	post := m.post
	m.background(func() {
		out, err := fn(context.Background(), it, summary)
		m.toMain(post, func() { apply(out, err) })
	})
}

func (m *Model) todoReplyDraftCard(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	drafting := m.todos.draftingReply[live.ID]
	btnLbl := locales.TodosDraftReplyBtn()
	if drafting {
		btnLbl = locales.TodosDraftingReply()
	}

	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.MessageSquareText()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.TodosReplyCardTitle()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
			if action.Button(c.Key(todosKey("draft-reply:"+live.ID)), btnLbl, action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(drafting).Shrink(0).Clicked() {
				m.generateTodoReplyDraft(live.ID)
			}
		})

		field.TextArea(c.Key(todosKey("reply-ta:"+live.ID)), &m.todos.replyDraftText, field.TextAreaProps{
			MinRows:     2,
			MaxRows:     6,
			Placeholder: locales.TodosReplyPlaceholder(),
		}).Label(locales.TodosReplyCardTitle())
		if m.todos.replyDraftByID == nil {
			m.todos.replyDraftByID = map[string]string{}
		}
		m.todos.replyDraftByID[live.ID] = m.todos.replyDraftText

		if strings.TrimSpace(m.todos.replyDraftText) != "" {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if action.Button(c.Key(todosKey("copy-reply:"+live.ID)), locales.TodosCopyReplyBtn(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					c.WriteClipboard(strings.TrimSpace(m.todos.replyDraftText))
					m.toast(feedback.ToastProps{Title: locales.TodosCopiedReplyToast(), Type: feedback.ToastSuccess})
				}
				if live.Source.Permalink != "" && m.openExternal != nil {
					if action.Button(c.Key(todosKey("reply-open-slack:"+live.ID)), locales.TodosOpenInSlack(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						_ = m.openExternal(live.Source.Permalink)
					}
				}
			})
		}
	})
}

func (m *Model) todoLinkedWorkflowChip(c *ui.Context, tk *theme.Tokens, run wfengine.RunRecord) {
	done, total, _ := workflowRunProgress(run)
	hasApprovals := len(m.workflowRunApprovals(run)) > 0
	name := firstNonEmptyStr(run.Graph.Name, run.WorkflowName, "Workflow")
	stageLbl := locales.TodosWorkflowStages(strconv.Itoa(done), strconv.Itoa(total))
	lbl := name + " · " + stageLbl

	bg := tk.FillQuaternary
	hoverBg := tk.FillTertiary
	border := tk.BorderSecondary
	txtCol := tk.TextSecondary
	spinning := false
	switch {
	case hasApprovals || run.Status == wfengine.RunWaitingGate:
		border = tk.Warning
		txtCol = tk.WarningText
	case run.Status == wfengine.RunRunning || run.Status == wfengine.RunPending:
		bg = tk.PrimaryBg
		hoverBg = tk.PrimaryBg
		border = tk.PrimaryBorder
		txtCol = tk.PrimaryText
		spinning = true
	case run.Status == wfengine.RunFailed:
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
		if spinning {
			spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
		} else {
			ui.Icon(c, lucide.Workflow()).FontSize(11).TextColor(txtCol).Shrink(0)
		}
		ui.Text(c, lbl).FontSize(11).TextColor(txtCol).SingleLine()
	})
	overlay.Tooltip(c, chip, locales.TodosOpenWorkflowRun(), overlay.TooltipProps{})
	if chip.Clicked() {
		m.todos.open = false
		m.OpenWorkflowRun(run.ID)
	}
}

func (m *Model) todoLinkedWorkflowDetailCard(c *ui.Context, tk *theme.Tokens, live todos.Item, run wfengine.RunRecord) {
	done, total, _ := workflowRunProgress(run)
	hasApprovals := len(m.workflowRunApprovals(run)) > 0
	stLbl, stCol := wfRunStatusTag(run.Status, hasApprovals)

	ui.Column(c).Gap(6).Padding(8, 10).Radius(tk.BorderRadiusSM).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			m.todoLinkedWorkflowChip(c.Key(todosKey("dt-wf-chip:"+live.ID)), tk, run)
			display.Tag(c, stLbl, display.TagProps{Size: theme.Small, Color: stCol})
		})

		if total > 0 {
			wfProgressBar(c, tk, done, total, 5, wfRunBarColor(tk, run.Status, hasApprovals))
			ordered := workflowRunOrderedNodes(run.Graph)
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for idx, n := range ordered {
					nodeLbl := strconv.Itoa(idx+1) + ". " + n.Title
					var tagCol display.TagColor
					if st := run.Nodes[n.ID]; st != nil {
						_, tagCol = wfNodeStatusTag(st.Status)
					}
					display.Tag(c, nodeLbl, display.TagProps{Size: theme.Small, Color: tagCol})
				}
			})
		}

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if action.Button(c.Key(todosKey("open-wf:"+live.ID)), locales.TodosOpenWorkflowRun(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				m.todos.open = false
				m.OpenWorkflowRun(run.ID)
			}
			if !live.IsDone() {
				if action.Button(c.Key(todosKey("wf-mark-done:"+live.ID)), locales.TodosMarkDone(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.todos.editDraft.Status = todos.StatusDone
					m.persistTodoDraftField(live.ID)
				}
			}
			if action.Button(c.Key(todosKey("unlink-wf:"+live.ID)), locales.TodosUnlinkWorkflowRun(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				if updated, err := m.todoStore().UnlinkWorkflowRun(live.ID); err == nil {
					m.todos.editDraft.LinkedWorkflowRunID = updated.LinkedWorkflowRunID
				}
			}
		})
	})
}

func (m *Model) todoDispatchCard(c *ui.Context, tk *theme.Tokens, live todos.Item, providers []agent.Provider) {
	d := &m.todos.editDraft

	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Bot()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.TodosDispatchTitle()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
		})

		// Target project folder.
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.TodosFieldProject())
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					projIn := field.Input(c.Key(todosKey("dt-proj:"+live.ID)), &d.ProjectDir, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.TodosProjectNone(),
					}).Label(locales.TodosFieldProject())
					if projIn.Submitted() && strings.TrimSpace(d.Title) != "" {
						m.saveSelectedTodoDetail()
					}
				})
				if m.pickFolder != nil {
					if action.Button(c.Key(todosKey("dt-pick:"+live.ID)), locales.NewSessionChoose(), action.ButtonProps{
						Size: theme.Small,
					}).Disabled(m.todos.pickingFolder).Shrink(0).Clicked() {
						m.chooseTodoProjectFolder()
					}
				}
			})
		})

		// Execution mode tabs: Smart Plan (default) | Single Agent | Agent Squad | Presets.
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			modes := []struct {
				mode  int
				label string
				icon  *ui.SVG
			}{
				{todoExecSmartPlan, locales.TodosExecModeSmartPlan(), lucide.Sparkles()},
				{todoExecAgent, locales.TodosExecModeAgent(), lucide.Bot()},
				{todoExecSquad, locales.TodosExecModeSquad(), lucide.Users()},
				{todoExecWorkflow, locales.TodosExecModeWorkflow(), lucide.Workflow()},
			}
			for _, em := range modes {
				modeVal := em.mode
				v := action.Default
				if m.todos.execMode == modeVal {
					v = action.Primary
				}
				if action.Button(c.Key(todosKey("exec-mode:"+strconv.Itoa(modeVal))), em.label, action.ButtonProps{
					Size:    theme.Small,
					Variant: v,
				}).Clicked() {
					m.todos.execMode = modeVal
				}
			}
		})

		// Live linked Workflow / Smart Plan run progress card (shown across all modes when linked).
		wfRun, hasWFRun := m.workflowRunByID(live.LinkedWorkflowRunID)
		if hasWFRun {
			m.todoLinkedWorkflowDetailCard(c, tk, live, wfRun)
		}

		// Live linked Agent session summary + Git branch + quick follow-up card.
		snap, hasLiveSess := m.taskSessionSnapshot(live.LinkedSessionID)
		if hasLiveSess {
			m.todoLinkedSessionDetailCard(c, tk, live, snap)
		}

		// Mode-specific configuration & launch controls.
		switch m.todos.execMode {
		case todoExecSmartPlan:
			m.todoSmartPlanSection(c, tk, live, providers, hasLiveSess, hasWFRun)

		case todoExecWorkflow:
			graphs := m.allWorkflowGraphs(d.ProjectDir)
			if len(graphs) == 0 {
				ui.Text(c, locales.TodosWorkflowEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
			} else {
				if d.WorkflowID == "" {
					d.WorkflowID = graphs[0].ID
				}
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, g := range graphs {
						gID := g.ID
						v := action.Default
						if d.WorkflowID == gID {
							v = action.Primary
						}
						if action.Button(c.Key(todosKey("dt-wf-id:"+gID)), g.Name, action.ButtonProps{
							Size:    theme.Small,
							Variant: v,
						}).Clicked() {
							d.WorkflowID = gID
							m.persistTodoDraftField(live.ID)
						}
					}
				})
				choice.Checkbox(c.Key(todosKey("dt-wt-wf:"+live.ID)), &d.Worktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{}).
					OnClick(func() {
						m.persistTodoDraftField(live.ID)
					})
			}

		case todoExecSquad:
			squads := m.profiles().Squads()
			if len(squads) == 0 {
				ui.Text(c, locales.TodosSquadEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
			} else {
				if d.SquadID == "" {
					d.SquadID = squads[0].ID
				}
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, sq := range squads {
						sqID := sq.ID
						v := action.Default
						if d.SquadID == sqID {
							v = action.Primary
						}
						if action.Button(c.Key(todosKey("dt-sq-id:"+sqID)), sq.Name, action.ButtonProps{
							Size:    theme.Small,
							Variant: v,
						}).Clicked() {
							d.SquadID = sqID
							m.persistTodoDraftField(live.ID)
						}
					}
				})
			}

		default: // todoExecAgent
			if len(providers) > 0 {
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, p := range providers {
						prov := p
						v := action.Default
						if d.Provider == prov {
							v = action.Primary
						}
						if action.Button(c.Key(todosKey("dt-prov:"+string(prov))), providerName(prov), action.ButtonProps{
							Size:    theme.Small,
							Variant: v,
						}).Clicked() {
							d.Provider = prov
							m.persistTodoDraftField(live.ID)
						}
					}
				})
			}
			choice.Checkbox(c.Key(todosKey("dt-wt:"+live.ID)), &d.Worktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{}).
				OnClick(func() {
					m.persistTodoDraftField(live.ID)
				})
		}

		// Primary action row (Smart Plan renders its own inline actions above).
		if m.todos.execMode == todoExecSmartPlan {
			return
		}
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			switch m.todos.execMode {
			case todoExecWorkflow:
				if graphs := m.allWorkflowGraphs(d.ProjectDir); len(graphs) > 0 && !hasWFRun {
					launchingWF := m.todos.startingWorkflow[live.ID]
					if action.Button(c.Key(todosKey("start-wf:"+live.ID)), locales.TodosStartWithWorkflow(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(launchingWF || m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.Start == nil).Clicked() {
						m.dispatchTodoToWorkflow(live.ID)
					}
				}

			case todoExecSquad:
				squads := m.profiles().Squads()
				if len(squads) > 0 && !hasLiveSess {
					launchingSq := m.todos.startingSquad[live.ID]
					if action.Button(c.Key(todosKey("start-squad:"+live.ID)), locales.TodosStartWithSquad(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(launchingSq).Clicked() {
						m.dispatchTodoToSquad(live.ID)
					}
				}
				if action.Button(c.Key(todosKey("start-discuss:"+live.ID)), locales.TodosStartDiscussion(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.startTodoRoundtableDiscussion(live.ID)
				}
				if action.Button(c.Key(todosKey("manage-squads:"+live.ID)), locales.TodosOpenSquadsPage(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.todos.open = false
					m.OpenSquads()
					m.squads.tab = 1
				}

			default: // todoExecAgent
				if hasLiveSess {
					if action.Button(c.Key(todosKey("open-sess:"+live.ID)), locales.TodosOpenLinkedSession(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Clicked() {
						m.showSession()
						m.Select(live.LinkedSessionID)
					}
					if !live.IsDone() {
						if action.Button(c.Key(todosKey("mark-done:"+live.ID)), locales.TodosMarkDone(), action.ButtonProps{
							Size: theme.Small,
						}).Clicked() {
							d.Status = todos.StatusDone
							m.persistTodoDraftField(live.ID)
						}
					}
					if action.Button(c.Key(todosKey("unlink-sess:"+live.ID)), locales.TodosUnlinkSession(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						if updated, err := m.todoStore().UnlinkSession(live.ID); err == nil {
							m.todos.editDraft.LinkedSessionID = updated.LinkedSessionID
						}
					}
				} else {
					launching := m.todos.startingAgent[live.ID]
					if action.Button(c.Key(todosKey("start-agent:"+live.ID)), locales.TodosStartWithAgent(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(launching).Clicked() {
						m.dispatchTodoToAgent(live.ID)
					}
				}
			}

			_, hasBoardTask := m.taskStore().ByID(live.LinkedTaskID)
			if hasBoardTask {
				if action.Button(c.Key(todosKey("open-board:"+live.ID)), locales.TodosOpenTaskBoard(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.OpenTaskBoard()
				}
			} else {
				if action.Button(c.Key(todosKey("to-board:"+live.ID)), locales.TodosPromoteToBoard(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.promoteTodoToTaskBoard(live.ID)
				}
			}
		})
	})
}

func (m *Model) dispatchTodoToWorkflow(todoID string) {
	if m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.Start == nil {
		return
	}
	if m.todos.startingWorkflow == nil {
		m.todos.startingWorkflow = map[string]bool{}
	}
	if m.todos.startingWorkflow[todoID] {
		return
	}
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(todoID)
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
	graphs := m.allWorkflowGraphs(cwd)
	if len(graphs) == 0 {
		return
	}
	var chosen config.WorkflowGraph
	found := false
	for _, g := range graphs {
		if g.ID == it.WorkflowID {
			chosen = g.Clone()
			found = true
			break
		}
	}
	if !found {
		chosen = graphs[0].Clone()
	}

	startFn := m.settings.hooks.WorkflowsRun.Start
	prov := it.Provider
	if prov == "" {
		prov = m.defaultTodoProvider()
	}
	envVars, _ := m.projectAndAccountEnv(cwd, prov)
	req := wfengine.RunRequest{
		Graph:    chosen,
		Title:    it.Title,
		Task:     it.BuildAgentPrompt(),
		Cwd:      cwd,
		Worktree: it.Worktree || chosen.Worktree,
		Env:      envVars,
		Trigger:  "todos",
	}

	m.todos.startingWorkflow[todoID] = true
	runStart := func() (wfengine.RunRecord, bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rec, err := startFn(ctx, req)
		if err != nil && (req.Worktree || req.Graph.Worktree) && isNonGitWorktreeErr(err) {
			retryReq := req
			retryReq.Worktree = false
			g := req.Graph.Clone()
			g.Worktree = false
			for i := range g.Nodes {
				g.Nodes[i].Worktree = false
			}
			retryReq.Graph = g
			rec, err = startFn(ctx, retryReq)
			return rec, true, err
		}
		return rec, false, err
	}
	finish := func(rec wfengine.RunRecord, fellBackNoWT bool, err error) {
		delete(m.todos.startingWorkflow, todoID)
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
		updated, lerr := m.todoStore().LinkWorkflowRun(todoID, rec.ID)
		if lerr == nil && m.todos.selectedID == todoID {
			m.selectTodoItem(updated)
		}
		m.upsertWorkflowRun(rec)
		m.Refresh()
		m.toast(feedback.ToastProps{
			Title: locales.TodosWorkflowLaunchedToast(chosen.Name, it.Title),
			Type:  feedback.ToastSuccess,
		})
	}

	if m.post == nil || m.background == nil {
		rec, fellBack, err := runStart()
		finish(rec, fellBack, err)
		return
	}
	post := m.post
	m.background(func() {
		rec, fellBack, err := runStart()
		m.toMain(post, func() { finish(rec, fellBack, err) })
	})
}

func (m *Model) dispatchTodoToSquad(todoID string) {
	if m.todos.startingSquad == nil {
		m.todos.startingSquad = map[string]bool{}
	}
	if m.todos.startingSquad[todoID] {
		return
	}
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(todoID)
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
	squads := m.profiles().Squads()
	if len(squads) == 0 {
		return
	}
	team := squads[0]
	for _, sq := range squads {
		if sq.ID == it.SquadID {
			team = sq
			break
		}
	}
	lead, ok := m.profiles().ProfileByID(team.LeadProfileID)
	if !ok {
		m.toast(feedback.ToastProps{
			Title:       locales.ComposerSendFailed(),
			Description: fmt.Sprintf("squad lead profile %q is missing", team.LeadProfileID),
			Type:        feedback.ToastError,
		})
		return
	}
	var roster strings.Builder
	for _, mid := range team.MemberProfileIDs {
		if mem, ok := m.profiles().ProfileByID(mid); ok {
			fmt.Fprintf(&roster, "- **%s** (%s, %s): %s\n", mem.Name, providerName(mem.Provider), mem.Permission, mem.Description)
		}
	}
	fullPrompt := fmt.Sprintf(
		"You are the Lead of Squad \"%s\".\n\nSquad Directive:\n%s\n\nAvailable Squad Members (delegate via create_agent when helpful):\n%s\nLead Instructions:\n%s\n\nUser Task:\n%s",
		team.Name, team.Directive, roster.String(), lead.Instructions, it.BuildAgentPrompt(),
	)

	envList, setupScript := m.projectAndAccountEnv(cwd, lead.Provider)
	m.todos.startingSquad[todoID] = true
	run := func() (string, bool, error) {
		perm, err := strictPermissionWithin(lead.Provider, lead.Permission)
		if err != nil {
			return "", false, err
		}
		req := app.NewSessionRequest{
			Provider:    lead.Provider,
			Cwd:         cwd,
			Model:       lead.Model,
			Permission:  perm,
			Worktree:    team.Worktree || it.Worktree,
			Env:         envList,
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
		_ = m.core.Rename(id, fmt.Sprintf("Squad · %s · %s", team.Name, it.Title))
		if err := m.core.Send(id, fullPrompt); err != nil {
			slog.Warn("todo squad send failed", "todo", it.ID, "squad", team.Name, "error", err)
			return id, fellBackNoWT, err
		}
		return id, fellBackNoWT, nil
	}
	finish := func(sessionID string, fellBackNoWT bool, err error) {
		delete(m.todos.startingSquad, todoID)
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
		m.toast(feedback.ToastProps{
			Title: locales.TodosSquadLaunchedToast(it.Title, team.Name),
			Type:  feedback.ToastSuccess,
		})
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

func (m *Model) startTodoRoundtableDiscussion(todoID string) {
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(todoID)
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
		cwd = m.home
	}
	m.todos.open = false
	m.discussion = discussionState{}
	m.OpenDiscussion()
	m.discussion.cwd = cwd
	m.discussion.topic = it.BuildAgentPrompt()
}
