package view

import (
	"context"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/ports"
	"agent-desk/locales"
)

func TestWave2HelperSideChatAndQuoteToMain(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	if err := tt.Click(locales.PanelTabMore()); err != nil {
		t.Fatalf("click More tools menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.PanelTabHelper()); err != nil {
		t.Fatalf("click Helper tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.HelperTitle()) {
		t.Fatalf("Helper tab missing title")
	}

	m.helper.draft = "Why is this test flaky?"
	tt.Frame()
	if err := tt.Click(locales.HelperTitle() + " " + locales.DiscussionSend()); err != nil {
		t.Fatalf("send helper prompt: %v", err)
	}
	tt.Frame()

	// Find created helper session and populate an assistant reply.
	if len(m.helper.sessions) == 0 {
		t.Fatal("expected helper session to be created")
	}
	var helperID string
	for _, id := range m.helper.sessions {
		helperID = id
	}
	sessions := core.Sessions()
	for i := range sessions {
		if sessions[i].ID == helperID {
			sessions[i].Status = agent.StatusDone
			sessions[i].Items = append(sessions[i].Items, agent.Item{
				ID:   "h-a1",
				Kind: agent.ItemAgent,
				Text: "It races on an unlocked map read.",
			})
		}
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()

	if !tt.HasText("It races on an unlocked map read.") {
		t.Fatalf("helper reply missing: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.HelperQuoteToMain()); err != nil {
		t.Fatalf("click Quote to main: %v", err)
	}
	tt.Frame()
	if got := *m.draft("s-claude"); !strings.Contains(got, "It races on an unlocked map read.") {
		t.Fatalf("main composer draft = %q, want quoted helper reply", got)
	}
}

func TestWave2PortsTabListsAndStopsProcess(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	killed := 0
	m.listPorts = func(context.Context) ([]ports.Entry, error) {
		return []ports.Entry{
			{Port: 5173, PID: 8888, Command: "vite", Address: "127.0.0.1"},
		}, nil
	}
	m.killPortPID = func(pid int) error {
		killed = pid
		return nil
	}
	tt := newTester(t, m)

	if err := tt.Click(locales.PanelTabMore()); err != nil {
		t.Fatalf("click More tools menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.PanelTabPorts()); err != nil {
		t.Fatalf("click Ports tab: %v", err)
	}
	tt.Frame()

	for _, want := range []string{":5173", "vite · PID 8888", locales.PortsPreview()} {
		if !tt.HasText(want) {
			t.Fatalf("Ports tab missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
	// First click arms inline confirmation; second click confirms termination.
	if err := tt.Click(locales.PortsStop() + " 5173"); err != nil {
		t.Fatalf("arm Stop port process: %v", err)
	}
	tt.Frame()
	if killed != 0 {
		t.Fatalf("first click should ask for confirmation, but killed pid = %d", killed)
	}
	if err := tt.Click(locales.PortsStop() + " 5173"); err != nil {
		t.Fatalf("confirm Stop port process: %v", err)
	}
	if killed != 8888 {
		t.Fatalf("killed pid = %d, want 8888", killed)
	}
}
