package session

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestInterruptAndSendStopsRunningTurnAndDispatchesRevisedPrompt(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "typo prompt")
	h.session(id, status(agent.StatusWorking))

	if err := h.m.InterruptAndSend(id, "fixed prompt", nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return agentSide.interrupts == 1
	})

	// Once the interrupted turn ends, the revised prompt is sent immediately.
	agentSide.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	select {
	case got := <-agentSide.sent:
		if got != "fixed prompt" {
			t.Fatalf("dispatched = %q, want %q", got, "fixed prompt")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("revised prompt was not dispatched after interrupt")
	}

	// When idle, InterruptAndSend sends directly without interrupting.
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.InterruptAndSend(id, "idle send", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-agentSide.sent:
		if got != "idle send" {
			t.Fatalf("idle send = %q, want %q", got, "idle send")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle InterruptAndSend did not dispatch")
	}
	agentSide.mu.Lock()
	interrupts := agentSide.interrupts
	agentSide.mu.Unlock()
	if interrupts != 1 {
		t.Fatalf("expected no extra interrupt when idle, got %d", interrupts)
	}
}
