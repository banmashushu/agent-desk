//go:build !windows

package ports

import (
	"os/exec"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

func terminateProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
