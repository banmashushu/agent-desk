package view

import (
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// QuickAskHooks wires the Spotlight-style Quick Ask floating window back to
// the desktop shell.
type QuickAskHooks struct {
	Close       func()
	OpenMain    func()
	OpenSession func(id string)
}

type quickAskKey string

type quickAskState struct {
	provider   agent.Provider
	cwd        string
	prompt     string
	launching  bool
	problem    string
	focusInput bool
	input      ui.Handle
}

// PrepareQuickAsk initializes the Spotlight Quick Ask form with the most
// relevant project directory and highest-quota available engine.
func (m *Model) PrepareQuickAsk() {
	m.Refresh()
	providers := m.core.Providers()
	p := m.quickAsk.provider
	if !p.Valid() || !containsProvider(providers, p) {
		if best, ok := m.bestQuotaProvider(providers); ok {
			p = best
		} else if len(providers) > 0 {
			p = providers[0]
		} else {
			p = agent.Claude
		}
	}
	cwd := m.quickAsk.cwd
	if cwd == "" {
		if s, ok := m.Selected(); ok && projectOf(s) != "" {
			cwd = projectOf(s)
		} else if m.lastCwd != "" {
			cwd = m.lastCwd
		} else {
			cwd = m.home
		}
	}
	m.quickAsk.provider = p
	m.quickAsk.cwd = cwd
	m.quickAsk.problem = ""
	m.quickAsk.launching = false
	m.quickAsk.focusInput = true
}

func containsProvider(list []agent.Provider, p agent.Provider) bool {
	for _, x := range list {
		if x == p {
			return true
		}
	}
	return false
}

// QuickAskView renders the frameless macOS Spotlight-style floating Quick Ask
// overlay: 1-click pending approvals, engine selector with quota badges,
// project folder selector, and Enter-to-launch prompt box.
func (m *Model) QuickAskView(c *ui.Context, hooks QuickAskHooks) {
	theme.Apply(c)
	tk := theme.TokensOf(c)

	if c.Shortcut(0, ui.KeyEscape) && hooks.Close != nil {
		hooks.Close()
		return
	}

	c.Root().Background(ui.Transparent)
	root := ui.Column(c).Fill().Padding(14).Gap(10).Radius(16)
	if !c.Vibrancy() {
		root.Background(tk.BgElevated).Border(1, tk.BorderSecondary)
	}
	root.Children(func() {
		// Header: engine pills + Open Main Window + Close.
		providers := m.core.Providers()
		best, hasBest := m.bestQuotaProvider(providers)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).DragWindow().Children(func() {
			for _, p := range providers {
				selected := m.quickAsk.provider == p
				pill := ui.ButtonBase(c.Key(quickAskKey("p:"+string(p)))).Label(providerName(p)).
					Row().Gap(6).Padding(4, 10).Height(28).Radius(14).AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Border(1, tk.BorderSecondary).Background(tk.FillQuaternary)
				if selected {
					pill.Border(1, tk.Primary).Background(tk.FillSecondary)
				}
				pill.Children(func() {
					providerAvatar(c, tk, p, agent.StatusIdle, 18)
					ui.Text(c, providerName(p)).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
					if hasBest && p == best {
						display.Tag(c, "★", display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
					}
				})
				if pill.Clicked() {
					m.quickAsk.provider = p
				}
			}
			ui.Spacer(c)
			if hooks.OpenMain != nil {
				if action.Button(c, locales.QuickAskOpenMain(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					hooks.OpenMain()
				}
			}
			if hooks.Close != nil {
				if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
					hooks.Close()
				}
			}
		})

		// Project folder row with recent-project quick chips.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, lucide.Folder()).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
			field.Input(c, &m.quickAsk.cwd, field.InputProps{
				Size:        theme.Small,
				Placeholder: "/path/to/project",
			}).Grow(1).Label(locales.NewSessionFolder())
			for _, proj := range m.recentProjects(3) {
				if proj == m.quickAsk.cwd {
					continue
				}
				base := filepath.Base(proj)
				chip := ui.ButtonBase(c.Key(quickAskKey("dir:"+proj))).Label(base).
					Padding(2, 8).Height(22).Radius(tk.BorderRadiusSM).
					Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
				if chip.Hovered() {
					chip.Background(tk.FillTertiary)
				}
				chip.Children(func() {
					ui.Text(c, base).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
				})
				if chip.Clicked() {
					m.quickAsk.cwd = proj
				}
			}
		})

		// Main prompt box (Enter launches immediately; Shift+Enter inserts newline).
		area := field.TextArea(c, &m.quickAsk.prompt, field.TextAreaProps{
			Placeholder: locales.QuickAskPlaceholder(),
			MinRows:     3,
			MaxRows:     6,
		}).Bind(&m.quickAsk.input).Label(locales.QuickAskTitle()).FontSize(14).LineHeight(1.45).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Mods == 0 && k.Key == ui.KeyEscape && hooks.Close != nil {
					hooks.Close()
					return true
				}
				if k.Mods == 0 && k.Key == ui.KeyEnter {
					m.quickAsk.prompt = k.Text()
					m.launchQuickAsk(hooks)
					return true
				}
				return false
			})
		if m.quickAsk.focusInput {
			m.quickAsk.focusInput = false
			m.quickAsk.input.Focus(c)
			_ = area
		}

		// Inline waiting approvals banner if any session is waiting on the user.
		if waiting, _ := waitingSessions(m.sessions); len(waiting) > 0 {
			ui.Scroll(c).MaxHeight(120).Gap(6).Children(func() {
				for _, s := range waiting {
					for _, ap := range s.Approvals {
						m.approvalCard(c.Key(approvalKey("qa:"+ap.ID)), tk, s.ID, ap)
					}
				}
			})
		}

		if m.quickAsk.problem != "" {
			ui.Text(c, m.quickAsk.problem).FontSize(12).TextColor(tk.ErrorText)
		}

		// Footer action bar.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, "⌥Space · Enter 派发 · Esc 关闭").FontSize(11).TextColor(tk.TextDescription)
			ui.Spacer(c)
			if action.Button(c, locales.QuickAskSend(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(m.quickAsk.launching || strings.TrimSpace(m.quickAsk.prompt) == "").Clicked() {
				m.launchQuickAsk(hooks)
			}
		})
	})
}

func (m *Model) recentProjects(limit int) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range m.sessions {
		p := projectOf(s)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (m *Model) launchQuickAsk(hooks QuickAskHooks) {
	if m.quickAsk.launching {
		return
	}
	prompt := strings.TrimSpace(m.quickAsk.prompt)
	if prompt == "" {
		return
	}
	p := m.quickAsk.provider
	if !p.Valid() {
		p = agent.Claude
	}
	cwd := strings.TrimSpace(m.quickAsk.cwd)
	if cwd == "" {
		cwd = m.home
	}
	var envVars []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		envVars = env.EnvList()
	}
	perm := m.newSessionPermission(p)

	run := func() (string, error) {
		id, err := m.core.NewSession(app.NewSessionRequest{
			Provider:   p,
			Cwd:        cwd,
			Permission: perm,
			Env:        envVars,
		})
		if err != nil {
			return "", err
		}
		if err := m.core.Send(id, prompt); err != nil {
			return id, err
		}
		return id, nil
	}

	finish := func(id string, err error) {
		m.quickAsk.launching = false
		if err != nil {
			slog.Warn("quick ask launch failed", "error", err)
			m.quickAsk.problem = createProblem(err)
			return
		}
		m.quickAsk.prompt = ""
		m.quickAsk.problem = ""
		m.lastCwd = cwd
		m.Refresh()
		m.toast(feedback.ToastProps{
			Title: locales.QuickAskLaunched(providerName(p), filepath.Base(cwd)),
			Type:  feedback.ToastSuccess,
		})
		if hooks.OpenSession != nil {
			hooks.OpenSession(id)
		} else if hooks.Close != nil {
			hooks.Close()
		}
	}

	m.quickAsk.launching = true
	m.quickAsk.problem = ""
	if m.post == nil {
		id, err := run()
		finish(id, err)
		return
	}
	post := m.post
	m.background(func() {
		id, err := run()
		post(func() { finish(id, err) })
	})
}
