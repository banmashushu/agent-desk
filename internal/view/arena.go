package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/locales"
)

type arenaKey string

type arenaRun struct {
	provider  agent.Provider
	sessionID string
}

type arenaState struct {
	open     bool
	cwd      string
	prompt   string
	worktree bool
	picked   map[agent.Provider]bool
	starting bool
	problem  string
	runs     []arenaRun
	winnerID string
}

// OpenArena opens the Arena multi-engine parallel comparison modal. If a race
// is already active, it re-opens the live side-by-side comparison; otherwise it
// opens the setup form pre-filled with the current project and all engines.
func (m *Model) OpenArena() {
	if len(m.arena.runs) > 0 {
		m.arena.open = true
		return
	}
	cwd := m.lastCwd
	if s, ok := m.Selected(); ok && projectOf(s) != "" {
		cwd = projectOf(s)
	}
	if cwd == "" {
		cwd = m.home
	}
	picked := map[agent.Provider]bool{}
	for _, p := range m.core.Providers() {
		picked[p] = true
	}
	m.arena = arenaState{
		open:     true,
		cwd:      cwd,
		worktree: true,
		picked:   picked,
	}
}

func (m *Model) resetArena() {
	cwd := m.arena.cwd
	m.arena = arenaState{}
	if cwd != "" {
		m.lastCwd = cwd
	}
	m.OpenArena()
}

func (m *Model) arenaModal(c *ui.Context, tk *theme.Tokens) {
	if !m.arena.open {
		return
	}
	if len(m.arena.runs) == 0 {
		m.arenaSetupModal(c, tk)
		return
	}
	m.arenaCompareModal(c, tk)
}

func (m *Model) arenaSetupModal(c *ui.Context, tk *theme.Tokens) {
	providers := m.core.Providers()
	best, hasBest := m.bestQuotaProvider(providers)

	feedback.Modal(c, &m.arena.open, feedback.ModalProps{
		Title:    locales.ArenaTitle(),
		Width:    580,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			ui.Text(c, locales.ArenaDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

			formLabel(c, tk, locales.ArenaEngines())
			ui.Column(c).Gap(6).Children(func() {
				for _, p := range providers {
					checked := m.arena.picked[p]
					row := ui.Row(c.Key(arenaKey("pick:"+string(p)))).Padding(8, 12).Gap(8).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary)
					if checked {
						row.Border(1, tk.Primary).Background(tk.FillSecondary)
					}
					row.Children(func() {
						choice.Checkbox(c, &checked, "", choice.CheckboxProps{}).Label(providerName(p))
						m.arena.picked[p] = checked
						providerAvatar(c, tk, p, agent.StatusIdle, 22)
						ui.Text(c, providerName(p)).Grow(1).FontWeight(500).TextColor(tk.Text)
						m.quotaHintTag(c, p, best, hasBest)
					})
				}
			})

			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.NewSessionFolder())
				field.Input(c, &m.arena.cwd, field.InputProps{Placeholder: "/path/to/project"}).Label(locales.NewSessionFolder())
			})

			choice.Checkbox(c, &m.arena.worktree, locales.ArenaIsolateWorktree(), choice.CheckboxProps{})

			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.ArenaPrompt())
				field.TextArea(c, &m.arena.prompt, field.TextAreaProps{
					Placeholder: locales.ArenaPromptPlaceholder(),
					MinRows:     3,
					MaxRows:     8,
				}).Label(locales.ArenaPrompt())
			})

			if m.arena.starting {
				ui.Text(c, locales.ArenaStarting()).FontSize(tk.FontSizeSM).TextColor(tk.Primary)
			}
			if m.arena.problem != "" {
				ui.Text(c, m.arena.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}

			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Clicked() {
					m.arena.open = false
				}
				if action.Button(c, locales.ArenaStart(), action.ButtonProps{Variant: action.Primary}).Disabled(m.arena.starting).Clicked() {
					m.startArenaRace()
				}
			})
		})
	})
}

func (m *Model) startArenaRace() {
	if m.arena.starting {
		return
	}
	var chosen []agent.Provider
	for _, p := range m.core.Providers() {
		if m.arena.picked[p] {
			chosen = append(chosen, p)
		}
	}
	prompt := strings.TrimSpace(m.arena.prompt)
	if len(chosen) < 2 || prompt == "" {
		m.arena.problem = locales.ArenaNeedTwo()
		return
	}
	cwd := strings.TrimSpace(m.arena.cwd)
	if cwd == "" {
		cwd = m.home
	}
	var envVars []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		envVars = env.EnvList()
	}
	shortTitle := prompt
	if r := []rune(shortTitle); len(r) > 28 {
		shortTitle = string(r[:28]) + "…"
	}
	worktree := m.arena.worktree

	runAll := func() ([]arenaRun, error) {
		var runs []arenaRun
		for _, p := range chosen {
			perm := m.newSessionPermission(p)
			id, err := m.core.NewSession(app.NewSessionRequest{
				Provider:   p,
				Cwd:        cwd,
				Permission: perm,
				Worktree:   worktree,
				Env:        envVars,
			})
			if err != nil {
				return runs, err
			}
			_ = m.core.Rename(id, fmt.Sprintf("Arena · %s · %s", providerName(p), shortTitle))
			_ = m.core.Send(id, prompt)
			runs = append(runs, arenaRun{provider: p, sessionID: id})
		}
		return runs, nil
	}

	finish := func(runs []arenaRun, err error) {
		m.arena.starting = false
		if err != nil && len(runs) == 0 {
			slog.Warn("starting arena race failed", "error", err)
			m.arena.problem = createProblem(err)
			return
		}
		m.arena.problem = ""
		m.arena.runs = runs
		m.arena.winnerID = ""
		m.Refresh()
	}

	m.arena.starting = true
	m.arena.problem = ""
	if m.post == nil {
		runs, err := runAll()
		finish(runs, err)
		return
	}
	post := m.post
	m.background(func() {
		runs, err := runAll()
		post(func() { finish(runs, err) })
	})
}

func (m *Model) arenaCompareModal(c *ui.Context, tk *theme.Tokens) {
	modalW, modalH := m.arenaBox.resolve(c, 1300, 620)
	feedback.Modal(c, &m.arena.open, feedback.ModalProps{
		Title:    locales.ArenaTitle(),
		Width:    modalW,
		NoFooter: true,
	}, func() {
		m.arenaBox.resizeChrome(c, tk, modalW, modalH, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				// Top bar: prompt summary + New Race.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(6, 10).Radius(tk.BorderRadius).
					Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
					ui.Icon(c, lucide.Swords()).FontSize(14).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, m.arena.prompt).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).SingleLine()
					if action.Button(c, locales.ArenaNewRace(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						m.resetArena()
					}
				})

				// Equal-width competitor columns side by side.
				ui.Row(c).Grow(1).Basis(0).MinHeight(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
					for _, r := range m.arena.runs {
						m.arenaColumn(c, tk, r)
					}
				})
			})
		})
	})
}

func (m *Model) arenaColumn(c *ui.Context, tk *theme.Tokens, r arenaRun) {
	s, ok := m.session(r.sessionID)
	isWinner := m.arena.winnerID != "" && m.arena.winnerID == r.sessionID
	border := tk.BorderSecondary
	if isWinner {
		border = tk.SuccessBorder
	}
	ui.Column(c.Key(arenaKey("col:"+r.sessionID))).Grow(1).Basis(0).MinWidth(0).Padding(10).Gap(8).
		Radius(tk.BorderRadius).Border(1, border).Background(tk.FillQuaternary).Children(func() {
		// Header: brand icon + name + status + winner badge.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			status := agent.StatusIdle
			if ok {
				status = s.Status
			}
			providerAvatar(c, tk, r.provider, status, 24)
			ui.Text(c, providerName(r.provider)).FontWeight(600).TextColor(tk.Text).Shrink(0)
			if ok {
				display.Tag(c, statusLabel(s.Status), display.TagProps{Size: theme.Small, Color: statusTagColor(s.Status)}).Shrink(0)
			}
			ui.Spacer(c)
			if isWinner {
				display.Tag(c, locales.ArenaWinnerBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
			}
		})

		if !ok {
			ui.Text(c, locales.ChatEmptySession()).FontSize(12).TextColor(tk.TextDescription)
			return
		}

		// Metadata strip: branch + live steps + changed file counts.
		res := m.core.Changes(s)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if branch, _, _ := liveBranchOf(s, res); branch != "" {
				display.Tag(c, branch, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if len(s.Steps) > 0 {
				done := 0
				for _, st := range s.Steps {
					if st.Status == agent.StepDone {
						done++
					}
				}
				display.Tag(c, locales.StepsProgress(strconv.Itoa(done), strconv.Itoa(len(s.Steps))), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if res.State == changes.Ready && len(res.Changes.Files) > 0 {
				added, deleted := 0, 0
				for _, f := range res.Changes.Files {
					added += f.Added
					deleted += f.Deleted
				}
				summary := fmt.Sprintf("%s (+%d −%d)", locales.ArenaFilesChanged(strconv.Itoa(len(res.Changes.Files))), added, deleted)
				btn := ui.ButtonBase(c).Label("Diff " + s.ID).Padding(2, 6).Radius(tk.BorderRadiusSM).Background(tk.BgElevated).Cursor(ui.CursorPointer)
				btn.Children(func() {
					ui.Text(c, summary).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine()
				})
				if btn.Clicked() {
					m.arena.open = false
					m.Select(s.ID)
					m.showSession()
					m.openDiffModal(res.Changes.Files)
				}
			}
		})

		// Live output preview (recent assistant messages & live stream).
		ui.Scroll(c).Grow(1).Basis(0).Padding(8).Gap(6).Radius(tk.BorderRadiusSM).Background(tk.BgElevated).Children(func() {
			rows := s.Items
			if s.Live != nil {
				rows = append(rows[:len(rows):len(rows)], *s.Live)
			}
			shown := 0
			for _, it := range rows {
				switch it.Kind {
				case agent.ItemAgent:
					if strings.TrimSpace(it.Text) != "" {
						ui.Text(c, it.Text).FontSize(12).TextColor(tk.Text).Selectable()
						shown++
					}
				case agent.ItemTool:
					if it.Title != "" {
						ui.Text(c, "▸ "+it.Title).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
						shown++
					}
				}
			}
			if shown == 0 {
				ui.Text(c, locales.StatusWorking()).FontSize(12).TextColor(tk.TextDescription)
			}
		})

		// Footer actions: Open Session + Pick Winner.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.ArenaOpenSession(), action.ButtonProps{Size: theme.Small}).
				Label(locales.ArenaOpenSession() + " " + s.ID).Clicked() {
				m.arena.open = false
				m.Select(s.ID)
				m.showSession()
			}
			ui.Spacer(c)
			if action.Button(c, locales.ArenaPickWinner(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
				Label(locales.ArenaPickWinner() + " " + s.ID).Disabled(s.Status.Busy()).Clicked() {
				m.pickArenaWinner(r)
			}
		})
	})
}

func (m *Model) pickArenaWinner(winner arenaRun) {
	m.arena.winnerID = winner.sessionID
	archived := 0
	for _, r := range m.arena.runs {
		if r.sessionID == winner.sessionID {
			continue
		}
		if s, ok := m.session(r.sessionID); ok && !s.Status.Busy() {
			if err := m.core.Archive(s.ID); err == nil {
				archived++
			}
		}
	}
	m.arena.open = false
	m.Refresh()
	m.Select(winner.sessionID)
	m.showSession()
	m.toast(feedback.ToastProps{
		Title: locales.ArenaWinnerPicked(providerName(winner.provider), strconv.Itoa(archived)),
		Type:  feedback.ToastSuccess,
	})
}
