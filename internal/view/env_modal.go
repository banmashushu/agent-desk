package view

import (
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type envForm struct {
	open        bool
	id          string
	name        string
	path        string
	provider    string
	model       string
	permission  string
	worktree    bool
	setupScript string
	scriptsText string
	envText     string
	picking     bool
	problem     string
}

func (m *Model) environments() *config.Environments {
	if m.settings.hooks == nil {
		return nil
	}
	return m.settings.hooks.Environments
}

func (m *Model) environmentFor(path string) (config.Environment, bool) {
	envs := m.environments()
	if envs == nil || path == "" {
		return config.Environment{}, false
	}
	return envs.ByPath(path)
}

func (m *Model) openNewEnvironment() {
	m.envDlg = envForm{open: true, path: m.lastCwd}
	if m.envDlg.path == "" {
		m.envDlg.path = m.home
	}
	if h := m.settings.hooks; h != nil && h.Store != nil {
		m.envDlg.worktree = h.Store.Get().Worktree
	}
}

func (m *Model) openEnvironmentFor(path string) {
	clean := filepath.Clean(path)
	if env, ok := m.environmentFor(clean); ok {
		m.envDlg = envForm{
			open:        true,
			id:          env.ID,
			name:        env.Name,
			path:        env.Path,
			provider:    string(env.Provider),
			model:       env.Model,
			permission:  string(env.Permission),
			worktree:    env.Worktree,
			setupScript: env.SetupScript,
			scriptsText: config.FormatScriptsText(env.Scripts),
			envText:     config.FormatEnvText(env.Env),
		}
		return
	}
	f := envForm{open: true, path: clean}
	if h := m.settings.hooks; h != nil && h.Store != nil {
		f.worktree = h.Store.Get().Worktree
	}
	m.envDlg = f
}

func (m *Model) chooseEnvFolder() {
	if m.envDlg.picking || m.post == nil {
		return
	}
	m.envDlg.picking = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		dir, err := pick()
		m.toMain(post, func() {
			m.envDlg.picking = false
			if err != nil {
				slog.Warn("picking an environment folder failed", "error", err)
				return
			}
			if dir != "" {
				m.envDlg.path = dir
				m.envDlg.problem = ""
			}
		})
	})
}

func (m *Model) saveEnvironment() {
	envs := m.environments()
	if envs == nil {
		return
	}
	path := strings.TrimSpace(m.envDlg.path)
	if !isDir(path) {
		m.envDlg.problem = locales.NewSessionFolderInvalid()
		return
	}
	saved, err := envs.Save(config.Environment{
		ID:          m.envDlg.id,
		Name:        strings.TrimSpace(m.envDlg.name),
		Path:        filepath.Clean(path),
		Provider:    agent.Provider(m.envDlg.provider),
		Model:       strings.TrimSpace(m.envDlg.model),
		Permission:  agent.Permission(m.envDlg.permission),
		Worktree:    m.envDlg.worktree,
		SetupScript: strings.TrimSpace(m.envDlg.setupScript),
		Scripts:     config.ParseScriptsText(m.envDlg.scriptsText),
		Env:         config.ParseEnvText(m.envDlg.envText),
	})
	if err != nil {
		slog.Warn("saving project environment failed", "error", err)
		m.envDlg.problem = locales.EnvSaveFailed()
		return
	}
	m.lastCwd = saved.Path
	m.envDlg = envForm{}
	m.toast(feedback.ToastProps{Title: locales.EnvSaved(saved.DisplayName()), Type: feedback.ToastSuccess})
}

func (m *Model) deleteEnvironment() {
	envs := m.environments()
	if envs == nil || m.envDlg.id == "" {
		return
	}
	name := strings.TrimSpace(m.envDlg.name)
	if name == "" {
		name = filepath.Base(m.envDlg.path)
	}
	if err := envs.Delete(m.envDlg.id); err != nil {
		slog.Warn("deleting project environment failed", "error", err)
		m.envDlg.problem = locales.EnvDeleteFailed()
		return
	}
	m.envDlg = envForm{}
	m.toast(feedback.ToastProps{Title: locales.EnvDeleted(name), Type: feedback.ToastSuccess})
}

func (m *Model) envModal(c *ui.Context, tk *theme.Tokens) {
	title := locales.EnvAddTitle()
	if m.envDlg.id != "" {
		title = locales.EnvEditTitle()
	}
	providerOpts := []field.SelectOption{
		{Value: "", Label: locales.EnvDefault()},
		{Value: string(agent.Codex), Label: "Codex"},
		{Value: string(agent.Claude), Label: "Claude"},
		{Value: string(agent.Antigravity), Label: "Antigravity"},
	}
	for _, p := range m.core.Providers() {
		if !p.BuiltIn() {
			providerOpts = append(providerOpts, field.SelectOption{Value: string(p), Label: providerName(p)})
		}
	}
	permOpts := []field.SelectOption{
		{Value: "", Label: locales.EnvDefault()},
		{Value: string(agent.PermissionPlan), Label: permissionName(agent.PermissionPlan)},
		{Value: string(agent.PermissionAsk), Label: permissionName(agent.PermissionAsk)},
		{Value: string(agent.PermissionEdit), Label: permissionName(agent.PermissionEdit)},
		{Value: string(agent.PermissionAuto), Label: permissionName(agent.PermissionAuto)},
	}
	feedback.Modal(c, &m.envDlg.open, feedback.ModalProps{
		Title:    title,
		Width:    540,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			ui.Scroll(c).MaxHeight(480).Vertical().Children(func() {
				ui.Column(c).Gap(12).Children(func() {
					// Folder path + Choose
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.NewSessionFolder())
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Grow(1).MinWidth(0).Children(func() {
								field.Input(c, &m.envDlg.path, field.InputProps{Placeholder: "/path/to/project"}).Label(locales.NewSessionFolder())
							})
							if action.Button(c, locales.NewSessionChoose(), action.ButtonProps{}).Disabled(m.envDlg.picking).Clicked() {
								m.chooseEnvFolder()
							}
						})
					})
					// Display name
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.EnvName())
						placeholder := locales.EnvNamePlaceholder()
						if p := strings.TrimSpace(m.envDlg.path); p != "" {
							placeholder = filepath.Base(p)
						}
						field.Input(c, &m.envDlg.name, field.InputProps{Placeholder: placeholder}).Label(locales.EnvName())
					})
					// Default Agent + Permission side by side
					ui.Row(c).Gap(12).Children(func() {
						ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
							formLabel(c, tk, locales.EnvProvider())
							field.Select(c, &m.envDlg.provider, field.SelectProps{Options: providerOpts}).Label(locales.EnvProvider())
						})
						ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
							formLabel(c, tk, locales.EnvPermission())
							field.Select(c, &m.envDlg.permission, field.SelectProps{Options: permOpts}).Label(locales.EnvPermission())
						})
					})
					// Default Model
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.EnvModel())
						field.Input(c, &m.envDlg.model, field.InputProps{Placeholder: locales.ModelDefault()}).Label(locales.EnvModel())
					})
					// Default Worktree toggle
					ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Basis(0).Gap(2).Children(func() {
							ui.Text(c, locales.NewSessionWorktree()).TextColor(tk.Text)
							ui.Text(c, locales.SettingsWorktreeDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
						})
						choice.Switch(c, &m.envDlg.worktree, choice.SwitchProps{}).Label(locales.NewSessionWorktree())
					})
					// Worktree setup script
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.EnvSetupScript())
						field.Input(c, &m.envDlg.setupScript, field.InputProps{Placeholder: locales.EnvSetupPlaceholder()}).Label(locales.EnvSetupScript())
					})
					// Quick project scripts
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.EnvScripts())
						field.TextArea(c, &m.envDlg.scriptsText, field.TextAreaProps{
							Placeholder: locales.EnvScriptsPlaceholder(),
							MinRows:     3,
							MaxRows:     6,
						}).Label(locales.EnvScripts())
					})
					// Environment variables
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.EnvVars())
						field.TextArea(c, &m.envDlg.envText, field.TextAreaProps{
							Placeholder: "KEY=VALUE\nNODE_ENV=development",
							MinRows:     3,
							MaxRows:     6,
						}).Label(locales.EnvVars())
					})
					if m.envDlg.problem != "" {
						ui.Text(c, m.envDlg.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
					}
				})
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if m.envDlg.id != "" {
					if action.Button(c, locales.EnvDelete(), action.ButtonProps{}).TextColor(tk.ErrorText).Clicked() {
						m.deleteEnvironment()
					}
				}
				ui.Box(c).Grow(1)
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Clicked() {
					m.envDlg = envForm{}
				}
				if action.Button(c, locales.EnvSave(), action.ButtonProps{Variant: action.Primary}).Clicked() {
					m.saveEnvironment()
				}
			})
		})
	})
}
