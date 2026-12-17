package view

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// contentCard is the middle card: the selected session's header, transcript
// and composer.
func (m *Model) contentCard(c *ui.Context, tk *theme.Tokens) {
	inset := float32(0)
	if !m.sidebarOpen {
		inset = 8
	}
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	if m.splitID != "" && !m.splitFocusRight {
		if sel, ok := m.Selected(); ok {
			if projPath, _ := m.sessionProjectInfo(sel); projPath != "" {
				edge = projectAccent(tk, projPath).border
			} else {
				edge = tk.PrimaryBorder
			}
		} else {
			edge = tk.PrimaryBorder
		}
	}
	card := ui.Column(c).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, inset).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip()
	m.takeDroppedFiles(card, tk)
	card.Children(func() {
		if m.previewArchived != nil {
			m.archivedPreviewContent(c, tk, *m.previewArchived)
			return
		}
		s, ok := m.Selected()
		if !ok {
			m.emptyContent(c, tk)
			return
		}
		if isDraftSession(s.ID) {
			m.draftHeader(c, tk, s)
			m.draftCanvas(c, tk, s)
			m.slashHints(c, tk, s)
			ui.Box(c.Key(composerKey(s.ID))).Padding(0, 16, 16, 16).Children(func() { m.composer(c, tk, s) })
			return
		}
		m.sessionHeader(c, tk, s)
		m.findBar(c, tk, s)
		m.transcriptView(c, tk, s)
		m.workingStatusBar(c, tk, s)
		m.approvalCards(c, tk, s)
		m.asyncQuestionCard(c, tk, s)
		m.childTasks(c, tk, s)
		m.backgroundTasks(c, tk, s)
		m.stepsCard(c, tk, s)
		m.queuedStrip(c, tk, s)
		m.reviewCommentsStrip(c, tk, s)
		m.replyAnnotationsStrip(c, tk, s)
		m.scheduledResumeStrip(c, tk, s)
		m.slashHints(c, tk, s)
		// Keyed, so the composer keeps the focus while the cards and
		// hints above it come and go.
		ui.Box(c.Key(composerKey(s.ID))).Padding(0, 16, 16, 16).Children(func() { m.composer(c, tk, s) })
		m.terminalDrawer(c, tk, s)
	})
}

// emptyContent invites the user to start a session or open the getting started guide.
func (m *Model) emptyContent(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Margin(ui.Auto).Gap(14).Padding(24).MaxWidth(400).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(48, 48).Radius(14).Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(22).TextColor(tk.Primary)
		})
		ui.Text(c, locales.AppName()).FontSize(tk.FontSizeXL).FontWeight(600).TextColor(tk.TextHeading)
		ui.Text(c, locales.ChatEmpty()).FontSize(tk.FontSize).TextColor(tk.TextDescription)
		ui.Row(c).Gap(8).Padding(4, 0, 0, 0).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.NewSessionTitle(), action.ButtonProps{Variant: action.Primary}).Clicked() {
				m.openNewSession()
			}
			if action.Button(c, locales.OnboardingOpen(), action.ButtonProps{Variant: action.Text}).Clicked() {
				m.OpenOnboarding()
			}
		})
	})
}

func (m *Model) sessionHeader(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Column(c).Shrink(0).Children(func() {
		ui.Row(c).Height(46).PaddingX(18).Gap(10).AlignItems(ui.Center).Children(func() {
			if projPath, projName := m.sessionProjectInfo(s); projName != "" {
				m.projectPill(c, tk, projPath, projName, false)
			}
			m.titleEditor(c, tk, s)
			// Quiet typographic provider metadata instead of an extra grey capsule.
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				providerAvatar(c, tk, s.Provider, agent.StatusIdle, 18)
				ui.Text(c, providerName(s.Provider)).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
			})
			if s.ParentID != "" {
				if parent, ok := m.session(s.ParentID); ok {
					back := ui.ButtonBase(c).Label(locales.ChildBackToParent()).Row().AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					back.Children(func() {
						display.Tag(c, locales.SessionChild(), display.TagProps{Size: theme.Small, Color: display.TagProcessing, Icon: lucide.CornerUpLeft()}).Shrink(0)
					})
					if back.Clicked() {
						m.OpenSession(parent.ID)
					}
				} else {
					display.Tag(c, locales.SessionChild(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
				}
			}
			if s.WorkflowRunID != "" {
				back := ui.ButtonBase(c).Label(locales.WfRunsBackToRun()).Row().AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				back.Children(func() {
					display.Tag(c, locales.WfRunsBackToRun(), display.TagProps{Size: theme.Small, Color: display.TagProcessing, Icon: lucide.Workflow()}).Shrink(0)
				})
				if back.Clicked() {
					m.OpenWorkflowRun(s.WorkflowRunID)
				}
			}
			if branch, ahead, behind := m.liveBranchInfo(s); branch != "" {
				label := branch
				if ahead > 0 {
					label += " ↑" + strconv.Itoa(ahead)
				}
				if behind > 0 {
					label += " ↓" + strconv.Itoa(behind)
				}
				btn := ui.ButtonBase(c).Label(locales.GitTreeOpen()).Row().Gap(4).Padding(0, 6).Height(22).
					MaxWidth(170).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
				if btn.Hovered() {
					btn.Background(tk.FillQuaternary)
				}
				btn.Children(func() {
					ui.Icon(c, lucide.GitBranch()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					ui.Text(c, label).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
				})
				if btn.Clicked() {
					m.OpenGitTree()
				}
			}
			ui.Spacer(c).MinWidth(8)
			// Reserve semantic colored pills for active/attention states; keep Done/Idle calm.
			if s.Status == agent.StatusDone || s.Status == agent.StatusIdle {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
					dot := tk.TextTertiary
					if s.Status == agent.StatusDone {
						dot = tk.Success
					}
					ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
					ui.Text(c, sessionStatus(s)).FontSize(12).TextColor(tk.TextDescription).SingleLine()
				})
			} else {
				display.Tag(c, sessionStatus(s), display.TagProps{Size: theme.Small, Color: sessionStatusColor(s)}).Shrink(0)
			}
			if (s.Status == agent.StatusFailed || s.Status == agent.StatusInterrupted) && hasLastUserMessage(s) {
				if action.Button(c, locales.RetryLast(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					m.retryLastUserMessage(s)
				}
			}
			termIcon := lucide.PanelBottom()
			if m.termOpen {
				termIcon = lucide.PanelBottomClose()
			}
			if action.ActionIcon(c, termIcon, small(locales.TerminalTitle())).Label(locales.TerminalTitle()).Shrink(0).Clicked() {
				m.ToggleTerminal()
			}
			m.sessionMoreMenu(c, tk, s)
		})
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
	})
}

func (m *Model) sessionMoreMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	var items []overlay.MenuItem
	if text := usageText(s.Usage); text != "" {
		extra := ""
		if cost := agent.EstimateCostUSD(s.Provider, s.Model, s.Usage); cost > 0 {
			extra = "~" + agent.FormatCostUSD(cost)
		}
		items = append(items,
			overlay.MenuItem{Key: "usage-info", Label: text, Extra: extra, Disabled: true},
			overlay.MenuItem{Divider: true},
		)
	}
	hasSessionOps := false
	if s.ParentID == "" {
		pinIcon, pinLabel := lucide.Pin(), locales.PinSession()
		if s.Pinned {
			pinIcon, pinLabel = lucide.PinOff(), locales.UnpinSession()
		}
		items = append(items, overlay.MenuItem{Key: "pin", Label: pinLabel, Icon: pinIcon})
		hasSessionOps = true
	}
	if len(s.Items) > 0 {
		items = append(items,
			overlay.MenuItem{Key: "handoff", Label: locales.HandoffAction(), Icon: lucide.ArrowLeftRight()},
			overlay.MenuItem{Key: "fork", Label: locales.ForkSession(), Icon: lucide.GitFork()},
			overlay.MenuItem{Key: "copy-md", Label: locales.CopyMarkdown(), Icon: lucide.Copy()},
			overlay.MenuItem{Key: "export", Label: locales.ExportMarkdown(), Icon: lucide.Download()},
		)
		hasSessionOps = true
	}
	if s.ID != "" {
		items = append(items, overlay.MenuItem{Key: "copy-id", Label: locales.CopySessionID(), Icon: lucide.Hash()})
		if pid := strings.TrimSpace(s.ProviderID); pid != "" && pid != s.ID {
			items = append(items, overlay.MenuItem{Key: "copy-provider-id", Label: locales.CopyProviderSessionID(), Icon: lucide.KeyRound()})
		}
		hasSessionOps = true
	}
	if s.Cwd != "" {
		if hasSessionOps {
			items = append(items, overlay.MenuItem{Divider: true})
		}
		ed := m.activeEditor()
		items = append(items,
			overlay.MenuItem{Key: "git-tree", Label: locales.GitTreeTitle(), Icon: lucide.GitBranch(), Hotkey: "shift+mod+g"},
			overlay.MenuItem{Key: "github", Label: locales.GhTitle(), Icon: lucide.GitPullRequest()},
			overlay.MenuItem{Key: "editor", Label: locales.OpenInEditor(ed.Name), Icon: lucide.CodeXml()},
			overlay.MenuItem{Key: "reveal", Label: locales.RevealFolder(), Icon: lucide.FolderOpen()},
			overlay.MenuItem{Key: "terminal-app", Label: locales.OpenTerminal(), Icon: lucide.SquareTerminal()},
			overlay.MenuItem{Key: "copy-cwd", Label: locales.CopyFolderPath(), Icon: lucide.Copy()},
		)
		hasSessionOps = true
	}
	if hasSessionOps {
		items = append(items, overlay.MenuItem{Divider: true})
	}
	items = append(items, overlay.MenuItem{
		Key:      "archive",
		Label:    locales.ArchiveSession(),
		Icon:     lucide.Archive(),
		Danger:   true,
		Disabled: treeBusy(m.sessions, s.ID),
	})
	if len(items) == 0 {
		return
	}
	if m.sessionMenuOpen == nil {
		m.sessionMenuOpen = map[string]bool{}
	}
	open := m.sessionMenuOpen[s.ID]
	chosen := overlay.DropdownMenu(c.Key(menuKey{"session-more", s.ID}), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		t.Label(locales.SessionMoreActions()).Row().Size(28, 28).Radius(tk.BorderRadiusSM).
			AlignItems(ui.Center).Justify(ui.Center).TextColor(tk.TextSecondary).Cursor(ui.CursorPointer).Shrink(0)
		if t.Hovered() || open {
			t.Background(tk.FillQuaternary)
		}
		t.Children(func() {
			ui.Icon(c, lucide.Ellipsis()).FontSize(15)
		})
	})
	m.sessionMenuOpen[s.ID] = open
	switch chosen {
	case "pin":
		m.togglePin(s)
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
		m.OpenGitTree()
	case "github":
		m.OpenGitHub()
	case "editor":
		m.launchEditor(s.Cwd)
	case "reveal":
		m.reveal(s.Cwd)
	case "terminal-app":
		m.openExternalTerminal(s.Cwd)
	case "copy-cwd":
		m.copyFolderPath(c, s)
	case "archive":
		m.archive(s)
	}
}

func (m *Model) togglePin(s agent.Snapshot) {
	if err := m.core.SetPinned(s.ID, !s.Pinned); err != nil {
		slog.Warn("pinning a session failed", "error", err)
		return
	}
	m.Refresh()
}

func lastUserItem(s agent.Snapshot) (agent.Item, bool) {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser && (s.Items[i].Text != "" || len(s.Items[i].Files) > 0) {
			return s.Items[i], true
		}
	}
	return agent.Item{}, false
}

func hasLastUserMessage(s agent.Snapshot) bool {
	_, ok := lastUserItem(s)
	return ok
}

func (m *Model) retryLastUserMessage(s agent.Snapshot) {
	it, ok := lastUserItem(s)
	if !ok {
		return
	}
	if err := m.core.SendFiles(s.ID, it.Text, it.Files); err != nil {
		slog.Warn("retrying last message failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

func (m *Model) forkSession(s agent.Snapshot) {
	id, err := m.core.Fork(s.ID)
	if err != nil {
		slog.Warn("forking a session failed", "error", err)
		why := ""
		if errors.Is(err, app.ErrCannotFork) {
			why = locales.ForkUnsupported()
		}
		m.toast(feedback.ToastProps{Title: locales.ForkFailed(), Description: why, Type: feedback.ToastError})
		return
	}
	m.Refresh()
	m.Select(id)
	m.showSession()
	m.toast(feedback.ToastProps{Title: locales.Forked(), Type: feedback.ToastSuccess})
}

const (
	// transcriptWindowTrigger enables automatic collapsing of older rows once
	// a session grows beyond this many transcript entries.
	transcriptWindowTrigger = 80
	// transcriptWindowStep is both the initial visible tail size and the
	// increment loaded on each "Show earlier" click.
	transcriptWindowStep = 60
)

// transcriptView lists the finished items, then the one being streamed. A
// row is keyed by its item's ID, so the streamed item keeps its row when it
// finishes and its text keeps fading in where it is.
func (m *Model) transcriptView(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	list := m.transcript(s.ID)
	entries := buildTranscriptEntries(s)
	hidden := 0
	if m.findOpen {
		if m.transcriptFound == nil {
			m.transcriptFound = map[string]bool{}
		}
		m.transcriptFound[s.ID] = true
	} else if len(entries) > transcriptWindowTrigger {
		limit := m.transcriptWindow(s.ID, list, entries)
		if limit > 0 && len(entries) > limit {
			hidden = len(entries) - limit
			entries = entries[hidden:]
		}
	}
	hasHeader := hidden > 0
	totalRows := len(entries)
	if hasHeader {
		totalRows++
	}
	list.Key = func(i int) any {
		// A later pass of the frame may read rows of the layout before.
		if i < 0 || i >= totalRows {
			return nil
		}
		if hasHeader && i == 0 {
			return itemKey("load-earlier:" + s.ID)
		}
		if hasHeader {
			i--
		}
		return itemKey(entries[i].key)
	}
	ui.List(c.Key(sessionKey(s.ID)), list, totalRows, func(i int) {
		if hasHeader && i == 0 {
			m.transcriptLoadEarlierRow(c, tk, s.ID, hidden)
			return
		}
		if hasHeader {
			i--
		}
		e := entries[i]
		matched := m.findOpen && m.findActiveKey != "" && e.key == m.findActiveKey
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			col := ui.Column(c).Grow(1).MinWidth(0).MaxWidth(820)
			if matched {
				col.Padding(4, 8).Radius(tk.BorderRadius).Border(1, tk.PrimaryBorder).Background(tk.PrimaryBg)
			}
			col.Children(func() {
				if len(e.tools) > 0 {
					m.toolGroupCard(c, tk, s, e)
					return
				}
				m.item(c, tk, s, e.item, rowKey(s.ID, e.item.ID), e.streaming)
			})
		})
	}).Grow(1).Basis(0).Padding(20, 28).Gap(18).Justify(ui.End).Children(func() {
		if totalRows == 0 {
			ui.Text(c, locales.ChatEmptySession()).Margin(ui.Auto).TextColor(tk.TextDescription)
		}
	})
	// Floating scroll-to-latest pill whenever the reader scrolls up in a long thread.
	if totalRows > 3 && !list.AtEnd() {
		ui.Box(c).FillWidth().Height(0).Children(func() {
			btn := ui.ButtonBase(c.Key(itemKey("jump-bottom:"+s.ID))).Label("Jump to bottom").
				Absolute().Right(24).Bottom(10).Row().Gap(4).Height(28).Padding(0, 10).Radius(14).
				AlignItems(ui.Center).Background(tk.BgElevated).Border(1, tk.Border).
				Shadow(0, 4, 12, 0, ui.RGBA(15, 23, 42, 0.12)).Cursor(ui.CursorPointer)
			if btn.Hovered() {
				btn.Background(tk.FillQuaternary)
			}
			btn.Children(func() {
				ui.Icon(c, lucide.ArrowDown()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			})
			if btn.Clicked() {
				list.ScrollTo(totalRows-1, ui.End)
			}
		})
	}
}

// transcriptWindow is how many of the newest entries the transcript
// shows: the user's choice (transcriptLimit), widened to keep the row the
// reader is at in it. Without this, entries arriving while the reader is
// up in the history, or the find bar closing, would cut away the rows they
// read. The widening holds while they are away from the end.
func (m *Model) transcriptWindow(sessionID string, list *ui.ListState, entries []transcriptEntry) int {
	limit := m.transcriptLimit[sessionID]
	if limit == 0 {
		limit = transcriptWindowStep
	}
	if limit < 0 {
		return limit
	}
	if m.transcriptFound == nil {
		m.transcriptFound = map[string]bool{}
	}
	// Closing the find bar brings back the window it opened up: what the
	// reader found there is no longer kept in view.
	closedFind := m.transcriptFound[sessionID]
	m.transcriptFound[sessionID] = false
	if closedFind || list.AtEnd() || list.Key == nil {
		delete(m.transcriptHold, sessionID)
		return limit
	}
	if at := readingEntry(list, entries); at >= 0 {
		if m.transcriptHold == nil {
			m.transcriptHold = map[string]int{}
		}
		// Where the reader is now: rows above it may come and go. It only
		// grows while they read: a later pass of the frame reads the last
		// layout's rows against this pass's, which only ever sit lower.
		m.transcriptHold[sessionID] = max(m.transcriptHold[sessionID], len(entries)-at)
	}
	return max(limit, m.transcriptHold[sessionID])
}

// readingEntry is the entry at the top of the transcript as the last
// frame showed it, the row the list keeps its place by, or -1.
func readingEntry(list *ui.ListState, entries []transcriptEntry) int {
	first, last := list.Visible()
	for row := first; row <= last; row++ {
		key, ok := list.Key(row).(itemKey)
		if !ok || strings.HasPrefix(string(key), "load-earlier:") {
			continue
		}
		for i := range entries {
			if itemKey(entries[i].key) == key {
				return i
			}
		}
		return -1
	}
	return -1
}

func (m *Model) transcriptLoadEarlierRow(c *ui.Context, tk *theme.Tokens, sessionID string, hidden int) {
	step := min(hidden, transcriptWindowStep)
	ui.Row(c).FillWidth().Justify(ui.Center).Gap(8).Padding(4, 8).AlignItems(ui.Center).Children(func() {
		if action.Button(c.Key(itemKey("more:"+sessionID)), locales.TranscriptShowEarlier(strconv.Itoa(step), strconv.Itoa(hidden)), action.ButtonProps{
			Size: theme.Small,
		}).Clicked() {
			if m.transcriptLimit == nil {
				m.transcriptLimit = map[string]int{}
			}
			cur := m.transcriptLimit[sessionID]
			if cur == 0 {
				cur = transcriptWindowStep
			}
			m.transcriptLimit[sessionID] = cur + transcriptWindowStep
		}
		if hidden > transcriptWindowStep {
			if action.Button(c.Key(itemKey("all:"+sessionID)), locales.TranscriptShowAll(), action.ButtonProps{
				Size: theme.Small, Variant: action.Text,
			}).Clicked() {
				if m.transcriptLimit == nil {
					m.transcriptLimit = map[string]int{}
				}
				m.transcriptLimit[sessionID] = -1
			}
		}
	})
	_ = tk
}

// item builds one transcript row. streaming marks the item still being
// written, whose text fades in as it comes.
func (m *Model) item(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, it agent.Item, key string, streaming bool) {
	switch it.Kind {
	case agent.ItemUser:
		displayText := cleanUserBubbleText(it.Text)
		msgCol := ui.Column(c).FillWidth().AlignItems(ui.End).Gap(4)
		msgCol.Children(func() {
			if displayText != "" {
				preview, totalLines, long := userMessagePreview(displayText)
				expanded := m.openUserMsgs[key]
				shown := displayText
				if long && !expanded {
					shown = preview
				}
				bubbleBg := tk.FillQuaternary
				bubbleEdge := tk.Border
				if tk.Dark {
					bubbleBg = tk.BgContainerSecondary
					bubbleEdge = tk.BorderSecondary
				}
				ui.Column(c).Padding(10, 14).Gap(4).Radius(16).Background(bubbleBg).
					Border(1, bubbleEdge).MaxWidth(600).Children(func() {
					ui.Text(c, shown).Selectable().FontSize(m.chatSize()).LineHeight(chatLineHeight).TextColor(tk.Text)
					if long {
						lbl := locales.UserMsgExpand(strconv.Itoa(totalLines))
						if expanded {
							lbl = locales.UserMsgCollapse()
						}
						if action.Button(c, lbl, action.ButtonProps{Variant: action.Link, Size: theme.Small}).AlignSelf(ui.Start).Clicked() {
							if m.openUserMsgs == nil {
								m.openUserMsgs = map[string]bool{}
							}
							m.openUserMsgs[key] = !expanded
						}
					}
				})
			}
			if len(it.Files) > 0 {
				m.sentFiles(c, tk, it)
			}
			if displayText != "" || len(it.Files) > 0 || it.Checkpoint != "" {
				actOpacity := float32(0.18)
				if msgCol.Hovered() || m.forwardMsgOpen[key] {
					actOpacity = 1
				}
				ui.Row(c).Gap(2).AlignItems(ui.Center).Opacity(actOpacity).Children(func() {
					if it.Text != "" {
						if action.ActionIcon(c, lucide.Pencil(), small(locales.EditPrompt())).Label(locales.EditPrompt() + " " + it.ID).Clicked() {
							m.queueDraftReplace(s.ID, it.Text)
							if len(it.Files) > 0 {
								m.attach(s.ID, it.Files)
							}
							if s.Status.Busy() {
								if m.editResend == nil {
									m.editResend = map[string]bool{}
								}
								m.editResend[s.ID] = true
							} else {
								delete(m.editResend, s.ID)
							}
							m.focusComposer = true
						}
						if action.ActionIcon(c, lucide.RotateCcw(), small(locales.ResendPrompt())).Label(locales.ResendPrompt() + " " + it.ID).Disabled(s.Status.Busy()).Clicked() {
							if err := m.core.SendFiles(s.ID, it.Text, it.Files); err != nil {
								slog.Warn("resending message failed", "error", err)
								m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
							} else {
								m.Refresh()
							}
						}
						if action.ActionIcon(c.Key(itemKey("user-todo:"+key)), lucide.ListTodo(), small(locales.TodosAddFromChat())).
							Label(locales.TodosAddFromChat() + " " + it.ID).Clicked() {
							m.createTodoFromChatItem(s, it)
						}
					}
					m.userMessageForwardButton(c, tk, s, it, key)
					if it.Checkpoint != "" {
						if action.ActionIcon(c, lucide.History(), small(locales.CheckpointRevert())).Label(locales.CheckpointRevert() + " " + it.ID).Disabled(s.AtWork()).Clicked() {
							m.requestCheckpointRevert(s.ID, it.Checkpoint, it.Text)
						}
					}
				})
			}
		})
	case agent.ItemAgent:
		m.agentReply(c, s, it, key, streaming)
	case agent.ItemThinking:
		m.thinkingCard(c, tk, it, key, streaming)
	case agent.ItemTool:
		if len(s.Steps) > 0 && isStepsMetaTool(it) {
			return
		}
		if artPath, ok := extractArtifactPathFromTool(it); ok {
			m.artifactToolCard(c, tk, s, it, key, artPath)
			return
		}
		m.toolCard(c, tk, it, key)
	case agent.ItemNote:
		if (it.Code == agent.NoteAgentError || it.Code == agent.NoteWarning) && isRoutineApprovalReviewNote(it.Text) {
			return
		}
		if it.Code == agent.NoteInterrupted {
			_, text, _ := noteWords(it)
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(2, 0).Children(func() {
				ui.Box(c).Grow(1).Height(1).Background(tk.BorderSecondary)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(3, 10).Radius(999).
					Background(tk.WarningBg).Border(1, tk.WarningBorder).Shrink(0).Children(func() {
					ui.Icon(c, lucide.Square()).FontSize(10).TextColor(tk.WarningText).Shrink(0)
					ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(tk.WarningText).SingleLine()
				})
				ui.Box(c).Grow(1).Height(1).Background(tk.BorderSecondary)
			})
			return
		}
		label, text, color := noteWords(it)
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			display.Tag(c, label, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if (it.Code == agent.NoteChildResult && it.Title != "") || it.Code == agent.NoteDelegated || it.Code == agent.NoteMerged {
					m.childResultTitle(c, tk, it)
				}
				ui.Text(c, text).TextColor(tk.TextSecondary).Selectable()
			})
		})
	}
}

// noteWords words a note: agent-desk's own notes by their code, in the
// user's language, and other notes by their text.
func isStepsMetaTool(it agent.Item) bool {
	t := strings.ToLower(strings.TrimSpace(it.Title))
	for _, name := range []string{"todowrite", "taskcreate", "taskupdate", "update_steps", "update_plan"} {
		if t == name ||
			strings.HasPrefix(t, name+" ") || strings.HasPrefix(t, name+"(") ||
			strings.Contains(t, " "+name) ||
			strings.HasSuffix(t, "__"+name) || strings.HasSuffix(t, "."+name) || strings.HasSuffix(t, "/"+name) ||
			strings.Contains(t, "__"+name+" ") || strings.Contains(t, "__"+name+"(") ||
			strings.Contains(t, "."+name+" ") || strings.Contains(t, "."+name+"(") {
			return true
		}
	}
	return false
}

func isRoutineApprovalReviewNote(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(lower, "automatic approval review approved") ||
		strings.HasPrefix(lower, "approved using a current low-risk async score")
}

func noteWords(it agent.Item) (label, text string, color display.TagColor) {
	switch it.Code {
	case agent.NoteAgentError:
		return locales.NoteAgentError(), it.Text, display.TagError
	case agent.NoteWarning:
		return locales.NoteLabel(), it.Text, display.TagWarning
	case agent.NoteDisconnected:
		return locales.NoteLabel(), locales.NoteDisconnected(), display.TagWarning
	case agent.NoteSendFailed, agent.NoteSendRateLimited:
		return locales.NoteLabel(), locales.NoteSendFailed(), display.TagError
	case agent.NoteHeldElsewhere:
		return locales.NoteLabel(), locales.NoteHeldElsewhere(), display.TagWarning
	case agent.NoteNotSent:
		return locales.NoteLabel(), locales.NoteNotSent(), display.TagWarning
	case agent.NoteModelFailed:
		return locales.NoteLabel(), locales.NoteModelFailed(), display.TagWarning
	case agent.NoteTask:
		return locales.NoteTask(), it.Text, display.TagProcessing
	case agent.NoteChildResult:
		return locales.NoteChildResult(), it.Text, display.TagSuccess
	case agent.NoteCancelled:
		return locales.NoteLabel(), locales.NoteCancelled(), display.TagWarning
	case agent.NoteInterrupted:
		if it.Text == "replaced" {
			return locales.NoteInterruptedLabel(), locales.NoteInterruptedReplaced(), display.TagWarning
		}
		return locales.NoteInterruptedLabel(), locales.NoteInterrupted(), display.TagWarning
	case agent.NoteMerged:
		return locales.NoteMerged(), locales.NoteMergedFiles(it.Text), display.TagSuccess
	case agent.NoteDelegated:
		return locales.NoteDelegated(providerName(agent.Provider(it.Title))), it.Text, display.TagProcessing
	case agent.NoteOutOfTime:
		return locales.NoteLabel(), locales.NoteOutOfTime(it.Text), display.TagWarning
	default:
		return locales.NoteLabel(), it.Text, display.TagInfo
	}
}

var (
	reSystemReminderBlock = regexp.MustCompile(`(?is)<system-reminder(?:\s[^>]*)?>[\s\S]*?</system-reminder>`)
	rePastedContentBlock  = regexp.MustCompile(`(?is)<pasted_content[A-Za-z0-9_-]*(?:\s[^>]*)?>([\s\S]*?)</pasted_content[A-Za-z0-9_-]*(?:\s[^>]*)?>`)
	reQuestionReplyBlock  = regexp.MustCompile(`(?is)<send_user_message_question_reply(?:\s[^>]*)?>([\s\S]*?)</send_user_message_question_reply>`)
	reExcessBlankLines    = regexp.MustCompile(`\n{3,}`)
)

type questionReplyEntry struct {
	Question string          `json:"question"`
	Title    string          `json:"title"`
	Header   string          `json:"header"`
	Prompt   string          `json:"prompt"`
	Label    string          `json:"label"`
	Answer   json.RawMessage `json:"answer"`
	Answers  json.RawMessage `json:"answers"`
	Selected json.RawMessage `json:"selected"`
	Value    json.RawMessage `json:"value"`
	Text     string          `json:"text"`
}

// cleanUserBubbleText sanitizes persisted raw protocol XML wrappers in user
// chat bubbles for display while leaving all normal user messages untouched:
//   - Strips <system-reminder>...</system-reminder> blocks.
//   - Unwraps <pasted_content ...>...</pasted_content...> wrappers to show only
//     the inner pasted text.
//   - Formats <send_user_message_question_reply>...</send_user_message_question_reply>
//     JSON answer arrays into clean human-readable lines.
func cleanUserBubbleText(raw string) string {
	if !strings.ContainsRune(raw, '<') {
		return raw
	}
	s := raw
	changed := false

	if reSystemReminderBlock.MatchString(s) {
		s = reSystemReminderBlock.ReplaceAllString(s, "")
		changed = true
	}

	if rePastedContentBlock.MatchString(s) {
		s = rePastedContentBlock.ReplaceAllStringFunc(s, func(match string) string {
			sub := rePastedContentBlock.FindStringSubmatch(match)
			if len(sub) != 2 {
				return match
			}
			return strings.Trim(sub[1], "\r\n")
		})
		changed = true
	}

	if reQuestionReplyBlock.MatchString(s) {
		s = reQuestionReplyBlock.ReplaceAllStringFunc(s, func(match string) string {
			sub := reQuestionReplyBlock.FindStringSubmatch(match)
			if len(sub) != 2 {
				return match
			}
			return formatQuestionReplyPayload(sub[1])
		})
		changed = true
	}

	if !changed {
		return raw
	}
	s = reExcessBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func formatQuestionReplyPayload(inner string) string {
	trimmed := strings.TrimSpace(inner)
	if trimmed == "" {
		return ""
	}
	var entries []questionReplyEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err == nil && len(entries) > 0 {
		if formatted := formatQuestionReplyEntries(entries); formatted != "" {
			return formatted
		}
	}
	var wrapped struct {
		Answers []questionReplyEntry `json:"answers"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapped); err == nil && len(wrapped.Answers) > 0 {
		if formatted := formatQuestionReplyEntries(wrapped.Answers); formatted != "" {
			return formatted
		}
	}
	var single questionReplyEntry
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil {
		if formatted := formatQuestionReplyEntries([]questionReplyEntry{single}); formatted != "" {
			return formatted
		}
	}
	return trimmed
}

func formatQuestionReplyEntries(entries []questionReplyEntry) string {
	var lines []string
	for _, e := range entries {
		label := firstNonEmptyTrimmed(e.Question, e.Title, e.Header, e.Prompt, e.Label)
		vals := extractQuestionReplyValues(e.Answer)
		if len(vals) == 0 {
			vals = extractQuestionReplyValues(e.Answers)
		}
		if len(vals) == 0 {
			vals = extractQuestionReplyValues(e.Selected)
		}
		if len(vals) == 0 {
			vals = extractQuestionReplyValues(e.Value)
		}
		if len(vals) == 0 && strings.TrimSpace(e.Text) != "" {
			vals = []string{strings.TrimSpace(e.Text)}
		}
		ans := strings.Join(vals, ", ")
		switch {
		case label != "" && ans != "":
			if strings.HasSuffix(label, ":") || strings.HasSuffix(label, "：") {
				lines = append(lines, label+" "+ans)
			} else {
				lines = append(lines, label+": "+ans)
			}
		case ans != "":
			lines = append(lines, ans)
		case label != "":
			lines = append(lines, label)
		}
	}
	return strings.Join(lines, "\n")
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func extractQuestionReplyValues(raw json.RawMessage) []string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		if t := strings.TrimSpace(str); t != "" {
			return []string{t}
		}
		return nil
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		var out []string
		for _, item := range arr {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	var anyArr []any
	if err := json.Unmarshal(raw, &anyArr); err == nil {
		var out []string
		for _, item := range anyArr {
			if item == nil {
				continue
			}
			if t := strings.TrimSpace(fmt.Sprint(item)); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return []string{strconv.FormatBool(b)}
	}
	var num json.Number
	if err := json.Unmarshal(raw, &num); err == nil && num.String() != "" {
		return []string{num.String()}
	}
	return nil
}
