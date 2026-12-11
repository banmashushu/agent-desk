package view

import (
	"context"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

func (m *Model) refreshComputerPerms() {
	h := m.settings.hooks
	if h == nil || h.Automation.CheckPermissions == nil {
		return
	}
	m.settings.compPerms = h.Automation.CheckPermissions()
	m.settings.compPermsLoaded = true
}

func (m *Model) probeChromeCDP() {
	h := m.settings.hooks
	if h == nil || h.Automation.CheckChrome == nil || m.settings.chromeChecking {
		return
	}
	m.settings.chromeChecking = true
	port := h.Store.Get().BrowserUse.EffectiveCDPPort()
	check := h.Automation.CheckChrome
	post := m.post
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		browser, err := check(ctx)
		m.toMain(post, func() {
			m.settings.chromeChecking = false
			if err != nil {
				m.settings.chromeStatusOK = false
				m.settings.chromeStatus = locales.SettingsChromeNotConnected(strconv.Itoa(port))
				return
			}
			m.settings.chromeStatusOK = true
			m.settings.chromeStatus = locales.SettingsChromeConnected(browser)
		})
	}()
}

func (m *Model) saveAutomationRules() {
	h := m.settings.hooks
	if h == nil {
		return
	}
	cur := h.Store.Get()
	if p, err := strconv.Atoi(strings.TrimSpace(m.settings.chromePortText)); err == nil && p >= 1024 && p <= 65535 {
		cur.BrowserUse.CDPPort = p
	} else {
		m.settings.chromePortText = strconv.Itoa(cur.BrowserUse.EffectiveCDPPort())
	}
	cur.BrowserUse.AllowedOrigins = strings.TrimSpace(m.settings.chromeAllowedText)
	cur.BrowserUse.DeniedOrigins = strings.TrimSpace(m.settings.chromeDeniedText)
	cur.ComputerUse.AllowedBundleIDs = strings.TrimSpace(m.settings.compAllowedText)
	cur.ComputerUse.DeniedBundleIDs = strings.TrimSpace(m.settings.compDeniedText)
	m.saveChoices(cur)
	m.toasts = append(m.toasts, feedback.ToastProps{Title: locales.SettingsAutomationSaved(), Type: feedback.ToastSuccess})
}

func (m *Model) automationSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil {
		return
	}
	cur := h.Store.Get()
	next := cur

	settingsSection(c, tk, locales.SettingsAutomationTitle(), func() {
		ui.Text(c, locales.SettingsAutomationDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

		// Claude in Chrome toggle
		switchRow(c, tk, &next.ClaudeChrome, locales.SettingsClaudeChrome(), locales.SettingsClaudeChromeDesc())

		// Chrome Use controls
		switchRow(c, tk, &next.BrowserUse.Enabled, locales.SettingsChromeEnable(), locales.SettingsChromeEnableDesc())
		if next.BrowserUse.Enabled {
			if h.Automation.BridgeStatus != nil {
				connected, bport := h.Automation.BridgeStatus()
				ui.Column(c).Gap(6).Padding(10, 12).Radius(tk.BorderRadius).
					Background(tk.BgLayout).Border(1, tk.BorderSecondary).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						dotCol := tk.WarningText
						statusText := locales.SettingsChromeExtWaiting(strconv.Itoa(bport))
						if connected {
							dotCol = tk.SuccessText
							statusText = locales.SettingsChromeExtConnected(strconv.Itoa(bport))
						}
						ui.Text(c, statusText).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(dotCol).Grow(1)
						if h.Automation.OpenExtensionDir != nil {
							if action.Button(c, locales.SettingsChromeExtOpenDir(), action.ButtonProps{Size: theme.Small}).Clicked() {
								if err := h.Automation.OpenExtensionDir(); err != nil {
									m.settings.failure = err.Error()
								}
							}
						}
					})
					ui.Text(c, locales.SettingsChromeExtHint()).FontSize(11.5).TextColor(tk.TextDescription)
					m.chromePairingRow(c, tk)
				})
			}
			switchRow(c, tk, &next.BrowserUse.Headless, locales.SettingsChromeHeadless(), locales.SettingsChromeHeadlessDesc())
			switchRow(c, tk, &next.BrowserUse.AutoLaunch, locales.SettingsChromeAutoLaunch(), locales.SettingsChromeAutoLaunchDesc())
			switchRow(c, tk, &next.BrowserUse.AllowEvalJS, locales.SettingsChromeEvalJS(), locales.SettingsChromeEvalJSDesc())

			ui.Row(c).Gap(12).AlignItems(ui.End).Wrap().Children(func() {
				ui.Column(c).Width(140).Gap(4).Children(func() {
					formLabel(c, tk, locales.SettingsChromePort())
					field.Input(c, &m.settings.chromePortText, field.InputProps{Placeholder: "9222"}).Label(locales.SettingsChromePort())
				})
				if h.Automation.OpenChromeRemoteDebug != nil {
					if action.Button(c, locales.SettingsChromeOpenRemoteDebug(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
						fn := h.Automation.OpenChromeRemoteDebug
						post := m.post
						go func() {
							copied, err := fn()
							m.toMain(post, func() {
								if err != nil {
									m.settings.failure = err.Error()
									return
								}
								msg := locales.SettingsChromeRemoteDebugOpened()
								if copied {
									msg = locales.SettingsChromeRemoteDebugCopied()
								}
								m.toasts = append(m.toasts, feedback.ToastProps{Title: msg, Type: feedback.ToastInfo})
							})
						}()
					}
				}
				if h.Automation.CheckChrome != nil {
					if action.Button(c, locales.SettingsChromeTest(), action.ButtonProps{Size: theme.Small}).Disabled(m.settings.chromeChecking).Clicked() {
						m.probeChromeCDP()
					}
				}
				if h.Automation.OpenChromeLogin != nil {
					if action.Button(c, locales.SettingsChromeOpenLogin(), action.ButtonProps{Size: theme.Small}).Clicked() {
						if err := h.Automation.OpenChromeLogin(); err != nil {
							m.settings.failure = err.Error()
						}
					}
				}
			})
			if m.settings.chromeStatus != "" {
				col := tk.ErrorText
				if m.settings.chromeStatusOK {
					col = tk.SuccessText
				}
				ui.Text(c, m.settings.chromeStatus).FontSize(tk.FontSizeSM).TextColor(col)
			}

			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsChromeAllowedOrigins())
				field.Input(c, &m.settings.chromeAllowedText, field.InputProps{Placeholder: "http://localhost:3000, *.example.com"}).Label(locales.SettingsChromeAllowedOrigins())
			})
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsChromeDeniedOrigins())
				field.Input(c, &m.settings.chromeDeniedText, field.InputProps{Placeholder: "bank.example.com, vault.internal"}).Label(locales.SettingsChromeDeniedOrigins())
			})
		}

		// Computer Use controls (macOS native background-first)
		if runtime.GOOS == "darwin" || m.settings.compPerms.Supported {
			ui.Box(c).Height(1).Background(tk.BorderSecondary).Margin(4, 0, 4, 0)
			switchRow(c, tk, &next.ComputerUse.Enabled, locales.SettingsComputerEnable(), locales.SettingsComputerEnableDesc())
			if next.ComputerUse.Enabled {
				switchRow(c, tk, &next.ComputerUse.AllowForegroundTakeover, locales.SettingsComputerForeground(), locales.SettingsComputerForegroundDesc())

				if m.settings.compPermsLoaded && m.settings.compPerms.Supported {
					ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
						screenLbl := locales.SettingsComputerScreenMissing()
						screenCol := tk.WarningText
						if m.settings.compPerms.ScreenRecording {
							screenLbl = locales.SettingsComputerScreenOK()
							screenCol = tk.SuccessText
						}
						axLbl := locales.SettingsComputerAxMissing()
						axCol := tk.WarningText
						if m.settings.compPerms.Accessibility {
							axLbl = locales.SettingsComputerAxOK()
							axCol = tk.SuccessText
						}
						ui.Text(c, screenLbl).FontSize(tk.FontSizeSM).TextColor(screenCol)
						ui.Text(c, "·").FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
						ui.Text(c, axLbl).FontSize(tk.FontSizeSM).TextColor(axCol)
						ui.Spacer(c)
						if (!m.settings.compPerms.ScreenRecording || !m.settings.compPerms.Accessibility) && h.Automation.RequestPermissions != nil {
							if action.Button(c, locales.SettingsComputerGrant(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
								m.settings.compPerms = h.Automation.RequestPermissions(!m.settings.compPerms.ScreenRecording, !m.settings.compPerms.Accessibility)
							}
						}
						if h.Automation.CheckPermissions != nil {
							if action.Button(c, locales.SettingsComputerRefresh(), action.ButtonProps{Size: theme.Small}).Clicked() {
								m.refreshComputerPerms()
							}
						}
					})
				}

				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.SettingsComputerAllowedApps())
					field.Input(c, &m.settings.compAllowedText, field.InputProps{Placeholder: "com.apple.Safari, com.apple.Notes"}).Label(locales.SettingsComputerAllowedApps())
				})
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.SettingsComputerDeniedApps())
					field.Input(c, &m.settings.compDeniedText, field.InputProps{Placeholder: "com.apple.mail"}).Label(locales.SettingsComputerDeniedApps())
				})
			}
		}

		if next.BrowserUse.Enabled || next.ComputerUse.Enabled {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if action.Button(c, locales.SettingsAutomationSave(), action.ButtonProps{Size: theme.Small}).Clicked() {
					m.saveAutomationRules()
				}
			})
		}
	})

	if !next.Equal(cur) {
		m.saveChoices(next)
	}
}

// chromePairingRow lets the user authorize one Chrome extension instance: the
// bridge refuses extensions that have not proven the pairing.
func (m *Model) chromePairingRow(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil || h.Automation.PairChromeExtension == nil {
		return
	}
	paired := h.Automation.BridgePaired != nil && h.Automation.BridgePaired()
	if m.settings.chromePairCode != "" &&
		(time.Now().After(m.settings.chromePairUntil) || (paired && !m.settings.chromePairWasPaired)) {
		m.settings.chromePairCode = ""
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		statusText := locales.SettingsChromeExtUnpaired()
		statusCol := tk.WarningText
		if paired {
			statusText = locales.SettingsChromeExtPaired()
			statusCol = tk.SuccessText
		}
		ui.Text(c, statusText).FontSize(11.5).TextColor(statusCol).Grow(1)
		if action.Button(c, locales.SettingsChromeExtPair(), action.ButtonProps{Size: theme.Small}).Clicked() {
			code, err := h.Automation.PairChromeExtension()
			if err != nil {
				m.settings.failure = err.Error()
			} else {
				m.settings.chromePairCode = code
				// Mirrors the desktop's 5-minute pairing code lifetime.
				m.settings.chromePairUntil = time.Now().Add(5 * time.Minute)
				m.settings.chromePairWasPaired = paired
			}
		}
		if paired && h.Automation.UnpairChromeExtension != nil {
			if action.Button(c, locales.SettingsChromeExtUnpair(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.settings.chromePairCode = ""
				if err := h.Automation.UnpairChromeExtension(); err != nil {
					m.settings.failure = err.Error()
				}
			}
		}
	})
	if m.settings.chromePairCode != "" {
		ui.Text(c, locales.SettingsChromeExtPairCode(m.settings.chromePairCode)).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text)
	}
}
