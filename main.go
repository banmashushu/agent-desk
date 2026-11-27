// agent-desk is a desktop client that runs Claude Code and Codex sessions
// side by side, lets them hand work to each other, and shows both agents'
// quota.
package main

import (
	"log"
	"time"

	"github.com/egoist/mygo"

	"agent-desk/internal/app"
	"agent-desk/internal/view"
	// The catalogs make the app's languages English and Simplified Chinese.
	_ "agent-desk/locales"
)

func main() {
	// Until the engine lands, the window shows demo sessions.
	model := view.NewModel(app.NewDemo(time.Now))
	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(view.WindowOptions(model))
		// Changes pushed by the core reach the window through Update, which
		// runs on the main thread and never blocks the core's goroutine.
		model.Follow(win.Update)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
