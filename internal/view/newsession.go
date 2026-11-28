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
	// restricted makes a Codex session ask before every change.
	restricted bool
	cwd        string
	// picking is set while the system's folder picker is up, creating while
	// a session in its own worktree is being made.
	picking, creating bool
	// problem says why the session was not created.
	problem string
}

// openNewSession opens the dialog on the folder used last; while a session
// is being made it only shows the dialog again.
func (m *Model) openNewSession() {
	if m.newSession.creating {
		m.newSession.open = true
		return
	}
	cwd := m.lastCwd
	if cwd == "" {
		cwd = m.home
	}
	m.newSession = newSessionForm{open: true, cwd: cwd}
	if h := m.settings.hooks; h != nil {
		defaults := h.Store.Get()
		m.newSession.worktree, m.newSession.restricted = defaults.Worktree, defaults.AskEveryChange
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
	return app.NewSessionRequest{
		Provider: p, Cwd: filepath.Clean(cwd), Model: m.newSession.model, Worktree: m.newSession.worktree,
		Restricted: m.newSession.restricted && p == agent.Codex,
	}, true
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
	m.settingsOpen = false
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
	if !m.newSession.open {
		return
	}
	providers := m.core.Providers()
	created := feedback.Modal(c, &m.newSession.open, feedback.ModalProps{
		Title:      locales.NewSessionTitle(),
		OkText:     locales.NewSessionCreate(),
		CancelText: locales.NewSessionCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			if len(providers) > 1 {
				formLabel(c, tk, locales.NewSessionAgent())
				action.Segmented(c, &m.newSession.provider, providerNames(providers), action.SegmentedProps{})
			}
			if len(providers) > 0 {
				m.fitModelChoice()
				p := providers[min(max(m.newSession.provider, 0), len(providers)-1)]
				formLabel(c, tk, locales.ModelLabel())
				field.Select(c, &m.newSession.model, field.SelectProps{
					Options: modelOptions(m.core.Models(p), m.newSession.model),
				}).Label(locales.ModelLabel())
			}
			formLabel(c, tk, locales.NewSessionFolder())
			m.folderRow(c)
			choice.Checkbox(c, &m.newSession.worktree, locales.NewSessionWorktree(), choice.CheckboxProps{})
			if len(providers) > 0 && providers[min(max(m.newSession.provider, 0), len(providers)-1)] == agent.Codex {
				choice.Checkbox(c, &m.newSession.restricted, locales.NewSessionAskEveryChange(), choice.CheckboxProps{})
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
