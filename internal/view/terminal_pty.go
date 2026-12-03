package view

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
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
	defaultPTYDrawerH = 260
	minPTYDrawerH     = 160
	maxPTYDrawerH     = 560
)

type ptyTabKey string

type ptyTab struct {
	id       int
	term     *terminal.Terminal
	exited   bool
	exitCode int
	focus    bool
}

type ptySessionState struct {
	tabs   []*ptyTab
	active int
	nextID int
	failed bool // set if libghostty-vt could not be initialized; falls back to line runner
}

// CloseTerminals closes every interactive PTY terminal owned by m. Call on app
// quit so spawned login shells shut down cleanly.
func (m *Model) CloseTerminals() {
	for _, ps := range m.ptyTerms {
		for _, tab := range ps.tabs {
			if tab.term != nil {
				_ = tab.term.Close()
			}
		}
	}
	m.ptyTerms = nil
}

func (m *Model) ptyOf(sessionID string) *ptySessionState {
	if m.ptyTerms == nil {
		m.ptyTerms = map[string]*ptySessionState{}
	}
	ps, ok := m.ptyTerms[sessionID]
	if !ok {
		ps = &ptySessionState{}
		m.ptyTerms[sessionID] = ps
	}
	return ps
}

func (m *Model) openPTYTab(s agent.Snapshot) *ptyTab {
	ps := m.ptyOf(s.ID)
	var extraEnv []string
	if env, ok := m.environmentFor(projectOf(s)); ok {
		extraEnv = env.EnvList()
	}
	dir := s.Cwd
	if dir == "" {
		dir = m.home
	}
	ps.nextID++
	tab := &ptyTab{id: ps.nextID, focus: true}
	post := m.post
	term, err := terminal.New(terminal.Options{
		Dir:              dir,
		Env:              extraEnv,
		ShellIntegration: true,
		Font:             terminal.Font{Size: 12},
		OnExit: func(code int) {
			if post != nil {
				post(func() {
					tab.exited = true
					tab.exitCode = code
				})
			}
		},
	})
	if err != nil {
		slog.Warn("interactive PTY terminal unavailable; falling back to command runner", "error", err)
		ps.failed = true
		return nil
	}
	tab.term = term
	ps.tabs = append(ps.tabs, tab)
	ps.active = len(ps.tabs) - 1
	return tab
}

// runScriptInNewTab starts command in a new shell tab, which waits at its
// prompt: typed into the active tab, it could go to a program running
// there, or join a half-typed command. It reports whether it started.
func (m *Model) runScriptInNewTab(s agent.Snapshot, command string) bool {
	tab := m.openPTYTab(s)
	if tab == nil || tab.term == nil {
		return false
	}
	// Send CR rather than LF: Enter in a terminal is '\r', which works in
	// POSIX PTYs (ICRNL / line editors) and is required by Windows ConPTY
	// (PowerShell / cmd.exe), where a bare '\n' does not submit the line.
	tab.term.Send([]byte(strings.TrimSpace(command) + "\r"))
	return true
}

func (m *Model) closePTYTab(sessionID string, idx int) {
	ps := m.ptyOf(sessionID)
	if idx < 0 || idx >= len(ps.tabs) {
		return
	}
	if ps.tabs[idx].term != nil {
		_ = ps.tabs[idx].term.Close()
	}
	ps.tabs = append(ps.tabs[:idx], ps.tabs[idx+1:]...)
	if ps.active >= len(ps.tabs) {
		ps.active = max(0, len(ps.tabs)-1)
	}
	if len(ps.tabs) == 0 {
		m.termOpen = false
	}
}

func (m *Model) activePTYTab(s agent.Snapshot) *ptyTab {
	ps := m.ptyOf(s.ID)
	if ps.failed {
		return nil
	}
	if len(ps.tabs) == 0 {
		return m.openPTYTab(s)
	}
	if ps.active < 0 || ps.active >= len(ps.tabs) {
		ps.active = 0
	}
	return ps.tabs[ps.active]
}

func (m *Model) usePTYDrawer(s agent.Snapshot) bool {
	if m.runShell != nil {
		return false
	}
	ps := m.ptyOf(s.ID)
	return !ps.failed
}

func (m *Model) ptyDrawerBody(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, drawerH float32) bool {
	if !m.usePTYDrawer(s) {
		return false
	}
	ps := m.ptyOf(s.ID)
	var tab *ptyTab
	if m.termOpen {
		tab = m.activePTYTab(s)
	} else if len(ps.tabs) > 0 {
		idx := ps.active
		if idx < 0 || idx >= len(ps.tabs) {
			idx = 0
		}
		tab = ps.tabs[idx]
	}
	if tab == nil || tab.term == nil {
		return false
	}
	scripts := m.projectScripts(s)

	ui.Column(c).Height(drawerH).Shrink(0).Background(tk.FillQuaternary).Children(func() {
		// Draggable top resize border so the user can make the PTY taller/shorter.
		resizer := ui.Box(c).Height(5).Shrink(0).Cursor(ui.CursorResizeNS).Background(tk.BorderSecondary)
		if _, dy, ok := resizer.Dragged(); ok {
			m.termDrawerH = clampF32(m.termDrawerH-dy, minPTYDrawerH, maxPTYDrawerH)
		}
		if resizer.DoubleClicked() {
			m.termDrawerH = defaultPTYDrawerH
		}

		// Multi-tab PTY header bar.
		ui.Row(c).Height(32).Shrink(0).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.SquareTerminal()).FontSize(13).TextColor(tk.TextSecondary).Shrink(0)
			for i, t := range ps.tabs {
				active := i == ps.active
				label := fmt.Sprintf("zsh %d", t.id)
				if title := strings.TrimSpace(t.term.Title()); title != "" && len([]rune(title)) <= 24 {
					label = title
				}
				chip := ui.Row(c.Key(ptyTabKey(fmt.Sprintf("%s:%d", s.ID, t.id)))).Gap(4).Padding(2, 6).Height(22).
					Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Shrink(0)
				if active {
					chip.Background(tk.BgElevated).Border(1, tk.BorderSecondary)
				}
				chip.Children(func() {
					btn := ui.ButtonBase(c).Label(label).Cursor(ui.CursorPointer)
					btn.Children(func() {
						txt := ui.Text(c, label).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
						if active {
							txt.TextColor(tk.Text).FontWeight(500)
						}
					})
					if btn.Clicked() {
						ps.active = i
						t.focus = true
					}
					if len(ps.tabs) > 1 {
						if action.ActionIcon(c, lucide.X(), small(locales.TerminalCloseTab())).Clicked() {
							m.closePTYTab(s.ID, i)
						}
					}
				})
			}
			if action.ActionIcon(c, lucide.Plus(), small(locales.TerminalNewTab())).Label(locales.TerminalNewTab()).Clicked() {
				m.openPTYTab(s)
			}
			ui.Spacer(c)
			if tab.exited {
				display.Tag(c, locales.TerminalExited(strconv.Itoa(tab.exitCode)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
				if action.Button(c, locales.TerminalRestart(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					m.closePTYTab(s.ID, ps.active)
					m.termOpen = true
					m.openPTYTab(s)
				}
			}
			if action.ActionIcon(c, lucide.Sparkles(), small(locales.TerminalFixWithAgent())).Label(locales.TerminalFixWithAgent()).Clicked() {
				m.sendPTYScreenToAgent(s, tab.term, true)
			}
			if action.ActionIcon(c, lucide.CornerDownLeft(), small(locales.TerminalQuoteScreen())).Label(locales.TerminalQuoteScreen()).Clicked() {
				m.sendPTYScreenToAgent(s, tab.term, false)
			}
			if action.ActionIcon(c, lucide.Trash2(), small(locales.TerminalClear())).Label(locales.TerminalClear()).Clicked() {
				tab.term.ClearScreen()
				tab.term.ClearScrollback()
			}
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.TerminalClose()).Clicked() {
				m.termOpen = false
			}
		})

		// Quick project scripts bar (sends directly into the active PTY shell).
		if len(scripts) > 0 {
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			ui.Row(c).Height(30).Shrink(0).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.TerminalScriptsLabel()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				for _, sc := range scripts {
					chip := ui.ButtonBase(c.Key(termScriptKey("pty:"+sc.Name+":"+sc.Command))).Label(sc.Name).
						Row().Gap(4).Padding(2, 8).Height(22).Radius(tk.BorderRadiusSM).
						Background(tk.BgElevated).Border(1, tk.BorderSecondary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if chip.Hovered() {
						chip.Background(tk.FillTertiary)
					}
					chip.Children(func() {
						ui.Icon(c, lucide.Play()).FontSize(10).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, sc.Name).FontSize(11).TextColor(tk.Text).SingleLine()
					})
					if chip.Clicked() {
						m.runQuickScript(s, sc.Command)
					}
				}
			})
		}

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// GPU-rendered Ghostty libghostty-vt terminal view.
		v := terminal.View(c.Key(ptyTabKey(fmt.Sprintf("view:%s:%d", s.ID, tab.id))), tab.term).Grow(1).Basis(0).MinHeight(0)
		if tab.focus {
			tab.focus = false
			v.AutoFocus()
		}
	})
	return true
}

func (m *Model) sendPTYScreenToAgent(s agent.Snapshot, term *terminal.Terminal, sendNow bool) {
	if term == nil {
		return
	}
	screen := trimTerminalScreen(term.Text())
	if screen == "" {
		return
	}
	var text string
	if sendNow {
		text = "Here is the recent output from the interactive terminal. Please inspect any errors and fix the root cause:\n\n```\n" + screen + "\n```\n"
		if err := m.core.Send(s.ID, text); err != nil {
			*m.draft(s.ID) = text
			m.focusComposer = true
			return
		}
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.TerminalFixSent(), Type: feedback.ToastSuccess})
		return
	}
	text = "Terminal output:\n```\n" + screen + "\n```\n"
	draft := m.draft(s.ID)
	if strings.TrimSpace(*draft) != "" {
		*draft = strings.TrimRight(*draft, "\n") + "\n\n" + text
	} else {
		*draft = text
	}
	m.focusComposer = true
}

func trimTerminalScreen(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	// Strip trailing empty lines from the VT grid.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 80 {
		lines = lines[len(lines)-80:]
	}
	out := strings.TrimSpace(strings.Join(lines, "\n"))
	if len(out) > maxTermQuoteLen {
		out = out[len(out)-maxTermQuoteLen:]
	}
	return out
}
