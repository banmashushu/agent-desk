//go:build live

package desktop

import (
	"context"
	"slices"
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

// TestLiveClaudeHandsWorkToCodex runs the orchestration slice end to end on
// the machine's own logins: a Claude session calls create_agent, a Codex
// session does the task, and its result comes back to the Claude session.
// The test answers approvals as the user would, allowing only the
// create_agent call. Run with: go test -tags live -run LiveClaudeHands .
func TestLiveClaudeHandsWorkToCodex(t *testing.T) {
	env := agentEnv(quiet)
	claudePath, err1 := proc.LookPath("claude", envValue(env, "PATH"))
	codexPath, err2 := proc.LookPath("codex", envValue(env, "PATH"))
	if err1 != nil || err2 != nil {
		t.Skip("claude and codex are both needed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: codexPath, Env: env, Dir: t.TempDir(), Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	lazy := newLazyCodex()
	lazy.set(srv.Client())

	agents := startOrchestration(quiet)
	defer agents.close(quiet)
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{
		Store: st, Logger: quiet, MCP: agents.issue, OnTurnEnded: agents.turnEnded,
		OnSend: agents.userSent, OnInterrupt: agents.interrupted,
		Drivers: map[agent.Provider]agent.Driver{
			agent.Claude: &claude.Driver{Path: claudePath, Env: env, Logger: quiet},
			agent.Codex:  codex.NewDriver(lazy.Client),
		},
	})
	defer m.Close()
	agents.attach(m, quiet, nil, nil)

	work := t.TempDir()
	parent, err := m.NewSession(agent.Claude, work, "")
	if err != nil {
		t.Fatal(err)
	}
	send(t, m, parent, "Call the create_agent tool of the agent_desk MCP server with agent \"codex\" and the prompt "+
		"\"Reply with exactly the word: banana\". Do nothing else. After the call, reply with exactly: delegated")
	allowOnly(t, m, parent, "mcp__agent_desk__create_agent")

	child := waitChild(t, m, parent)
	t.Logf("child %s (%s) titled %q", child.ID, child.Provider, child.Title)
	done := waitFor(t, m, child.ID, 5*time.Minute, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	logTranscript(t, done)
	if !strings.Contains(strings.ToLower(lastAgentText(done)), "banana") {
		t.Fatalf("child reply = %q", lastAgentText(done))
	}
	got := waitFor(t, m, parent, 5*time.Minute, func(s agent.Snapshot) bool {
		return hasResult(s, "banana") && !s.Status.Busy()
	})
	logTranscript(t, got)
}

// TestLiveCodexHandsWorkToClaude is the other direction: a Codex session
// calls create_agent, a Claude session does the task, and its result comes
// back to the Codex session. Run with: go test -tags live -run LiveCodexHands .
func TestLiveCodexHandsWorkToClaude(t *testing.T) {
	env := agentEnv(quiet)
	claudePath, err1 := proc.LookPath("claude", envValue(env, "PATH"))
	codexPath, err2 := proc.LookPath("codex", envValue(env, "PATH"))
	if err1 != nil || err2 != nil {
		t.Skip("claude and codex are both needed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: codexPath, Env: env, Dir: t.TempDir(), Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	lazy := newLazyCodex()
	lazy.set(srv.Client())
	agents := startOrchestration(quiet)
	defer agents.close(quiet)
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{
		Store: st, Logger: quiet, MCP: agents.issue, OnTurnEnded: agents.turnEnded,
		OnSend: agents.userSent, OnInterrupt: agents.interrupted,
		Drivers: map[agent.Provider]agent.Driver{
			agent.Claude: &claude.Driver{Path: claudePath, Env: env, Logger: quiet},
			agent.Codex:  codex.NewDriver(lazy.Client),
		},
	})
	defer m.Close()
	agents.attach(m, quiet, nil, nil)

	parent, _ := m.NewSession(agent.Codex, t.TempDir(), "")
	send(t, m, parent, "Call the create_agent tool of the agent_desk MCP server with agent \"claude\" and the prompt "+
		"\"Reply with exactly the word: mango\". Do nothing else. After the call, reply with exactly: delegated")
	allowOnly(t, m, parent, "agent_desk.create_agent")
	logTranscript(t, snapshot(m, parent))

	child := waitChild(t, m, parent)
	t.Logf("child %s (%s), permission %s", child.ID, child.Provider, child.Permission)
	done := waitFor(t, m, child.ID, 5*time.Minute, func(s agent.Snapshot) bool { return !s.Status.Busy() && len(s.Items) > 1 })
	logTranscript(t, done)
	got := waitFor(t, m, parent, 5*time.Minute, func(s agent.Snapshot) bool { return hasResult(s, "mango") && !s.Status.Busy() })
	logTranscript(t, got)
}

// allowOnly answers the session's approvals until its turn ends: the named
// tools are allowed, anything else denied.
func allowOnly(t *testing.T, m *session.Manager, id string, tools ...string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		s := snapshot(m, id)
		if !s.Status.Busy() {
			return
		}
		for _, a := range s.Approvals {
			d := agent.Deny
			if slices.Contains(tools, a.Title) && a.Offers(agent.Allow) {
				d = agent.Allow
			}
			t.Logf("approval %s %q: %s", a.Kind, a.Title, d)
			_ = m.Respond(id, a.ID, d)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func waitChild(t *testing.T, m *session.Manager, parent string) agent.Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		for _, s := range m.Sessions() {
			if s.ParentID == parent {
				return s
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no child session; parent = %+v", snapshot(m, parent))
	return agent.Snapshot{}
}

func hasResult(s agent.Snapshot, word string) bool {
	for _, it := range s.Items {
		if it.Code == agent.NoteChildResult && strings.Contains(strings.ToLower(it.Text), word) {
			return true
		}
	}
	return false
}
