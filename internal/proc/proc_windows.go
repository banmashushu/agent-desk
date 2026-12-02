//go:build windows

package proc

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// ConfigureGroup starts cmd in its own Windows process group with no visible
// console window.
func ConfigureGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
}

// ConfigureContextGroup configures cmd (created with exec.CommandContext) in
// its own process group and kills the process tree when ctx is cancelled.
func ConfigureContextGroup(cmd *exec.Cmd) {
	ConfigureGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			killProcessGroup(cmd.Process)
		}
		return nil
	}
}

// KillGroup terminates cmd and any child processes it spawned.
func KillGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		killProcessGroup(cmd.Process)
	}
}

func terminateGroup(p *os.Process) {
	killProcessGroup(p)
}

func killProcessGroup(p *os.Process) {
	if p == nil {
		return
	}
	kill := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(p.Pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = kill.Run()
	_ = p.Kill()
}
