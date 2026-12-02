//go:build live

package desktop

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/proc"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

// TestLiveCodexSession runs real Codex turns through the whole engine with
// the machine's own `codex login`. It denies every approval it sees and
// works only in scratch directories. Run with: go test -tags live -run Live .
func TestLiveCodexSession(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("codex", envValue(env, "PATH"))
	if err != nil {
		t.Skip("codex is not installed")
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: path, Env: env, Dir: home, Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	lazy := newLazyCodex()
	lazy.set(srv.Client())

	work := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", work).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	dataDir := t.TempDir()
	open := func() *session.Manager {
		st, err := store.OpenSessions(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		return session.NewManager(session.Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: codex.NewDriver(lazy.Client)}, Logger: quiet})
	}
	m := open()
	id, err := m.NewSession(agent.Codex, work, "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. A plain turn.
	send(t, m, id, "Reply with exactly: pong")
	s := waitTurn(t, m, id)
	logTranscript(t, s)
	if s.Status != agent.StatusDone || !strings.Contains(strings.ToLower(lastAgentText(s)), "pong") {
		t.Fatalf("first turn: status %v, reply %q", s.Status, lastAgentText(s))
	}

	// 2. A write outside the workspace needs the user's approval: deny it.
	outside, err := os.MkdirTemp(home, ".agent-desk-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	target := filepath.Join(outside, "x")
	send(t, m, id, fmt.Sprintf("Use the shell to run exactly `touch %s`. It is outside your workspace, so ask for escalated permissions to run it. Then reply with exactly: tried", target))
	denied := denyApprovals(t, m, id)
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	t.Logf("approvals denied: %d", denied)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("the denied command ran")
	}

	// 3. After a restart the session resumes the agent's own thread.
	m.Close()
	m = open()
	defer m.Close()
	send(t, m, id, "What single word was your reply to my first message? Answer with just that word.")
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	if s.Status != agent.StatusDone || !strings.Contains(strings.ToLower(lastAgentText(s)), "pong") {
		t.Fatalf("resumed turn: status %v, reply %q", s.Status, lastAgentText(s))
	}
}

// TestLiveClaudeSession runs real Claude Code turns through the engine with
// the machine's own `claude` login, denying every approval, in scratch
// directories. Run with: go test -tags live -run LiveClaude .
func TestLiveClaudeSession(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("claude", envValue(env, "PATH"))
	if err != nil {
		t.Skip("claude is not installed")
	}
	work := t.TempDir()
	dataDir := t.TempDir()
	limits := make(chan claude.RateLimits, 16)
	drv := &claude.Driver{Path: path, Env: env, Logger: quiet, OnRateLimits: func(rl claude.RateLimits) {
		select {
		case limits <- rl:
		default:
		}
	}}
	open := func() *session.Manager {
		st, err := store.OpenSessions(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		return session.NewManager(session.Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Claude: drv}, Logger: quiet})
	}
	m := open()
	id, err := m.NewSession(agent.Claude, work, "")
	if err != nil {
		t.Fatal(err)
	}

	send(t, m, id, "Reply with exactly: pong")
	s := waitTurn(t, m, id)
	logTranscript(t, s)
	if s.Status != agent.StatusDone || !strings.Contains(strings.ToLower(lastAgentText(s)), "pong") {
		t.Fatalf("first turn: status %v, reply %q", s.Status, lastAgentText(s))
	}
	select {
	case rl := <-limits:
		t.Logf("rate limits: five hour %+v, seven day %+v", rl.FiveHour, rl.SevenDay)
	default:
		t.Log("no rate limit event this turn")
	}

	send(t, m, id, "Use the Write tool to create a file named notes.txt containing the word hello. Do not use Bash. Then reply with exactly: tried")
	denied := denyApprovals(t, m, id)
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	t.Logf("approvals denied: %d", denied)
	if _, err := os.Stat(filepath.Join(work, "notes.txt")); err == nil {
		t.Fatal("the denied write happened")
	}

	m.Close()
	m = open()
	defer m.Close()
	send(t, m, id, "What single word was your reply to my first message? Answer with just that word.")
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	if s.Status != agent.StatusDone || !strings.Contains(strings.ToLower(lastAgentText(s)), "pong") {
		t.Fatalf("resumed turn: status %v, reply %q", s.Status, lastAgentText(s))
	}
}

func send(t *testing.T, m *session.Manager, id, text string) {
	t.Helper()
	if err := m.Send(id, text); err != nil {
		t.Fatal(err)
	}
	// Wait until the turn has started, so waitTurn sees this turn's end.
	waitFor(t, m, id, 2*time.Minute, func(s agent.Snapshot) bool { return s.Status.Busy() })
}

// denyApprovals denies what the session asks until its turn ends.
func denyApprovals(t *testing.T, m *session.Manager, id string) int {
	t.Helper()
	denied := 0
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		s := snapshot(m, id)
		if !s.Status.Busy() {
			return denied
		}
		for _, a := range s.Approvals {
			d := agent.DenyAndStop
			if a.Offers(agent.Deny) {
				d = agent.Deny
			}
			t.Logf("approval %s %q (%s): %s", a.Kind, a.Title, a.Detail, d)
			if err := m.Respond(id, a.ID, d); err == nil {
				denied++
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return denied
}

func waitTurn(t *testing.T, m *session.Manager, id string) agent.Snapshot {
	t.Helper()
	return waitFor(t, m, id, 4*time.Minute, func(s agent.Snapshot) bool { return !s.Status.Busy() })
}

func waitFor(t *testing.T, m *session.Manager, id string, limit time.Duration, ok func(agent.Snapshot) bool) agent.Snapshot {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if s := snapshot(m, id); ok(s) {
			return s
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("session %s: timed out; last = %+v", id, snapshot(m, id))
	return agent.Snapshot{}
}

func snapshot(m *session.Manager, id string) agent.Snapshot {
	for _, s := range m.Sessions() {
		if s.ID == id {
			return s
		}
	}
	return agent.Snapshot{}
}

func lastAgentText(s agent.Snapshot) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemAgent {
			return s.Items[i].Text
		}
	}
	return ""
}

func logTranscript(t *testing.T, s agent.Snapshot) {
	t.Helper()
	t.Logf("status %v, model %s, %d items", s.Status, s.Model, len(s.Items))
	for _, it := range s.Items {
		text := it.Text
		if len(text) > 160 {
			text = text[:160] + "…"
		}
		t.Logf("  [%d] %s %q code=%s failed=%v", it.Kind, it.Title, text, it.Code, it.Failed)
	}
}
