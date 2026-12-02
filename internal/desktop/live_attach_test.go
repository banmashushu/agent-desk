//go:build live

package desktop

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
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

// redPNG writes a small image filled with red, for an agent to look at.
func redPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.Set(x, y, color.RGBA{R: 220, A: 255})
		}
	}
	path := filepath.Join(t.TempDir(), "swatch.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

// seesTheImage sends an image to a new session of the agent, and checks
// the agent saw it: it names its color.
func seesTheImage(t *testing.T, p agent.Provider, drv agent.Driver) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Drivers: map[agent.Provider]agent.Driver{p: drv}, Logger: quiet})
	defer m.Close()
	id, err := m.NewSession(p, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	img := redPNG(t)
	if err := m.SendFiles(id, "What single color fills the attached image? Answer with one word.", []string{img}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, id, 2*time.Minute, func(s agent.Snapshot) bool { return s.Status.Busy() })
	s := waitTurn(t, m, id)
	logTranscript(t, s)
	if len(s.Items) == 0 || len(s.Items[0].Files) != 1 || s.Items[0].Files[0] != img {
		t.Fatalf("the message lost its file: %+v", s.Items)
	}
	// The agent may answer in the user's language.
	reply := strings.ToLower(lastAgentText(s))
	if s.Status != agent.StatusDone || !(strings.Contains(reply, "red") || strings.Contains(reply, "红")) {
		t.Fatalf("status %v, reply %q", s.Status, lastAgentText(s))
	}
}

func TestLiveClaudeSeesAnImage(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("claude", envValue(env, "PATH"))
	if err != nil {
		t.Skip("claude is not installed")
	}
	seesTheImage(t, agent.Claude, &claude.Driver{Path: path, Env: env, Logger: quiet})
}

func TestLiveCodexSeesAnImage(t *testing.T) {
	env := agentEnv(quiet)
	path, err := proc.LookPath("codex", envValue(env, "PATH"))
	if err != nil {
		t.Skip("codex is not installed")
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: path, Env: env, Dir: home, Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	seesTheImage(t, agent.Codex, codex.NewDriver(func(context.Context) (*codex.Client, error) { return srv.Client(), nil }))
}
