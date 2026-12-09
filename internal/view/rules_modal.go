package view

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"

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
	open         bool
	dir          string
	tab          int
	loaded       int
	content      string
	exists       bool
	problem      string
	viewMode     int // 0 = rendered Markdown preview, 1 = raw source editor
	mdAnchor     string
	mdAnchorVer  uint64
	mdScroll     ui.ScrollState
	mdCacheSrc   string
	mdCacheValid bool
	mdCacheFM    []frontmatterField
	mdCacheBody  string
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
		m.rulesDlg.viewMode = 1
	} else {
		m.rulesDlg.content = string(raw)
		m.rulesDlg.exists = true
		if strings.TrimSpace(m.rulesDlg.content) != "" {
			m.rulesDlg.viewMode = 0
		} else {
			m.rulesDlg.viewMode = 1
		}
	}
	m.rulesDlg.loaded = idx
	m.rulesDlg.problem = ""
	m.rulesDlg.mdAnchor = ""
	m.rulesDlg.mdAnchorVer = 0
	m.rulesDlg.mdScroll = ui.ScrollState{}
	m.rulesDlg.mdCacheValid = false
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
	if m.rulesDlg.open && m.rulesDlg.tab != m.rulesDlg.loaded {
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
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				action.Segmented(c, &m.rulesDlg.tab, tabs, action.SegmentedProps{Size: theme.Small})
				ui.Spacer(c)
				prevRulesMode := m.rulesDlg.viewMode
				action.Segmented(c.Key(codePreviewKey("rules-mode")), &m.rulesDlg.viewMode, []string{
					locales.CodePreviewModePreview(),
					locales.CodePreviewModeSource(),
				}, action.SegmentedProps{Size: theme.Small}).Shrink(0)
				if m.rulesDlg.viewMode != prevRulesMode {
					m.rulesDlg.mdAnchor = ""
				}
			})
			status := locales.RulesMissing()
			if m.rulesDlg.exists {
				status = full
			}
			ui.Text(c, status).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			if m.rulesDlg.viewMode == 0 {
				if strings.TrimSpace(m.rulesDlg.content) == "" {
					ui.Column(c).Height(260).Justify(ui.Center).AlignItems(ui.Center).Radius(tk.BorderRadius).
						Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.CodePreviewEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
				} else {
					if !m.rulesDlg.mdCacheValid || m.rulesDlg.mdCacheSrc != m.rulesDlg.content {
						m.rulesDlg.mdCacheFM, m.rulesDlg.mdCacheBody = parseYAMLFrontmatter(m.rulesDlg.content)
						m.rulesDlg.mdCacheSrc = m.rulesDlg.content
						m.rulesDlg.mdCacheValid = true
					}
					relRulePath := filepath.ToSlash(projectRuleFiles[idx].relPath)
					ui.Scroll(c.Key(codePreviewKey("rules-preview:"+full))).TrackScroll(&m.rulesDlg.mdScroll).Height(320).Padding(14, 18).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainer).Children(func() {
						renderFrontmatterCard(c, tk, m.rulesDlg.mdCacheFM)
						renderMarkdownDocument(c, tk, m.rulesDlg.mdCacheBody, mdDocProps{
							Key:           "rule:" + full,
							Cwd:           m.rulesDlg.dir,
							RelPath:       relRulePath,
							Anchor:        m.rulesDlg.mdAnchor,
							AnchorVersion: m.rulesDlg.mdAnchorVer,
							OnLink: func(href string) {
								m.handleRulesMarkdownLink(relRulePath, href, c.Modifiers()&ui.Super != 0)
							},
						})
					})
				}
			} else {
				field.TextArea(c, &m.rulesDlg.content, field.TextAreaProps{
					Placeholder: locales.RulesPlaceholder(),
					MinRows:     12,
					MaxRows:     18,
				}).Font("monospace").FontSize(12).Label(projectRuleFiles[idx].label)
			}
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

func (m *Model) handleRulesMarkdownLink(relRulePath, href string, external bool) {
	href = strings.TrimSpace(href)
	if href == "" {
		return
	}
	if strings.HasPrefix(href, "#") {
		if slug := decodeAnchorFragment(href, false); slug != "" {
			m.rulesDlg.mdAnchor = slug
			m.rulesDlg.mdAnchorVer++
		}
		return
	}
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if !external {
			m.rulesDlg.open = false
		}
		m.HandleWebTargetClick(href, external)
		return
	}
	if strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		m.HandleWebTargetClick(href, external)
		return
	}
	pathPart, line, anchor, anchorEscaped := splitLinkTargetAndFragment(href)
	if targetFull, targetRel, ok := resolvePreviewRelativeFile(m.rulesDlg.dir, relRulePath, pathPart); ok {
		if isHTMLFile(targetFull) && line == 0 {
			if !external {
				m.rulesDlg.open = false
			}
			m.HandleWebFileClick(targetFull, external)
			return
		}
		if external {
			m.launchEditorAt(targetFull, line)
			return
		}
		sid := ""
		if s, ok := m.Selected(); ok {
			sid = s.ID
		}
		m.rulesDlg.open = false
		if line > 0 {
			m.OpenCodePreviewAtLine(sid, m.rulesDlg.dir, targetRel, line)
		} else {
			m.OpenCodePreviewAtAnchor(sid, m.rulesDlg.dir, targetRel, decodeAnchorFragment(anchor, !anchorEscaped))
		}
	}
}
