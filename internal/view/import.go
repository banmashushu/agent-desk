package view

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const (
	importModalWidth = 620
	importListHeight = 380
	importTimeout    = 25 * time.Second
)

type importKey string

type importDialogState struct {
	open      bool
	loading   bool
	importing bool
	query     string
	items     []agent.ExternalSession
	// picked are the sessions ticked to import, by importID; folded the
	// projects folded away, by folder.
	picked map[string]bool
	folded map[string]bool
	batch  importBatch
}

func (m *Model) openImportDialog() {
	m.importDlg.open = true
	m.importDlg.query = ""
	if m.importDlg.loading || m.importDlg.batch.running {
		return
	}
	m.importDlg.picked = nil
	m.importDlg.loading = true
	core, post := m.core, m.post
	done := func(items []agent.ExternalSession, err error) {
		m.importDlg.loading = false
		if err != nil {
			slog.Warn("listing external sessions failed", "error", err)
			return
		}
		m.importDlg.items = items
	}
	if post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		done(core.ListExternal(ctx))
		return
	}
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		items, err := core.ListExternal(ctx)
		post(func() { done(items, err) })
	})
}

func (m *Model) importModal(c *ui.Context, tk *theme.Tokens) {
	feedback.Modal(c, &m.importDlg.open, feedback.ModalProps{
		Title:    locales.ImportTitle(),
		Width:    importModalWidth,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			field.Input(c, &m.importDlg.query, field.InputProps{
				Placeholder: locales.ImportSearch(),
				Size:        theme.Small,
				Variant:     field.InputFilled,
				Prefix:      lucide.Search(),
			}).Label(locales.ImportSearch())
			if m.importDlg.loading && len(m.importDlg.items) == 0 {
				ui.Text(c, locales.ImportLoading()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
				return
			}
			shown := filterExternal(m.importDlg.items, m.importDlg.query)
			if len(shown) == 0 {
				ui.Text(c, locales.ImportEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			} else {
				ui.Scroll(c).MaxHeight(importListHeight).Gap(2).Children(func() {
					for _, g := range m.importGroups(shown) {
						m.importGroupView(c.Key(importKey("group:"+g.path)), tk, g)
					}
				})
			}
			// The footer stays while anything is left to import: what is
			// ticked stays importable though the search shows none of it.
			if len(m.importDlg.items) > 0 || m.importDlg.batch.running {
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
				m.importFooter(c, tk, shown)
			}
		})
	})
}

// importExternal imports one session alone and opens it.
func (m *Model) importExternal(ext agent.ExternalSession, title string) {
	if m.importDlg.importing || m.importDlg.batch.running || m.importDlg.loading {
		return
	}
	done := func(id string, err error) {
		m.importDlg.importing = false
		if err != nil {
			slog.Warn("importing an external session failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ImportFailed(), Type: feedback.ToastError})
			return
		}
		m.importDlg.open = false
		m.Refresh()
		m.Select(id)
		m.showSession()
		m.toast(feedback.ToastProps{Title: locales.Imported(title), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		id, err := m.core.ImportSession(ext)
		done(id, err)
		return
	}
	m.importDlg.importing = true
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.ImportSession(ext)
		post(func() { done(id, err) })
	})
}

func (m *Model) syncSession(s agent.Snapshot) {
	if m.syncing != "" || s.Status.Busy() {
		return
	}
	done := func(err error) {
		m.syncing = ""
		if err != nil {
			slog.Warn("syncing session from CLI failed", "session", s.ID, "error", err)
			m.toast(feedback.ToastProps{Title: locales.SyncFailed(), Type: feedback.ToastError})
			return
		}
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.Synced(), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		done(m.core.SyncSession(ctx, s.ID))
		return
	}
	m.syncing = s.ID
	core, post := m.core, m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		err := core.SyncSession(ctx, s.ID)
		post(func() { done(err) })
	})
}

func filterExternal(items []agent.ExternalSession, query string) []agent.ExternalSession {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items
	}
	var out []agent.ExternalSession
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Title), q) ||
			strings.Contains(strings.ToLower(it.Cwd), q) ||
			strings.Contains(strings.ToLower(string(it.Provider)), q) {
			out = append(out, it)
		}
	}
	return out
}
