//go:build live

package desktop

import (
	"context"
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

// liveRig is a session engine with orchestration on the machine's own
// logins.
func liveRig(t *testing.T) *session.Manager {
	t.Helper()
	env := agentEnv(quiet)
	claudePath, err1 := proc.LookPath("claude", envValue(env, "PATH"))
	codexPath, err2 := proc.LookPath("codex", envValue(env, "PATH"))
	if err1 != nil || err2 != nil {
		t.Skip("claude and codex are both needed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: codexPath, Env: env, Dir: t.TempDir(), Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	lazy := newLazyCodex()
	lazy.set(srv.Client())
	agents := startOrchestration(quiet)
	t.Cleanup(func() { agents.close(quiet) })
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
	t.Cleanup(m.Close)
	agents.attach(m, quiet, nil, nil)
	return m
}

// TestLiveBothAgentsListTheirAgents checks that both CLIs take the tools'
// schemas and can call one with no arguments. Run with:
// go test -tags live -run LiveBothAgentsList .
func TestLiveBothAgentsListTheirAgents(t *testing.T) {
	m := liveRig(t)
	for p, tool := range map[agent.Provider]string{agent.Claude: "mcp__agent_desk__list_agents", agent.Codex: "agent_desk.list_agents"} {
		id, err := m.NewSession(p, t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		send(t, m, id, "Call the list_agents tool of the agent_desk MCP server. Do nothing else. "+
			"Then reply with exactly the text the tool returned.")
		allowOnly(t, m, id, tool)
		s := waitFor(t, m, id, 4*time.Minute, func(s agent.Snapshot) bool { return !s.Status.Busy() })
		logTranscript(t, s)
		// An agent may pass on the tool's text or its structured output.
		reply := strings.ToLower(strings.ReplaceAll(lastAgentText(s), " ", ""))
		if !strings.Contains(reply, "noagentsessions") && !strings.Contains(reply, `"agents":[]`) {
			t.Errorf("%s reply = %q", p, lastAgentText(s))
		}
	}
}

// TestLiveClaudeGivesItsChildAFollowUp runs send_agent_prompt end to end:
// the Claude session's child answers its first task, then a follow-up, and
// both results come back. Run with: go test -tags live -run LiveClaudeGives .
func TestLiveClaudeGivesItsChildAFollowUp(t *testing.T) {
	m := liveRig(t)
	parent, err := m.NewSession(agent.Claude, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	send(t, m, parent, "Call the create_agent tool of the agent_desk MCP server with agent \"codex\" and the prompt "+
		"\"Reply with exactly the word: banana\". Do nothing else. After the call, reply with exactly: delegated")
	allowOnly(t, m, parent, "mcp__agent_desk__create_agent")
	child := waitChild(t, m, parent)
	waitFor(t, m, parent, 5*time.Minute, func(s agent.Snapshot) bool { return hasResult(s, "banana") && !s.Status.Busy() })

	send(t, m, parent, "Call the send_agent_prompt tool of the agent_desk MCP server with agent_id \""+child.ID+
		"\" and the prompt \"Reply with exactly the word: cherry\". Do nothing else. After the call, reply with exactly: sent")
	allowOnly(t, m, parent, "mcp__agent_desk__send_agent_prompt")
	got := waitFor(t, m, parent, 5*time.Minute, func(s agent.Snapshot) bool { return hasResult(s, "cherry") && !s.Status.Busy() })
	logTranscript(t, got)
	if s := snapshot(m, child.ID); s.Reporting {
		t.Fatalf("the child still owes a result: %+v", s)
	}
}
