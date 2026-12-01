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
func (m *Model) childModelSettings(c *ui.Context, tk *theme.Tokens, models *config.ChildModels) {
	settingsSection(c, tk, locales.SettingsChildAgents(), func() {
		ui.Text(c, locales.SettingsChildModelDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		m.childModelRow(c, tk, models, agent.Codex, locales.SettingsCodexChildModel())
		m.childModelRow(c, tk, models, agent.Claude, locales.SettingsClaudeChildModel())
		m.childModelRow(c, tk, models, agent.Antigravity, locales.SettingsAntigravityChildModel())
	})
}

// childModelRow picks among agent p's models, its default first.
func (m *Model) childModelRow(c *ui.Context, tk *theme.Tokens, models *config.ChildModels, p agent.Provider, label string) {
	chosen := models.Of(p)
	settingRow(c, tk, label, "", func() {
		ui.Box(c.Key(childModelKey(p))).Width(200).Children(func() {
			picker(c, chosen, pickOptions(modelOptions(m.core.Models(p), *chosen)), pickerProps{Filled: true}).Label(label)
		})
	})
}
