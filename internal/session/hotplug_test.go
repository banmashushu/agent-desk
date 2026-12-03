package session

import (
	"context"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

type stubDriver struct{}

func (stubDriver) Start(_ context.Context, opts agent.StartOptions) (agent.Session, error) {
	if opts.OnEvent != nil {
		opts.OnEvent(agent.SessionStarted{ProviderID: "stub-1"})
	}
	return stubSession{}, nil
}

func (stubDriver) Resume(_ context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	if opts.OnEvent != nil {
		opts.OnEvent(agent.SessionStarted{ProviderID: id})
	}
	return stubSession{}, nil
}

type stubSession struct{}

func (stubSession) Send(context.Context, string) error              { return nil }
func (stubSession) Respond(string, agent.Decision) error            { return agent.ErrNoApproval }
func (stubSession) Interrupt(context.Context) error                 { return nil }
func (stubSession) Close() error                                    { return nil }

func TestRegisterAndUnregisterDriverHotPlug(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{
		Store:   st,
		Drivers: map[agent.Provider]agent.Driver{agent.Claude: stubDriver{}},
	})
	defer m.Close()

	notified := make(chan struct{}, 4)
	cancel := m.Subscribe(func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	})
	defer cancel()

	// Hot-register two discovered providers; Providers() must keep built-ins first
	// and discovered providers sorted alphabetically.
	m.RegisterDriver("zcode", stubDriver{})
	m.RegisterDriver("opencode", stubDriver{})

	got := m.Providers()
	want := []agent.Provider{agent.Claude, "opencode", "zcode"}
	if !slices.Equal(got, want) {
		t.Fatalf("Providers() = %v, want %v", got, want)
	}

	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("expected subscriber notification on RegisterDriver")
	}

	// Can create a session immediately using the newly hot-plugged provider.
	id, err := m.Create(Spec{Provider: "zcode", Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Create(zcode) failed: %v", err)
	}
	if id == "" {
		t.Fatal("expected non-empty session ID")
	}

	// Unregistering removes it cleanly from Providers().
	m.UnregisterDriver("zcode")
	got = m.Providers()
	want = []agent.Provider{agent.Claude, "opencode"}
	if !slices.Equal(got, want) {
		t.Fatalf("Providers() after unregister = %v, want %v", got, want)
	}
}
