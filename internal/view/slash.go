package view

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// slashCommand is a command the composer runs itself, typed as
// "/name argument" at the start of the text.
type slashCommand struct {
	name, arg, desc string
	// needsArg marks a command that does nothing without its argument.
	needsArg bool
	run      func(s agent.Snapshot, arg string)
}

// usage is how the command is typed.
func (c slashCommand) usage() string {
	if c.arg == "" {
		return "/" + c.name
	}
	return "/" + c.name + " <" + c.arg + ">"
}

// slashCommands are the composer's commands for session s.
func (m *Model) slashCommands(s agent.Snapshot) []slashCommand {
	hand := func(ps ...agent.Provider) func(agent.Snapshot, string) {
		return func(s agent.Snapshot, task string) {
			*m.draft(s.ID) = task
			m.delegate(s, ps)
		}
	}
	task := locales.SlashArgTask()
	var out []slashCommand
	if !isDraftSession(s.ID) {
		out = append(out,
			slashCommand{"codex", task, locales.SlashCodex(), true, hand(agent.Codex)},
			slashCommand{"claude", task, locales.SlashClaude(), true, hand(agent.Claude)},
			slashCommand{"agy", task, locales.SlashAntigravity(), true, hand(agent.Antigravity)},
			slashCommand{"both", task, locales.SlashBoth(), true, hand(agent.Codex, agent.Claude)},
			slashCommand{"all", task, locales.SlashAll(), true, hand(m.core.Providers()...)},
		)
	}
	out = append(out, slashCommand{name: "plan", desc: locales.SlashPlanDesc(), run: m.slashPlan})
	for _, p := range agent.ExecutionPermissions(s.Provider) {
		out = append(out, slashCommand{name: string(p), desc: locales.SlashPermission() + " · " + permissionName(p), run: m.slashPermission(p)})
	}
	out = append(out, slashCommand{name: "effort", arg: locales.SlashArgLevel(), desc: locales.SlashEffort(), run: m.slashEffort})
	if isDraftSession(s.ID) {
		return out
	}
	return append(out,
		slashCommand{name: "compact", desc: locales.SlashCompact(), run: m.slashCompact},
		slashCommand{name: "fork", desc: locales.SlashFork(), run: func(s agent.Snapshot, _ string) { m.forkSession(s) }},
		slashCommand{name: "rename", arg: locales.SlashArgTitle(), desc: locales.SlashRename(), needsArg: true, run: m.slashRename},
		slashCommand{name: "archive", desc: locales.SlashArchive(), run: func(s agent.Snapshot, _ string) { m.archive(s) }},
		slashCommand{name: "stop", desc: locales.SlashStop(), run: m.slashStop},
	)
}

// runSlash runs the draft when it is one of the composer's commands, and
// reports whether it was: anything else goes to the agent as it is, as
// Claude Code's own commands do. A command missing its argument keeps the
// draft and says how to type it.
func (m *Model) runSlash(id string) bool {
	text := strings.TrimSpace(*m.draft(id))
	if !strings.HasPrefix(text, "/") {
		return false
	}
	s, ok := m.session(id)
	if !ok {
		return false
	}
	name, arg := splitCommand(text[1:])
	cmds := m.slashCommands(s)
	i := slices.IndexFunc(cmds, func(c slashCommand) bool { return strings.EqualFold(c.name, name) })
	if i < 0 {
		return false
	}
	cmd := cmds[i]
	if cmd.needsArg && arg == "" {
		m.toast(feedback.ToastProps{Title: locales.SlashNeedsArg(cmd.usage()), Type: feedback.ToastWarning})
		return true
	}
	*m.draft(id) = ""
	cmd.run(s, arg)
	return true
}

// splitCommand parts a command at its first space or line break: the
// name, and the argument after it.
func splitCommand(s string) (name, arg string) {
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func (m *Model) slashPlan(s agent.Snapshot, arg string) {
	trimmed := strings.TrimSpace(arg)
	if strings.EqualFold(trimmed, "off") {
		if isDraftSession(s.ID) {
			m.newSession.planMode = false
			m.toast(feedback.ToastProps{Title: locales.PlanModeOff(), Type: feedback.ToastInfo})
			return
		}
		if err := m.core.SetPlanMode(s.ID, false); err != nil {
			slog.Warn("disabling plan mode failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError})
			return
		}
		m.toast(feedback.ToastProps{Title: locales.PlanModeOff(), Type: feedback.ToastInfo})
		m.Refresh()
		return
	}
	if m.refuseUnsupported(s.Provider, agent.PermissionPlan) {
		if trimmed != "" {
			*m.draft(s.ID) = "/plan " + trimmed
		}
		return
	}
	if isDraftSession(s.ID) {
		m.newSession.planMode = true
	} else if err := m.core.SetPlanMode(s.ID, true); err != nil {
		slog.Warn("enabling plan mode failed", "error", err)
		if trimmed != "" {
			*m.draft(s.ID) = "/plan " + trimmed
		}
		m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError})
		return
	}
	if trimmed == "" {
		m.toast(feedback.ToastProps{Title: locales.PlanModeOn(), Type: feedback.ToastInfo})
		if !isDraftSession(s.ID) {
			m.Refresh()
		}
		return
	}
	*m.draft(s.ID) = trimmed
	if err := m.sendDraftBody(s.ID); err != nil && !errors.Is(err, errDraftProblem) && !errors.Is(err, errDraftCreating) {
		slog.Warn("sending /plan task failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
}

func (m *Model) slashPermission(p agent.Permission) func(agent.Snapshot, string) {
	return func(s agent.Snapshot, arg string) {
		trimmed := strings.TrimSpace(arg)
		if m.refuseUnsupported(s.Provider, p) {
			if trimmed != "" {
				*m.draft(s.ID) = "/" + string(p) + " " + trimmed
			}
			return
		}
		if isDraftSession(s.ID) {
			m.newSession.permission = string(agent.FitPermission(s.Provider, p))
			m.newSession.permissionOf = s.Provider
		} else if err := m.core.SetPermission(s.ID, p); err != nil {
			slog.Warn("changing a session's permission failed", "error", err)
			if trimmed != "" {
				*m.draft(s.ID) = "/" + string(p) + " " + trimmed
			}
			m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError})
			return
		}
		if trimmed == "" {
			m.toast(feedback.ToastProps{Title: locales.SlashPermissionSwitched(permissionName(p)), Type: feedback.ToastInfo})
			if !isDraftSession(s.ID) {
				m.Refresh()
			}
			return
		}
		*m.draft(s.ID) = trimmed
		if err := m.sendDraftBody(s.ID); err != nil && !errors.Is(err, errDraftProblem) && !errors.Is(err, errDraftCreating) {
			slog.Warn("sending message after permission switch failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
			return
		}
	}
}

// slashEffort sets the reasoning effort, the default without a level.
func (m *Model) slashEffort(s agent.Snapshot, arg string) {
	level := strings.ToLower(arg)
	if level != "" && !slices.Contains(effortsFor(m.core.Models(s.Provider), s), level) {
		m.toast(feedback.ToastProps{Title: locales.SlashUnknownLevel(arg), Type: feedback.ToastWarning})
		return
	}
	if isDraftSession(s.ID) {
		m.newSession.effort = level
		return
	}
	m.slashDone(m.core.SetModel(s.ID, s.ModelChoice, level), "choosing an effort failed", locales.NoteModelFailed())
}

func (m *Model) slashRename(s agent.Snapshot, title string) {
	m.slashDone(m.core.Rename(s.ID, title), "renaming a session failed", locales.RenameFailed())
}

func (m *Model) slashStop(s agent.Snapshot, _ string) {
	if s.AtWork() {
		m.slashDone(m.core.Interrupt(s.ID), "stopping a turn failed", locales.SlashStopFailed())
	}
}

func (m *Model) slashCompact(s agent.Snapshot, _ string) {
	if err := m.core.Compact(s.ID); err != nil {
		slog.Warn("compacting a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.SlashCompactFailed(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.SlashCompactStarted(), Type: feedback.ToastInfo})
	m.Refresh()
}

// slashDone shows what came of a command: the new state, or a toast that
// it failed, with the details only in the log.
func (m *Model) slashDone(err error, what, failed string) {
	if err != nil {
		slog.Warn(what, "error", err)
		m.toast(feedback.ToastProps{Title: failed, Type: feedback.ToastError})
		return
	}
	m.Refresh()
}
