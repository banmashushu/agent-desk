package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

type listingDriver struct {
	*fakeDriver
	external []agent.ExternalSession
}

func (l *listingDriver) ListExternal(context.Context) ([]agent.ExternalSession, error) {
	return l.external, nil
}

func TestIdleClaudeProcessEvictsAndResumesOnNextMessage(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newFakeDriver()
	m := NewManager(Options{
		Store:       st,
		Drivers:     map[agent.Provider]agent.Driver{agent.Claude: drv},
		IdleTimeout: 30 * time.Millisecond,
	})
	defer m.Close()

	id, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	s1.emit(
		agent.SessionStarted{ProviderID: "claude-uuid-1", Model: "sonnet"},
		agent.TurnStarted{TurnID: "t1"},
		agent.TurnEnded{Status: agent.StatusDone},
	)

	// Idle timer should close s1 automatically after 30ms.
	waitFor(t, func() bool {
		_, _, closed := s1.state()
		return closed
	})

	// Sending another message resumes using claude-uuid-1.
	if err := m.Send(id, "second"); err != nil {
		t.Fatal(err)
	}
	s2 := <-drv.started
	if got := <-s2.sent; got != "second" {
		t.Fatalf("resumed sent = %q", got)
	}
	drv.mu.Lock()
	resumes := append([]string(nil), drv.resumes...)
	drv.mu.Unlock()
	if len(resumes) != 1 || resumes[0] != "claude-uuid-1" {
		t.Fatalf("resumes = %v, want [claude-uuid-1]", resumes)
	}
}

func TestExternalImportMCPStatusAndDeleteArchived(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	ext := agent.ExternalSession{
		Provider:   agent.Codex,
		ProviderID: "ext-thread-1",
		Title:      "CLI chat",
		Cwd:        "/repo/app",
		UpdatedAt:  time.Now(),
	}
	drv := &listingDriver{fakeDriver: newFakeDriver(), external: []agent.ExternalSession{ext}}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	defer m.Close()

	listed, err := m.ListExternal(context.Background())
	if err != nil || len(listed) != 1 || listed[0].ProviderID != "ext-thread-1" {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	id, err := m.Import(ext)
	if err != nil {
		t.Fatal(err)
	}
	// Importing the same external session again returns the existing ID.
	if again, err := m.Import(ext); err != nil || again != id {
		t.Fatalf("duplicate import = %q, %v (want %q)", again, err, id)
	}
	// Once imported, it no longer appears in unimported external sessions.
	listed, err = m.ListExternal(context.Background())
	if err != nil || len(listed) != 0 {
		t.Fatalf("after import listed = %+v, %v", listed, err)
	}

	// Sending to the imported session resumes ext-thread-1 and records MCP status.
	if err := m.Send(id, "continue"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	drv.mu.Lock()
	resumes := append([]string(nil), drv.resumes...)
	drv.mu.Unlock()
	if len(resumes) != 1 || resumes[0] != "ext-thread-1" {
		t.Fatalf("resumes = %v, want [ext-thread-1]", resumes)
	}
	s1.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.MCPStatusUpdated{Servers: []agent.MCPStatus{{Name: "github", Status: "failed", Error: "no token"}, {Name: "idea", Status: "connected"}}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == id && len(s.MCPServers) == 2 && s.Status == agent.StatusDone {
				return true
			}
		}
		return false
	})

	// Archive then permanently delete the session and its transcript log.
	if err := m.Archive(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(m.Archived()) == 1 })
	if err := m.DeleteArchived(id); err != nil {
		t.Fatal(err)
	}
	if len(m.Archived()) != 0 {
		t.Fatalf("archived after delete = %+v", m.Archived())
	}
	if _, err := os.Stat(filepath.Join(dir, "sessions", id+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("transcript log still exists after permanent delete: %v", err)
	}
}

func TestAntigravityQueuesFollowUpMessagesWhileBusy(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newFakeDriver()
	m := NewManager(Options{
		Store:   st,
		Drivers: map[agent.Provider]agent.Driver{agent.Antigravity: drv},
	})
	defer m.Close()

	id, err := m.NewSession(agent.Antigravity, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	if got := <-s1.sent; got != "first" {
		t.Fatalf("first sent = %q", got)
	}
	s1.emit(agent.TurnStarted{TurnID: "t1"})

	// Sending while Antigravity is busy queues visibly instead of failing mid-turn.
	if err := m.Send(id, "second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == id && len(s.Queued) == 1 && s.Queued[0].Text == "second" {
				return true
			}
		}
		return false
	})

	// Finishing turn 1 automatically drains the queued message.
	s1.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := <-s1.sent; got != "second" {
		t.Fatalf("drained queued sent = %q", got)
	}
}
