package view

import (
	"log/slog"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"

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
	picker(c.Key(modelKey(s.ID)), &choice, pickOptions(modelOptions(models, s.ModelChoice)), pickerProps{Small: true}).
		Label(locales.ModelLabel())
	if choice != s.ModelChoice {
		m.showModelError(c, m.chooseModel(s, choice))
	}
	efforts := effortsFor(models, s)
	if len(efforts) == 0 {
		return
	}
	effort := s.Effort
	picker(c.Key(effortKey(s.ID)), &effort, pickOptions(effortOptions(efforts)), pickerProps{Small: true}).
		Label(locales.EffortLabel())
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
	if isDraftSession(s.ID) {
		m.newSession.model = model
		m.newSession.effort = effort
		m.newSession.chosen.model = true
		return nil
	}
	if err := m.core.SetModel(s.ID, model, effort); err != nil {
		return err
	}
	m.Refresh()
	return nil
}

func (m *Model) chooseEffort(s agent.Snapshot, effort string) error {
	if isDraftSession(s.ID) {
		m.newSession.effort = effort
		return nil
	}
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
// with the default chosen, the one the agent says it runs, or else the one
// it runs by default.
func effortsFor(models []agent.Model, s agent.Snapshot) []string {
	name := s.ModelChoice
	if name == "" {
		name = s.Model
	}
	for _, md := range models {
		if name != "" && (md.ID == name || md.Runs == name) {
			return md.Efforts
		}
	}
	if s.ModelChoice == "" {
		for _, md := range models {
			if md.IsDefault {
				return md.Efforts
			}
		}
	}
	return nil
}

// hasModel reports whether id is one of models.
func hasModel(models []agent.Model, id string) bool {
	return slices.ContainsFunc(models, func(md agent.Model) bool { return md.ID == id })
}

// modelSummary returns the concise display name for the session's active model
// and reasoning effort shown in the compact Codex-style composer trigger.
func modelSummary(models []agent.Model, s agent.Snapshot) (modelLabel, effortLabel string) {
	chosen := s.ModelChoice
	if chosen == "" {
		chosen = s.Model
	}
	if chosen != "" {
		for _, md := range models {
			if md.ID == chosen || md.Runs == chosen {
				modelLabel = md.Name
				break
			}
		}
		if modelLabel == "" {
			modelLabel = chosen
		}
	} else {
		for _, md := range models {
			if md.IsDefault && md.Name != "" {
				modelLabel = md.Name
				break
			}
		}
		if modelLabel == "" {
			modelLabel = locales.ModelDefault()
		}
	}
	efforts := effortsFor(models, s)
	if len(efforts) > 0 && s.Effort != "" {
		effortLabel = s.Effort
	}
	return modelLabel, effortLabel
}
