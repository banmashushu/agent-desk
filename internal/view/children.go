package view

import (
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const (
	// maxActivity bounds the line saying what a child does now.
	maxActivity = 90
	// childListHeight bounds the strip of children; more scroll.
	childListHeight = 220
)

// children are the sessions s started, in the order they came.
func children(sessions []agent.Snapshot, id string) []agent.Snapshot {
	var out []agent.Snapshot
	for _, s := range sessions {
		if s.ParentID == id && s.ID != id {
			out = append(out, s)
		}
	}
	return out
}

// childTasks shows, above the composer, the agents this session started:
// what each does now and what waits for the user, each a click from its
// own transcript.
func (m *Model) childTasks(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	kids := children(m.sessions, s.ID)
	if len(kids) == 0 {
		return
	}
	running := 0
	var idleKids []agent.Snapshot
	for _, k := range kids {
		if atWork(k) {
			running++
		} else if !treeBusy(m.sessions, k.ID) {
			idleKids = append(idleKids, k)
		}
	}
	label := locales.ChildTasks() + " · " + strconv.Itoa(len(kids))
	if running > 0 {
		label += " · " + locales.ChildTasksRunning(strconv.Itoa(running))
	}
	open := !m.foldedChildren[s.ID]
	ui.Column(c).Margin(0, 20, 6, 20).Padding(8, 10).Gap(4).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.BgContainerSecondary).Children(func() {
		if len(idleKids) > 0 {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					ui.Collapsible(c, label, &open, func() {}).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
				})
				if action.Button(c.Key(menuKey{"child-archive-done", s.ID}), locales.ChildArchiveDone(strconv.Itoa(len(idleKids))), action.ButtonProps{
					Variant: action.Link, Size: theme.Small,
				}).Shrink(0).Clicked() {
					m.archiveDoneChildren(idleKids)
				}
			})
			if open {
				ui.Scroll(c).MaxHeight(childListHeight).Gap(6).Children(func() {
					for _, k := range kids {
						m.childRow(c.Key(sessionKey(k.ID)), tk, k)
					}
				})
			}
		} else {
			ui.Collapsible(c, label, &open, func() {
				ui.Scroll(c).MaxHeight(childListHeight).Gap(6).Children(func() {
					for _, k := range kids {
						m.childRow(c.Key(sessionKey(k.ID)), tk, k)
					}
				})
			}).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
		}
	})
	m.foldedChildren[s.ID] = !open
}

func (m *Model) archiveDoneChildren(kids []agent.Snapshot) {
	if len(kids) == 0 {
		return
	}
	if m.post == nil {
		archived := 0
		for _, k := range kids {
			if err := m.core.Archive(k.ID); err == nil {
				archived++
			}
		}
		if archived > 0 {
			m.toast(feedback.ToastProps{Title: locales.ChildArchiveDoneToast(strconv.Itoa(archived)), Type: feedback.ToastSuccess})
			m.Refresh()
		}
		return
	}
	core, post := m.core, m.post
	batch := slices.Clone(kids)
	m.background(func() {
		archived := 0
		for _, k := range batch {
			if err := core.Archive(k.ID); err == nil {
				archived++
			}
		}
		post(func() {
			if archived > 0 {
				m.toast(feedback.ToastProps{Title: locales.ChildArchiveDoneToast(strconv.Itoa(archived)), Type: feedback.ToastSuccess})
				m.Refresh()
			}
		})
	})
}

// childRow is one delegated sub-agent card: Antumi-style bordered white card
// showing provider avatar, model/engine, live activity excerpt, status badge,
// and direct Open / Continue / Merge / Stop / Archive actions.
func (m *Model) childRow(c *ui.Context, tk *theme.Tokens, k agent.Snapshot) {
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		// Top row: avatar + title + status tags + quick action icons.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			open := ui.ButtonBase(c).Label(locales.ChildOpen()+" "+sessionTitle(k)).Row().Grow(1).MinWidth(0).
				Padding(2, 4).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if open.Hovered() {
				open.Background(tk.FillQuaternary)
			}
			open.Children(func() {
				providerAvatar(c, tk, k.Provider, avatarStatus(k), 24)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, sessionTitle(k)).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(0)
						meta := providerName(k.Provider)
						if k.Model != "" {
							meta += " · " + shortModelName(k.Model)
						}
						ui.Text(c, meta).FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
					})
					ui.Text(c, providerName(k.Provider)+" · "+activity(k)).FontSize(12).TextColor(tk.TextDescription).SingleLine()
				})
				if n := len(k.Approvals); n > 0 {
					display.Tag(c, locales.ChildWaiting(strconv.Itoa(n)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
				}
				display.Tag(c, sessionStatus(k), display.TagProps{Size: theme.Small, Color: sessionStatusColor(k)}).Shrink(0)
				ui.Row(c).Gap(3).Padding(2, 7).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
					AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.ChildCardOpen()).FontSize(11).FontWeight(500).TextColor(tk.PrimaryText).SingleLine()
					ui.Icon(c, lucide.ChevronRight()).FontSize(11).TextColor(tk.PrimaryText).Shrink(0)
				})
			})
			if open.Clicked() {
				m.openAndFocusChild(k.ID)
			}
			if !atWork(k) {
				cont := action.ActionIcon(c.Key(menuKey{"child-continue", k.ID}), lucide.MessageSquarePlus(), small(locales.ChildContinue())).
					Label(locales.ChildContinue() + " " + sessionTitle(k))
				if cont.Clicked() {
					m.openAndFocusChild(k.ID)
				}
			}
			m.mergeButton(c, k)
			if atWork(k) {
				stop := action.ActionIcon(c.Key(menuKey{"child-stop", k.ID}), lucide.Square(), small(locales.ComposerStop())).
					Label(locales.ComposerStop() + " " + sessionTitle(k))
				if stop.Clicked() {
					m.stopChild(c, k)
				}
			} else {
				arch := action.ActionIcon(c.Key(menuKey{"child-archive", k.ID}), lucide.Archive(), small(locales.ChildArchive())).
					Label(locales.ChildArchive() + " " + sessionTitle(k)).
					Disabled(treeBusy(m.sessions, k.ID))
				if arch.Clicked() {
					m.archive(k)
				}
			}
		})
	})
}

func (m *Model) openAndFocusChild(id string) {
	m.OpenSession(id)
	m.focusComposer = true
}

func shortModelName(model string) string {
	s := strings.TrimSpace(model)
	if len(s) > 28 {
		return s[:28] + "…"
	}
	return s
}

func (m *Model) stopChild(c *ui.Context, k agent.Snapshot) {
	if err := m.core.Interrupt(k.ID); err != nil {
		slog.Warn("stopping an agent failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.StopFailed(), Type: feedback.ToastError})
	}
}

// activity says what a session does now: the action waiting for the
// user, the step it is on, or the last thing it did.
func activity(s agent.Snapshot) string {
	if len(s.Approvals) > 0 {
		return firstLine(s.Approvals[0].Title)
	}
	if s.Live != nil {
		if line := itemLine(*s.Live); line != "" {
			return line
		}
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		if line := itemLine(s.Items[i]); line != "" {
			return line
		}
	}
	if s.Status.Busy() {
		return locales.ChildStarting()
	}
	return sessionStatus(s)
}

func itemLine(it agent.Item) string {
	switch it.Kind {
	case agent.ItemTool:
		return firstLine(it.Title)
	case agent.ItemAgent, agent.ItemThinking:
		return firstLine(it.Text)
	}
	return ""
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > maxActivity {
		return string(r[:maxActivity]) + "…"
	}
	return line
}

// childResultTitle names the child a note is about, the one whose result
// it carries or that a task went to: a link to its session while that
// session is there.
func (m *Model) childResultTitle(c *ui.Context, tk *theme.Tokens, it agent.Item) {
	title := it.Title
	i := slices.IndexFunc(m.sessions, func(s agent.Snapshot) bool { return s.ID == it.Ref })
	if it.Code == agent.NoteDelegated {
		if i < 0 {
			return // the task went to a session that is gone
		}
		title = sessionTitle(m.sessions[i])
	}
	if it.Ref == "" || i < 0 {
		ui.Text(c, title).FontWeight(600).TextColor(tk.Text).SingleLine()
		return
	}
	link := action.Button(c, title, action.ButtonProps{Variant: action.Link, Size: theme.Small}).AlignSelf(ui.Start)
	if link.Clicked() {
		m.OpenSession(it.Ref)
	}
}
