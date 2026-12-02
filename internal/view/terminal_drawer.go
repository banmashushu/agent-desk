package view

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const (
	maxTermLines    = 500
	maxTermQuoteLen = 6000
	termDrawerH     = 210
)

type termState struct {
	cmd        string
	lines      []string
	running    bool
	cancel     context.CancelFunc
	lastCmd    string
	lastOut    strings.Builder
	exitCode   int
	hasRan     bool
	history    []string
	histIdx    int
	input      ui.Handle
	focusInput bool
}

// ToggleTerminal shows or hides the built-in shell drawer for the current session.
func (m *Model) ToggleTerminal() {
	m.termOpen = !m.termOpen
	if m.termOpen {
		if s, ok := m.Selected(); ok {
			m.termOf(s.ID).focusInput = true
		}
	}
}

func (m *Model) termOf(sessionID string) *termState {
	if m.terms == nil {
		m.terms = map[string]*termState{}
	}
	st, ok := m.terms[sessionID]
	if !ok {
		st = &termState{}
		m.terms[sessionID] = st
	}
	return st
}

func (m *Model) runTermCommand(s agent.Snapshot, raw string) {
	cmdStr := strings.TrimSpace(raw)
	if cmdStr == "" {
		return
	}
	st := m.termOf(s.ID)
	if st.running {
		return
	}
	st.cmd = ""
	st.lastCmd = cmdStr
	st.lastOut.Reset()
	st.hasRan = true
	st.exitCode = 0
	if len(st.history) == 0 || st.history[len(st.history)-1] != cmdStr {
		st.history = append(st.history, cmdStr)
	}
	st.histIdx = len(st.history)
	st.appendLine("$ " + cmdStr)

	var extraEnv []string
	if env, ok := m.environmentFor(projectOf(s)); ok {
		extraEnv = env.EnvList()
	}

	ctx, cancel := context.WithCancel(context.Background())
	st.running = true
	st.cancel = cancel

	post := m.post
	run := func(onLine func(string)) int {
		if m.runShell != nil {
			return m.runShell(ctx, s.Cwd, cmdStr, extraEnv, onLine)
		}
		return execShellCommand(ctx, s.Cwd, cmdStr, extraEnv, onLine)
	}

	if post == nil {
		code := run(func(line string) { st.recordOutput(line) })
		st.finishRun(code)
		return
	}

	m.background(func() {
		var pending []string
		flush := func() {
			if len(pending) == 0 {
				return
			}
			batch := pending
			pending = nil
			post(func() {
				for _, l := range batch {
					st.recordOutput(l)
				}
			})
		}
		lastFlush := time.Now()
		code := run(func(line string) {
			pending = append(pending, line)
			if len(pending) >= 16 || time.Since(lastFlush) >= 40*time.Millisecond {
				flush()
				lastFlush = time.Now()
			}
		})
		flush()
		post(func() { st.finishRun(code) })
	})
}

func (st *termState) appendLine(line string) {
	st.lines = append(st.lines, line)
	if len(st.lines) > maxTermLines {
		st.lines = st.lines[len(st.lines)-maxTermLines:]
	}
}

func (st *termState) recordOutput(line string) {
	st.appendLine(line)
	if st.lastOut.Len() < maxTermQuoteLen {
		if st.lastOut.Len() > 0 {
			st.lastOut.WriteByte('\n')
		}
		rem := maxTermQuoteLen - st.lastOut.Len()
		if len(line) > rem {
			st.lastOut.WriteString(line[:rem])
		} else {
			st.lastOut.WriteString(line)
		}
	}
}

func (st *termState) finishRun(code int) {
	st.running = false
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.exitCode = code
	if code != 0 {
		st.appendLine(fmt.Sprintf("[exit %d]", code))
	}
}

func (st *termState) stop() {
	if st.cancel != nil {
		st.cancel()
	}
}

func execShellCommand(ctx context.Context, dir, command string, extraEnv []string, onLine func(string)) int {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		if ps, err := exec.LookPath("powershell.exe"); err == nil {
			cmd = exec.CommandContext(ctx, ps, "-NoProfile", "-Command", command)
		} else {
			cmd = exec.CommandContext(ctx, "cmd.exe", "/C", command)
		}
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.CommandContext(ctx, shell, "-c", command)
	}
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		onLine(err.Error())
		return 1
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 1
}

func (m *Model) quoteTerminalToComposer(s agent.Snapshot) {
	st := m.termOf(s.ID)
	if !st.hasRan || st.lastCmd == "" {
		return
	}
	out := strings.TrimSpace(st.lastOut.String())
	var b strings.Builder
	fmt.Fprintf(&b, "Ran `%s` (exit %d):\n```", st.lastCmd, st.exitCode)
	if out != "" {
		b.WriteByte('\n')
		b.WriteString(out)
		b.WriteByte('\n')
	}
	b.WriteString("```\n")
	draft := m.draft(s.ID)
	if strings.TrimSpace(*draft) != "" {
		*draft = strings.TrimRight(*draft, "\n") + "\n\n" + b.String()
	} else {
		*draft = b.String()
	}
	m.focusComposer = true
}

// runQuickScript runs a project script: in a shell tab of its own, where
// the terminal is interactive, or else in the command runner.
func (m *Model) runQuickScript(s agent.Snapshot, command string) {
	m.termOpen = true
	if m.usePTYDrawer(s) && m.runScriptInNewTab(s, command) {
		return
	}
	m.runTermCommand(s, command)
}

func (m *Model) sendTerminalFailureToAgent(s agent.Snapshot) {
	st := m.termOf(s.ID)
	if !st.hasRan || st.lastCmd == "" {
		return
	}
	out := strings.TrimSpace(st.lastOut.String())
	var b strings.Builder
	fmt.Fprintf(&b, "The project command `%s` failed with exit code %d. Please inspect the error below and fix the root cause:\n\n```", st.lastCmd, st.exitCode)
	if out != "" {
		b.WriteByte('\n')
		b.WriteString(out)
		b.WriteByte('\n')
	}
	b.WriteString("```\n")
	if err := m.core.Send(s.ID, b.String()); err != nil {
		slog.Warn("sending terminal failure to agent failed", "error", err)
		*m.draft(s.ID) = b.String()
		m.focusComposer = true
		return
	}
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.TerminalFixSent(), Type: feedback.ToastSuccess})
}

type termScriptKey string

// terminalDrawer slides the built-in shell up under the composer while
// termOpen is set, and back down after.
func (m *Model) terminalDrawer(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	usePTY := m.usePTYDrawer(s)
	var drawerH float32
	if usePTY {
		if m.termDrawerH <= 0 {
			m.termDrawerH = defaultPTYDrawerH
		}
		drawerH = m.termDrawerH
	} else {
		drawerH = float32(termDrawerH)
		if m.termOpen && len(m.projectScripts(s)) > 0 {
			drawerH += 30
		}
	}
	drawerH = linger(m, "terminalHeight", drawerH, m.termOpen) // as it was, on the way down
	slideUp(c, "terminal", m.termOpen, drawerH, func() {
		if usePTY && m.ptyDrawerBody(c, tk, s, drawerH) {
			return
		}
		m.terminalBody(c, tk, s, drawerH)
	})
}

func (m *Model) terminalBody(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, drawerH float32) {
	st := m.termOf(s.ID)
	if m.termOpen && st.focusInput {
		st.focusInput = false
		st.input.Focus(c)
	}
	scripts := m.projectScripts(s)
	ui.Column(c).Height(drawerH).Shrink(0).Background(tk.FillQuaternary).Children(func() {
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		// Drawer header bar.
		ui.Row(c).Height(32).Shrink(0).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.SquareTerminal()).FontSize(13).TextColor(tk.TextSecondary)
			ui.Text(c, locales.TerminalTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text)
			ui.Text(c, s.Cwd).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			if st.running {
				display.Tag(c, locales.StatusWorking(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				if action.ActionIcon(c, lucide.Square(), small(locales.ComposerStop())).Label(locales.TerminalStop()).Clicked() {
					st.stop()
				}
			} else if st.hasRan && st.lastCmd != "" {
				if st.exitCode != 0 {
					display.Tag(c, locales.TerminalExitBadge(strconv.Itoa(st.exitCode)), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
					if action.Button(c, locales.TerminalFixWithAgent(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Shrink(0).Clicked() {
						m.sendTerminalFailureToAgent(s)
					}
				}
				if action.ActionIcon(c, lucide.CornerDownLeft(), small(locales.TerminalSendToAgent())).Label(locales.TerminalSendToAgent()).Clicked() {
					m.quoteTerminalToComposer(s)
				}
			}
			if len(st.lines) > 0 && !st.running {
				if action.ActionIcon(c, lucide.Trash2(), small(locales.TerminalClear())).Label(locales.TerminalClear()).Clicked() {
					st.lines = nil
					st.lastOut.Reset()
					st.hasRan = false
				}
			}
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.TerminalClose()).Clicked() {
				m.termOpen = false
			}
		})
		if len(scripts) > 0 {
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			ui.Row(c).Height(30).Shrink(0).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.TerminalScriptsLabel()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				for _, sc := range scripts {
					chip := ui.ButtonBase(c.Key(termScriptKey(sc.Name+":"+sc.Command))).Label(sc.Name).
						Row().Gap(4).Padding(2, 8).Height(22).Radius(tk.BorderRadiusSM).
						Background(tk.BgElevated).Border(1, tk.BorderSecondary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if st.running {
						chip.Disabled(true)
					} else if chip.Hovered() {
						chip.Background(tk.FillTertiary)
					}
					chip.Children(func() {
						ui.Icon(c, lucide.Play()).FontSize(10).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, sc.Name).FontSize(11).TextColor(tk.Text).SingleLine()
					})
					if chip.Clicked() && !st.running {
						m.runTermCommand(s, sc.Command)
					}
				}
			})
		}
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// Scrollable monospace output area.
		ui.Scroll(c).Grow(1).Basis(0).Padding(6, 12).Gap(1).Children(func() {
			if len(st.lines) == 0 {
				ui.Text(c, locales.TerminalHint()).Font("monospace").FontSize(11).TextColor(tk.TextDescription)
				return
			}
			for _, line := range st.lines {
				color := tk.TextSecondary
				if strings.HasPrefix(line, "$ ") {
					color = tk.Text
				} else if strings.HasPrefix(line, "[exit ") {
					color = tk.ErrorText
				}
				ui.Text(c, line).Font("monospace").FontSize(11).TextColor(color).Selectable()
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		// Command prompt bar.
		ui.Row(c).Padding(6, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "$").Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Primary)
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c, &st.cmd, field.InputProps{
					Placeholder: locales.TerminalPlaceholder(),
					Size:        theme.Small,
					Variant:     field.InputBorderless,
				}).Bind(&st.input).Label(locales.TerminalPlaceholder()).OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyEnter:
						m.runTermCommand(s, k.Text())
						return true
					case ui.KeyUp:
						if len(st.history) > 0 && st.histIdx > 0 {
							st.histIdx--
							st.cmd = st.history[st.histIdx]
							k.SetText(st.cmd)
							return true
						}
					case ui.KeyDown:
						if st.histIdx < len(st.history)-1 {
							st.histIdx++
							st.cmd = st.history[st.histIdx]
							k.SetText(st.cmd)
							return true
						} else if st.histIdx == len(st.history)-1 {
							st.histIdx = len(st.history)
							st.cmd = ""
							k.SetText("")
							return true
						}
					}
					return false
				})
			})
			if action.Button(c, locales.TerminalRun(), action.ButtonProps{Size: theme.Small}).Disabled(st.running || strings.TrimSpace(st.cmd) == "").Clicked() {
				m.runTermCommand(s, st.cmd)
			}
		})
	})
}
