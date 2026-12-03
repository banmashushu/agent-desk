package view

import (
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	onboardingModalWidth = 660
	onboardingStepCount  = 4
)

type (
	onboardingStepKey string
	onboardingToolKey string
)

type onboardingState struct {
	open    bool
	step    int
	wasOpen bool
}

// OpenOnboarding opens the interactive Getting Started guide at step 1.
func (m *Model) OpenOnboarding() {
	m.onboarding = onboardingState{open: true, step: 0, wasOpen: true}
}

// MaybeOpenOnboarding opens the Getting Started guide on first launch when the
// user has not completed/dismissed onboarding yet and has no existing sessions.
func (m *Model) MaybeOpenOnboarding() {
	if len(m.sessions) > 0 {
		return
	}
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		if m.settings.hooks.Store.Get().OnboardingDone {
			return
		}
	}
	m.OpenOnboarding()
}

func (m *Model) finishOnboarding(openNew bool) {
	m.onboarding.open = false
	m.markOnboardingDone()
	if openNew {
		m.showSession()
		m.openNewSession()
	}
}

func (m *Model) markOnboardingDone() {
	m.onboarding.wasOpen = false
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return
	}
	cur := m.settings.hooks.Store.Get()
	if cur.OnboardingDone {
		return
	}
	cur.OnboardingDone = true
	m.saveChoices(cur)
}

func (m *Model) onboardingModal(c *ui.Context, tk *theme.Tokens) {
	feedback.Modal(c, &m.onboarding.open, feedback.ModalProps{
		Title:    locales.OnboardingTitle(),
		Width:    onboardingModalWidth,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(14).Children(func() {
			m.onboardingStepper(c, tk)
			ui.Scroll(c).MaxHeight(400).Gap(12).Children(func() {
				switch m.onboarding.step {
				case 0:
					m.onboardingStepWelcome(c, tk)
				case 1:
					m.onboardingStepSession(c, tk)
				case 2:
					m.onboardingStepReview(c, tk)
				default:
					m.onboardingStepPower(c, tk)
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			m.onboardingFooter(c, tk)
		})
	})
	if m.onboarding.wasOpen && !m.onboarding.open {
		m.markOnboardingDone()
	}
}

func (m *Model) onboardingStepper(c *ui.Context, tk *theme.Tokens) {
	labels := []string{
		locales.OnboardingStep1(),
		locales.OnboardingStep2(),
		locales.OnboardingStep3(),
		locales.OnboardingStep4(),
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		for i, label := range labels {
			idx := i
			active := m.onboarding.step == idx
			done := idx < m.onboarding.step
			pill := ui.ButtonBase(c.Key(onboardingStepKey(strconv.Itoa(idx)))).Label(label).
				Row().Grow(1).Basis(0).MinWidth(0).Height(30).Padding(0, 8).Gap(5).
				AlignItems(ui.Center).Justify(ui.Center).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
			switch {
			case active:
				pill.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
			case pill.Hovered():
				pill.Background(tk.FillTertiary).Border(1, tk.BorderSecondary)
			default:
				pill.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
			}
			pill.Children(func() {
				if done {
					ui.Icon(c, lucide.Check()).FontSize(12).TextColor(tk.SuccessText).Shrink(0)
				}
				col := tk.TextSecondary
				if active {
					col = tk.Primary
				}
				txt := ui.Text(c, label).FontSize(12).TextColor(col).SingleLine()
				if active {
					txt.FontWeight(600)
				}
			})
			if pill.Clicked() {
				m.onboarding.step = idx
			}
		}
	})
}

func (m *Model) onboardingStepWelcome(c *ui.Context, tk *theme.Tokens) {
	// Hero card introducing Agent Desk.
	ui.Row(c).Padding(14, 16).Gap(14).AlignItems(ui.Center).Radius(tk.BorderRadiusLG).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Box(c).Size(44, 44).Shrink(0).Radius(tk.BorderRadius).Background(tk.PrimaryBg).
			Border(1, tk.PrimaryBorder).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, lucide.Rocket()).FontSize(22).TextColor(tk.Primary)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, locales.OnboardingWelcomeHeadline()).FontSize(15).FontWeight(600).TextColor(tk.Text)
			ui.Text(c, locales.OnboardingWelcomeDesc()).FontSize(12).TextColor(tk.TextSecondary)
		})
	})

	// Live CLI detection checklist.
	var tools config.Tools
	var extraAgents []agent.ProviderInfo
	if m.settings.hooks != nil {
		tools = m.settings.hooks.InUse
		if m.settings.hooks.Agents.List != nil {
			for _, a := range m.settings.hooks.Agents.List() {
				if a.Enabled && a.Binary != "" {
					extraAgents = append(extraAgents, a)
				}
			}
		}
	}
	hasAgentCLI := tools.Claude != "" || tools.Codex != "" || tools.Antigravity != "" || len(extraAgents) > 0

	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, locales.OnboardingCliTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(1)
			if m.settings.hooks != nil {
				if action.Button(c, locales.OnboardingCliConfigure(), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					m.onboarding.open = false
					m.markOnboardingDone()
					m.OpenSettings()
				}
			}
		})

		type toolEntry struct {
			id      string
			name    string
			path    string
			install string
			prov    agent.Provider
			isGit   bool
		}
		entries := []toolEntry{
			{id: "claude", name: "Claude Code", path: tools.Claude, install: "npm i -g @anthropic-ai/claude-code", prov: agent.Claude},
			{id: "codex", name: "Codex CLI", path: tools.Codex, install: "npm i -g @openai/codex", prov: agent.Codex},
			{id: "agy", name: "Antigravity (agy)", path: tools.Antigravity, install: "agy", prov: agent.Antigravity},
			{id: "git", name: "Git", path: tools.Git, install: "git --version", isGit: true},
		}

		ui.Column(c).Gap(6).Children(func() {
			for _, e := range entries {
				entry := e
				ui.Row(c.Key(onboardingToolKey(entry.id))).Padding(8, 10).Gap(10).AlignItems(ui.Center).
					Radius(tk.BorderRadius).Background(tk.BgElevated).Border(1, tk.BorderSecondary).Children(func() {
					if entry.isGit {
						ui.Box(c).Size(26, 26).Shrink(0).Radius(7).Background(tk.FillTertiary).
							AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							ui.Icon(c, lucide.GitBranch()).FontSize(14).TextColor(tk.TextSecondary)
						})
					} else {
						providerAvatar(c, tk, entry.prov, agent.StatusIdle, 26)
					}
					ui.Text(c, entry.name).FontSize(13).FontWeight(500).TextColor(tk.Text).Shrink(0)
					if entry.path != "" {
						display.Tag(c, locales.OnboardingCliReady(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagSuccess,
						}).Shrink(0)
						ui.Spacer(c)
						short := filepath.Base(entry.path)
						if dir := filepath.Base(filepath.Dir(entry.path)); dir != "" && dir != "." && dir != "/" {
							short = dir + "/" + short
						}
						pathText := ui.Text(c, short).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(1).MinWidth(0)
						overlay.Tooltip(c, pathText, entry.path, overlay.TooltipProps{})
					} else {
						display.Tag(c, locales.OnboardingCliMissing(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagWarning,
						}).Shrink(0)
						ui.Spacer(c)
						if entry.install != "" {
							copyBtn := ui.ButtonBase(c.Key(onboardingToolKey("copy:"+entry.id))).Label(entry.install).
								Row().Gap(4).Padding(3, 7).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
								Background(tk.FillQuaternary).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
							if copyBtn.Hovered() {
								copyBtn.Background(tk.FillTertiary)
							}
							copyBtn.Children(func() {
								ui.Text(c, entry.install).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Shrink(1).MinWidth(0)
								ui.Icon(c, lucide.Copy()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
							})
							if copyBtn.Clicked() {
								c.WriteClipboard(entry.install)
								feedback.ShowToast(c, feedback.ToastProps{Title: locales.OnboardingCliInstallCopied(), Type: feedback.ToastSuccess})
							}
						}
					}
				})
			}
		})

		if len(extraAgents) > 0 {
			ui.Text(c, locales.OnboardingExtraAgents()).FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary)
			ui.Column(c).Gap(6).Children(func() {
				for _, extra := range extraAgents {
					a := extra
					ui.Row(c.Key(onboardingToolKey("extra:"+string(a.ID)))).Padding(8, 10).Gap(10).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Background(tk.BgElevated).Border(1, tk.BorderSecondary).Children(func() {
						providerAvatar(c, tk, a.ID, agent.StatusIdle, 26)
						ui.Text(c, a.Name).FontSize(13).FontWeight(500).TextColor(tk.Text).Shrink(0)
						display.Tag(c, locales.OnboardingCliReady(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagSuccess,
						}).Shrink(0)
						display.Tag(c, protocolTagLabel(a.Protocol), display.TagProps{
							Size: theme.Small,
						}).Shrink(0)
						ui.Spacer(c)
						short := compactBinaryPath(a.Binary)
						pathText := ui.Text(c, short).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(1).MinWidth(0)
						overlay.Tooltip(c, pathText, a.Binary, overlay.TooltipProps{})
					})
				}
			})
		}

		if !hasAgentCLI && m.settings.hooks != nil {
			ui.Row(c).Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadius).
				Background(tk.WarningBg).Border(1, tk.WarningBorder).Children(func() {
				ui.Icon(c, lucide.TriangleAlert()).FontSize(15).TextColor(tk.WarningText).Shrink(0)
				ui.Text(c, locales.OnboardingCliNoneWarning()).FontSize(12).TextColor(tk.TextSecondary).Grow(1).MinWidth(0)
			})
		}
	})
}

func (m *Model) onboardingStepSession(c *ui.Context, tk *theme.Tokens) {
	ui.Text(c, locales.OnboardingSessionHeadline()).FontSize(15).FontWeight(600).TextColor(tk.Text)
	onboardingFeatureCard(c, tk, lucide.SquarePen(), locales.OnboardingSessionCard1Title(), locales.OnboardingSessionCard1Desc())
	onboardingFeatureCard(c, tk, lucide.GitBranch(), locales.OnboardingSessionCard2Title(), locales.OnboardingSessionCard2Desc())
	onboardingFeatureCard(c, tk, lucide.Sparkles(), locales.OnboardingSessionCard3Title(), locales.OnboardingSessionCard3Desc())
	ui.Row(c).Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		if action.Button(c, locales.OnboardingQuickNewSession(), action.ButtonProps{
			Size: theme.Small,
		}).Clicked() {
			m.finishOnboarding(true)
		}
		if action.Button(c, locales.OnboardingQuickImport(), action.ButtonProps{
			Size: theme.Small,
		}).Clicked() {
			m.onboarding.open = false
			m.markOnboardingDone()
			m.openImportDialog()
		}
	})
}

func (m *Model) onboardingStepReview(c *ui.Context, tk *theme.Tokens) {
	ui.Text(c, locales.OnboardingReviewHeadline()).FontSize(15).FontWeight(600).TextColor(tk.Text)
	onboardingFeatureCard(c, tk, lucide.ShieldCheck(), locales.OnboardingReviewCard1Title(), locales.OnboardingReviewCard1Desc())
	onboardingFeatureCard(c, tk, lucide.FileDiff(), locales.OnboardingReviewCard2Title(), locales.OnboardingReviewCard2Desc())
	onboardingFeatureCard(c, tk, lucide.GitCommitHorizontal(), locales.OnboardingReviewCard3Title(), locales.OnboardingReviewCard3Desc())
}

func (m *Model) onboardingStepPower(c *ui.Context, tk *theme.Tokens) {
	ui.Text(c, locales.OnboardingPowerHeadline()).FontSize(15).FontWeight(600).TextColor(tk.Text)
	onboardingFeatureCard(c, tk, lucide.Columns2(), locales.OnboardingPowerCard1Title(), locales.OnboardingPowerCard1Desc())
	onboardingFeatureCard(c, tk, lucide.Workflow(), locales.OnboardingPowerCard2Title(), locales.OnboardingPowerCard2Desc())
	onboardingFeatureCard(c, tk, lucide.Globe(), locales.OnboardingPowerCard3Title(), locales.OnboardingPowerCard3Desc())

	// Compact shortcut cheat-strip.
	shortcuts := []struct{ keys, label string }{
		{"⌘K", locales.PaletteTitle()},
		{"⌘N", locales.MenuNewSession()},
		{"⌘J", locales.TerminalTitle()},
		{"⇧⌘G", locales.GitTreeTitle()},
		{"⌘/", locales.ShortcutsTitle()},
	}
	ui.Column(c).Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Text(c, locales.OnboardingShortcutsLabel()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			for _, sc := range shortcuts {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					display.Tag(c, sc.keys, display.TagProps{Size: theme.Small}).Shrink(0)
					ui.Text(c, sc.label).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
				})
			}
		})
	})
}

func onboardingFeatureCard(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, title, desc string) {
	ui.Row(c).Padding(10, 12).Gap(12).AlignItems(ui.Start).Radius(tk.BorderRadius).
		Background(tk.BgElevated).Border(1, tk.BorderSecondary).Children(func() {
		ui.Box(c).Size(32, 32).Shrink(0).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, icon).FontSize(16).TextColor(tk.Primary)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(tk.Text)
			ui.Text(c, desc).FontSize(12).TextColor(tk.TextSecondary)
		})
	})
}

func (m *Model) onboardingFooter(c *ui.Context, tk *theme.Tokens) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.OnboardingStepCounter(strconv.Itoa(m.onboarding.step+1), strconv.Itoa(onboardingStepCount))).
			FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		if m.onboarding.step < onboardingStepCount-1 {
			if action.Button(c, locales.OnboardingSkip(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Text,
			}).Shrink(0).Clicked() {
				m.finishOnboarding(false)
			}
		}
		ui.Spacer(c)
		if m.onboarding.step > 0 {
			if action.Button(c, locales.OnboardingBack(), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.onboarding.step--
			}
		}
		if m.onboarding.step < onboardingStepCount-1 {
			if action.Button(c, locales.OnboardingNext(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.onboarding.step++
			}
		} else if len(m.sessions) == 0 {
			if action.Button(c, locales.OnboardingFinishExplore(), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.finishOnboarding(false)
			}
			if action.Button(c, locales.OnboardingFinishStart(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.finishOnboarding(true)
			}
		} else {
			if action.Button(c, locales.OnboardingQuickNewSession(), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.finishOnboarding(true)
			}
			if action.Button(c, locales.OnboardingDone(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.finishOnboarding(false)
			}
		}
	})
}
