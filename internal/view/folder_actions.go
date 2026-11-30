package view

import (
	"log/slog"
	"os/exec"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// folderActions open the session's folder in the Finder, or a terminal
// there.
func (m *Model) folderActions(c *ui.Context, s agent.Snapshot) {
	if s.Cwd == "" {
		return
	}
	if action.ActionIcon(c, lucide.FolderOpen(), small(locales.RevealFolder())).Label(locales.RevealFolder()).Clicked() {
		m.reveal(s.Cwd)
	}
	if action.ActionIcon(c, lucide.SquareTerminal(), small(locales.OpenTerminal())).Label(locales.OpenTerminal()).Clicked() {
		dir, open, post := s.Cwd, m.openTerminal, m.post
		m.background(func() {
			if err := open(dir); err != nil {
				slog.Warn("opening a terminal failed", "error", err)
				if post != nil {
					post(func() { m.sendFailure = locales.OpenTerminalFailed() })
				}
			}
		})
	}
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
