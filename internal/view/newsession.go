package view

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// newSessionForm is the new-session dialog: which agent, and which folder
// it works in.
type newSessionForm struct {
	open bool
	// provider indexes the core's providers.
	provider int
	// model is the model chosen for the agent, "" for its default.
	model string
	// worktree starts the session in its own git worktree.
	worktree bool
	// permission is how freely the session's agent works at first, as the
	// user chose it for permissionOf; otherwise the settings' default for
	// the agent chosen.
	permission   string
	permissionOf agent.Provider
	cwd          string
	// picking is set while the system's folder picker is up, creating while
	// a session in its own worktree is being made.
	picking, creating bool
	// problem says why the session was not created.
	problem string
}

// openNewSession opens the dialog on the folder used last; while a session
// is being made it only shows the dialog again.
func (m *Model) openNewSession() {
	m.openNewSessionAt("")
}

// openNewSessionAt opens the dialog pre-filled with dir (or the last used
// folder when dir is empty).
func (m *Model) openNewSessionAt(dir string) {
	if m.newSession.creating {
		m.newSession.open = true
		return
	}
	cwd := dir
	if cwd == "" {
		cwd = m.lastCwd
	}
	if cwd == "" {
		cwd = m.home
	}
	m.newSession = newSessionForm{open: true, cwd: cwd}
	if h := m.settings.hooks; h != nil && h.Store != nil {
		m.newSession.worktree = h.Store.Get().Worktree
	}
	if env, ok := m.environmentFor(cwd); ok {
		m.newSession.worktree = env.Worktree
		if env.Provider != "" {
			for i, p := range m.core.Providers() {
				if p == env.Provider {
					m.newSession.provider = i
					break
				}
			}
		}
		if env.Model != "" {
			m.newSession.model = env.Model
		}
		if env.Permission != "" {
			providers := m.core.Providers()
			if len(providers) > 0 {
				p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
				m.newSession.permission = string(agent.FitPermission(p, env.Permission))
				m.newSession.permissionOf = p
			}
		}
	}
}

// createSession creates the session the dialog describes and selects it.
// One in its own worktree is made off the main thread, as git may take a
// while; the dialog waits for it. It reports whether the session was made,
// or is being made; when not, the dialog says why.
func (m *Model) createSession() bool {
	if m.newSession.creating {
		return true
	}
	req, ok := m.sessionRequest()
	if !ok {
		return false
	}
	if !req.Worktree || m.post == nil {
		id, err := m.core.NewSession(req)
		m.sessionCreated(req.Cwd, id, err)
		return err == nil
	}
	m.newSession.creating, m.newSession.problem = true, ""
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.NewSession(req)
		post(func() { m.sessionCreated(req.Cwd, id, err) })
	})
	return true
}

// sessionRequest is the session the dialog describes, if it describes one.
func (m *Model) sessionRequest() (app.NewSessionRequest, bool) {
	providers := m.core.Providers()
	if len(providers) == 0 {
		m.newSession.problem = locales.NewSessionNoAgents()
		return app.NewSessionRequest{}, false
	}
	p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
	m.fitModelChoice()
	cwd := strings.TrimSpace(m.newSession.cwd)
	if !isDir(cwd) {
		m.newSession.problem = locales.NewSessionFolderInvalid()
		return app.NewSessionRequest{}, false
	}
	clean := filepath.Clean(cwd)
	req := app.NewSessionRequest{
		Provider: p, Cwd: clean, Model: m.newSession.model, Worktree: m.newSession.worktree,
		Permission: m.newSessionPermission(p),
	}
	if env, ok := m.environmentFor(clean); ok {
		req.Env = env.EnvList()
		req.SetupScript = env.SetupScript
	}
	return req, true
}

// sessionCreated selects the new session and closes the dialog, or says in
// the dialog why there is none.
func (m *Model) sessionCreated(cwd, id string, err error) {
	m.newSession.creating = false
	if err != nil {
		m.newSession.problem = createProblem(err)
		return
	}
	m.lastCwd = cwd
	m.newSession = newSessionForm{}
	m.showSession()
	m.Refresh()
	m.Select(id)
}

func createProblem(err error) string {
	switch {
	case errors.Is(err, app.ErrNotRepo):
		return locales.NewSessionNotRepo()
	case errors.Is(err, app.ErrNoCommits):
		return locales.NewSessionNoCommits()
	default:
		slog.Warn("creating a session failed", "error", err)
		return locales.NewSessionFailed()
	}
}

// fitModelChoice drops a chosen model the chosen agent does not run, as
// after switching agents.
func (m *Model) fitModelChoice() {
	providers := m.core.Providers()
	if m.newSession.model == "" || len(providers) == 0 {
		return
	}
	p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
	if !hasModel(m.core.Models(p), m.newSession.model) {
		m.newSession.model = ""
	}
}

func isDir(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// chooseFolder shows the system's folder picker off the main thread, as it
// waits for the user, and fills in the folder chosen.
func (m *Model) chooseFolder() {
	if m.newSession.picking || m.post == nil {
		return
	}
	m.newSession.picking = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		path, err := pick()
		post(func() {
			m.newSession.picking = false
			if err != nil {
				slog.Warn("the folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.newSession.cwd = path
				m.newSession.problem = ""
			}
		})
	})
}

func pickFolderDialog() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: locales.NewSessionFolder(), Directory: true, CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func (m *Model) newSessionDialog(c *ui.Context, tk *theme.Tokens) {
	providers := m.core.Providers()
	created := feedback.Modal(c, &m.newSession.open, feedback.ModalProps{
		Title:      locales.NewSessionTitle(),
		OkText:     locales.NewSessionCreate(),
		CancelText: locales.NewSessionCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			if len(providers) > 1 {
				best, hasBest := m.bestQuotaProvider(providers)
				selected := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					formLabel(c, tk, locales.NewSessionAgent())
					ui.Spacer(c)
					m.quotaHintTag(c, selected, best, hasBest)
				})
				action.Segmented(c, &m.newSession.provider, providerNames(providers), action.SegmentedProps{})
			}
			if len(providers) > 0 {
				m.fitModelChoice()
				p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
				formLabel(c, tk, locales.ModelLabel())
				picker(c, &m.newSession.model, pickOptions(modelOptions(m.core.Models(p), m.newSession.model)), pickerProps{Filled: true}).
					Label(locales.ModelLabel())
			}
			formLabel(c, tk, locales.NewSessionFolder())
			m.folderRow(c)
			choice.Checkbox(c, &m.newSession.worktree, locales.NewSessionWorktree(), choice.CheckboxProps{})
			if len(providers) > 0 {
				p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
				shown := string(m.newSessionPermission(p))
				chosen := shown
				formLabel(c, tk, locales.PermissionLabel())
				picker(c, &chosen, permissionOptions(p), pickerProps{Filled: true}).Label(locales.PermissionLabel())
				if chosen != shown {
					m.newSession.permission, m.newSession.permissionOf = chosen, p
				}
			}
			if m.newSession.creating {
				ui.Text(c, locales.NewSessionCreating()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			}
			if m.newSession.problem != "" {
				ui.Text(c, m.newSession.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}
		})
	})
	if created {
		m.createSession()
	}
}

func (m *Model) folderRow(c *ui.Context) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			field.Input(c, &m.newSession.cwd, field.InputProps{Invalid: m.newSession.problem != ""}).
				Label(locales.NewSessionFolder())
		})
		choose := action.Button(c, locales.NewSessionChoose(), action.ButtonProps{}).Disabled(m.newSession.picking)
		if choose.Clicked() {
			m.chooseFolder()
		}
	})
}

func formLabel(c *ui.Context, tk *theme.Tokens, text string) {
	ui.Text(c, text).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
}

func providerNames(ps []agent.Provider) []string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = providerName(p)
	}
	return names
}

// newSessionPermission is the permission the dialog starts agent p with:
// the one chosen, when p offers it, or else the settings' default for p.
func (m *Model) newSessionPermission(p agent.Provider) agent.Permission {
	chosen := agent.Permission(m.newSession.permission)
	if m.newSession.permissionOf == p && chosen.Valid() && agent.FitPermission(p, chosen) == chosen {
		return chosen
	}
	return m.defaultPermission(p)
}

// defaultPermission is how a new session of agent p works when the user
// chose nothing for it: the settings' default, or the agent's own.
func (m *Model) defaultPermission(p agent.Provider) agent.Permission {
	if h := m.settings.hooks; h != nil && h.Store != nil {
		return h.Store.Get().Permission(p)
	}
	return agent.DefaultPermission(p)
}

// defaultPermissionIn is how a new session of agent p in folder cwd works
// when the user chose nothing for it: the saved project's permission when
// cwd is one that sets it, or else defaultPermission. Scheduled
// automations resolve theirs the same way (config.NewSessionPermission).
func (m *Model) defaultPermissionIn(p agent.Provider, cwd string) agent.Permission {
	if h := m.settings.hooks; h != nil && h.Store != nil {
		return config.NewSessionPermission(h.Store.Get(), h.Environments, p, cwd)
	}
	return m.defaultPermission(p)
}
