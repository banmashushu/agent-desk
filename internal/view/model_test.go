package view

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

func TestNewModelSelectsFirstSession(t *testing.T) {
	m := NewModel(newFakeCore())
	s, ok := m.Selected()
	if !ok || s.ID != "s-claude" {
		t.Fatalf("selected = %q, %v", s.ID, ok)
	}
	if len(m.Sessions()) != 2 {
		t.Fatalf("sessions = %d", len(m.Sessions()))
	}
}

func TestNewModelWithoutSessions(t *testing.T) {
	m := NewModel(&fakeCore{})
	if _, ok := m.Selected(); ok {
		t.Fatal("selected a session that does not exist")
	}
	if err := m.SendDraft(); !errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want ErrNoSession", err)
	}
}

func TestSelect(t *testing.T) {
	m := NewModel(newFakeCore())
	m.Select("s-codex")
	if s, _ := m.Selected(); s.ID != "s-codex" {
		t.Fatalf("selected = %q", s.ID)
	}
	m.Select("missing")
	if s, _ := m.Selected(); s.ID != "s-codex" {
		t.Fatalf("an unknown id changed the selection to %q", s.ID)
	}
}

func TestSendDraftSendsAndClears(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	*m.draft("s-claude") = "add tests"

	if err := m.SendDraft(); err != nil {
		t.Fatal(err)
	}

	if got := core.sentMessages(); len(got) != 1 || got[0].sessionID != "s-claude" || got[0].text != "add tests" || got[0].files != nil {
		t.Fatalf("sent = %+v", got)
	}
	if *m.draft("s-claude") != "" {
		t.Errorf("draft = %q, want cleared", *m.draft("s-claude"))
	}
	s, _ := m.Selected()
	if last, _ := s.LastItem(); last.Text != "add tests" {
		t.Errorf("model did not refresh: last item %+v", last)
	}
}

func TestDraftsArePerSession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	*m.draft("s-claude") = "for claude"

	m.Select("s-codex")
	if err := m.SendDraft(); !errors.Is(err, app.ErrEmptyMessage) {
		t.Fatalf("err = %v, want ErrEmptyMessage for codex's empty draft", err)
	}
	if len(core.sentMessages()) != 0 {
		t.Fatalf("claude's draft went to codex: %+v", core.sentMessages())
	}
	if *m.draft("s-claude") != "for claude" {
		t.Errorf("claude draft = %q", *m.draft("s-claude"))
	}
}

func TestSendDraftKeepsTextOnFailure(t *testing.T) {
	core := newFakeCore()
	core.err = errors.New("agent offline")
	m := NewModel(core)
	*m.draft("s-claude") = "add tests"

	if err := m.SendDraft(); err == nil {
		t.Fatal("want an error")
	}
	if *m.draft("s-claude") != "add tests" {
		t.Errorf("draft = %q, want kept", *m.draft("s-claude"))
	}
}

func TestSendDraftIgnoresBlank(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	*m.draft("s-claude") = "   "
	if err := m.SendDraft(); !errors.Is(err, app.ErrEmptyMessage) {
		t.Fatalf("err = %v", err)
	}
	if len(core.sentMessages()) != 0 {
		t.Fatal("sent a blank message")
	}
}

func TestRefreshKeepsSelectionWhenItStillExists(t *testing.T) {
	m := NewModel(newFakeCore())
	m.Select("s-codex")
	m.Refresh()
	if s, _ := m.Selected(); s.ID != "s-codex" {
		t.Fatalf("selected = %q", s.ID)
	}
}

func TestRefreshFallsBackAndForgetsRemovedSessions(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.Select("s-codex")
	m.transcript("s-codex")
	*m.draft("s-codex") = "draft"

	core.replace(core.Sessions()[:1])
	m.Refresh()

	if s, _ := m.Selected(); s.ID != "s-claude" {
		t.Fatalf("selected = %q, want the first remaining session", s.ID)
	}
	if _, ok := m.transcripts["s-codex"]; ok {
		t.Error("kept the scroll state of a removed session")
	}
	// A written draft waits, as the session may be archived and come back.
	if d, ok := m.drafts["s-codex"]; !ok || *d != "draft" {
		t.Error("lost the written draft of a session that went away")
	}
}

func TestFollowRefreshesOnChanges(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.after = func(_ time.Duration, f func()) { f() }
	posts := 0
	cancel := m.Follow(func(fn func()) { posts++; fn() })

	added := core.Sessions()[0].WithItem(agent.Item{ID: "new", Kind: agent.ItemAgent, Text: "pushed"})
	core.replace([]agent.Snapshot{added, core.Sessions()[1]})

	if posts != 1 {
		t.Fatalf("posts = %d, want 1", posts)
	}
	s, _ := m.Selected()
	if last, _ := s.LastItem(); last.Text != "pushed" {
		t.Fatalf("model did not refresh: %+v", last)
	}

	cancel()
	core.replace(core.Sessions())
	if posts != 1 {
		t.Fatalf("posts = %d after cancel", posts)
	}
}

func TestSendFailureMessageIsLocalizedAndHidesDetails(t *testing.T) {
	cases := map[error]string{
		ErrNoSession:                 locales.ComposerNoSession(),
		app.ErrUnknownSession:        locales.ComposerSessionMissing(),
		errors.New("token=secret42"): locales.ComposerSendFailedDetail(),
	}
	for err, want := range cases {
		got := sendFailureMessage(err)
		if got != want {
			t.Errorf("sendFailureMessage(%v) = %q, want %q", err, got, want)
		}
		if strings.Contains(got, "secret42") {
			t.Errorf("leaked error details: %q", got)
		}
	}
}
