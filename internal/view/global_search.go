package view

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type globalSearchState struct {
	open            bool
	query           string
	lastQuery       string
	lastArchived    bool
	includeArchived bool
	provider        agent.Provider // "" = all
	running         bool
	seq             int
	hits            []agent.SessionSearchHit
	focusInput      bool
	inputHandle     ui.Handle
}

// OpenGlobalSearch opens the cross-session full-text search modal (⌥⌘F).
func (m *Model) OpenGlobalSearch() {
	if !m.globalSearch.open {
		m.globalSearch.includeArchived = true
	}
	m.globalSearch.open = true
	m.globalSearch.focusInput = true
	if strings.TrimSpace(m.globalSearch.query) != "" {
		m.runGlobalSearch()
	}
}

func (m *Model) runGlobalSearch() {
	q := strings.TrimSpace(m.globalSearch.query)
	inc := m.globalSearch.includeArchived
	m.globalSearch.lastQuery = q
	m.globalSearch.lastArchived = inc
	m.globalSearch.seq++
	seq := m.globalSearch.seq
	if q == "" {
		m.globalSearch.hits = nil
		m.globalSearch.running = false
		return
	}
	if m.post == nil {
		m.globalSearch.hits = m.core.SearchSessions(q, inc, 80)
		m.globalSearch.running = false
		return
	}
	m.globalSearch.running = true
	core, post := m.core, m.post
	m.background(func() {
		hits := core.SearchSessions(q, inc, 80)
		post(func() {
			if m.globalSearch.seq != seq {
				return
			}
			m.globalSearch.hits = hits
			m.globalSearch.running = false
		})
	})
}

func (m *Model) globalSearchModal(c *ui.Context, tk *theme.Tokens) {
	if !m.globalSearch.open {
		closedDialog(c, &m.globalSearch.open)
		return
	}
	feedback.Modal(c, &m.globalSearch.open, feedback.ModalProps{
		Title: locales.GlobalSearchTitle(), Width: 740, NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Height(520).Children(func() {
			// Search input row
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				inp := field.Input(c.Key(itemKey("global-search-input")), &m.globalSearch.query, field.InputProps{
					Placeholder: locales.GlobalSearchPlaceholder(),
					Prefix:      lucide.Search(),
				}).Bind(&m.globalSearch.inputHandle).Grow(1).MinWidth(0)
				_ = inp
				if m.globalSearch.focusInput {
					m.globalSearch.focusInput = false
					m.globalSearch.inputHandle.Focus(c)
				}
			})

			// Filter row: engine pills + include archived toggle + match count
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				m.globalSearchEngineChip(c, tk, "", locales.GlobalSearchAllEngines())
				for _, p := range m.core.Providers() {
					m.globalSearchEngineChip(c, tk, p, providerName(p))
				}
				ui.Spacer(c)
				choice.Checkbox(c.Key(itemKey("gs-arch")), &m.globalSearch.includeArchived, locales.GlobalSearchIncludeArchived(), choice.CheckboxProps{})
			})

			// Trigger search when query or archived toggle changed
			q := strings.TrimSpace(m.globalSearch.query)
			if q != m.globalSearch.lastQuery || m.globalSearch.includeArchived != m.globalSearch.lastArchived {
				m.runGlobalSearch()
			}

			// Filter hits by selected provider
			var shown []agent.SessionSearchHit
			for _, h := range m.globalSearch.hits {
				if m.globalSearch.provider != "" && h.Provider != m.globalSearch.provider {
					continue
				}
				shown = append(shown, h)
			}

			// Status summary line
			if q != "" {
				statusText := locales.GlobalSearchCount(strconv.Itoa(len(shown)))
				if m.globalSearch.running {
					statusText = locales.CodeSearchRunning()
				}
				ui.Text(c, statusText).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			}

			// Results list
			ui.Scroll(c).Grow(1).Basis(0).Gap(6).Children(func() {
				if q == "" {
					ui.Text(c, locales.GlobalSearchEmpty()).Padding(24, 12).FontSize(13).TextColor(tk.TextDescription)
					return
				}
				if !m.globalSearch.running && len(shown) == 0 {
					ui.Text(c, locales.GlobalSearchNoMatch()).Padding(24, 12).FontSize(13).TextColor(tk.TextDescription)
					return
				}
				for _, h := range shown {
					m.globalSearchHitRow(c, tk, h, q)
				}
			})
		})
	})
}

func (m *Model) globalSearchEngineChip(c *ui.Context, tk *theme.Tokens, p agent.Provider, label string) {
	active := m.globalSearch.provider == p
	variant := action.Default
	if active {
		variant = action.Primary
	}
	if action.Button(c.Key(itemKey("gs-eng:"+string(p))), label, action.ButtonProps{
		Size: theme.Small, Variant: variant,
	}).Clicked() {
		m.globalSearch.provider = p
	}
	_ = tk
}

func (m *Model) globalSearchHitRow(c *ui.Context, tk *theme.Tokens, h agent.SessionSearchHit, query string) {
	title := h.Title
	if title == "" {
		title = h.SessionID
	}
	row := ui.ButtonBase(c.Key(itemKey("gs-hit:"+h.SessionID))).Label(title).
		Column().FillWidth().Padding(8, 10).Gap(4).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			providerAvatar(c, tk, h.Provider, agent.StatusIdle, 18)
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
			if h.Archived {
				display.Tag(c, locales.GlobalSearchArchivedTag(), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if h.MatchCount > 0 {
				display.Tag(c, locales.GlobalSearchMatches(strconv.Itoa(h.MatchCount)), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if h.Cwd != "" {
				ui.Text(c, filepath.Base(h.Cwd)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
		})
		if h.Snippet != "" {
			ui.Text(c, h.Snippet).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2)
		}
	})
	if row.Clicked() {
		m.openGlobalSearchHit(h, query)
	}
}

func (m *Model) openGlobalSearchHit(h agent.SessionSearchHit, query string) {
	m.globalSearch.open = false
	jump := func() {
		m.OpenSession(h.SessionID)
		// Expand full transcript when jumping from search so the match is always reachable.
		if m.transcriptLimit == nil {
			m.transcriptLimit = map[string]int{}
		}
		m.transcriptLimit[h.SessionID] = -1
		if query != "" {
			m.findOpen = true
			m.findQuery = query
			m.foundQuery = "" // force findBar to scroll to first match
			m.findMatch = 0
		}
	}
	if !h.Archived {
		jump()
		return
	}
	// Restore archived session first, then open and jump to match.
	if m.post == nil {
		if err := m.core.Unarchive(h.SessionID); err != nil {
			m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
			return
		}
		jump()
		return
	}
	m.toast(feedback.ToastProps{Title: locales.GlobalSearchUnarchiving(), Type: feedback.ToastInfo})
	core, post := m.core, m.post
	m.background(func() {
		err := core.Unarchive(h.SessionID)
		post(func() {
			if err != nil {
				m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
				return
			}
			jump()
		})
	})
}
