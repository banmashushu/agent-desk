package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type childModelKey agent.Provider

// childModelSettings choose the model each agent runs when a session hands
// it work.
func (m *Model) childModelSettings(c *ui.Context, tk *theme.Tokens, models *config.ChildModels, providers []agent.Provider) {
	settingsSection(c, tk, locales.SettingsChildAgents(), func() {
		ui.Text(c, locales.SettingsChildModelDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		for _, p := range providers {
			m.childModelRow(c, tk, models, p, agentChildModelLabel(p))
		}
	})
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
