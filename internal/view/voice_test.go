package view

import (
	"testing"

	"agent-desk/locales"
)

type fakeVoice struct {
	started   bool
	stopped   int
	onPartial func(string)
	onError   func(string)
}

func (f *fakeVoice) Start(_ string, onPartial func(string), onError func(string)) error {
	f.started = true
	f.onPartial = onPartial
	f.onError = onError
	return nil
}

func (f *fakeVoice) Stop() {
	f.started = false
	f.stopped++
}

func TestComposerVoiceDictationStreamsIntoDraftAndStops(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	fv := &fakeVoice{}
	m.SetVoiceRecognizer(fv)
	*m.draft("s-claude") = "Please"
	tt := newTester(t, m)

	// Start dictation via Mic button.
	if err := tt.Click(locales.VoiceStart()); err != nil {
		t.Fatalf("click voice start: %v", err)
	}
	tt.Frame()
	if !fv.started || !m.voice.active {
		t.Fatal("expected voice recognizer started")
	}

	// Simulate streaming speech recognition results.
	fv.onPartial("refactor the auth handler")
	tt.Frame()
	if got := *m.draft("s-claude"); got != "Please refactor the auth handler" {
		t.Fatalf("draft = %q, want prefix + recognized speech", got)
	}

	// Stop dictation via Mic button.
	if err := tt.Click(locales.VoiceStop()); err != nil {
		t.Fatalf("click voice stop: %v", err)
	}
	tt.Frame()
	if m.voice.active || fv.stopped == 0 {
		t.Fatalf("expected voice stopped (active=%v stopped=%d)", m.voice.active, fv.stopped)
	}
}
