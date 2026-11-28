package view

import (
	"log/slog"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type (
	modelKey  string
	effortKey string
)

// modelPickers choose the session's model and, for agents that have one,
// its reasoning effort. A change applies from the agent's next turn.
func (m *Model) modelPickers(c *ui.Context, s agent.Snapshot) {
	models := m.core.Models(s.Provider)
	choice := s.ModelChoice
	field.Select(c.Key(modelKey(s.ID)), &choice, field.SelectProps{
		Options: modelOptions(models, s.ModelChoice), Size: theme.Small, Variant: field.InputBorderless,
	}).Label(locales.ModelLabel())
	if choice != s.ModelChoice {
		m.showModelError(c, m.chooseModel(s, choice))
	}
	efforts := effortsFor(models, s)
	if len(efforts) == 0 {
		return
	}
	effort := s.Effort
	field.Select(c.Key(effortKey(s.ID)), &effort, field.SelectProps{
		Options: effortOptions(efforts), Size: theme.Small, Variant: field.InputBorderless,
	}).Label(locales.EffortLabel())
	if effort != s.Effort {
		m.showModelError(c, m.chooseEffort(s, effort))
	}
}

// chooseModel switches the session's model, keeping the effort when the
// new model takes it.
func (m *Model) chooseModel(s agent.Snapshot, model string) error {
	effort := s.Effort
	next := s
	next.ModelChoice = model
	if !slices.Contains(effortsFor(m.core.Models(s.Provider), next), effort) {
		effort = ""
	}
	if err := m.core.SetModel(s.ID, model, effort); err != nil {
		return err
	}
	m.Refresh()
	return nil
}

func (m *Model) chooseEffort(s agent.Snapshot, effort string) error {
	if err := m.core.SetModel(s.ID, s.ModelChoice, effort); err != nil {
		return err
	}
	m.Refresh()
	return nil
}

func (m *Model) showModelError(c *ui.Context, err error) {
	if err == nil {
		return
	}
	slog.Warn("choosing a model failed", "error", err)
	feedback.ShowToast(c, feedback.ToastProps{Title: locales.NoteModelFailed(), Type: feedback.ToastError})
}

// modelOptions lists the agent's default first, then its models. A chosen
// model the list lacks, as before the list arrives, is listed too, so the
// picker still shows it.
func modelOptions(models []agent.Model, chosen string) []field.SelectOption {
	out := []field.SelectOption{{Value: "", Label: locales.ModelDefault()}}
	found := chosen == ""
	for _, md := range models {
		out = append(out, field.SelectOption{Value: md.ID, Label: md.Name})
		found = found || md.ID == chosen
	}
	if !found {
		out = append(out, field.SelectOption{Value: chosen, Label: chosen})
	}
	return out
}

func effortOptions(efforts []string) []field.SelectOption {
	out := []field.SelectOption{{Value: "", Label: locales.EffortDefault()}}
	for _, e := range efforts {
		out = append(out, field.SelectOption{Value: e, Label: e})
	}
	return out
}

// effortsFor are the efforts of the session's model: the chosen one, or,
// with the default chosen, the one the agent says it runs.
func effortsFor(models []agent.Model, s agent.Snapshot) []string {
	name := s.ModelChoice
	if name == "" {
		name = s.Model
	}
	for _, md := range models {
		if md.ID == name {
			return md.Efforts
		}
	}
	return nil
}

// hasModel reports whether id is one of models.
func hasModel(models []agent.Model, id string) bool {
	return slices.ContainsFunc(models, func(md agent.Model) bool { return md.ID == id })
}
