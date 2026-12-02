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

// TestLiveModelChoice picks models on the real CLIs: Claude starts on one
// model and switches to another mid-session; Codex starts on a model from
// its own list. Run with: go test -tags live -run LiveModelChoice .
func TestLiveModelChoice(t *testing.T) {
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
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Logger: quiet, Drivers: map[agent.Provider]agent.Driver{
		agent.Claude: &claude.Driver{Path: claudePath, Env: env, Logger: quiet},
		agent.Codex:  codex.NewDriver(lazy.Client),
	}})
	defer m.Close()
	work := t.TempDir()

	// Claude: start on Sonnet, then switch to Haiku.
	id, _ := m.NewSession(agent.Claude, work, "sonnet")
	send(t, m, id, "Reply with exactly: one")
	s := waitTurn(t, m, id)
	t.Logf("claude started on %q", s.Model)
	if !strings.Contains(s.Model, "sonnet") {
		t.Fatalf("model = %q", s.Model)
	}
	if err := m.SetModel(id, "haiku", ""); err != nil {
		t.Fatal(err)
	}
	send(t, m, id, "Reply with exactly: two")
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	if !strings.Contains(s.Model, "haiku") || s.ModelChoice != "haiku" {
		t.Fatalf("after the switch: model %q, choice %q", s.Model, s.ModelChoice)
	}

	// Codex: start on a model from its own list, with low effort.
	var models []agent.Model
	deadline := time.Now().Add(time.Minute)
	for len(models) == 0 && time.Now().Before(deadline) {
		models = m.Models(agent.Codex)
		time.Sleep(200 * time.Millisecond)
	}
	if len(models) < 2 {
		t.Fatalf("codex models = %+v", models)
	}
	// Not the model the user's own Codex config runs by default, so the
	// turn shows the choice took effect.
	pick := models[0]
	for _, md := range models {
		if md.ID != "gpt-6.2-astra" {
			pick = md
			break
		}
	}
	t.Logf("codex models: %d; picking %s (%v)", len(models), pick.ID, pick.Efforts)
	cid, _ := m.NewSession(agent.Codex, work, pick.ID)
	if err := m.SetModel(cid, pick.ID, "low"); err != nil {
		t.Fatal(err)
	}
	send(t, m, cid, "Reply with exactly: three")
	cs := waitTurn(t, m, cid)
	logTranscript(t, cs)
	if cs.Status != agent.StatusDone || cs.Model != pick.ID {
		t.Fatalf("codex: status %v, model %q, want %q", cs.Status, cs.Model, pick.ID)
	}

	// Back to the default: the user's own configured model again.
	if err := m.SetModel(cid, "", ""); err != nil {
		t.Fatal(err)
	}
	send(t, m, cid, "Reply with exactly: four")
	cs = waitTurn(t, m, cid)
	t.Logf("codex back on the default runs %q", cs.Model)
	if cs.Status != agent.StatusDone || cs.Model == pick.ID || cs.Model == "" || cs.ModelChoice != "" {
		t.Fatalf("codex default: status %v, model %q, choice %q", cs.Status, cs.Model, cs.ModelChoice)
	}
}
