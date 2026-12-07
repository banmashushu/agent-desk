package view

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
	"agent-desk/locales"
)

var errWorkflowMissing = errors.New("the selected workflow is no longer available")

// composerTarget is where the composer's next message goes instead of the
// session's own agent: the agents to hand it to, picked with @, or the
// workflow to send it through, picked with /. They do not mix.
type composerTarget struct {
	agents    []agent.Provider
	workflow  string // a workflow's key
	profileID string // an AgentProfile ID
}

func (m *Model) setProfileTarget(id, profileID string) {
	m.setTarget(id, composerTarget{profileID: profileID})
}

// addAgentTargets tags session id's next message for agents ps too. A
// workflow tag gives way: a task goes to agents or through a workflow.
func (m *Model) addAgentTargets(id string, ps ...agent.Provider) {
	next := composerTarget{agents: slices.Clone(m.composerTargets[id].agents)}
	for _, p := range ps {
		if !slices.Contains(next.agents, p) {
			next.agents = append(next.agents, p)
		}
	}
	m.setTarget(id, next)
}

// setWorkflowTarget sends session id's next message through workflow key,
// in place of any agent tags.
func (m *Model) setWorkflowTarget(id, key string) {
	m.setTarget(id, composerTarget{workflow: key})
}

func (m *Model) dropAgentTarget(id string, p agent.Provider) {
	tg := m.composerTargets[id]
	m.setTarget(id, composerTarget{agents: slices.DeleteFunc(slices.Clone(tg.agents), func(q agent.Provider) bool { return q == p })})
}

func (m *Model) setTarget(id string, tg composerTarget) {
	if len(tg.agents) == 0 && tg.workflow == "" && tg.profileID == "" {
		delete(m.composerTargets, id)
		return
	}
	if m.composerTargets == nil {
		m.composerTargets = map[string]composerTarget{}
	}
	m.composerTargets[id] = tg
}

// Composer tags store exact graph IDs. A name or alias cannot replace a missing tag.
func (m *Model) workflowByKey(id, key string) (config.WorkflowGraph, bool) {
	g, ok := m.workflowGraphByKey(key, m.sessionProjectDir(id))
	return g, ok && g.ID == key
}

func (m *Model) workflowTargetLabel(id, key string) string {
	if g, ok := m.workflowByKey(id, key); ok {
		return g.Name
	}
	return key
}

// sendComposed sends session id's draft where its tags say: to the agents
// they name, through the workflow they name, or else to the session's own
// agent. Agent tags go once the task was handed on; a workflow's once sent.
func (m *Model) sendComposed(id string) error {
	tg := m.composerTargets[id]
	if len(tg.agents) == 0 && tg.workflow == "" && tg.profileID == "" {
		return m.sendFrom(id)
	}
	var graph config.WorkflowGraph
	if tg.workflow != "" {
		var ok bool
		graph, ok = m.workflowByKey(id, tg.workflow)
		if !ok {
			return errWorkflowMissing
		}
	}
	// A command of the composer's own runs as ever; the tags wait for the
	// next message.
	if m.runSlash(id) {
		return nil
	}
	if tg.profileID != "" {
		s, ok := m.session(id)
		if !ok {
			return app.ErrUnknownSession
		}
		prof, ok := m.profiles().ProfileByID(tg.profileID)
		if !ok {
			m.setTarget(id, composerTarget{})
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: "selected agent profile no longer exists", Type: feedback.ToastError})
			return nil
		}
		draft := strings.TrimSpace(*m.draft(id))
		if draft == "" {
			return app.ErrEmptyMessage
		}
		m.delegateToProfile(s, prof, draft, tg)
		return nil
	}
	if len(tg.agents) > 0 {
		s, ok := m.session(id)
		if !ok {
			return app.ErrUnknownSession
		}
		if m.delegating[id] {
			m.toast(feedback.ToastProps{Title: locales.DelegateBusy(), Type: feedback.ToastWarning})
			return nil
		}
		// The tags go with the message, so the next one is free; they come
		// back if no agent took it.
		m.setTarget(id, composerTarget{})
		m.delegateFrom(s, tg.agents, tg)
		return nil
	}
	if err := m.launchWorkflowFromComposer(id, graph); err != nil {
		return err
	}
	m.setTarget(id, composerTarget{})
	return nil
}

// sendLabel says where the send button sends the draft.
func (m *Model) sendLabel(id string) string {
	tg := m.composerTargets[id]
	if len(tg.agents) > 0 {
		names := make([]string, len(tg.agents))
		for i, p := range tg.agents {
			if p == router.AutoProvider {
				names[i] = locales.DelegateAutoTag()
			} else {
				names[i] = providerName(p)
			}
		}
		return locales.DelegateTo(strings.Join(names, " · "))
	}
	if tg.profileID != "" {
		if prof, ok := m.profiles().ProfileByID(tg.profileID); ok {
			return locales.DelegateTo(prof.Name)
		}
	}
	if tg.workflow != "" {
		return m.workflowTargetLabel(id, tg.workflow)
	}
	return locales.ComposerSend()
}

func (m *Model) delegateToProfile(parent agent.Snapshot, prof config.AgentProfile, prompt string, restoreTarget composerTarget) {
	cwd := parent.Cwd
	if cwd == "" {
		cwd = m.home
	}
	perm, err := strictPermissionWithin(prof.Provider, prof.Permission)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	full := prompt
	if strings.TrimSpace(prof.Instructions) != "" {
		full = prof.Instructions + "\n\n---\nTask:\n" + prompt
	}
	envList, setupScript := m.projectAndAccountEnv(cwd, prof.Provider)
	prevDraft := *m.draft(parent.ID)
	m.setTarget(parent.ID, composerTarget{})
	m.queueDraftReplace(parent.ID, "")
	run := func() (string, error) {
		id, err := m.core.NewSession(app.NewSessionRequest{
			Provider:    prof.Provider,
			Cwd:         cwd,
			Model:       prof.Model,
			Permission:  perm,
			Worktree:    perm != agent.PermissionPlan,
			Env:         envList,
			SetupScript: setupScript,
		})
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, prof.Name+" · "+firstLine(prompt))
		if err := m.core.Send(id, full); err != nil {
			return id, err
		}
		return id, nil
	}
	finish := func(id string, err error) {
		if err != nil {
			if id == "" {
				// Creation failed: restore the user's draft and target chip.
				if strings.TrimSpace(*m.draft(parent.ID)) == "" {
					m.queueDraftReplace(parent.ID, prevDraft)
				}
				m.setTarget(parent.ID, restoreTarget)
			} else {
				m.OpenSession(id)
			}
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.OpenSession(id)
	}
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

// planModeChip draws a visible dismissible Plan Mode badge above the composer
// input whenever read-only Plan Mode is active, keeping the user's underlying
// approval permission (ask / edit / auto) intact when exited.
func (m *Model) planModeChip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if !isPlanModeActive(s) {
		return
	}
	ui.Row(c).Wrap().Gap(6).Padding(8, 10, 0, 10).Children(func() {
		removed := false
		ui.Row(c.Key(itemKey("plan-mode:"+s.ID))).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.ClipboardList()).FontSize(12).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.PlanModeLabel()).FontSize(12).FontWeight(500).TextColor(tk.PrimaryText).SingleLine()
			exitLbl := locales.PlanModeExit()
			removed = action.ActionIcon(c, lucide.X(), small(exitLbl)).Label(exitLbl).Clicked()
		})
		if removed {
			if isDraftSession(s.ID) {
				m.newSession.planMode = false
				m.toast(feedback.ToastProps{Title: locales.PlanModeOff(), Type: feedback.ToastInfo})
			} else if err := m.core.SetPlanMode(s.ID, false); err != nil {
				m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError})
			} else {
				m.toast(feedback.ToastProps{Title: locales.PlanModeOff(), Type: feedback.ToastInfo})
				m.Refresh()
			}
		}
	})
}

// editResendChip indicates that sending the edited draft will stop the
// currently running turn first and immediately dispatch the revised prompt.
func (m *Model) editResendChip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if !m.editResend[s.ID] {
		return
	}
	if !s.Status.Busy() {
		delete(m.editResend, s.ID)
		return
	}
	ui.Row(c).Wrap().Gap(6).Padding(8, 10, 0, 10).Children(func() {
		removed := false
		ui.Row(c.Key(itemKey("edit-resend:"+s.ID))).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).Background(tk.WarningBg).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.RotateCcw()).FontSize(12).TextColor(tk.WarningText).Shrink(0)
			ui.Text(c, locales.EditResendChip()).FontSize(12).FontWeight(500).TextColor(tk.WarningText).SingleLine()
			cancelLbl := locales.EditResendCancel()
			removed = action.ActionIcon(c, lucide.X(), small(cancelLbl)).Label(cancelLbl).Clicked()
		})
		if removed {
			delete(m.editResend, s.ID)
		}
	})
}

// composerSuggestionBar displays the full AI follow-up suggestion across the
// full composer width (wrapping cleanly up to 3 lines) so long suggestions are
// never clipped by the right-side controls in the single-pill input row.
func (m *Model) composerSuggestionBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, sug string) {
	ui.Row(c.Key(itemKey("sug-bar:"+s.ID))).FillWidth().Gap(6).Padding(4, 6, 4, 8).
		Radius(tk.BorderRadius).Background(tk.FillQuaternary).AlignItems(ui.Center).Children(func() {
		accept := ui.ButtonBase(c.Key(itemKey("sug-accept:"+s.ID))).Label(sug).
			Grow(1).MinWidth(0).Row().Gap(6).AlignItems(ui.Start).Cursor(ui.CursorPointer)
		accept.Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(12).TextColor(tk.Primary).Margin(3, 0, 0, 0).Shrink(0)
			ui.Text(c, sug).Grow(1).MinWidth(0).FontSize(12).LineHeight(1.45).TextColor(tk.TextSecondary).MaxLines(3)
		})
		if accept.Clicked() {
			m.queueDraftReplace(s.ID, sug)
			m.focusComposer = true
		}
		ui.Text(c, locales.ComposerTabAccept()).FontSize(10).TextColor(tk.TextTertiary).
			Padding(2, 6).Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Shrink(0)
		if action.ActionIcon(c.Key(itemKey("sug-dismiss:"+s.ID)), lucide.X(), small(locales.QuestionDismiss())).
			Label(locales.QuestionDismiss() + " " + locales.ComposerTabAccept()).Clicked() {
			m.dismissSuggestion(s)
		}
	})
}

// targetChips show session id's tags above the composer's text, each with
// a button that takes it off.
func (m *Model) targetChips(c *ui.Context, tk *theme.Tokens, id string) {
	tg := m.composerTargets[id]
	if len(tg.agents) == 0 && tg.workflow == "" && tg.profileID == "" {
		return
	}
	ui.Row(c).Wrap().Gap(6).Padding(8, 10, 0, 10).Children(func() {
		if tg.profileID != "" {
			name := tg.profileID
			if prof, ok := m.profiles().ProfileByID(tg.profileID); ok {
				name = prof.Name
			}
			if targetChip(c.Key(itemKey("prof:"+tg.profileID)), tk, lucide.Bot(), locales.DelegateTo(name)) {
				m.setTarget(id, composerTarget{})
			}
		}
		for _, p := range tg.agents {
			icon := lucide.GitFork()
			label := locales.DelegateTo(providerName(p))
			if p == router.AutoProvider {
				icon = lucide.Sparkles()
				if dec, ok := m.previewAutoRoute(); ok {
					label = locales.DelegateAutoDesc(dec.Summary())
				} else {
					label = locales.DelegateTo(locales.DelegateAutoTag())
				}
			}
			if targetChip(c.Key(itemKey("to:"+string(p))), tk, icon, label) {
				m.dropAgentTarget(id, p)
			}
		}
		if tg.workflow != "" && targetChip(c.Key(itemKey("wf:"+tg.workflow)), tk, lucide.Workflow(), m.workflowTargetLabel(id, tg.workflow)) {
			m.setTarget(id, composerTarget{})
		}
	})
}

// targetChip draws one tag and reports whether its remove button was
// clicked.
func targetChip(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string) bool {
	removed := false
	ui.Row(c).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
		AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).FontSize(12).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, label).FontSize(12).TextColor(tk.PrimaryText).SingleLine()
		remove := locales.AttachRemove(label)
		removed = action.ActionIcon(c, lucide.X(), small(remove)).Label(remove).Clicked()
	})
	return removed
}

// agentCompletions are the agents @ can hand the message to, matched by
// name, then one for all of them.
func (m *Model) agentCompletions(query string) []completionItem {
	providers := m.core.Providers()
	q := strings.ToLower(query)
	var out []completionItem
	for _, p := range providers {
		name := providerName(p)
		if !agentMatches(q, p, name) {
			continue
		}
		qText, qHigh := m.providerQuotaBadge(p)
		out = append(out, completionItem{
			key: "agent:" + string(p), label: "@" + name, desc: locales.DelegateTo(name),
			icon: lucide.GitFork(), pick: &composerTarget{agents: []agent.Provider{p}},
			quotaText: qText, quotaHigh: qHigh,
		})
	}
	// One letter is not enough for all: it starts a session for each agent.
	if len(providers) > 1 && (q == "" || (len(q) > 1 && strings.HasPrefix("all", q))) {
		desc := locales.DelegateBoth()
		if len(providers) > 2 {
			desc = locales.DelegateAll()
		}
		out = append(out, completionItem{
			key: "agent:all", label: "@all", desc: desc,
			icon: lucide.Users(), pick: &composerTarget{agents: providers},
		})
	}
	// @auto picks the healthiest available engine via the quota-aware router.
	if len(providers) > 1 && (q == "" || (len(q) > 1 && strings.HasPrefix("auto", q))) {
		desc := locales.DelegateAutoTag()
		if dec, ok := m.previewAutoRoute(); ok {
			desc = locales.DelegateAutoDesc(dec.Summary())
		}
		out = append(out, completionItem{
			key: "agent:auto", label: locales.DelegateAutoLabel(), desc: desc,
			icon: lucide.Sparkles(), pick: &composerTarget{agents: []agent.Provider{router.AutoProvider}},
		})
	}
	return out
}

// agentMatches reports whether q starts the agent's ID, its name, or for
// Antigravity its command's name, agy.
func agentMatches(q string, p agent.Provider, name string) bool {
	for _, n := range []string{string(p), strings.ToLower(name)} {
		if strings.HasPrefix(n, q) {
			return true
		}
	}
	return p == agent.Antigravity && strings.HasPrefix("agy", q)
}

// providerQuotaBadge returns a compact live quota badge (e.g. "5h 18%" or "95%")
// for provider p so the user sees headroom right inside the @ agent menu.
func (m *Model) providerQuotaBadge(p agent.Provider) (string, bool) {
	for _, snap := range m.quotas {
		if snap.Provider != p || !snap.Available {
			continue
		}
		wins := snap.PrimaryWindows()
		if len(wins) == 0 {
			continue
		}
		top := wins[0]
		for _, w := range wins[1:] {
			if w.UsedPercent > top.UsedPercent {
				top = w
			}
		}
		pct := strconv.Itoa(int(top.UsedPercent)) + "%"
		switch top.Kind {
		case quota.FiveHour:
			return "5h " + pct, top.UsedPercent >= 85
		case quota.Weekly:
			return "7d " + pct, top.UsedPercent >= 85
		default:
			return pct, top.UsedPercent >= 85
		}
	}
	return "", false
}

// workflowCompletions are the DAG workflows / can launch directly from the
// composer, matched by ID, stripped builtin prefix, or name.
func (m *Model) workflowCompletions(query string) []completionItem {
	q := strings.ToLower(query)
	var out []completionItem
	for _, g := range m.allWorkflowGraphs(m.sessionProjectDir(m.selected)) {
		shortID := strings.ToLower(strings.TrimPrefix(g.ID, "builtin:"))
		if q != "" && !strings.Contains(strings.ToLower(g.ID), q) && !strings.Contains(shortID, q) && !strings.Contains(strings.ToLower(g.Name), q) {
			continue
		}
		out = append(out, completionItem{
			key: "workflow:" + g.ID, label: g.Name, desc: g.Description, badge: locales.WorkflowMenu(),
			icon: lucide.Workflow(), pick: &composerTarget{workflow: g.ID},
		})
	}
	return out
}

// acceptCompletion puts item into session id's draft text: its text, or for
// an agent or a workflow a tag in place of what was typed for it.
func (m *Model) acceptCompletion(id, text string, start int, item completionItem) string {
	if item.pick == nil {
		return applyCompletion(text, start, item.insert)
	}
	if item.pick.workflow != "" {
		m.setWorkflowTarget(id, item.pick.workflow)
	} else if item.pick.profileID != "" {
		m.setProfileTarget(id, item.pick.profileID)
	} else {
		m.addAgentTargets(id, item.pick.agents...)
	}
	return applyCompletion(text, start, "")
}
