package view

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/store"
	"agent-desk/locales"
)

var projectRuleFiles = []struct {
	label   string
	relPath string
}{
	{"AGENTS.md", "AGENTS.md"},
	{"CLAUDE.md", "CLAUDE.md"},
	{"GEMINI.md", filepath.Join(".gemini", "GEMINI.md")},
}

type rulesDialogState struct {
	open     bool
	dir      string
	tab      int
	loaded   int
	content  string
	exists   bool
	problem  string
}

func (m *Model) openProjectRules(dir string) {
	if dir == "" {
		return
	}
	m.rulesDlg = rulesDialogState{open: true, dir: filepath.Clean(dir), tab: 0, loaded: -1}
	// Prefer the first existing rule file if present.
	for i, rf := range projectRuleFiles {
		if _, err := os.Stat(filepath.Join(m.rulesDlg.dir, rf.relPath)); err == nil {
			m.rulesDlg.tab = i
			break
		}
	}
	m.loadRuleTab()
}

func (m *Model) loadRuleTab() {
	idx := min(max(m.rulesDlg.tab, 0), len(projectRuleFiles)-1)
	full := filepath.Join(m.rulesDlg.dir, projectRuleFiles[idx].relPath)
	raw, err := os.ReadFile(full)
	if err != nil {
		m.rulesDlg.content = ""
		m.rulesDlg.exists = false
	} else {
		m.rulesDlg.content = string(raw)
		m.rulesDlg.exists = true
	}
	m.rulesDlg.loaded = idx
	m.rulesDlg.problem = ""
}

func (m *Model) saveRuleTab() {
	idx := min(max(m.rulesDlg.tab, 0), len(projectRuleFiles)-1)
	rel := projectRuleFiles[idx].relPath
	full := filepath.Join(m.rulesDlg.dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		slog.Warn("creating project rules directory failed", "error", err)
		m.rulesDlg.problem = locales.RulesSaveFailed()
		return
	}
	if err := store.WriteFileAtomic(full, []byte(m.rulesDlg.content)); err != nil {
		slog.Warn("saving project rules failed", "path", full, "error", err)
		m.rulesDlg.problem = locales.RulesSaveFailed()
		return
	}
	m.rulesDlg.exists = true
	m.rulesDlg.problem = ""
	m.toast(feedback.ToastProps{Title: locales.RulesSaved(rel), Type: feedback.ToastSuccess})
}

func (m *Model) rulesModal(c *ui.Context, tk *theme.Tokens) {
	if !m.rulesDlg.open {
		return
	}
	if m.rulesDlg.tab != m.rulesDlg.loaded {
		m.loadRuleTab()
	}
	tabs := make([]string, len(projectRuleFiles))
	for i, rf := range projectRuleFiles {
		tabs[i] = rf.label
	}
	idx := min(max(m.rulesDlg.tab, 0), len(projectRuleFiles)-1)
	full := filepath.Join(m.rulesDlg.dir, projectRuleFiles[idx].relPath)

	feedback.Modal(c, &m.rulesDlg.open, feedback.ModalProps{
		Title:    locales.RulesTitle(filepath.Base(m.rulesDlg.dir)),
		Width:    640,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			action.Segmented(c, &m.rulesDlg.tab, tabs, action.SegmentedProps{Size: theme.Small})
			status := locales.RulesMissing()
			if m.rulesDlg.exists {
				status = full
			}
			ui.Text(c, status).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			field.TextArea(c, &m.rulesDlg.content, field.TextAreaProps{
				Placeholder: locales.RulesPlaceholder(),
				MinRows:     12,
				MaxRows:     18,
			}).Font("monospace").FontSize(12).Label(projectRuleFiles[idx].label)
			if m.rulesDlg.problem != "" {
				ui.Text(c, m.rulesDlg.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if action.Button(c, locales.ChangesClose(), action.ButtonProps{}).Clicked() {
					m.rulesDlg = rulesDialogState{}
				}
				if action.Button(c, locales.EnvSave(), action.ButtonProps{Variant: action.Primary}).Clicked() {
					m.saveRuleTab()
				}
			})
		})
	})
}
