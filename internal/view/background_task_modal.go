package view

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const bgTaskPollInterval = 1500 * time.Millisecond

type bgTaskModalState struct {
	open         bool
	openSeq      int
	sessionID    string
	sessionCwd   string
	taskID       string
	task         agent.BackgroundTask
	detail       agent.BackgroundTaskDetail
	loading      bool
	loadErr      string
	gen          int
	promptOpen   bool
	box          modalBoxSize
	openTools    map[string]bool
	openThinking map[string]bool
}

func (m *Model) openBackgroundTask(s agent.Snapshot, t agent.BackgroundTask) {
	m.bgTaskModal.gen++
	m.bgTaskModal.openSeq++
	m.bgTaskModal.open = true
	m.bgTaskModal.sessionID = s.ID
	m.bgTaskModal.sessionCwd = s.Cwd
	m.bgTaskModal.taskID = t.ID
	m.bgTaskModal.task = t
	m.bgTaskModal.detail = agent.BackgroundTaskDetail{TaskID: t.ID, Prompt: t.Prompt}
	m.bgTaskModal.loadErr = ""
	m.bgTaskModal.promptOpen = false
	m.bgTaskModal.openTools = map[string]bool{}
	m.bgTaskModal.openThinking = map[string]bool{}
	m.fetchBackgroundTask(m.bgTaskModal.gen, true)
}

func (m *Model) closeBackgroundTask() {
	m.bgTaskModal.open = false
	m.bgTaskModal.loading = false
	m.bgTaskModal.gen++
}

func (m *Model) currentBackgroundTask() (agent.BackgroundTask, bool) {
	if s, ok := m.session(m.bgTaskModal.sessionID); ok {
		for _, t := range s.Background {
			if t.ID == m.bgTaskModal.taskID {
				m.bgTaskModal.task = t
				return t, true
			}
		}
		// Follow tasks whose ID was upgraded from toolCallId to subagent
		// conversationId while the inspector modal was already open.
		prev := m.bgTaskModal.task
		if prev.Description != "" || prev.Prompt != "" {
			for _, t := range s.Background {
				if t.Description == prev.Description && t.Prompt == prev.Prompt {
					m.bgTaskModal.taskID = t.ID
					m.bgTaskModal.task = t
					return t, true
				}
			}
		}
	}
	return m.bgTaskModal.task, m.bgTaskModal.task.ID != ""
}

func (m *Model) fetchBackgroundTask(gen int, showLoading bool) {
	if !m.bgTaskModal.open || m.bgTaskModal.gen != gen {
		return
	}
	sid, tid := m.bgTaskModal.sessionID, m.bgTaskModal.taskID
	if m.post == nil {
		detail, err := m.core.LoadBackgroundTask(context.Background(), sid, tid)
		m.onBackgroundTaskLoaded(gen, tid, detail, err)
		return
	}
	if showLoading {
		m.bgTaskModal.loading = true
	}
	core := m.core
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		detail, err := core.LoadBackgroundTask(ctx, sid, tid)
		cancel()
		m.toMain(post, func() {
			m.onBackgroundTaskLoaded(gen, tid, detail, err)
		})
	})
}

func (m *Model) onBackgroundTaskLoaded(gen int, reqTaskID string, detail agent.BackgroundTaskDetail, err error) {
	if !m.bgTaskModal.open || m.bgTaskModal.gen != gen {
		return
	}
	m.bgTaskModal.loading = false
	t, _ := m.currentBackgroundTask()
	idUpgraded := t.ID != "" && reqTaskID != "" && t.ID != reqTaskID
	if err != nil {
		m.bgTaskModal.loadErr = err.Error()
	} else {
		m.bgTaskModal.loadErr = ""
		hasNew := len(detail.Items) > 0 || detail.RawOutput != ""
		hasPrev := len(m.bgTaskModal.detail.Items) > 0 || m.bgTaskModal.detail.RawOutput != ""
		// Avoid blank-flashing when an in-flight poll returns empty (e.g. after
		// task.ID upgraded from toolCallID to conversationId) while we already
		// have loaded items.
		if hasNew || !hasPrev {
			m.bgTaskModal.detail = detail
		}
		if !hasNew && idUpgraded {
			m.fetchBackgroundTask(gen, false)
			return
		}
	}
	if t.Running() && m.post != nil && m.after != nil {
		post := m.post
		m.after(bgTaskPollInterval, func() {
			m.toMain(post, func() {
				if m.bgTaskModal.open && m.bgTaskModal.gen == gen {
					m.fetchBackgroundTask(gen, false)
				}
			})
		})
	}
}

func (m *Model) backgroundTaskModal(c *ui.Context, tk *theme.Tokens) {
	if !m.bgTaskModal.open {
		closedDialog(c, &m.bgTaskModal.open)
		return
	}
	t, _ := m.currentBackgroundTask()
	title := t.Description
	if title == "" {
		title = t.ID
	}
	w, h := m.bgTaskModal.box.resolve(c, 880, 640)
	open := m.bgTaskModal.open
	feedback.Modal(c, &open, feedback.ModalProps{
		Title:    title,
		Width:    w,
		NoFooter: true,
	}, func() {
		m.bgTaskModal.box.resizeChrome(c, tk, w, h, func() {
			m.bgTaskModalBody(c, tk, t)
		})
	})
	if !open {
		m.closeBackgroundTask()
	}
}

func (m *Model) bgTaskModalBody(c *ui.Context, tk *theme.Tokens, t agent.BackgroundTask) {
	detail := m.bgTaskModal.detail
	now := m.now()

	// Top status & metadata bar.
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 0, 8, 0).Shrink(0).Wrap().Children(func() {
		display.Tag(c, taskStatusLabel(t.Status), display.TagProps{Size: theme.Small, Color: taskStatusColor(t.Status)}).Shrink(0)
		if t.Kind != "" {
			display.Tag(c, t.Kind, display.TagProps{Size: theme.Small}).Shrink(0)
		}
		if detail.Model != "" {
			display.Tag(c, detail.Model, display.TagProps{Size: theme.Small}).Shrink(0)
		}
		if t.Running() {
			display.Tag(c, locales.TaskAutoRefresh(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
		}
		if meta := taskDetail(t, now); meta != "" {
			ui.Text(c, meta).FontSize(12).TextColor(tk.TextDescription).SingleLine()
		}
		if u := usageText(detail.Usage); u != "" {
			ui.Text(c, "· "+u).FontSize(12).TextColor(tk.TextDescription).SingleLine()
		}
		ui.Spacer(c).MinWidth(8)
		instanceKey := "bg-task-" + strconv.Itoa(m.bgTaskModal.openSeq)
		if copyText := formatBgTaskCopyText(t, detail); copyText != "" {
			m.copyButton(c, "bg-task-copy:"+instanceKey, copyText)
		}
		if action.ActionIcon(c.Key(menuKey{"bg-task-refresh", instanceKey}), lucide.RefreshCw(), small(locales.FileTreeRefresh())).
			Label(locales.FileTreeRefresh()).Disabled(m.bgTaskModal.loading).Clicked() {
			m.bgTaskModal.gen++
			m.fetchBackgroundTask(m.bgTaskModal.gen, true)
		}
	})

	ui.Box(c).Height(1).FillWidth().Background(tk.BorderSecondary).Shrink(0)

	ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(10, 4, 8, 0).Gap(10).Children(func() {
		if m.bgTaskModal.loadErr != "" {
			ui.Box(c).FillWidth().Padding(8, 10).Radius(tk.BorderRadius).
				Border(1, tk.WarningBorder).Background(tk.WarningBg).Children(func() {
				ui.Text(c, m.bgTaskModal.loadErr).FontSize(tk.FontSizeSM).TextColor(tk.WarningText).Selectable()
			})
		}
		prompt := strings.TrimSpace(detail.Prompt)
		if prompt == "" {
			prompt = strings.TrimSpace(t.Prompt)
		}
		if prompt != "" {
			m.bgTaskPromptCard(c, tk, prompt)
		}

		if len(detail.Items) > 0 {
			ui.Text(c, locales.TaskActivityLabel()+" · "+strconv.Itoa(len(detail.Items))).
				FontSize(12).FontWeight(500).TextColor(tk.TextDescription)
			m.bgTaskItems(c, tk, detail.Items)
		} else if detail.RawOutput != "" {
			ui.Text(c, locales.TaskRawOutputLabel()).FontSize(12).FontWeight(500).TextColor(tk.TextDescription)
			ui.Box(c).FillWidth().Padding(10).Radius(tk.BorderRadius).
				Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Text(c, detail.RawOutput).Font("monospace").FontSize(12).LineHeight(1.45).
					TextColor(tk.TextSecondary).Selectable()
			})
		} else {
			if strings.TrimSpace(t.Summary) != "" {
				ui.Box(c).FillWidth().Padding(10).Radius(tk.BorderRadius).
					Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, t.Summary).FontSize(tk.FontSizeSM).LineHeight(1.5).TextColor(tk.Text).Selectable()
				})
			}
			emptyMsg := locales.TaskNoLogs()
			if t.Running() {
				emptyMsg = locales.TaskWaitingLogs()
			}
			ui.Text(c, emptyMsg).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Padding(8, 2)
		}
	})
}

func (m *Model) bgTaskPromptCard(c *ui.Context, tk *theme.Tokens, prompt string) {
	open := m.bgTaskModal.promptOpen
	header := locales.TaskPromptLabel() + " · " + firstLine(prompt)
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Collapsible(c, header, &open, func() {
			ui.Text(c, prompt).FontSize(tk.FontSizeSM).LineHeight(1.5).TextColor(tk.Text).Selectable()
		}).FontSize(12).TextColor(tk.TextSecondary)
	})
	m.bgTaskModal.promptOpen = open
}

func (m *Model) bgTaskItems(c *ui.Context, tk *theme.Tokens, items []agent.Item) {
	pseudoSession := agent.Snapshot{ID: m.bgTaskModal.sessionID, Cwd: m.bgTaskModal.sessionCwd}
	instancePrefix := "bg-task-" + strconv.Itoa(m.bgTaskModal.openSeq)
	for i, it := range items {
		itemID := it.ID
		if itemID == "" {
			itemID = strconv.Itoa(i)
		}
		widgetKey := instancePrefix + ":" + itemID
		switch it.Kind {
		case agent.ItemUser:
			ui.Box(c.Key(itemKey(widgetKey))).FillWidth().Padding(8, 10).Radius(tk.BorderRadius).
				Background(tk.PrimaryBg).Children(func() {
				ui.Text(c, it.Text).FontSize(tk.FontSizeSM).LineHeight(1.5).TextColor(tk.Text).Selectable()
			})
		case agent.ItemThinking:
			if m.bgTaskModal.openThinking == nil {
				m.bgTaskModal.openThinking = map[string]bool{}
			}
			open := m.bgTaskModal.openThinking[itemID]
			ui.Column(c.Key(itemKey(widgetKey))).FillWidth().Padding(6, 10).Radius(tk.BorderRadius).
				Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Collapsible(c, locales.ThinkingLabel()+" · "+cleanThinkingSummary(it.Text), &open, func() {
					ui.Text(c, it.Text).FontSize(12).LineHeight(1.5).TextColor(tk.TextDescription).Selectable()
				}).FontSize(12).TextColor(tk.TextDescription)
			})
			m.bgTaskModal.openThinking[itemID] = open
		case agent.ItemTool:
			if m.bgTaskModal.openTools == nil {
				m.bgTaskModal.openTools = map[string]bool{}
			}
			open := m.bgTaskModal.openTools[itemID]
			border := tk.BorderSecondary
			if it.Failed {
				border = tk.ErrorBorder
			}
			label := it.Title
			if label == "" {
				label = locales.ToolLabel()
			}
			if it.Failed {
				label += " · " + locales.StatusFailed()
			}
			ui.Column(c.Key(itemKey(widgetKey))).FillWidth().Padding(6, 10).Radius(tk.BorderRadius).
				Border(1, border).Background(tk.FillQuaternary).Children(func() {
				if strings.TrimSpace(it.Text) == "" {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, lucide.Wrench()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
						ui.Text(c, label).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					})
				} else {
					ui.Collapsible(c, label, &open, func() {
						ui.Text(c, it.Text).Font("monospace").FontSize(12).LineHeight(1.45).
							TextColor(tk.TextSecondary).Selectable()
					}).FontSize(12).TextColor(tk.TextSecondary)
				}
			})
			m.bgTaskModal.openTools[itemID] = open
		case agent.ItemAgent:
			ui.Column(c.Key(itemKey(widgetKey))).FillWidth().Padding(8, 10).Gap(4).Radius(tk.BorderRadius).
				Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
				m.agentReply(c, pseudoSession, it, widgetKey, false)
			})
		}
	}
}

func formatBgTaskCopyText(t agent.BackgroundTask, d agent.BackgroundTaskDetail) string {
	var b strings.Builder
	if t.Description != "" {
		fmt.Fprintf(&b, "# %s\n\n", t.Description)
	}
	if p := strings.TrimSpace(d.Prompt); p != "" {
		fmt.Fprintf(&b, "## Prompt\n%s\n\n", p)
	}
	for _, it := range d.Items {
		switch it.Kind {
		case agent.ItemTool:
			fmt.Fprintf(&b, "### Tool: %s\n%s\n\n", it.Title, strings.TrimSpace(it.Text))
		case agent.ItemAgent:
			fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(it.Text))
		case agent.ItemUser:
			fmt.Fprintf(&b, "### Follow-up\n%s\n\n", strings.TrimSpace(it.Text))
		}
	}
	if d.RawOutput != "" {
		b.WriteString(d.RawOutput)
	} else if len(d.Items) == 0 && t.Summary != "" {
		b.WriteString(t.Summary)
	}
	return strings.TrimSpace(b.String())
}
