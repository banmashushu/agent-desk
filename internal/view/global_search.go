package view

import (
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// globalSearchShown is how many results the search lists, after the
// engine filter: the search itself returns every matching session.
const globalSearchShown = 80

type globalSearchState struct {
	open            bool
	query           string
	lastQuery       string
	lastArchived    bool
	includeArchived bool
	provider        agent.Provider // "" = all
	running         bool
	seq             int
	// live is seq as the search workers read it: a worker whose search
	// was replaced or closed before it ran skips the scan.
	live atomic.Int64
	// hits are the results of hitsQuery, with hitsArchived: only results
	// of the query typed are listed and can be opened.
	hits         []agent.SessionSearchHit
	hitsQuery    string
	hitsArchived bool
	// opening counts the user's searches opened and results chosen; a
	// restore that finishes after either does not move the selection.
	opening     int
	focusInput  bool
	inputHandle ui.Handle
}

// OpenGlobalSearch opens the cross-session full-text search modal (⌥⌘F).
func (m *Model) OpenGlobalSearch() {
	m.globalSearch.opening++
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
	seq := m.bumpGlobalSearch()
	if q == "" {
		m.setGlobalSearchHits(q, inc, nil)
		return
	}
	if m.post == nil {
		m.setGlobalSearchHits(q, inc, m.core.SearchSessions(q, inc, -1))
		return
	}
	m.globalSearch.running = true
	core, post, live := m.core, m.post, &m.globalSearch.live
	m.background(func() {
		// Typing queues a search per key: only the last one still wanted
		// scans the archived transcripts.
		if live.Load() != int64(seq) {
			return
		}
		hits := core.SearchSessions(q, inc, -1)
		post(func() {
			if m.globalSearch.seq != seq {
				return
			}
			m.setGlobalSearchHits(q, inc, hits)
		})
	})
}

// bumpGlobalSearch replaces the search under way, if any.
func (m *Model) bumpGlobalSearch() int {
	m.globalSearch.seq++
	m.globalSearch.live.Store(int64(m.globalSearch.seq))
	return m.globalSearch.seq
}

func (m *Model) setGlobalSearchHits(q string, archived bool, hits []agent.SessionSearchHit) {
	m.globalSearch.hits = hits
	m.globalSearch.hitsQuery = q
	m.globalSearch.hitsArchived = archived
	m.globalSearch.running = false
}

// cancelGlobalSearch drops the search under way as the dialog closes; it
// runs again when the dialog opens.
func (m *Model) cancelGlobalSearch() {
	if !m.globalSearch.running {
		return
	}
	m.bumpGlobalSearch()
	m.globalSearch.running = false
	m.globalSearch.lastQuery = ""
	m.globalSearch.hitsQuery = ""
}

// shownGlobalHits are the results of the query typed for the engine
// chosen, the first globalSearchShown of them, and how many there are.
func (m *Model) shownGlobalHits(q string) ([]agent.SessionSearchHit, int) {
	gs := &m.globalSearch
	if gs.hitsQuery != q || gs.hitsArchived != gs.includeArchived {
		return nil, 0
	}
	var shown []agent.SessionSearchHit
	total := 0
	for _, h := range gs.hits {
		if gs.provider != "" && h.Provider != gs.provider {
			continue
		}
		total++
		if len(shown) < globalSearchShown {
			shown = append(shown, h)
		}
	}
	return shown, total
}

func (m *Model) globalSearchModal(c *ui.Context, tk *theme.Tokens) {
	if !m.globalSearch.open {
		m.cancelGlobalSearch()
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

			// Filter hits by selected provider, before cutting the list.
			shown, total := m.shownGlobalHits(q)

			// Status summary line
			if q != "" {
				statusText := locales.GlobalSearchCount(strconv.Itoa(total))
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
	m.globalSearch.opening++
	opening, from := m.globalSearch.opening, m.selected
	if !h.Archived {
		m.jumpToSearchHit(h, query)
		return
	}
	// Restoring an archived session restores its archived tree, by the
	// tree's top; the result opened may be a child in it.
	root := h.ArchiveRoot
	if root == "" {
		root = h.SessionID
	}
	if m.post == nil {
		m.searchHitRestored(h, query, m.core.Unarchive(root))
		return
	}
	m.toast(feedback.ToastProps{Title: locales.GlobalSearchUnarchiving(), Type: feedback.ToastInfo})
	core, post := m.core, m.post
	m.background(func() {
		err := core.Unarchive(root)
		post(func() {
			if m.restoreOverridden(opening, from) {
				// The user went on to another session, search, result or
				// page while this one was being restored: show it back,
				// stay where they are.
				if err != nil && !errors.Is(err, app.ErrWorktreeNotRestored) {
					slog.Warn("restoring a searched session failed", "error", err)
					m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
				}
				m.Refresh()
				return
			}
			m.searchHitRestored(h, query, err)
		})
	})
}

// restoreOverridden reports whether the user moved on since choosing the
// result being restored: chose another session or result, opened the
// search again, or opened a page such as Settings over the sessions.
func (m *Model) restoreOverridden(opening int, from string) bool {
	return m.globalSearch.opening != opening || m.selected != from || m.globalSearch.open || m.pageOpen()
}

// searchHitRestored opens the result once its session is back. Sessions
// back without their worktree are back all the same: the result opens,
// with a warning.
func (m *Model) searchHitRestored(h agent.SessionSearchHit, query string, err error) {
	switch {
	case err == nil:
	case errors.Is(err, app.ErrWorktreeNotRestored):
		m.toast(feedback.ToastProps{Title: locales.SettingsRestoreNoWorktree(), Description: h.Title, Type: feedback.ToastWarning})
	default:
		slog.Warn("restoring a searched session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
		return
	}
	m.jumpToSearchHit(h, query)
}

// jumpToSearchHit opens the result's session at the item it matched,
// opening the folded burst or output that shows it. The find bar opens
// on that item when the transcript shows the query, and stays shut when
// only the title or a hidden item matched.
func (m *Model) jumpToSearchHit(h agent.SessionSearchHit, query string) {
	m.OpenSession(h.SessionID)
	s, ok := m.Selected()
	if !ok || s.ID != h.SessionID {
		return
	}
	entries := buildTranscriptEntries(s)
	target := entryOfItem(entries, h.ItemID)
	if target >= 0 {
		m.revealSearchedItem(s.ID, entries[target], h.ItemID)
	}
	matches := findEntryMatches(entries, query)
	if len(matches) == 0 {
		m.findOpen = false
		return
	}
	m.findOpen = true
	m.findQuery = query
	m.foundQuery = "" // force findBar to scroll to the match
	m.findMatch = max(0, slices.Index(matches, target))
}

// revealSearchedItem unfolds what hides the item: its burst, its output,
// its thinking or the rest of a long message.
func (m *Model) revealSearchedItem(sessionID string, e transcriptEntry, itemID string) {
	it := e.item
	if len(e.tools) > 0 {
		m.openToolGroups[rowKey(sessionID, e.key)] = true
		for _, t := range e.tools {
			if t.ID == itemID {
				it = t
			}
		}
	}
	key := rowKey(sessionID, it.ID)
	switch it.Kind {
	case agent.ItemTool:
		m.openTools[key] = true
	case agent.ItemThinking:
		m.openThinking[key] = true
	case agent.ItemUser:
		m.openUserMsgs[key] = true
	}
}
