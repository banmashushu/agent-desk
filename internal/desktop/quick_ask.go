package desktop

import (
	"log/slog"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"agent-desk/internal/view"
	"agent-desk/locales"
)

const quickAskShortcut = "Alt+Space"

// quickAskController manages the global Alt+Space hotkey and its Spotlight-like
// floating Quick Ask window.
type quickAskController struct {
	shell *shell

	mu  sync.Mutex
	win *mygo.Window
}

func newQuickAskController(s *shell) *quickAskController {
	return &quickAskController{shell: s}
}

func (q *quickAskController) start() {
	if err := mygo.GlobalShortcut.Register(quickAskShortcut, q.toggle); err != nil {
		slog.Warn("global quick-ask shortcut unavailable", "shortcut", quickAskShortcut, "error", err)
	}
}

func (q *quickAskController) destroy() {
	mygo.GlobalShortcut.Unregister(quickAskShortcut)
	q.close()
}

func (q *quickAskController) close() {
	q.mu.Lock()
	w := q.win
	q.win = nil
	q.mu.Unlock()
	q.shell.model.QuickAskClosed()
	if w != nil {
		w.Close()
	}
}

func (q *quickAskController) toggle() {
	q.mu.Lock()
	existing := q.win
	q.mu.Unlock()
	if existing != nil {
		q.close()
		return
	}

	q.shell.model.PrepareQuickAsk()
	hooks := view.QuickAskHooks{
		Close: q.close,
		OpenMain: func() {
			q.close()
			q.shell.do(func() {})
		},
		OpenSession: func(id string) {
			q.close()
			q.shell.do(func() { q.shell.model.OpenSession(id) })
		},
	}

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           locales.QuickAskTitle(),
		Width:           640,
		Height:          330,
		MinWidth:        520,
		MinHeight:       260,
		AlwaysOnTop:     true,
		TitleBarStyle:   mygo.TitleBarHidden,
		Vibrancy:        mygo.VibrancyPopover,
		BackgroundColor: "light-dark(#f8f8f8, #141414)",
		Content: ui.View(func(c *ui.Context) {
			q.shell.model.QuickAskView(c, hooks)
		}),
	})
	w.Center()
	w.Focus()
	mygo.App.Focus()

	q.mu.Lock()
	q.win = w
	q.mu.Unlock()

	w.OnClosed(func() {
		q.mu.Lock()
		gone := q.win == w
		if gone {
			q.win = nil
		}
		q.mu.Unlock()
		if gone {
			q.shell.model.QuickAskClosed()
		}
	})
}
