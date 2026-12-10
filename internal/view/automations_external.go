package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	autoTabAll      = "all"
	autoTabManaged  = "managed"
	autoTabExternal = "external"
)

// ExternalAutomationsLoader discovers native scheduled tasks and execution logs
// from external coding agents (Codex / Claude).
type ExternalAutomationsLoader func() ([]config.ExternalAutomation, error)

// SetExternalAutomationsLoader overrides the external automation scanner (used in tests).
func (m *Model) SetExternalAutomationsLoader(fn ExternalAutomationsLoader) {
	m.autoDlg.extLoader = fn
}

func (m *Model) externalAutomationsLoader() ExternalAutomationsLoader {
	if m.autoDlg.extLoader != nil {
		return m.autoDlg.extLoader
	}
	return config.DiscoverExternalAutomations
}

func (m *Model) refreshExternalAutomations() {
	loader := m.externalAutomationsLoader()
	m.autoDlg.extGen++
	gen := m.autoDlg.extGen
	done := func(items []config.ExternalAutomation, err error) {
		if m.autoDlg.extGen != gen {
			return
		}
		m.autoDlg.extLoading = false
		m.autoDlg.extLoaded = true
		if err != nil {
			m.autoDlg.extErr = err.Error()
			return
		}
		m.autoDlg.extErr = ""
		m.autoDlg.extItems = items
	}
	if m.post == nil {
		items, err := loader()
		done(items, err)
		return
	}
	m.autoDlg.extLoading = true
	post := m.post
	m.background(func() {
		items, err := loader()
		post(func() { done(items, err) })
	})
}

func (m *Model) automationFallbackCwd() string {
	if s, ok := m.Selected(); ok && s.Cwd != "" {
		return s.Cwd
	}
	if m.autoDlg.cwd != "" {
		return m.autoDlg.cwd
	}
	return m.home
}

func findImportedAutomation(list []config.Automation, ext config.ExternalAutomation) (config.Automation, bool) {
	for _, a := range list {
		if a.ExternalSource != "" && a.ExternalID != "" &&
			a.ExternalSource == ext.Source && a.ExternalID == ext.ID {
			return a, true
		}
	}
	return config.Automation{}, false
}

func (m *Model) importExternalAutomation(st *config.Automations, ext config.ExternalAutomation, existing *config.Automation) {
	if st == nil {
		return
	}
	// New imports from an active external agent task start paused so the same
	// job does not double-fire in both Codex/Claude and Agent Desk. Re-syncing
	// an existing imported job preserves its current Enabled state and History.
	enabled := false
	if existing != nil {
		enabled = existing.Enabled
	}
	item := ext.ToAutomation(m.automationFallbackCwd(), enabled)
	if existing != nil {
		item.ID = existing.ID
	}
	if _, err := st.Upsert(item); err != nil {
		m.toast(feedback.ToastProps{Title: locales.AutomationsRunFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	_ = m.refreshManagedAutomations(false)
	if existing != nil {
		m.toast(feedback.ToastProps{Title: locales.AutomationsResyncedToast(item.Name), Type: feedback.ToastSuccess})
	} else {
		m.toast(feedback.ToastProps{Title: locales.AutomationsImportedToast(item.Name), Type: feedback.ToastSuccess})
	}
}

func (m *Model) importAllExternalAutomations(st *config.Automations, managed []config.Automation) {
	if st == nil || len(m.autoDlg.extItems) == 0 {
		return
	}
	fallbackCwd := m.automationFallbackCwd()
	added, skipped := 0, 0
	var lastErr error
	for _, ext := range m.autoDlg.extItems {
		if _, imported := findImportedAutomation(managed, ext); imported {
			continue
		}
		res, err := st.Import([]config.Automation{ext.ToAutomation(fallbackCwd, false)}, false)
		if err != nil {
			skipped++
			lastErr = err
			slog.Warn("skipping invalid external automation during import all", "key", ext.Key(), "error", err)
			continue
		}
		added += res.Added
		skipped += res.Skipped
	}
	_ = m.refreshManagedAutomations(false)
	if added == 0 && skipped == 0 {
		return
	}
	if added == 0 && lastErr != nil {
		m.toast(feedback.ToastProps{Title: locales.AutomationsRunFailed(), Description: lastErr.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.AutomationsImportAllToast(fmt.Sprintf("%d", added), fmt.Sprintf("%d", skipped)),
		Type:  feedback.ToastSuccess,
	})
}

func (m *Model) openExternalAutomationSession(provider agent.Provider, extSessionID, cwd, title string) {
	extSessionID = strings.TrimSpace(extSessionID)
	if extSessionID == "" {
		return
	}
	for _, s := range m.sessions {
		if s.Provider == provider && s.ProviderID == extSessionID {
			m.autoDlg.openExtGen++
			m.autoDlg.open = false
			m.OpenSession(s.ID)
			return
		}
	}
	if m.core == nil {
		return
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		cwd = strings.TrimSpace(m.automationFallbackCwd())
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		m.toast(feedback.ToastProps{Title: locales.ImportFailed(), Description: "invalid external session workspace directory", Type: feedback.ToastError})
		return
	}
	ext := agent.ExternalSession{
		Provider:   provider,
		ProviderID: extSessionID,
		Cwd:        filepath.Clean(cwd),
		Title:      strings.TrimSpace(title),
	}
	m.autoDlg.openExtGen++
	gen := m.autoDlg.openExtGen
	done := func(id string, err error) {
		if m.autoDlg.openExtGen != gen || !m.autoDlg.open {
			return
		}
		if err != nil {
			slog.Warn("opening external automation session failed", "provider", provider, "session", extSessionID, "error", err)
			m.toast(feedback.ToastProps{Title: locales.ImportFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.autoDlg.open = false
		m.Refresh()
		m.OpenSession(id)
	}
	if m.post == nil {
		id, err := m.core.ImportSession(ext)
		done(id, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.ImportSession(ext)
		post(func() { done(id, err) })
	})
}

func externalSourceDisplayName(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case config.ExternalSourceCodex:
		return "Codex"
	case config.ExternalSourceClaude:
		return "Claude"
	default:
		return src
	}
}

func (m *Model) automationsFilterBar(c *ui.Context, tk *theme.Tokens, st *config.Automations, managed []config.Automation) {
	extItems := m.autoDlg.extItems
	unimported := 0
	for _, ext := range extItems {
		if _, ok := findImportedAutomation(managed, ext); !ok {
			unimported++
		}
	}
	if m.autoDlg.tab == "" {
		m.autoDlg.tab = autoTabAll
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Wrap().Children(func() {
		tabs := []struct {
			id    string
			label string
		}{
			{autoTabAll, locales.AutomationsTabAll(fmt.Sprintf("%d", len(managed)+len(extItems)))},
			{autoTabManaged, locales.AutomationsTabManaged(fmt.Sprintf("%d", len(managed)))},
			{autoTabExternal, locales.AutomationsTabExternal(fmt.Sprintf("%d", len(extItems)))},
		}
		for _, tb := range tabs {
			v := action.ButtonVariant(0)
			if m.autoDlg.tab == tb.id {
				v = action.Primary
			}
			if action.Button(c.Key(autoModalKey("tab:"+tb.id)), tb.label, action.ButtonProps{
				Size:    theme.Small,
				Variant: v,
			}).Label("auto-tab-" + tb.id).Shrink(0).Clicked() {
				m.autoDlg.tab = tb.id
			}
		}
		ui.Spacer(c)
		if m.autoDlg.extLoading {
			ui.Text(c, locales.AutomationsExternalScanning()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		}
		if unimported > 0 && st != nil {
			if action.Button(c.Key(autoModalKey("import-all")), locales.AutomationsImportAll(fmt.Sprintf("%d", unimported)), action.ButtonProps{
				Size: theme.Small,
			}).Label("import-all-external").Shrink(0).Clicked() {
				m.importAllExternalAutomations(st, managed)
			}
		}
	})
}

func (m *Model) externalAutomationCard(c *ui.Context, tk *theme.Tokens, st *config.Automations, managed []config.Automation, ext config.ExternalAutomation) {
	key := ext.Key()
	existing, imported := findImportedAutomation(managed, ext)

	ui.Column(c.Key(autoModalKey("ext:"+key))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Icon(c, lucide.Download()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, ext.Name).FontSize(13).FontWeight(600).TextColor(tk.Text)
			srcColor := display.TagProcessing
			if ext.Source == config.ExternalSourceClaude {
				srcColor = display.TagWarning
			}
			display.Tag(c, externalSourceDisplayName(ext.Source), display.TagProps{Size: theme.Small, Color: srcColor}).Shrink(0)
			if ext.Schedule != "" {
				tag := display.Tag(c, ext.Schedule, display.TagProps{Size: theme.Small}).Shrink(0)
				if ext.RawSchedule != "" && ext.RawSchedule != ext.Schedule {
					tag.Tooltip(ext.RawSchedule)
				}
			} else if ext.RawSchedule != "" {
				display.Tag(c, ext.RawSchedule, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if ext.Enabled {
				display.Tag(c, locales.ConnectorsEnabled(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
			} else {
				display.Tag(c, locales.ConnectorsDisabled(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
			if imported {
				display.Tag(c, locales.AutomationsImportedTag(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
			}
			ui.Spacer(c)
			if st != nil {
				if imported {
					cp := existing
					if action.Button(c, locales.AutomationsResync(), action.ButtonProps{Size: theme.Small}).
						Label("resync " + key).Shrink(0).Clicked() {
						m.importExternalAutomation(st, ext, &cp)
					}
				} else {
					if action.Button(c, locales.AutomationsImportOne(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
						Label("import " + key).Shrink(0).Clicked() {
						m.importExternalAutomation(st, ext, nil)
					}
				}
			}
		})

		preview := strings.TrimSpace(ext.Description)
		if preview == "" {
			preview = strings.TrimSpace(ext.Prompt)
		}
		if preview != "" {
			ui.Text(c, preview).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2)
		}

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			cwdText := ext.Cwd
			if cwdText == "" {
				cwdText = ext.SourcePath
			}
			ui.Text(c, cwdText).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Grow(1).MinWidth(0)
			if !ext.LastRunAt.IsZero() {
				ui.Text(c, ext.LastRunAt.Local().Format("01-02 15:04")).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			}
			histOpen := m.autoDlg.openExtHist[key]
			histLabel := locales.AutomationsHistory(fmt.Sprintf("%d", len(ext.Runs)))
			histVar := action.ButtonVariant(0)
			if histOpen {
				histVar = action.Primary
			}
			if action.Button(c, histLabel, action.ButtonProps{Size: theme.Small, Variant: histVar}).
				Label("ext-history " + key).Shrink(0).Clicked() {
				if m.autoDlg.openExtHist == nil {
					m.autoDlg.openExtHist = map[string]bool{}
				}
				m.autoDlg.openExtHist[key] = !histOpen
			}
			if ext.ThreadID != "" {
				if action.Button(c, locales.AutomationsOpenExternalSession(), action.ButtonProps{Size: theme.Small}).
					Label("ext-open-thread " + key).Shrink(0).Clicked() {
					m.openExternalAutomationSession(ext.Provider, ext.ThreadID, ext.Cwd, ext.Name)
				}
			}
		})

		if m.autoDlg.openExtHist[key] {
			m.externalAutomationRunsList(c, tk, ext)
		}
	})
}

func (m *Model) externalAutomationRunsList(c *ui.Context, tk *theme.Tokens, ext config.ExternalAutomation) {
	ui.Column(c).Padding(8, 10).Gap(6).Radius(tk.BorderRadiusSM).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		if len(ext.Runs) == 0 {
			ui.Text(c, locales.AutomationsHistoryEmpty()).FontSize(11).TextColor(tk.TextDescription)
			return
		}
		for i, run := range ext.Runs {
			r := run
			runKey := fmt.Sprintf("%s:%d:%s", ext.Key(), i, r.ID)
			statusLabel, statusColor := automationRunStatusStyle(r.Status)
			when := r.StartedAt.Local().Format("01-02 15:04")
			if !r.FinishedAt.IsZero() && r.FinishedAt.After(r.StartedAt) {
				when += " · " + r.FinishedAt.Sub(r.StartedAt).Round(1e9).String()
			}
			expanded := m.autoDlg.openExtRun[runKey]
			ui.Column(c.Key(autoModalKey("ext-run:" + runKey))).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					display.Tag(c, statusLabel, display.TagProps{Size: theme.Small, Color: statusColor}).Shrink(0)
					switch strings.ToUpper(r.Decision) {
					case "NOTIFY":
						display.Tag(c, locales.AutomationsDecisionNotify(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
					case "SILENT":
						display.Tag(c, locales.AutomationsDecisionSilent(), display.TagProps{Size: theme.Small}).Shrink(0)
					}
					ui.Text(c, when).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					ui.Text(c, r.Summary).FontSize(11).TextColor(tk.TextSecondary).SingleLine().Grow(1).MinWidth(0)
					if strings.TrimSpace(r.FullText) != "" && r.FullText != r.Summary {
						lbl := locales.AutomationsExpandDetail()
						if expanded {
							lbl = locales.AutomationsCollapseDetail()
						}
						if action.Button(c, lbl, action.ButtonProps{Size: theme.Small}).
							Label("ext-run-detail " + runKey).Shrink(0).Clicked() {
							if m.autoDlg.openExtRun == nil {
								m.autoDlg.openExtRun = map[string]bool{}
							}
							m.autoDlg.openExtRun[runKey] = !expanded
						}
					}
					if r.SessionID != "" {
						if action.Button(c, locales.AutomationsOpenExternalSession(), action.ButtonProps{Size: theme.Small}).
							Label("ext-run-open " + runKey).Shrink(0).Clicked() {
							cwd := r.Cwd
							if cwd == "" {
								cwd = ext.Cwd
							}
							m.openExternalAutomationSession(ext.Provider, r.SessionID, cwd, ext.Name)
						}
					}
				})
				if expanded && strings.TrimSpace(r.FullText) != "" {
					ui.Box(c).FillWidth().Padding(8, 10).Radius(tk.BorderRadiusSM).
						Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Text(c, r.FullText).FontSize(11).LineHeight(1.45).TextColor(tk.Text).Selectable()
					})
				}
			})
		}
	})
}
