package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type (
	defaultModelKey agent.Provider
	childModelKey   agent.Provider
)

func agentDefaultModelLabel(p agent.Provider) string {
	switch p {
	case agent.Codex:
		return locales.SettingsCodexDefaultModel()
	case agent.Claude:
		return locales.SettingsClaudeDefaultModel()
	case agent.Antigravity:
		return locales.SettingsAntigravityDefaultModel()
	default:
		return locales.SettingsAgentDefaultModel(providerName(p))
	}
}

func agentChildModelLabel(p agent.Provider) string {
	switch p {
	case agent.Codex:
		return locales.SettingsCodexChildModel()
	case agent.Claude:
		return locales.SettingsClaudeChildModel()
	case agent.Antigravity:
		return locales.SettingsAntigravityChildModel()
	default:
		return locales.SettingsAgentChildModel(providerName(p))
	}
}

// defaultModelRow picks the default model new sessions of agent p start with.
func (m *Model) defaultModelRow(c *ui.Context, tk *theme.Tokens, models *config.ChildModels, p agent.Provider, label string) {
	chosen := models.Get(p)
	settingRow(c, tk, label, "", func() {
		ui.Box(c.Key(defaultModelKey(p))).Width(200).Children(func() {
			picker(c, &chosen, pickOptions(modelOptions(m.core.Models(p), chosen)), pickerProps{Filled: true}).Label(label)
		})
	})
	if chosen != models.Get(p) {
		models.Set(p, chosen)
	}
}

// childModelRow picks among agent p's models, its default first.
func (m *Model) childModelRow(c *ui.Context, tk *theme.Tokens, models *config.ChildModels, p agent.Provider, label string) {
	chosen := models.Get(p)
	settingRow(c, tk, label, "", func() {
		ui.Box(c.Key(childModelKey(p))).Width(200).Children(func() {
			picker(c, &chosen, pickOptions(modelOptions(m.core.Models(p), chosen)), pickerProps{Filled: true}).Label(label)
		})
	})
	if chosen != models.Get(p) {
		models.Set(p, chosen)
	}
}
