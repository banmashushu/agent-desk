// Package ports discovers local TCP listening ports across macOS, Linux, and
// Windows so developers can jump straight into Web Preview or terminate stale
// dev servers from the right inspector panel.
package ports

import (
	"context"
	"errors"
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
		cmd := exec.CommandContext(ctx, "netstat", "-ano", "-p", "TCP")
		hideWindow(cmd)
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		return ParseNetstatOutput(string(out)), nil
	}
	cmd := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		// lsof exits 1 with empty stdout/stderr when no listening sockets match.
		// Surface missing binary (exec.ErrNotFound) or real command errors.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 && len(out) == 0 && len(ee.Stderr) == 0 {
			return nil, nil
		}
		if len(out) == 0 {
			return nil, err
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

// ParseNetstatOutput parses Windows `netstat -ano -p TCP` stdout lines,
// including non-English localized Windows states.
func ParseNetstatOutput(raw string) []Entry {
	seen := map[string]bool{}
	var out []Entry
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.EqualFold(fields[0], "TCP") {
			continue
		}
		if !isNetstatListening(fields[2], fields[3]) {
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

func isNetstatListening(foreign, state string) bool {
	up := strings.ToUpper(strings.TrimSpace(state))
	switch up {
	case "LISTENING", "LISTEN", "侦听", "監聽", "リッスン", "ABHÖREN", "ECOUTE", "ÉCOUTE", "ESCUCHANDO", "OUVINDO", "ПРОСЛУШИВАНИЕ":
		return true
	case "ESTABLISHED", "TIME_WAIT", "CLOSE_WAIT", "FIN_WAIT_1", "FIN_WAIT_2", "SYN_SENT", "SYN_RECV", "LAST_ACK", "CLOSING", "CLOSED", "BOUND":
		return false
	}
	// Fallback for other localized Windows builds: listening TCP sockets have a
	// wildcard zero foreign address (0.0.0.0:0 or [::]:0) and a non-English state.
	return (foreign == "0.0.0.0:0" || foreign == "[::]:0") && !isASCIIUpperState(up)
}

func isASCIIUpperState(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || c == '_' || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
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

// Kill gracefully terminates process pid (SIGTERM on Unix), refusing to stop
// invalid, self, or parent processes.
func Kill(pid int) error {
	return KillProtected(pid)
}

// KillProtected gracefully terminates process pid while refusing any PID in
// protectedPIDs as well as invalid, self, or parent PIDs.
func KillProtected(pid int, protectedPIDs ...int) error {
	if pid <= 1 || pid == os.Getpid() || pid == os.Getppid() || slices.Contains(protectedPIDs, pid) {
		return fmt.Errorf("refusing to terminate protected pid %d", pid)
	}
	return terminateProcess(pid)
}
