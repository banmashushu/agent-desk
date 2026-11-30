package view

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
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
	importTimeout    = 15 * time.Second
)

type importKey string

type importDialogState struct {
	open      bool
	loading   bool
	importing bool
	query     string
	items     []agent.ExternalSession
}

func (m *Model) openImportDialog() {
	m.importDlg.open = true
	m.importDlg.query = ""
	if m.importDlg.loading {
		return
	}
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
	if !m.importDlg.open {
		return
	}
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
				return
			}
			ui.Scroll(c).MaxHeight(importListHeight).Gap(4).Children(func() {
				for _, ext := range shown {
					m.importRow(c.Key(importKey(string(ext.Provider)+":"+ext.ProviderID)), tk, ext)
				}
			})
		})
	})
}

func (m *Model) importRow(c *ui.Context, tk *theme.Tokens, ext agent.ExternalSession) {
	title := ext.Title
	if title == "" {
		title = filepath.Base(ext.Cwd)
	}
	row := ui.ButtonBase(c).Label(title).Row().Padding(8, 10).Gap(10).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainer).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		display.Tag(c, providerName(ext.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text).SingleLine()
			ui.Text(c, ext.Cwd).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
		})
	})
	if row.Clicked() {
		m.importExternal(ext, title)
	}
}

func (m *Model) importExternal(ext agent.ExternalSession, title string) {
	if m.importDlg.importing {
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
