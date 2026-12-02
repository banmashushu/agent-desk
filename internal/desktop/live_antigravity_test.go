package desktop

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/antigravity"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

func TestLiveAntigravityACP(t *testing.T) {
	if os.Getenv("AGENT_DESK_LIVE") != "1" {
		t.Skip("set AGENT_DESK_LIVE=1 to run live agy ACP test")
	}
	agyPath, err := exec.LookPath("agy")
	if err != nil {
		t.Skipf("agy not on PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := antigravity.StartServer(ctx, antigravity.ServerOptions{
		Path:    agyPath,
		Env:     os.Environ(),
		Dir:     cwd,
		Version: appVersion,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Stop()

	drv := antigravity.NewDriver(func(context.Context) (*antigravity.Client, error) {
		return srv.Client(), nil
	})

	models, err := drv.Models(ctx)
	if err != nil || len(models) == 0 {
		t.Fatalf("Models = %+v, err=%v", models, err)
	}
	t.Logf("Antigravity models discovered: %d (first=%s efforts=%v)", len(models), models[0].Name, models[0].Efforts)

	ext, err := drv.ListExternal(ctx)
	if err != nil {
		t.Fatalf("ListExternal: %v", err)
	}
	t.Logf("Antigravity external sessions discovered: %d", len(ext))

	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{
		Store:   st,
		Drivers: map[agent.Provider]agent.Driver{agent.Antigravity: drv},
	})
	defer m.Close()

	id, err := m.Create(session.Spec{
		Provider:   agent.Antigravity,
		Cwd:        cwd,
		Permission: agent.PermissionPlan,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "Reply with just: ok"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(45 * time.Second)
	var final agent.Snapshot
	for time.Now().Before(deadline) {
		for _, s := range m.Sessions() {
			if s.ID == id {
				final = s
				break
			}
		}
		if final.Status == agent.StatusDone || final.Status == agent.StatusFailed {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if final.Status != agent.StatusDone {
		t.Fatalf("status = %v, items = %+v", final.Status, final.Items)
	}
	var reply string
	for _, it := range final.Items {
		if it.Kind == agent.ItemAgent {
			reply += it.Text
		}
	}
	if !strings.Contains(strings.ToLower(reply), "ok") {
		t.Fatalf("unexpected reply = %q", reply)
	}
	t.Logf("Antigravity live reply = %q, contextWindow = %d, contextUsed = %d", strings.TrimSpace(reply), final.Usage.ContextWindow, final.Usage.ContextUsed)
}
