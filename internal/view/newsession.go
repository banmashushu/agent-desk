package view

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// draftSessionID is the reserved in-memory snapshot ID for an unsent new
// session draft. Nothing is written to disk and no git worktree is created
// until the user sends the first message.
const draftSessionID = "__draft__"

var (
	// errDraftProblem signals a validation or creation failure already shown
	// inline in the draft view; the caller keeps the draft intact without
	// duplicating a generic send-error toast.
	errDraftProblem = errors.New("view: draft problem shown inline")
	// errDraftCreating signals that async worktree creation is underway for
	// the draft's first message, so the draft text stays visible until done.
	errDraftCreating = errors.New("view: draft worktree creation in progress")
)

func isDraftSession(id string) bool {
	return id == draftSessionID
}

// newSessionForm holds the in-memory state of an unsent draft new session:
// chosen agent, folder, worktree toggle, model, effort, speed tier, plan mode,
// and permission.
type newSessionForm struct {
	open bool
	// provider indexes the core's providers.
	provider int
	// model is the model chosen for the agent, "" for its default.
	model string
	// effort is the reasoning effort chosen for the agent, "" for default.
	effort string
	// serviceTier is the speed tier chosen (e.g. Codex Fast Mode).
	serviceTier string
	// planMode starts the session in orthogonal read-only planning mode.
	planMode bool
	// worktree starts the session in its own git worktree.
	worktree bool
	// permission is how freely the session's agent works at first, as the
	// user chose it for permissionOf; otherwise the settings' default for
	// the agent chosen.
	permission   string
	permissionOf agent.Provider
	// chosen marks what the user picked in this draft: the agent, model and
	// worktree toggle they chose stay when the draft moves to another
	// project; what that project's (or the global) defaults filled in is
	// worked out again for it. A permission is only ever the user's choice:
	// unset, it follows the draft's folder and agent.
	chosen draftChoices
	// linkPrompt is the text an external new-session link put in the
	// composer, so a later link may replace it unless the user changed it.
	linkPrompt string
	cwd        string
	// prevSelected remembers the real session active before opening the draft.
	prevSelected string
	// folderMenuOpen toggles the draft header's quick project switcher popover.
	folderMenuOpen bool
	// picking is set while the system's folder picker is up, creating while
	// a session in its own worktree is being made.
	picking, creating bool
	// problem says why the session was not created.
	problem string
}

// draftChoices says which of a draft's settings the user picked.
type draftChoices struct {
	provider, model, worktree bool
}

// openNewSession opens an inline draft chat on the active project (or the
// folder used last). While a worktree session is already being made, it brings
// that draft back into focus.
func (m *Model) openNewSession() {
	m.openNewSessionAt("")
}

// OpenNewSessionDraft opens a new-session draft for an external deep link
// (agentdesk://new?path=...&prompt=...), optionally picking pathArg when it is
// an existing directory and pre-filling prompt in the composer without sending
// or creating a worktree. While a worktree session is already being created,
// the in-progress draft is brought into focus without overwriting it.
func (m *Model) OpenNewSessionDraft(pathArg, prompt string) {
	dir := m.resolveExistingDir(pathArg)
	if m.newSession.creating {
		// The draft being made stays as it is; the link's draft waits
		// aside for the user.
		m.stashLinkDraft(dir, prompt)
		m.newSession.open = true
		m.selected = draftSessionID
		m.showSession()
		return
	}
	if m.newSession.open && m.draftHandWritten() {
		// The user is writing a draft of their own: a link never touches
		// it, its folder, settings, text, pastes or files. The link's
		// draft waits aside, for the user to switch to or drop: the two
		// are never put together nor sent to the other's folder.
		m.stashLinkDraft(dir, prompt)
		m.selected = draftSessionID
		m.showSession()
		m.focusComposer = true
	} else {
		m.openNewSessionAt(dir)
		m.queueDraftReplace(draftSessionID, prompt)
		m.newSession.linkPrompt = prompt
	}
	m.palette.open = false
	m.inboxOpen = false
	if m.onboarding.open {
		m.onboarding.open = false
		m.onboarding.wasOpen = false
	}
}

// draftHandWritten reports whether the open draft holds anything the user
// wrote or attached, rather than nothing or the text a link put there.
func (m *Model) draftHandWritten() bool {
	if len(m.attached[draftSessionID]) > 0 || len(m.pastedBlocks[draftSessionID]) > 0 {
		return true
	}
	text := strings.TrimSpace(*m.draft(draftSessionID))
	return text != "" && text != strings.TrimSpace(m.newSession.linkPrompt)
}

func (m *Model) resolveExistingDir(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home := m.home
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home == "" {
			return ""
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) || !isDir(p) {
		return ""
	}
	return p
}

// openNewSessionAt opens an inline draft chat pre-filled with dir (or the
// active session's project / last used folder when dir is empty).
func (m *Model) openNewSessionAt(dir string) {
	if m.newSession.creating {
		m.newSession.open = true
		m.selected = draftSessionID
		m.showSession()
		return
	}
	cwd := dir
	if cwd == "" {
		cwd = m.lastCwd
	}
	if cwd == "" && m.selected != "" && !isDraftSession(m.selected) {
		if cur, ok := m.session(m.selected); ok {
			if proj := projectOf(cur); isDir(proj) {
				cwd = proj
			}
		}
	}
	if cwd == "" {
		cwd = m.home
	}
	prev := m.selected
	if isDraftSession(prev) {
		prev = m.newSession.prevSelected
	}
	m.newSession = newSessionForm{
		open:         true,
		cwd:          cwd,
		prevSelected: prev,
	}
	m.applyDraftDefaults(cwd)
	m.clearDraftComposerState()
	m.selected = draftSessionID
	m.showSession()
	m.focusComposer = true
	if m.onSelect != nil {
		m.onSelect(m.draftSnapshot(), true)
	}
}

// applyDraftDefaults fills in what the user did not choose in the draft
// from the defaults for folder cwd: its saved project's, else the global
// settings'. Whatever an earlier folder filled in goes; the user's own
// choices stay. The permission is not stored: unless the user chose one,
// newSessionPermission works it out for the folder and agent each time.
func (m *Model) defaultModelFor(p agent.Provider) string {
	if h := m.settings.hooks; h != nil && h.Store != nil {
		return h.Store.Get().DefaultModel(p)
	}
	return ""
}

// defaultModelIn returns the project environment's model override for p in cwd
// when configured, falling back to the global per-engine DefaultModel setting.
func (m *Model) defaultModelIn(p agent.Provider, cwd string) string {
	if cwd != "" {
		if env, ok := m.environmentFor(filepath.Clean(cwd)); ok && env.Model != "" && (env.Provider == "" || env.Provider == p) {
			return env.Model
		}
	}
	return m.defaultModelFor(p)
}

func (m *Model) applyDraftDefaults(cwd string) {
	ns := &m.newSession
	env, hasEnv := m.environmentFor(cwd)
	if !ns.chosen.worktree {
		ns.worktree = false
		if h := m.settings.hooks; h != nil && h.Store != nil {
			ns.worktree = h.Store.Get().Worktree
		}
		if hasEnv {
			ns.worktree = env.Worktree
		}
	}
	if !ns.chosen.provider {
		ns.provider = 0
		if hasEnv && env.Provider != "" {
			for i, p := range m.core.Providers() {
				if p == env.Provider {
					ns.provider = i
					break
				}
			}
		}
	}
	if !ns.chosen.model {
		ns.model = m.defaultModelFor(m.draftProvider())
		if hasEnv && env.Model != "" {
			ns.model = env.Model
		}
	}
	if ns.effort != "" && !slices.Contains(effortsFor(m.core.Models(m.draftProvider()), m.draftSnapshot()), ns.effort) {
		ns.effort = ""
	}
}

func (m *Model) clearDraftComposerState() {
	if d, ok := m.drafts[draftSessionID]; ok {
		*d = ""
	}
	delete(m.drafts, draftSessionID)
	delete(m.composerBound, draftSessionID)
	delete(m.composerLast, draftSessionID)
	delete(m.pendingDraft, draftSessionID)
	delete(m.attached, draftSessionID)
	delete(m.editResend, draftSessionID)
	delete(m.composerTargets, draftSessionID)
	delete(m.plusOpen, draftSessionID)
	delete(m.modelMenuOpen, draftSessionID)
	m.dropPastes(draftSessionID)
}

// closeDraftSession exits the unsent draft without persisting anything and
// restores the previously selected real session.
func (m *Model) closeDraftSession() {
	if !m.newSession.open || m.newSession.creating {
		return
	}
	prev := m.newSession.prevSelected
	m.newSession = newSessionForm{}
	m.clearDraftComposerState()
	if m.selected == draftSessionID {
		m.selected = ""
		for _, s := range m.sessions {
			if s.ID == prev {
				m.selected = prev
				break
			}
		}
		if m.selected == "" && len(m.sessions) > 0 {
			m.selected = m.sessions[0].ID
		}
		if m.onSelect != nil {
			s, ok := m.Selected()
			m.onSelect(s, ok)
		}
	}
}

func (m *Model) draftProvider() agent.Provider {
	providers := m.core.Providers()
	if len(providers) == 0 {
		return agent.Codex
	}
	return providers[min(max(m.newSession.provider, 0), len(providers)-1)]
}

func (m *Model) draftSnapshot() agent.Snapshot {
	p := m.draftProvider()
	m.fitModelChoice()
	return agent.Snapshot{
		ID:          draftSessionID,
		Title:       locales.NewSessionTitle(),
		Provider:    p,
		ModelChoice: m.newSession.model,
		Effort:      m.newSession.effort,
		ServiceTier: m.newSession.serviceTier,
		Permission:  m.newSessionPermission(p),
		PlanMode:    m.newSession.planMode,
		Cwd:         strings.TrimSpace(m.newSession.cwd),
		Status:      agent.StatusIdle,
	}
}

func (m *Model) setDraftProvider(idx int) {
	providers := m.core.Providers()
	if len(providers) == 0 {
		return
	}
	idx = min(max(idx, 0), len(providers)-1)
	if idx == m.newSession.provider {
		return
	}
	m.newSession.provider = idx
	m.newSession.chosen.provider = true
	m.newSession.problem = ""
	p := providers[idx]
	if !m.newSession.chosen.model {
		m.newSession.model = m.defaultModelFor(p)
		if env, ok := m.environmentFor(strings.TrimSpace(m.newSession.cwd)); ok && env.Model != "" && (env.Provider == "" || env.Provider == p) {
			m.newSession.model = env.Model
		}
	}
	m.fitModelChoice()
	if p != agent.Codex {
		m.newSession.serviceTier = ""
	}
	if m.newSession.effort != "" {
		if !slices.Contains(effortsFor(m.core.Models(p), m.draftSnapshot()), m.newSession.effort) {
			m.newSession.effort = ""
		}
	}
}

func (m *Model) setDraftCwd(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	m.newSession.cwd = dir
	m.newSession.problem = ""
	m.newSession.folderMenuOpen = false
	m.applyDraftDefaults(dir)
	m.fitModelChoice()
	if m.onSelect != nil && m.selected == draftSessionID {
		m.onSelect(m.draftSnapshot(), true)
	}
}

// sendDraftNewSession materializes the draft into a real session and
// dispatches the user's first message. When Worktree is enabled and m.post is
// available, git worktree creation runs off the main thread while keeping the
// user's text and attachments intact on error.
func (m *Model) sendDraftNewSession(composed string, files []string) error {
	if m.newSession.creating {
		return errDraftCreating
	}
	req, ok := m.sessionRequest()
	if !ok {
		return errDraftProblem
	}
	filesCopy := slices.Clone(files)
	// dispatch sends the first message, first being what the composer held
	// for it, which comes back in the new session's composer if it fails.
	dispatch := func(newID string, first handedDraft) error {
		var sendErr error
		if len(filesCopy) > 0 {
			sendErr = m.core.SendFiles(newID, composed, filesCopy)
		} else {
			sendErr = m.core.Send(newID, composed)
		}
		// What the user wrote in the draft since this message went is the
		// new session's next draft.
		next := m.takeDraft(draftSessionID)
		m.lastCwd = req.Cwd
		m.newSession = newSessionForm{}
		m.clearDraftComposerState()
		m.showSession()
		m.Refresh()
		m.Select(newID)
		m.focusComposer = true
		if sendErr != nil {
			next = first.before(next)
		}
		m.putDraft(newID, next)
		return sendErr
	}

	if !req.Worktree || m.post == nil {
		id, err := m.core.NewSession(req)
		if err != nil {
			m.newSession.problem = createProblem(err)
			return errDraftProblem
		}
		return dispatch(id, m.takeDraft(draftSessionID))
	}

	// The message leaves the composer while the worktree is made, so the
	// user may write the next one meanwhile; it comes back if the session
	// cannot be made.
	sent := m.takeDraft(draftSessionID)
	m.queueDraftReplace(draftSessionID, "")
	m.newSession.creating, m.newSession.problem = true, ""
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.NewSession(req)
		post(func() {
			m.newSession.creating = false
			if err != nil {
				m.newSession.problem = createProblem(err)
				m.putDraft(draftSessionID, sent.before(m.takeDraft(draftSessionID)))
				return
			}
			if sendErr := dispatch(id, sent); sendErr != nil {
				m.sendFailure = sendFailureMessage(sendErr)
			}
		})
	})
	return errDraftCreating
}

// takeDraft takes session id's composer content out: its text, pastes and
// files.
func (m *Model) takeDraft(id string) handedDraft {
	d := handedDraft{
		text:   *m.draft(id),
		pastes: slices.Clone(m.pastedBlocks[id]),
		files:  slices.Clone(m.attached[id]),
	}
	*m.draft(id) = ""
	delete(m.attached, id)
	m.dropPastes(id)
	return d
}

// putDraft puts d in session id's composer, in place of what it holds.
func (m *Model) putDraft(id string, d handedDraft) {
	if d.text != "" || *m.draft(id) != "" {
		m.queueDraftReplace(id, d.text)
	}
	if len(d.pastes) > 0 {
		m.pastedBlocks[id] = slices.Clone(d.pastes)
	} else {
		m.dropPastes(id)
	}
	if len(d.files) > 0 {
		m.attached[id] = slices.Clone(d.files)
	} else {
		delete(m.attached, id)
	}
}

// before is d followed by later, as one draft: d's text, a blank line and
// later's text, the pastes of each where they were, and both's files.
func (d handedDraft) before(later handedDraft) handedDraft {
	if strings.TrimSpace(later.text) == "" && len(later.pastes) == 0 && len(later.files) == 0 {
		return d
	}
	if strings.TrimSpace(d.text) == "" && len(d.pastes) == 0 && len(d.files) == 0 {
		return later
	}
	out := handedDraft{text: d.text, pastes: slices.Clone(d.pastes), files: slices.Clone(d.files)}
	for i := range out.pastes {
		if out.pastes[i].At < 0 {
			out.pastes[i].At = len([]rune(d.text)) // its end, not the end of both
		}
	}
	sep := ""
	if out.text != "" && later.text != "" {
		sep = "\n\n"
	}
	shift := len([]rune(out.text + sep))
	out.text += sep + later.text
	for _, p := range later.pastes {
		if p.At >= 0 {
			p.At += shift
		}
		p.before, p.after = "", ""
		out.pastes = append(out.pastes, p)
	}
	for _, f := range later.files {
		if !slices.Contains(out.files, f) {
			out.files = append(out.files, f)
		}
	}
	return out
}

// createSession creates the session the draft form describes and selects it.
// One in its own worktree is made off the main thread, as git may take a
// while. It reports whether the session was made, or is being made; when not,
// m.newSession.problem says why.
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

// sessionRequest is the session the draft describes, if it describes one.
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
	tier := m.newSession.serviceTier
	if p != agent.Codex {
		tier = ""
	}
	// An agent that cannot be held to the mode chosen is not started in a
	// freer one: the user chooses one it supports.
	mode := m.newSessionPermission(p)
	if m.newSession.planMode {
		mode = agent.PermissionPlan
	}
	if !agent.Supports(p, mode) {
		names := make([]string, 0, 4)
		for _, q := range agent.SupportedPermissions(p) {
			names = append(names, permissionName(q))
		}
		m.newSession.problem = locales.NewSessionModeUnsupported(providerName(p), permissionName(mode), strings.Join(names, " / "))
		return app.NewSessionRequest{}, false
	}
	req := app.NewSessionRequest{
		Provider:    p,
		Cwd:         clean,
		Model:       m.newSession.model,
		Effort:      m.newSession.effort,
		ServiceTier: tier,
		PlanMode:    m.newSession.planMode,
		Worktree:    m.newSession.worktree,
		Permission:  m.newSessionPermission(p),
	}
	req.Env, req.SetupScript = m.projectAndAccountEnv(clean, p)
	return req, true
}

// projectAndAccountEnv combines the saved project environment variables & setup
// script for cwd with any active multi-account credential overrides for p.
func (m *Model) projectAndAccountEnv(cwd string, p agent.Provider) ([]string, string) {
	var envList []string
	var setupScript string
	if env, ok := m.environmentFor(cwd); ok {
		envList = append(envList, env.EnvList()...)
		setupScript = env.SetupScript
	}
	if m.accountsStore != nil {
		envList = append(envList, m.accountsStore.EnvFor(p)...)
	}
	return envList, setupScript
}

// sessionCreated selects the new session and closes the draft, or records in
// m.newSession.problem why creation failed.
func (m *Model) sessionCreated(cwd, id string, err error) {
	m.newSession.creating = false
	if err != nil {
		m.newSession.problem = createProblem(err)
		return
	}
	m.lastCwd = cwd
	m.newSession = newSessionForm{}
	m.clearDraftComposerState()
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
		m.toMain(post, func() {
			m.newSession.picking = false
			if err != nil {
				slog.Warn("the folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.setDraftCwd(path)
			}
		})
	})
}

// activeDialogParent returns the currently focused or open MyGo window so
// native macOS open/save panels present as non-blocking window sheets
// (beginSheetModalForWindow:completionHandler:) instead of synchronous
// application-modal runModal loops that can freeze the main thread.
func activeDialogParent() *mygo.Window {
	if w := mygo.FocusedWindow(); w != nil {
		return w
	}
	if ws := mygo.Windows(); len(ws) > 0 {
		return ws[0]
	}
	return nil
}

func pickFolderDialog() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: activeDialogParent(),
		Title:  locales.NewSessionFolder(), Directory: true, CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// draftHeader renders the compact 46px header bar of an unsent draft session:
// interactive project folder selector on the left, close button on the right.
func (m *Model) draftHeader(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Row(c).Height(46).Shrink(0).PaddingX(16).Gap(8).AlignItems(ui.Center).Children(func() {
		m.draftFolderPicker(c, tk, s)
		ui.Text(c, locales.NewSessionTitle()).FontSize(13).FontWeight(500).TextColor(tk.TextDescription).SingleLine()
		ui.Spacer(c).MinWidth(8)
		if action.ActionIcon(c.Key(itemKey("draft-close")), lucide.X(), small(locales.DraftClose())).
			Label(locales.DraftClose()).Disabled(m.newSession.creating).Shrink(0).Clicked() {
			m.closeDraftSession()
		}
	})
}

func (m *Model) draftFolderPicker(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	folderName := filepath.Base(strings.TrimSpace(s.Cwd))
	if env, ok := m.environmentFor(s.Cwd); ok {
		folderName = env.DisplayName()
	}
	if folderName == "" || folderName == "." || folderName == string(filepath.Separator) {
		folderName = locales.NewSessionFolder()
	}
	projects := m.knownProjectPaths(s.Cwd)

	trigger := ui.ButtonBase(c.Key(menuKey{"draft-folder-btn", draftSessionID})).Label(locales.DraftSwitchFolder()).
		Row().Gap(6).Padding(0, 10).Height(28).Radius(tk.BorderRadius).AlignItems(ui.Center).
		Background(tk.FillQuaternary).Cursor(ui.CursorPointer).Disabled(m.newSession.creating || m.newSession.picking).Shrink(1).MinWidth(0)
	if trigger.Hovered() || m.newSession.folderMenuOpen {
		trigger.Background(tk.FillTertiary)
	}
	trigger.Children(func() {
		ui.Icon(c, lucide.Folder()).FontSize(13).TextColor(tk.TextSecondary).Shrink(0)
		ui.Text(c, folderName).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
		ui.Icon(c, lucide.ChevronDown()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
	})

	if len(projects) <= 1 {
		if trigger.Clicked() {
			m.chooseFolder()
		}
		return
	}

	open := m.newSession.folderMenuOpen
	overlay.Popover(c.Key(menuKey{"draft-folder", draftSessionID}), trigger, &open, overlay.PopoverProps{Placement: overlay.Bottom}, func() {
		ui.Column(c).Width(280).Gap(4).Children(func() {
			ui.Text(c, locales.NewSessionFolder()).Padding(0, 6).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
			ui.Scroll(c).MaxHeight(220).Gap(2).Children(func() {
				for _, p := range projects {
					label := filepath.Base(p)
					if env, ok := m.environmentFor(p); ok {
						label = env.DisplayName()
					}
					selected := filepath.Clean(p) == filepath.Clean(strings.TrimSpace(s.Cwd))
					if settingsChoiceRow(c.Key(menuKey{"df:" + p, draftSessionID}), tk, label, m.displayPath(p), selected) {
						open = false
						m.setDraftCwd(p)
					}
				}
			})
			ui.Box(c).Height(1).Margin(2, 0).Background(tk.BorderSecondary)
			if plusMenuItem(c.Key(menuKey{"df-browse", draftSessionID}), tk, lucide.FolderOpen(), locales.NewSessionChoose()) {
				open = false
				m.chooseFolder()
			}
		})
	})
	m.newSession.folderMenuOpen = open
}

// knownProjectPaths returns deduplicated project folders from saved project
// environments and active sessions for quick draft switching.
func (m *Model) knownProjectPaths(current string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !filepath.IsAbs(clean) || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	add(current)
	if envs := m.environments(); envs != nil {
		for _, env := range envs.List() {
			add(env.Path)
		}
	}
	for _, s := range m.sessions {
		if s.ParentID == "" {
			add(projectOf(s))
		}
	}
	return out
}

// draftCanvas renders the uncluttered opening canvas above the draft composer:
// just a crisp typographic anchor (project name + interactive path) and inline
// status/error feedback when creating a worktree or validating input.
func (m *Model) draftCanvas(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	projectTitle := filepath.Base(strings.TrimSpace(s.Cwd))
	if env, ok := m.environmentFor(s.Cwd); ok {
		projectTitle = env.DisplayName()
	}
	if projectTitle == "" || projectTitle == "." || projectTitle == string(filepath.Separator) {
		projectTitle = locales.NewSessionTitle()
	}
	ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(24).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, projectTitle).FontSize(20).FontWeight(600).TextColor(tk.Text).SingleLine()
		if cwd := strings.TrimSpace(s.Cwd); cwd != "" {
			pathBtn := ui.ButtonBase(c.Key(itemKey("draft-path-btn"))).Label(locales.DraftSwitchFolder()).
				Row().Gap(6).Padding(4, 10).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Disabled(m.newSession.creating || m.newSession.picking)
			if pathBtn.Hovered() {
				pathBtn.Background(tk.FillQuaternary)
			}
			pathBtn.Children(func() {
				ui.Icon(c, lucide.Folder()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				ui.Text(c, m.displayPath(cwd)).Font("monospace").FontSize(12).TextColor(tk.TextDescription).SingleLine()
			})
			if pathBtn.Clicked() {
				m.chooseFolder()
			}
		}
		if m.newSession.creating {
			ui.Row(c).Gap(6).Padding(6, 12).Radius(999).Background(tk.FillQuaternary).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.Loader()).FontSize(12).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.NewSessionCreating()).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			})
		}
		if m.newSession.problem != "" {
			ui.Row(c).Gap(6).Padding(6, 12).Radius(tk.BorderRadius).Background(tk.ErrorBg).Border(1, tk.ErrorBorder).
				AlignItems(ui.Center).MaxWidth(520).Children(func() {
				ui.Icon(c, lucide.CircleAlert()).FontSize(13).TextColor(tk.ErrorText).Shrink(0)
				ui.Text(c, m.newSession.problem).FontSize(12).TextColor(tk.ErrorText).MaxLines(3)
			})
		}
		m.draftStashRows(c, tk)
	})
}

// composerDraftProviderBar renders the connected inline Agent segmented
// switcher directly inside the draft composer bar.
func (m *Model) composerDraftProviderBar(c *ui.Context, tk *theme.Tokens) {
	providers := m.core.Providers()
	if len(providers) == 0 {
		return
	}
	activeIdx := min(max(m.newSession.provider, 0), len(providers)-1)
	best, hasBest := m.bestQuotaProvider(providers)

	ui.Row(c.Key(itemKey("draft-providers"))).Gap(2).Padding(2).Radius(14).
		Background(tk.FillQuaternary).AlignItems(ui.Center).Shrink(0).Children(func() {
		for i, p := range providers {
			selected := i == activeIdx
			_, fg := providerColors(tk, p)
			btn := ui.ButtonBase(c.Key(menuKey{"draft-prov:" + string(p), draftSessionID})).
				Label(locales.NewSessionAgent()+" "+providerName(p)).Row().Gap(5).Padding(0, 8).Height(24).Radius(12).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Disabled(m.newSession.creating).Shrink(0)
			if selected {
				btn.Background(tk.BgContainer).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
			} else if btn.Hovered() {
				btn.Background(tk.FillTertiary)
			}
			btn.Children(func() {
				iconColor := tk.TextTertiary
				textColor := tk.TextSecondary
				if selected {
					iconColor = fg
					textColor = tk.Text
				}
				ui.Icon(c, providerGlyph(p)).FontSize(12).TextColor(iconColor).Shrink(0)
				lbl := ui.Text(c, providerName(p)).FontSize(12).TextColor(textColor).SingleLine()
				if selected {
					lbl.FontWeight(500)
				}
			})
			if rem, ok := m.providerHeadroom(p); ok {
				tip := locales.HandoffQuotaLeft(strconv.Itoa(rem))
				if rem <= 15 {
					tip = locales.HandoffQuotaTight(strconv.Itoa(rem))
				} else if hasBest && p == best {
					tip += " · " + locales.HandoffRecommended()
				}
				overlay.Tooltip(c, btn, tip, overlay.TooltipProps{})
			}
			if btn.Clicked() {
				m.setDraftProvider(i)
			}
		}
	})
}

// composerDraftWorktreeToggle renders the inline Worktree toggle pill inside
// the draft composer bar.
func (m *Model) composerDraftWorktreeToggle(c *ui.Context, tk *theme.Tokens) {
	on := m.newSession.worktree
	btn := ui.ButtonBase(c.Key(itemKey("draft-worktree"))).Label(locales.NewSessionWorktree()).
		Row().Gap(4).Padding(0, 8).Height(26).Radius(13).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Disabled(m.newSession.creating).Shrink(0)
	if on {
		btn.Background(tk.PrimaryBg)
	} else if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		iconColor := tk.TextTertiary
		textColor := tk.TextSecondary
		if on {
			iconColor = tk.Primary
			textColor = tk.PrimaryText
		}
		ui.Icon(c, lucide.GitBranch()).FontSize(12).TextColor(iconColor).Shrink(0)
		t := ui.Text(c, locales.DraftWorktreeShort()).FontSize(12).TextColor(textColor).SingleLine()
		if on {
			t.FontWeight(500)
		}
	})
	overlay.Tooltip(c, btn, locales.NewSessionWorktree(), overlay.TooltipProps{})
	if btn.Clicked() {
		m.newSession.worktree = !m.newSession.worktree
		m.newSession.chosen.worktree = true
		m.newSession.problem = ""
	}
}

func (m *Model) displayPath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if m.home != "" {
		home := filepath.Clean(m.home)
		if clean == home {
			return "~"
		}
		if strings.HasPrefix(clean, home+string(filepath.Separator)) {
			return "~" + clean[len(home):]
		}
	}
	return clean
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

// newSessionPermission is the permission the draft starts agent p with:
// the one the user chose, when p offers it, or else the default for p in
// the draft's folder: its saved project's, or the settings'.
func (m *Model) newSessionPermission(p agent.Provider) agent.Permission {
	chosen := agent.Permission(m.newSession.permission)
	if m.newSession.permissionOf == p && chosen.Valid() && agent.FitPermission(p, chosen) == chosen {
		return chosen
	}
	if cwd := strings.TrimSpace(m.newSession.cwd); cwd != "" {
		return m.defaultPermissionIn(p, filepath.Clean(cwd))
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
