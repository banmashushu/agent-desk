package view

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type settingsAcctKey string

type accountsImportUIState struct {
	open     bool
	formOpen bool
	json     string
}

var (
	accountsImportStatesMu sync.Mutex
	accountsImportStates   = map[weak.Pointer[Model]]*accountsImportUIState{}
)

func (m *Model) accountsImportState() *accountsImportUIState {
	wp := weak.Make(m)
	accountsImportStatesMu.Lock()
	defer accountsImportStatesMu.Unlock()
	if st, ok := accountsImportStates[wp]; ok {
		return st
	}
	st := &accountsImportUIState{}
	accountsImportStates[wp] = st
	runtime.AddCleanup(m, func(key weak.Pointer[Model]) {
		accountsImportStatesMu.Lock()
		delete(accountsImportStates, key)
		accountsImportStatesMu.Unlock()
	}, wp)
	return st
}

func formatImportedAccountsToast(added, skipped int) string {
	if skipped > 0 {
		return locales.AccountsCCSwitchImportedSkipped(fmt.Sprintf("%d", added), fmt.Sprintf("%d", skipped))
	}
	return locales.AccountsCCSwitchImported(fmt.Sprintf("%d", added))
}

func (m *Model) detectAndImportCCSwitch() {
	paths := config.DefaultCCSwitchPaths(m.home)
	if len(paths) == 0 {
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchNotFound(), Type: feedback.ToastError})
		return
	}
	store := m.accounts()
	foundFiles := 0
	totalAdded := 0
	totalSkipped := 0
	var lastErr error
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		foundFiles++
		parsed, err := config.ParseCCSwitchJSON(raw)
		if err != nil {
			lastErr = err
			continue
		}
		added, skipped, err := store.ImportAccounts(parsed)
		if err != nil {
			lastErr = err
			continue
		}
		totalAdded += added
		totalSkipped += skipped
	}
	switch {
	case foundFiles == 0:
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchNotFound(), Type: feedback.ToastError})
	case totalAdded > 0:
		m.toast(feedback.ToastProps{Title: formatImportedAccountsToast(totalAdded, totalSkipped), Type: feedback.ToastSuccess})
	case totalSkipped > 0:
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchAllExist(fmt.Sprintf("%d", totalSkipped)), Type: feedback.ToastInfo})
	case lastErr != nil:
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchParseFailed(), Description: lastErr.Error(), Type: feedback.ToastError})
	default:
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchNoneFound(), Type: feedback.ToastWarning})
	}
}

func (m *Model) importCCSwitchJSON(imp *accountsImportUIState) {
	parsed, err := config.ParseCCSwitchJSON([]byte(imp.json))
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchInvalidJSON(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	if len(parsed) == 0 {
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchJSONNoneFound(), Type: feedback.ToastWarning})
		return
	}
	added, skipped, err := m.accounts().ImportAccounts(parsed)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchImportFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	if added > 0 {
		imp.json = ""
		imp.open = false
		m.toast(feedback.ToastProps{Title: formatImportedAccountsToast(added, skipped), Type: feedback.ToastSuccess})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.AccountsCCSwitchSkippedDup(fmt.Sprintf("%d", skipped)), Type: feedback.ToastInfo})
}

func parseAccountEnvLines(raw string) []string {
	var out []string
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(ln)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func (m *Model) chooseAccountConfigDir() {
	if m.settings.acctPicking || m.pickFolder == nil {
		return
	}
	if m.post == nil {
		if path, err := m.pickFolder(); err == nil && path != "" {
			m.settings.acctEditDir = path
		}
		return
	}
	m.settings.acctPicking = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.settings.acctPicking = false
			if err != nil {
				slog.Warn("account config dir picker failed", "error", err)
				return
			}
			if path != "" {
				m.settings.acctEditDir = path
			}
		})
	})
}

// accountsSettings renders full Multi-Account Pool CRUD (list, switch, edit,
// delete, and add with folder picker + extra env) inside Settings -> AI Agents.
func (m *Model) accountsSettings(c *ui.Context, tk *theme.Tokens) {
	store := m.accounts()
	list := store.List()
	providers := m.core.Providers()
	if m.settings.acctEditProv == "" {
		if len(providers) > 0 {
			m.settings.acctEditProv = providers[0]
		} else {
			m.settings.acctEditProv = agent.Claude
		}
	}

	settingsSection(c, tk, locales.AccountsTitle(), func() {
		imp := m.accountsImportState()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if m.settings.hooks != nil && m.settings.hooks.Store != nil {
				cur := m.settings.hooks.Store.Get()
				next := cur.Clone()
				ui.Row(c.Key(settingsAcctKey("auto-failover"))).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					choice.Switch(c, &next.Routing.AutoFailoverAccount, choice.SwitchProps{}).Label(locales.AccountsAutoFailover())
					ui.Text(c, locales.AccountsAutoFailover()).FontSize(12.5).TextColor(tk.Text).SingleLine()
				})
				if !next.Equal(cur) {
					m.saveChoices(next)
				}
			} else {
				ui.Spacer(c)
			}
			if action.Button(c.Key(settingsAcctKey("cc-toggle")), locales.AccountsImportCCSwitch(), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				imp.open = !imp.open
			}
			showForm := m.settings.activeTab == settingsTabAgents ||
				m.settings.acctEditID != "" ||
				m.settings.acctEditName != "" ||
				imp.formOpen
			if !showForm {
				if action.Button(c.Key(settingsAcctKey("add-open")), locales.AccountsAdd(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Shrink(0).Clicked() {
					imp.formOpen = true
				}
			}
		})

		if imp.open {
			ui.Column(c.Key(settingsAcctKey("cc-panel"))).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
				Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.AccountsCCSwitchHint()).
						Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					if action.Button(c.Key(settingsAcctKey("cc-detect")), locales.AccountsCCSwitchDetect(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.detectAndImportCCSwitch()
					}
				})
				field.TextArea(c.Key(settingsAcctKey("cc-json")), &imp.json, field.TextAreaProps{
					Placeholder: locales.AccountsCCSwitchPlaceholder(),
					MinRows:     3,
					MaxRows:     6,
				}).Label("CC Switch JSON")
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if action.Button(c.Key(settingsAcctKey("cc-import")), locales.AccountsCCSwitchImport(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(strings.TrimSpace(imp.json) == "").Clicked() {
						m.importCCSwitchJSON(imp)
					}
				})
			})
		}

		if len(list) == 0 {
			ui.Text(c, locales.AccountsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		} else {
			ui.Column(c).Gap(6).Children(func() {
				for _, a := range list {
					acct := a
					ui.Row(c.Key(settingsAcctKey("row:"+acct.ID))).Padding(8, 10).Gap(8).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
						providerAvatar(c, tk, acct.Provider, agent.StatusIdle, 20)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, acct.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
								display.Tag(c, providerName(acct.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
								if acct.Active {
									display.Tag(c, locales.AccountsActive(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
								}
							})
							if acct.ConfigDir != "" {
								ui.Text(c, acct.ConfigDir).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
							}
						})
						if !acct.Active {
							if action.Button(c.Key(settingsAcctKey("sw:"+acct.ID)), locales.AccountsSwitch(), action.ButtonProps{
								Size: theme.Small, Variant: action.Text,
							}).Label(locales.AccountsSwitch()+" "+acct.Name).Shrink(0).Clicked() {
								if _, err := store.SetActive(acct.Provider, acct.ID); err == nil {
									m.toast(feedback.ToastProps{Title: locales.AccountsSwitchedToast(providerName(acct.Provider), acct.Name), Type: feedback.ToastSuccess})
								}
							}
						}
						if action.ActionIcon(c.Key(settingsAcctKey("ed:"+acct.ID)), lucide.Pencil(), small(locales.SquadsEdit())).
							Label(locales.SquadsEdit() + " " + acct.Name).Clicked() {
							m.settings.acctEditID = acct.ID
							m.settings.acctEditName = acct.Name
							m.settings.acctEditProv = acct.Provider
							m.settings.acctEditDir = acct.ConfigDir
							m.settings.acctEditEnv = strings.Join(acct.ExtraEnv, "\n")
						}
						if action.ActionIcon(c.Key(settingsAcctKey("del:"+acct.ID)), lucide.Trash2(), small(locales.SquadsDelete())).
							Label(locales.SquadsDelete() + " " + acct.Name).Clicked() {
							if err := store.Delete(acct.ID); err == nil {
								if m.settings.acctEditID == acct.ID {
									m.settings.acctEditID = ""
									m.settings.acctEditName = ""
									m.settings.acctEditDir = ""
									m.settings.acctEditEnv = ""
								}
								m.toast(feedback.ToastProps{Title: locales.AccountsDeletedToast(acct.Name), Type: feedback.ToastInfo})
							}
						}
					})
				}
			})
		}

		// Add / Edit Account form (expanded by default in AI Agents tab or when adding/editing).
		showForm := m.settings.activeTab == settingsTabAgents ||
			m.settings.acctEditID != "" ||
			m.settings.acctEditName != "" ||
			imp.formOpen
		if showForm {
			ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
			// Coding Plan Quick Templates bar.
			ui.Row(c.Key(settingsAcctKey("presets"))).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.AccountsCodingPlanTemplates()).FontSize(11).FontWeight(500).TextColor(tk.TextDescription).Shrink(0)
				for _, p := range config.CodingPlanPresets() {
					preset := p
					if action.Button(c.Key(settingsAcctKey("preset:"+preset.ID)), preset.Name, action.ButtonProps{
						Size: theme.Small, Variant: action.Text,
					}).Label(preset.Name).Shrink(0).Clicked() {
						m.settings.acctEditID = ""
						m.settings.acctEditName = preset.Name
						m.settings.acctEditProv = preset.Provider
						m.settings.acctEditDir = ""
						m.settings.acctEditEnv = strings.Join(preset.EnvTemplate, "\n")
					}
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.End).Children(func() {
				ui.Column(c).Width(150).Gap(4).Children(func() {
					formLabel(c, tk, locales.SquadsFieldEngine())
					provStr := string(m.settings.acctEditProv)
					opts := make([]field.SelectOption, 0, max(len(providers), 3))
					srcProvs := providers
					if len(srcProvs) == 0 {
						srcProvs = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
					}
					for _, p := range srcProvs {
						opts = append(opts, field.SelectOption{Value: string(p), Label: providerName(p)})
					}
					field.Select(c.Key(settingsAcctKey("prov")), &provStr, field.SelectProps{Options: opts}).Label(locales.SquadsFieldEngine())
					m.settings.acctEditProv = agent.Provider(provStr)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					formLabel(c, tk, locales.SquadsFieldName())
					field.Input(c.Key(settingsAcctKey("name")), &m.settings.acctEditName, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.AccountsNamePlaceholder(),
					}).Label(locales.AccountsNamePlaceholder())
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					field.Input(c.Key(settingsAcctKey("dir")), &m.settings.acctEditDir, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.AccountsDirPlaceholder(),
					}).Label(locales.AccountsDirPlaceholder())
				})
				if action.Button(c.Key(settingsAcctKey("browse")), locales.NewSessionChoose(), action.ButtonProps{Size: theme.Small}).
					Disabled(m.settings.acctPicking).Shrink(0).Clicked() {
					m.chooseAccountConfigDir()
				}
			})
			field.TextArea(c.Key(settingsAcctKey("env")), &m.settings.acctEditEnv, field.TextAreaProps{
				Placeholder: locales.AccountsExtraEnvPlaceholder(),
				MinRows:     2,
				MaxRows:     4,
			}).Label(locales.AccountsExtraEnvPlaceholder())
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if m.settings.acctEditID != "" {
					if action.Button(c.Key(settingsAcctKey("cancel")), locales.NewSessionCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
						m.settings.acctEditID = ""
						m.settings.acctEditName = ""
						m.settings.acctEditDir = ""
						m.settings.acctEditEnv = ""
					}
				}
				saveLbl := locales.AccountsAdd()
				if m.settings.acctEditID != "" {
					saveLbl = locales.SquadsSave()
				}
				if action.Button(c.Key(settingsAcctKey("save")), saveLbl, action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Disabled(strings.TrimSpace(m.settings.acctEditName) == "").Clicked() {
					acct := config.Account{
						ID:        m.settings.acctEditID,
						Name:      strings.TrimSpace(m.settings.acctEditName),
						Provider:  m.settings.acctEditProv,
						ConfigDir: strings.TrimSpace(m.settings.acctEditDir),
						ExtraEnv:  parseAccountEnvLines(m.settings.acctEditEnv),
					}
					if existing, ok := store.ActiveFor(acct.Provider); ok && existing.ID == acct.ID {
						acct.Active = true
					}
					if saved, err := store.Save(acct); err == nil {
						m.settings.acctEditID = ""
						m.settings.acctEditName = ""
						m.settings.acctEditDir = ""
						m.settings.acctEditEnv = ""
						imp.formOpen = false
						m.toast(feedback.ToastProps{Title: locales.AccountsSavedToast(saved.Name), Type: feedback.ToastSuccess})
					}
				}
			})
			})
		}
	})
}
