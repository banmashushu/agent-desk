package view

import (
	"log/slog"
	"os/exec"
	"strings"

	"github.com/egoist/mygo"

	"agent-desk/locales"
)

// openExternalTerminal opens the session's folder in Terminal.app asynchronously.
func (m *Model) openExternalTerminal(dir string) {
	if dir == "" {
		return
	}
	open, post := m.openTerminal, m.post
	m.background(func() {
		if err := open(dir); err != nil {
			slog.Warn("opening a terminal failed", "error", err)
			if post != nil {
				post(func() { m.sendFailure = locales.OpenTerminalFailed() })
			}
		}
	})
}

// revealInFinder shows a folder in the Finder.
func revealInFinder(path string) { mygo.Shell.ShowItemInFolder(path) }

// terminalAt opens the Terminal app in dir. The folder goes to open as
// one argument, never through a shell.
func terminalAt(dir string) error {
	if strings.HasPrefix(dir, "-") {
		return exec.ErrNotFound
	}
	return exec.Command("/usr/bin/open", "-a", "Terminal", "--", dir).Run()
}
