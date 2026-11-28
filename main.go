// agent-desk is a desktop client that runs Claude Code and Codex sessions
// side by side, lets them hand work to each other, and shows both agents'
// quota.
package main

import (
	"log"
	"log/slog"
	"os"

	"github.com/egoist/mygo"

	"agent-desk/internal/view"
	// The catalogs make the app's languages English and Simplified Chinese.
	_ "agent-desk/locales"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	eng, err := newEngine(logger)
	if err != nil {
		log.Fatal(err)
	}
	model := view.NewModel(eng.desk)
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(view.WindowOptions(model))
		// Changes pushed by the engine reach the window through Update, which
		// runs on the main thread and never blocks the engine's goroutines.
		model.Follow(win.Update)
		go eng.start()
	})
	mygo.App.OnQuit(eng.shutdown)
	if err := mygo.App.Run(); err != nil {
		eng.shutdown()
		log.Fatal(err)
	}
}
