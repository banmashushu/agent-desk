//go:build unix

package codex

import (
	"context"
	"log/slog"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func listAllUnixProcs() []helperProc {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,pgid=,args=").Output()
	if err != nil {
		return nil
	}
	return parseUnixPSOutput(string(out))
}

func parseUnixPSOutput(raw string) []helperProc {
	var procs []helperProc
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		// Reconstruct command portion starting after the 3 numeric columns.
		cmd := strings.Join(fields[3:], " ")
		procs = append(procs, helperProc{pid: pid, ppid: ppid, pgid: pgid, cmd: cmd})
	}
	return procs
}

func findCodexHelperChildren(serverPID int) []helperProc {
	if serverPID <= 0 {
		return nil
	}
	return selectHelperDescendants(listAllUnixProcs(), serverPID)
}

func isCodexComputerUseRunning() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	for _, p := range listAllUnixProcs() {
		if strings.Contains(p.cmd, "Codex Computer Use.app/Contents/MacOS/") ||
			strings.Contains(p.cmd, "CUALockScreenGuardian.app/Contents/MacOS/") {
			return true
		}
	}
	return false
}

// terminateCodexHelpers stops surviving detached helper processes that were
// spawned by serverPID. Before signalling any PID, it re-checks the current
// process table so reused PIDs or helpers owned by another Codex server (such
// as ChatGPT.app) are never touched.
func terminateCodexHelpers(serverPID int, candidates []helperProc, grace time.Duration, log *slog.Logger) {
	if len(candidates) == 0 {
		return
	}
	liveByPID := map[int]helperProc{}
	for _, p := range listAllUnixProcs() {
		liveByPID[p.pid] = p
	}
	var targets []helperProc
	seen := map[int]bool{}
	for _, c := range candidates {
		if c.pid <= 0 || seen[c.pid] {
			continue
		}
		cur, alive := liveByPID[c.pid]
		if !alive || !isCodexHelperCommand(cur.cmd) {
			continue
		}
		// Only touch processes still parented to our serverPID, or orphaned to
		// PID 1 (init/launchd) after serverPID exited.
		if cur.ppid != serverPID && cur.ppid != 1 {
			continue
		}
		seen[c.pid] = true
		targets = append(targets, cur)
	}
	if len(targets) == 0 {
		return
	}

	signalOne := func(p helperProc, sig syscall.Signal) {
		if p.pgid > 0 && p.pgid == p.pid {
			if err := syscall.Kill(-p.pgid, sig); err == nil {
				return
			}
		}
		_ = syscall.Kill(p.pid, sig)
	}

	for _, p := range targets {
		signalOne(p, syscall.SIGTERM)
	}
	if grace <= 0 {
		grace = helperStopGrace
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		anyAlive := false
		for _, p := range targets {
			if syscall.Kill(p.pid, 0) == nil {
				anyAlive = true
				break
			}
		}
		if !anyAlive {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	// Escalate any straggler to SIGKILL after re-verifying its command.
	liveByPID = map[int]helperProc{}
	for _, p := range listAllUnixProcs() {
		liveByPID[p.pid] = p
	}
	for _, p := range targets {
		cur, alive := liveByPID[p.pid]
		if !alive || !isCodexHelperCommand(cur.cmd) || (cur.ppid != serverPID && cur.ppid != 1) {
			continue
		}
		signalOne(cur, syscall.SIGKILL)
		if log != nil {
			log.Debug("codex: force-killed lingering helper process", "pid", cur.pid, "cmd", cur.cmd)
		}
	}
}
