package view

import (
	"log/slog"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// importBatch is a run importing several CLI sessions one after another,
// as each reads its history first.
type importBatch struct {
	running          bool
	done, total      int
	imported, failed int
	stop             *atomic.Bool
}

// pickedState reports whether all of items are ticked, and whether any is.
func (m *Model) pickedState(items []agent.ExternalSession) (all, some bool) {
	all = len(items) > 0
	for _, ext := range items {
		if m.importDlg.picked[importID(ext)] {
			some = true
		} else {
			all = false
		}
	}
	return all, some
}

func (m *Model) setPicked(items []agent.ExternalSession, on bool) {
	if m.importDlg.picked == nil {
		m.importDlg.picked = map[string]bool{}
	}
	for _, ext := range items {
		if on {
			m.importDlg.picked[importID(ext)] = true
		} else {
			delete(m.importDlg.picked, importID(ext))
		}
	}
}

// pickedItems are the ticked sessions, in the list's order, the search
// aside: what is ticked stays ticked while the user looks for more.
func (m *Model) pickedItems() []agent.ExternalSession {
	var out []agent.ExternalSession
	for _, ext := range m.importDlg.items {
		if m.importDlg.picked[importID(ext)] {
			out = append(out, ext)
		}
	}
	return out
}

// importFooter offers to import what is ticked or all that is shown, or,
// while a run goes, says how far it got and offers to stop it.
func (m *Model) importFooter(c *ui.Context, tk *theme.Tokens, shown []agent.ExternalSession) {
	b := m.importDlg.batch
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if b.running {
			ui.Text(c, locales.ImportProgress(strconv.Itoa(b.done), strconv.Itoa(b.total))).Grow(1).
				FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
			stopping := b.stop != nil && b.stop.Load()
			if action.Button(c, locales.ImportStop(), action.ButtonProps{Size: theme.Small}).Disabled(stopping).Clicked() && b.stop != nil {
				b.stop.Store(true)
			}
			return
		}
		picked := m.pickedItems()
		busy := m.importDlg.importing || m.importDlg.loading
		all, some := m.pickedState(shown)
		checked := all
		choice.Checkbox(c, &checked, locales.ImportSelectAll(), choice.CheckboxProps{Indeterminate: some && !all}).
			Shrink(0).Disabled(len(shown) == 0)
		if checked != all {
			m.setPicked(shown, checked)
		}
		ui.Text(c, locales.ImportPickedCount(strconv.Itoa(len(picked)))).Grow(1).
			FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		if action.Button(c, locales.ImportAll(strconv.Itoa(len(shown))), action.ButtonProps{Size: theme.Small}).
			Disabled(len(shown) == 0 || busy).Clicked() {
			m.importBatch(shown)
		}
		if action.Button(c, locales.ImportPicked(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
			Disabled(len(picked) == 0 || busy).Clicked() {
			m.importBatch(picked)
		}
	})
}

// importBatch imports list one session after another off the main thread,
// stopping before the next one once the user asks.
func (m *Model) importBatch(list []agent.ExternalSession) {
	// Not while the list loads: the list read then, from before this run,
	// would bring back what it imports.
	if m.importDlg.batch.running || m.importDlg.importing || m.importDlg.loading || len(list) == 0 {
		return
	}
	stop := &atomic.Bool{}
	m.importDlg.batch = importBatch{running: true, total: len(list), stop: stop}
	core := m.core
	run := func(report func(func())) {
		for _, ext := range slices.Clone(list) {
			if stop.Load() {
				break
			}
			_, err := core.ImportSession(ext)
			report(func() { m.importStepDone(ext, err) })
		}
		report(m.importBatchDone)
	}
	if m.post == nil {
		run(func(f func()) { f() })
		return
	}
	// The window can close and open again while the run goes: each step
	// reports to the window open when it ends, which draws it.
	post := m.post
	m.background(func() { run(func(f func()) { m.toMain(post, f) }) })
}

// importStepDone notes one session of the run: an imported one leaves the
// list, a failed one stays and is ticked to try again, ticked before or
// not, as "Import all" takes what is shown, ticked or not.
func (m *Model) importStepDone(ext agent.ExternalSession, err error) {
	b := &m.importDlg.batch
	b.done++
	if err != nil {
		b.failed++
		slog.Warn("importing an external session failed", "error", err)
		m.setPicked([]agent.ExternalSession{ext}, true)
		return
	}
	b.imported++
	id := importID(ext)
	delete(m.importDlg.picked, id)
	m.importDlg.items = slices.DeleteFunc(slices.Clone(m.importDlg.items), func(e agent.ExternalSession) bool { return importID(e) == id })
}

// importBatchDone ends the run and says what came of it.
func (m *Model) importBatchDone() {
	b := m.importDlg.batch
	m.importDlg.batch = importBatch{}
	m.Refresh()
	if b.failed == 0 {
		m.toast(feedback.ToastProps{Title: locales.ImportBatchDone(strconv.Itoa(b.imported)), Type: feedback.ToastSuccess})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.ImportBatchPartial(strconv.Itoa(b.imported), strconv.Itoa(b.failed)),
		Type:  feedback.ToastWarning,
	})
}
