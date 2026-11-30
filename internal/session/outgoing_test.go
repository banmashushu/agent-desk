package session

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestAttachedFilesReachTheAgentAndTheTranscript(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	files := []string{"/tmp/shot.png", "/tmp/spec.md"}
	if err := h.m.SendFiles(id, "  ", files); err != nil {
		t.Fatal(err)
	}
	var sess *fakeSession
	select {
	case sess = <-h.driver.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was never started")
	}
	if got := <-sess.sent; got != " [/tmp/shot.png,/tmp/spec.md]" {
		t.Fatalf("agent got %q", got)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 1 })
	if !slices.Equal(s.Items[0].Files, files) || s.Items[0].Text != "" || s.Title != "shot.png" {
		t.Fatalf("session = %+v", s)
	}
}

func TestAnAgentWithoutFilesGetsThemListed(t *testing.T) {
	h := newHarness(t)
	h.driver.fixed = true
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.SendFiles(id, "look", []string{"/tmp/a.png"}); err != nil {
		t.Fatal(err)
	}
	if got := <-agentSide.sent; got != agent.WithFiles("look", []string{"/tmp/a.png"}) {
		t.Fatalf("agent got %q", got)
	}
}

func TestBadAttachmentsAreRefused(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	many := make([]string, MaxAttachments+1)
	for i := range many {
		many[i] = "/tmp/f"
	}
	for _, files := range [][]string{{"relative.png"}, {"/tmp/a\nb"}, many} {
		if err := h.m.SendFiles(id, "x", files); !errors.Is(err, ErrBadAttachment) {
			t.Errorf("files %q: err = %v", strings.Join(files[:1], ","), err)
		}
	}
	if err := h.m.SendFiles(id, " ", nil); !errors.Is(err, agent.ErrEmptyMessage) {
		t.Fatalf("an empty message: %v", err)
	}
}
