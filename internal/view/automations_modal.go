package view

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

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

type autoModalKey string

// AutomationRunner runs a single automation immediately and returns the spawned
// session ID.
type AutomationRunner func(ctx context.Context, job config.Automation) (string, error)

type automationsModalState struct {
	open           bool
	adding         bool
	editingID      string
	editingEn      bool
	name           string
	trigger        string // config.TriggerCron or config.TriggerGitHubCIFailure
	schedule       string
	workflowID     string
	branch         string
	verifyCmd      string
	provider       agent.Provider
	permission     agent.Permission
	cwd            string
	prompt         string
	worktree       bool
	reuseSession   bool
	problem        string
	running        map[string]bool
	openHistory    map[string]bool
	runner         AutomationRunner
	box            modalBoxSize
	tab            string
	extLoader      ExternalAutomationsLoader
	extLoaded      bool
	extLoading     bool
	extGen         int
	extErr         string
	extItems       []config.ExternalAutomation
	openExtHist    map[string]bool
	openExtRun     map[string]bool
	openExtGen     int
	managedStore   *config.Automations
	managedItems   []config.Automation
	managedVersion uint64
	managedLoadErr string
}

// SetAutomationRunner installs the immediate-run callback used by the
// Scheduled Automations modal.
func (m *Model) SetAutomationRunner(fn AutomationRunner) {
	m.autoDlg.runner = fn
}

func (m *Model) automationsStore() *config.Automations {
	if m.settings.hooks != nil {
		return m.settings.hooks.Automations
	}
	return nil
}

func (m *Model) refreshManagedAutomations(reload bool) error {
	st := m.automationsStore()
	if st == nil {
		m.autoDlg.managedStore = nil
		m.autoDlg.managedItems = nil
		m.autoDlg.managedVersion = 0
		m.autoDlg.managedLoadErr = ""
		return nil
	}
	var err error
	if reload {
		err = st.Reload()
	}
	m.autoDlg.managedStore = st
	m.autoDlg.managedItems = st.List()
	m.autoDlg.managedVersion = st.Version()
	m.autoDlg.managedLoadErr = st.LastLoadError()
	return err
}

func (m *Model) cachedManagedAutomations(st *config.Automations) []config.Automation {
	if st == nil {
		return nil
	}
	if m.autoDlg.managedStore != st || m.autoDlg.managedVersion != st.Version() {
		_ = m.refreshManagedAutomations(false)
	}
	return m.autoDlg.managedItems
}

// OpenAutomations opens the Scheduled Automations center.
func (m *Model) OpenAutomations() {
	m.autoDlg.open = true
	m.autoDlg.adding = false
	m.autoDlg.editingID = ""
	m.autoDlg.problem = ""
	m.autoDlg.openExtGen++
	_ = m.refreshManagedAutomations(true)
	if m.autoDlg.running == nil {
		m.autoDlg.running = map[string]bool{}
	}
	if m.autoDlg.openHistory == nil {
		m.autoDlg.openHistory = map[string]bool{}
	}
	if m.autoDlg.openExtHist == nil {
		m.autoDlg.openExtHist = map[string]bool{}
	}
	if m.autoDlg.openExtRun == nil {
		m.autoDlg.openExtRun = map[string]bool{}
	}
	if m.autoDlg.tab == "" {
		m.autoDlg.tab = autoTabAll
	}
	m.refreshExternalAutomations()
	if m.autoDlg.schedule == "" {
		m.autoDlg.schedule = "0 9 * * 1-5"
	}
	if m.autoDlg.trigger == "" {
		m.autoDlg.trigger = config.TriggerCron
	}
	if m.autoDlg.provider == "" {
		m.autoDlg.provider = agent.Claude
	}
	if m.autoDlg.permission == "" {
		m.autoDlg.permission = agent.PermissionAuto
	}
	if m.autoDlg.cwd == "" {
		if s, ok := m.Selected(); ok && s.Cwd != "" {
			m.autoDlg.cwd = s.Cwd
		} else {
			m.autoDlg.cwd = m.home
		}
	}
}

func (m *Model) resetAutomationForm() {
	m.autoDlg.editingID = ""
	m.autoDlg.editingEn = true
	m.autoDlg.name = ""
	m.autoDlg.trigger = config.TriggerCron
	m.autoDlg.schedule = "0 9 * * 1-5"
	m.autoDlg.workflowID = ""
	m.autoDlg.branch = ""
	m.autoDlg.verifyCmd = ""
	if m.autoDlg.provider == "" {
		m.autoDlg.provider = agent.Claude
	}
	m.autoDlg.permission = agent.PermissionAuto
	m.autoDlg.prompt = ""
	m.autoDlg.worktree = true
	m.autoDlg.reuseSession = false
	m.autoDlg.problem = ""
}

func (m *Model) editAutomation(job config.Automation) {
	m.autoDlg.adding = true
	m.autoDlg.editingID = job.ID
	m.autoDlg.editingEn = job.Enabled
	m.autoDlg.name = job.Name
	m.autoDlg.trigger = job.EffectiveTrigger()
	m.autoDlg.schedule = job.Schedule
	if m.autoDlg.schedule == "" {
		m.autoDlg.schedule = "0 9 * * 1-5"
	}
	m.autoDlg.workflowID = job.WorkflowID
	m.autoDlg.branch = job.Branch
	m.autoDlg.verifyCmd = job.VerifyCommand
	m.autoDlg.provider = job.Provider
	m.autoDlg.permission = job.EffectivePermission()
	m.autoDlg.cwd = job.Cwd
	m.autoDlg.prompt = job.Prompt
	m.autoDlg.worktree = job.Worktree
	m.autoDlg.reuseSession = job.ReuseSession
	m.autoDlg.problem = ""
}

func (m *Model) automationsModal(c *ui.Context, tk *theme.Tokens) {
	if !m.autoDlg.open {
		m.autoDlg.adding = false
		closedDialog(c, &m.autoDlg.open)
		return
	}
	width, height := m.autoDlg.box.resolve(c, 840, 560)
	feedback.Modal(c, &m.autoDlg.open, feedback.ModalProps{
		Title:    locales.AutomationsTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.autoDlg.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				st := m.automationsStore()
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.AutomationsDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
					if st != nil && st.Path() != "" {
						if action.ActionIcon(c.Key(autoModalKey("reload")), lucide.RefreshCw(), small(locales.AutomationsReload())).
							Label(locales.AutomationsReload()).Clicked() {
							m.refreshExternalAutomations()
							if err := m.refreshManagedAutomations(true); err != nil {
								m.toast(feedback.ToastProps{Title: locales.AutomationsUnreadable(), Description: err.Error(), Type: feedback.ToastError})
							} else {
								m.toast(feedback.ToastProps{Title: locales.AutomationsReloaded(), Type: feedback.ToastSuccess})
							}
						}
					} else {
						if action.ActionIcon(c.Key(autoModalKey("reload")), lucide.RefreshCw(), small(locales.AutomationsReload())).
							Label(locales.AutomationsReload()).Clicked() {
							m.refreshExternalAutomations()
							_ = m.refreshManagedAutomations(true)
						}
					}
					btnLabel := locales.AutomationsNew()
					btnVar := action.Primary
					if m.autoDlg.adding {
						btnLabel = locales.McpFormCollapse()
						btnVar = 0
					}
					if action.Button(c, btnLabel, action.ButtonProps{Size: theme.Small, Variant: btnVar}).Shrink(0).Clicked() {
						if m.autoDlg.adding {
							m.autoDlg.adding = false
							m.autoDlg.editingID = ""
							m.autoDlg.problem = ""
						} else {
							m.resetAutomationForm()
							m.autoDlg.adding = true
						}
					}
				})

				list := m.cachedManagedAutomations(st)
				if m.autoDlg.managedLoadErr != "" {
					feedback.Alert(c, locales.AutomationsUnreadable(), feedback.AlertProps{
						Type:        feedback.Warning,
						Description: m.autoDlg.managedLoadErr,
						Selectable:  true,
					})
				}
				if m.autoDlg.extErr != "" {
					feedback.Alert(c, locales.AutomationsExternalSection(), feedback.AlertProps{
						Type:        feedback.Warning,
						Description: m.autoDlg.extErr,
						Selectable:  true,
					})
				}

				if m.autoDlg.adding {
					m.automationAddForm(c, tk)
				}

				m.automationsFilterBar(c, tk, st, list)

				showManaged := m.autoDlg.tab == "" || m.autoDlg.tab == autoTabAll || m.autoDlg.tab == autoTabManaged
				showExternal := m.autoDlg.tab == "" || m.autoDlg.tab == autoTabAll || m.autoDlg.tab == autoTabExternal

				hasManaged := showManaged && len(list) > 0
				hasExternal := showExternal && len(m.autoDlg.extItems) > 0

				if !hasManaged && !hasExternal {
					emptyMsg := locales.AutomationsEmpty()
					if m.autoDlg.tab == autoTabExternal {
						if m.autoDlg.extLoading {
							emptyMsg = locales.AutomationsExternalScanning()
						} else {
							emptyMsg = locales.AutomationsExternalEmpty()
						}
					}
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, emptyMsg).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}

				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
					if hasManaged {
						for _, job := range list {
							m.automationCard(c, tk, st, job)
						}
					}
					if hasExternal {
						if hasManaged {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(6, 2, 0, 2).Children(func() {
								ui.Icon(c, lucide.Download()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
								ui.Text(c, locales.AutomationsExternalSection()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
							})
						}
						for _, ext := range m.autoDlg.extItems {
							m.externalAutomationCard(c, tk, st, list, ext)
						}
					}
				})
			})
		})
	})
}

func (m *Model) automationAddForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Padding(10, 12).Gap(8).Shrink(0).Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Clock()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			formTitle := locales.AutomationsNew()
			if m.autoDlg.editingID != "" {
				formTitle = locales.AutomationsEdit()
			}
			ui.Text(c, formTitle).FontSize(12).FontWeight(600).TextColor(tk.Text)
			ui.Spacer(c)
			// Quick cron presets.
			presets := []struct {
				label, cron string
			}{
				{locales.AutomationsPresetHourly(), "0 * * * *"},
				{locales.AutomationsPresetDaily(), "0 9 * * *"},
				{locales.AutomationsPresetWeekdays(), "0 9 * * 1-5"},
			}
			for _, pr := range presets {
				if action.Button(c.Key(autoModalKey("pr:"+pr.cron)), pr.label, action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					m.autoDlg.schedule = pr.cron
				}
			}
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Clicked() {
				m.autoDlg.adding = false
				m.autoDlg.editingID = ""
				m.autoDlg.problem = ""
			}
		})

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(200).Gap(4).Children(func() {
				formLabel(c, tk, locales.AutomationsTriggerLabel())
				field.Select(c, &m.autoDlg.trigger, field.SelectProps{
					Size: theme.Small,
					Options: []field.SelectOption{
						{Value: config.TriggerCron, Label: locales.AutomationsTriggerCron()},
						{Value: config.TriggerGitHubCIFailure, Label: locales.AutomationsTriggerCI()},
					},
				}).Label(locales.AutomationsTriggerLabel())
			})
			if m.autoDlg.trigger != config.TriggerGitHubCIFailure {
				wfOpts := []field.SelectOption{{Value: "", Label: locales.AutomationsWorkflowSingle()}}
				for _, g := range m.allWorkflowGraphs(m.autoDlg.cwd) {
					wfOpts = append(wfOpts, field.SelectOption{Value: g.ID, Label: g.Name})
				}
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					formLabel(c, tk, locales.AutomationsWorkflowLabel())
					field.Select(c, &m.autoDlg.workflowID, field.SelectProps{
						Size:    theme.Small,
						Options: wfOpts,
					}).Label(locales.AutomationsWorkflowLabel())
				})
			}
		})

		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.WorkflowName())
				field.Input(c, &m.autoDlg.name, field.InputProps{Size: theme.Small, Placeholder: locales.AutomationsNamePlaceholder()}).Label(locales.WorkflowName())
			})
			if m.autoDlg.trigger == config.TriggerGitHubCIFailure {
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					formLabel(c, tk, locales.AutomationsBranchPlaceholder())
					field.Input(c, &m.autoDlg.branch, field.InputProps{Size: theme.Small, Placeholder: "main"}).Label(locales.AutomationsBranchPlaceholder())
				})
			} else {
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					formLabel(c, tk, locales.AutomationsCronLabel())
					field.Input(c, &m.autoDlg.schedule, field.InputProps{Size: theme.Small, Placeholder: "0 9 * * 1-5"}).Label(locales.AutomationsCronLabel())
				})
			}
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.NewSessionFolder())
				field.Input(c, &m.autoDlg.cwd, field.InputProps{Size: theme.Small, Placeholder: "/path/to/repo"}).Label(locales.NewSessionFolder())
			})
		})

		if m.autoDlg.trigger == config.TriggerGitHubCIFailure {
			field.Input(c, &m.autoDlg.verifyCmd, field.InputProps{Size: theme.Small, Placeholder: locales.AutomationsVerifyPlaceholder()}).Label(locales.AutomationsVerifyPlaceholder())
		} else if cs, err := config.ParseCron(m.autoDlg.schedule); err == nil {
			if next, ok := cs.NextAfter(m.now()); ok {
				ui.Text(c, locales.AutomationsNextRun(next.Format("2006-01-02 15:04"))).FontSize(11).TextColor(tk.TextDescription)
			}
		} else {
			ui.Text(c, locales.AutomationsCronInvalid()).FontSize(11).TextColor(tk.ErrorText)
		}

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.AutomationsPromptLabel())
			field.TextArea(c, &m.autoDlg.prompt, field.TextAreaProps{
				Placeholder: locales.AutomationsPromptPlaceholder(),
				MinRows:     2,
				MaxRows:     4,
			}).Label(locales.AutomationsPromptLabel())
		})

		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			autoProvs := m.core.Providers()
			if len(autoProvs) == 0 {
				autoProvs = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
			}
			for _, p := range autoProvs {
				v := action.ButtonVariant(0)
				if m.autoDlg.provider == p {
					v = action.Primary
				}
				if action.Button(c.Key(autoModalKey("prov:"+string(p))), providerName(p), action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
					m.autoDlg.provider = p
				}
			}
			if m.autoDlg.permission == "" {
				m.autoDlg.permission = agent.PermissionAuto
			}
			permStr := string(m.autoDlg.permission)
			permOpts := make([]field.SelectOption, 0, 4)
			for _, perm := range agent.Permissions(m.autoDlg.provider) {
				permOpts = append(permOpts, field.SelectOption{Value: string(perm), Label: permissionName(perm)})
			}
			if len(permOpts) > 0 {
				ui.Box(c).Width(150).Shrink(0).Children(func() {
					field.Select(c, &permStr, field.SelectProps{
						Size:    theme.Small,
						Options: permOpts,
					}).Label(locales.AutomationsPermissionLabel())
				})
				m.autoDlg.permission = agent.Permission(permStr)
			}
			choice.Checkbox(c, &m.autoDlg.worktree, locales.NewSessionWorktree(), choice.CheckboxProps{})
			if m.autoDlg.trigger != config.TriggerGitHubCIFailure && m.autoDlg.workflowID == "" {
				choice.Checkbox(c, &m.autoDlg.reuseSession, locales.AutomationsReuseSession(), choice.CheckboxProps{})
			}
			ui.Spacer(c)
			if action.Button(c, locales.ConfirmCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.autoDlg.adding = false
				m.autoDlg.editingID = ""
				m.autoDlg.problem = ""
			}
			if action.Button(c, locales.AutomationsSave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.saveAutomation()
			}
		})

		if m.autoDlg.problem != "" {
			ui.Text(c, m.autoDlg.problem).FontSize(12).TextColor(tk.ErrorText)
		}
	})
}

func (m *Model) saveAutomation() {
	st := m.automationsStore()
	if st == nil {
		m.autoDlg.problem = locales.AutomationsSaveFailed()
		return
	}
	enabled := true
	if m.autoDlg.editingID != "" {
		enabled = m.autoDlg.editingEn
	}
	perm := m.autoDlg.permission
	if perm == "" {
		perm = agent.PermissionAuto
	}
	_, err := st.Upsert(config.Automation{
		ID:            m.autoDlg.editingID,
		Name:          m.autoDlg.name,
		Trigger:       m.autoDlg.trigger,
		Schedule:      m.autoDlg.schedule,
		WorkflowID:    m.autoDlg.workflowID,
		Branch:        m.autoDlg.branch,
		VerifyCommand: m.autoDlg.verifyCmd,
		Provider:      m.autoDlg.provider,
		Permission:    perm,
		Cwd:           m.autoDlg.cwd,
		Prompt:        m.autoDlg.prompt,
		Worktree:      m.autoDlg.worktree,
		ReuseSession:  m.autoDlg.reuseSession,
		Enabled:       enabled,
	})
	if err != nil {
		m.autoDlg.problem = err.Error()
		return
	}
	m.resetAutomationForm()
	m.autoDlg.adding = false
	_ = m.refreshManagedAutomations(false)
	m.toast(feedback.ToastProps{Title: locales.AutomationsSaved(), Type: feedback.ToastSuccess})
}

func (m *Model) automationCard(c *ui.Context, tk *theme.Tokens, st *config.Automations, job config.Automation) {
	borderColor := tk.BorderSecondary
	if job.PausedReason != "" {
		borderColor = tk.ErrorBorder
	}
	ui.Column(c.Key(autoModalKey("job:"+job.ID))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, borderColor).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			providerAvatar(c, tk, job.Provider, agent.StatusIdle, 18)
			ui.Text(c, job.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
			if job.EffectiveTrigger() == config.TriggerGitHubCIFailure {
				lbl := locales.AutomationsTriggerCI()
				if job.Branch != "" {
					lbl += " · " + job.Branch
				}
				display.Tag(c, lbl, display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			} else {
				display.Tag(c, job.Schedule, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if job.ExternalSource != "" {
				display.Tag(c, locales.AutomationsFromSource(externalSourceDisplayName(job.ExternalSource)), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if job.WorkflowID != "" {
				display.Tag(c, "workflow", display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if job.Worktree {
				display.Tag(c, "worktree", display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if job.ReuseSession && job.WorkflowID == "" && job.EffectiveTrigger() != config.TriggerGitHubCIFailure {
				display.Tag(c, locales.AutomationsReuseBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if job.WorkflowID == "" && job.EffectiveTrigger() != config.TriggerGitHubCIFailure {
				perm := job.EffectivePermission()
				permCol := display.TagColor("")
				switch perm {
				case agent.PermissionAuto:
					permCol = display.TagSuccess
				case agent.PermissionAsk:
					permCol = display.TagWarning
				}
				display.Tag(c, permissionName(perm), display.TagProps{Size: theme.Small, Color: permCol}).Shrink(0)
			}
			if job.Enabled {
				display.Tag(c, locales.ConnectorsEnabled(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
			} else if job.PausedReason != "" {
				display.Tag(c, locales.AutoCircuitPaused(), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
			} else {
				display.Tag(c, locales.ConnectorsDisabled(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
			if job.ConsecutiveFailures > 0 {
				failColor := display.TagWarning
				if job.ConsecutiveFailures >= config.MaxConsecutiveFailures || job.PausedReason != "" {
					failColor = display.TagError
				}
				display.Tag(c, locales.AutoCircuitFailures(fmt.Sprintf("%d", job.ConsecutiveFailures), fmt.Sprintf("%d", config.MaxConsecutiveFailures)), display.TagProps{
					Size:  theme.Small,
					Color: failColor,
				}).Shrink(0)
			}
			ui.Spacer(c)
			running := m.autoDlg.running[job.ID]
			if action.Button(c, locales.AutomationsRunNow(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
				Label(locales.AutomationsRunNow() + " " + job.ID).Disabled(running || m.autoDlg.runner == nil).Shrink(0).Clicked() {
				m.runAutomationNow(job)
			}
			toggleLabel := locales.ConnectorsEnable()
			if job.Enabled {
				toggleLabel = locales.ConnectorsDisable()
			}
			if action.Button(c, toggleLabel, action.ButtonProps{Size: theme.Small}).
				Label(toggleLabel + " " + job.ID).Shrink(0).Clicked() {
				if err := st.SetEnabled(job.ID, !job.Enabled); err != nil {
					slog.Warn("toggling automation failed", "id", job.ID, "error", err)
				}
				_ = m.refreshManagedAutomations(false)
			}
			if action.ActionIcon(c, lucide.Pencil(), small(locales.AutomationsEdit())).Label("edit " + job.ID).Clicked() {
				m.editAutomation(job)
			}
			if action.ActionIcon(c, lucide.Trash2(), small(locales.SnippetsDelete())).Label("delete " + job.ID).Clicked() {
				_ = st.Delete(job.ID)
				_ = m.refreshManagedAutomations(false)
			}
		})

		ui.Text(c, strings.TrimSpace(job.Prompt)).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2)

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, job.Cwd).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Grow(1).MinWidth(0)
			if cs, err := config.ParseCron(job.Schedule); err == nil && job.Enabled && job.EffectiveTrigger() == config.TriggerCron {
				if next, ok := cs.NextAfter(m.now()); ok {
					ui.Text(c, locales.AutomationsNextRun(next.Format("01-02 15:04"))).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				}
			}
			histOpen := m.autoDlg.openHistory[job.ID]
			histLabel := locales.AutomationsHistory(fmt.Sprintf("%d", len(job.History)))
			histVar := action.ButtonVariant(0)
			if histOpen {
				histVar = action.Primary
			}
			if action.Button(c, histLabel, action.ButtonProps{Size: theme.Small, Variant: histVar}).
				Label("history " + job.ID).Shrink(0).Clicked() {
				if m.autoDlg.openHistory == nil {
					m.autoDlg.openHistory = map[string]bool{}
				}
				m.autoDlg.openHistory[job.ID] = !histOpen
			}
			if job.LastSessionID != "" {
				if action.Button(c, locales.AutomationsOpenLast(), action.ButtonProps{Size: theme.Small}).
					Label("open-last " + job.ID).Shrink(0).Clicked() {
					m.openAutomationTarget(job, job.LastSessionID)
				}
			}
		})
		if m.autoDlg.openHistory[job.ID] {
			m.automationHistoryList(c, tk, job)
		}
		if job.PausedReason != "" {
			ui.Row(c).Gap(6).Padding(6, 10).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
				Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
				ui.Icon(c, lucide.TriangleAlert()).FontSize(13).TextColor(tk.ErrorText).Shrink(0)
				ui.Text(c, job.PausedReason).FontSize(11).TextColor(tk.ErrorText).Grow(1).MinWidth(0).MaxLines(2)
			})
		} else if job.LastError != "" {
			ui.Text(c, job.LastError).FontSize(11).TextColor(tk.ErrorText).MaxLines(2)
		}
	})
}

func (m *Model) openAutomationTarget(job config.Automation, refID string) {
	if refID == "" {
		return
	}
	m.autoDlg.open = false
	if job.WorkflowID != "" || job.EffectiveTrigger() == config.TriggerGitHubCIFailure {
		m.OpenWorkflowRun(refID)
		return
	}
	m.OpenSession(refID)
}

func (m *Model) automationHistoryList(c *ui.Context, tk *theme.Tokens, job config.Automation) {
	ui.Column(c).Padding(8, 10).Gap(4).Radius(tk.BorderRadiusSM).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		if len(job.History) == 0 {
			ui.Text(c, locales.AutomationsHistoryEmpty()).FontSize(11).TextColor(tk.TextDescription)
			return
		}
		for _, run := range job.History {
			r := run
			statusLabel, statusColor := automationRunStatusStyle(r.Status)
			trigLabel := locales.AutomationsTriggerCron()
			switch r.Trigger {
			case config.TriggerManual:
				trigLabel = locales.AutomationsTriggerManual()
			case config.TriggerGitHubCIFailure:
				trigLabel = locales.AutomationsTriggerCI()
			}
			when := r.StartedAt.Local().Format("01-02 15:04")
			if !r.FinishedAt.IsZero() && r.FinishedAt.After(r.StartedAt) {
				dur := r.FinishedAt.Sub(r.StartedAt).Round(time.Second)
				when += " · " + dur.String()
			}
			preview := firstLine(strings.TrimSpace(r.Summary))
			if preview == "" && r.Error != "" {
				preview = firstLine(strings.TrimSpace(r.Error))
			}
			canOpen := r.SessionID != "" || r.RunID != ""
			row := ui.ButtonBase(c.Key(autoModalKey("hist:"+job.ID+":"+r.ID))).
				Label("open-run "+r.ID).
				Row().FillWidth().Gap(8).Padding(5, 6).AlignItems(ui.Center).
				Radius(tk.BorderRadiusSM).Disabled(!canOpen)
			if canOpen {
				row.Cursor(ui.CursorPointer)
				if row.Hovered() {
					row.Background(tk.FillQuaternary)
				}
			}
			row.Children(func() {
				display.Tag(c, statusLabel, display.TagProps{Size: theme.Small, Color: statusColor}).Shrink(0)
				ui.Text(c, when).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
				display.Tag(c, trigLabel, display.TagProps{Size: theme.Small}).Shrink(0)
				if preview != "" {
					pCol := tk.TextSecondary
					if r.Status == "failed" {
						pCol = tk.ErrorText
					}
					ui.Text(c, preview).FontSize(11).TextColor(pCol).SingleLine().Grow(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				if canOpen {
					ui.Icon(c, lucide.ChevronRight()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				}
			})
			if row.Clicked() && canOpen {
				m.autoDlg.open = false
				if r.RunID != "" {
					m.OpenWorkflowRun(r.RunID)
				} else {
					m.OpenSession(r.SessionID)
				}
			}
		}
	})
}

func automationRunStatusStyle(status string) (string, display.TagColor) {
	switch status {
	case "done":
		return locales.AutomationsRunDone(), display.TagSuccess
	case "failed":
		return locales.AutomationsRunFailedStatus(), display.TagError
	case "interrupted":
		return locales.AutomationsRunInterrupted(), display.TagWarning
	default:
		return locales.AutomationsRunRunning(), display.TagProcessing
	}
}

func (m *Model) runAutomationNow(job config.Automation) {
	runner := m.autoDlg.runner
	if runner == nil {
		return
	}
	m.autoDlg.running[job.ID] = true
	finish := func(sessionID string, err error) {
		delete(m.autoDlg.running, job.ID)
		_ = m.refreshManagedAutomations(false)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.AutomationsRunFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.AutomationsStarted(job.Name), Type: feedback.ToastSuccess})
		if sessionID != "" {
			m.openAutomationTarget(job, sessionID)
		}
	}
	if m.post == nil {
		sid, err := runner(context.Background(), job)
		finish(sid, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sid, err := runner(ctx, job)
		post(func() { finish(sid, err) })
	})
}
