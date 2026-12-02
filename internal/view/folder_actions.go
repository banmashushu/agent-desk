package view

import (
	"log/slog"
	"os/exec"
	"runtime"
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

// terminalAt opens the system's terminal app in dir without passing dir
// through a shell.
func terminalAt(dir string) error {
	if strings.HasPrefix(dir, "-") {
		return exec.ErrNotFound
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", "-a", "Terminal", "--", dir).Run()
	case "windows":
		if wt, err := exec.LookPath("wt"); err == nil {
			return exec.Command(wt, "-d", dir).Start()
		}
		cmd := exec.Command("cmd.exe", "/C", "start", "", "/D", dir, "cmd.exe")
		return cmd.Start()
	default:
		candidates := []struct {
			bin  string
			args []string
		}{
			{"x-terminal-emulator", nil},
			{"gnome-terminal", []string{"--working-directory=" + dir}},
			{"konsole", []string{"--workdir", dir}},
			{"xfce4-terminal", []string{"--working-directory=" + dir}},
			{"kitty", []string{"--directory", dir}},
			{"alacritty", []string{"--working-directory", dir}},
			{"wezterm", []string{"start", "--cwd", dir}},
			{"xterm", nil},
		}
		for _, c := range candidates {
			if path, err := exec.LookPath(c.bin); err == nil {
				cmd := exec.Command(path, c.args...)
				cmd.Dir = dir
				return cmd.Start()
			}
		}
		return exec.ErrNotFound
	}
}
