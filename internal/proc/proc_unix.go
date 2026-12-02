//go:build !windows

package proc

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ConfigureGroup places cmd in its own process group.
func ConfigureGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// ConfigureContextGroup places cmd (created with exec.CommandContext) in its
// own process group and terminates the whole group when ctx is cancelled.
func ConfigureContextGroup(cmd *exec.Cmd) {
	ConfigureGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
}

// KillGroup forcefully terminates cmd's process group when started.
func KillGroup(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func terminateGroup(p *os.Process) {
	if p == nil {
		return
	}
	err := syscall.Kill(-p.Pid, syscall.SIGTERM)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = p.Signal(syscall.SIGTERM)
	}
}

func killProcessGroup(p *os.Process) {
	if p == nil {
		return
	}
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = p.Kill()
	}
}
