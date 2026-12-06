// Package ports discovers local TCP listening ports across macOS, Linux, and
// Windows so developers can jump straight into Web Preview or terminate stale
// dev servers from the right inspector panel.
package ports

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Entry describes one listening local TCP port and its owning process.
type Entry struct {
	Port    int
	PID     int
	Command string
	Address string
}

// URL returns the local HTTP URL for previewing this port.
func (e Entry) URL() string {
	return fmt.Sprintf("http://localhost:%d", e.Port)
}

// List inspects local TCP listening sockets and returns deduplicated entries
// sorted by port ascending.
func List(ctx context.Context) ([]Entry, error) {
	if runtime.GOOS == "windows" {
		out, err := exec.CommandContext(ctx, "netstat", "-ano", "-p", "TCP").Output()
		if err != nil {
			return nil, err
		}
		return ParseNetstatOutput(string(out)), nil
	}
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN").Output()
	if err != nil {
		// lsof exits 1 when no sockets match; treat empty output as empty list.
		if len(out) == 0 {
			return nil, nil
		}
	}
	return ParseLsofOutput(string(out)), nil
}

// ParseLsofOutput parses `lsof -nP -iTCP -sTCP:LISTEN` stdout lines.
func ParseLsofOutput(raw string) []Entry {
	seen := map[string]bool{}
	var out []Entry
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 9 || fields[0] == "COMMAND" {
			continue
		}
		cmd := fields[0]
		pid, err := strconv.Atoi(fields[1])
		if err != nil || pid <= 0 {
			continue
		}
		// Name column is usually fields[8] (e.g. "*:3000" or "127.0.0.1:5173") followed by "(LISTEN)".
		name := fields[8]
		if name == "(LISTEN)" && len(fields) >= 9 {
			name = fields[7]
		}
		port, addr, ok := splitHostPort(name)
		if !ok || port <= 0 {
			continue
		}
		key := strconv.Itoa(port) + ":" + strconv.Itoa(pid)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Entry{Port: port, PID: pid, Command: cmd, Address: addr})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return a.PID - b.PID
	})
	return out
}

// ParseNetstatOutput parses Windows `netstat -ano -p TCP` stdout lines.
func ParseNetstatOutput(raw string) []Entry {
	seen := map[string]bool{}
	var out []Entry
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.EqualFold(fields[0], "TCP") || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		port, addr, ok := splitHostPort(fields[1])
		if !ok || port <= 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[4])
		if err != nil || pid <= 0 {
			continue
		}
		key := strconv.Itoa(port) + ":" + strconv.Itoa(pid)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Entry{Port: port, PID: pid, Command: "pid:" + strconv.Itoa(pid), Address: addr})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return a.PID - b.PID
	})
	return out
}

func splitHostPort(s string) (port int, addr string, ok bool) {
	idx := strings.LastIndexByte(s, ':')
	if idx < 0 || idx == len(s)-1 {
		return 0, "", false
	}
	p, err := strconv.Atoi(s[idx+1:])
	if err != nil {
		return 0, "", false
	}
	return p, s[:idx], true
}

// Kill terminates process pid.
func Kill(pid int) error {
	if pid <= 0 || pid == os.Getpid() {
		return fmt.Errorf("refusing to terminate invalid pid %d", pid)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Kill()
}
