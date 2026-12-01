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

// Closing the window stops dictation into it, and what the recognizer
// still sends after is dropped.
func TestClosingTheWindowStopsDictation(t *testing.T) {
	m := NewModel(newFakeCore())
	fv := &fakeVoice{}
	m.SetVoiceRecognizer(fv)
	*m.draft("s-claude") = "Please"
	unfollow := m.Follow(func(f func()) { f() })
	m.startVoice("s-claude")
	if !fv.started {
		t.Fatal("dictation did not start")
	}
	unfollow()
	if fv.stopped != 1 || m.voice.active {
		t.Fatalf("stopped %d times, active %v", fv.stopped, m.voice.active)
	}
	again := m.Follow(func(f func()) { f() })
	defer again()
	fv.onPartial("late words")
	if got := *m.draft("s-claude"); got != "Please" {
		t.Fatalf("draft = %q after the window closed", got)
	}
}

// Archiving the session dictated into stops dictation, and what comes
// after does not reach its draft.
func TestArchivingTheDictatedSessionStopsDictation(t *testing.T) {
	m := NewModel(newFakeCore())
	fv := &fakeVoice{}
	m.SetVoiceRecognizer(fv)
	*m.draft("s-claude") = "Please"
	m.startVoice("s-claude")
	s, _ := m.session("s-claude")
	m.archive(s)
	if fv.stopped != 1 || m.voice.active {
		t.Fatalf("stopped %d times, active %v", fv.stopped, m.voice.active)
	}
	fv.onPartial("late words")
	if got := *m.draft("s-claude"); got != "Please" {
		t.Fatalf("draft = %q after archiving", got)
	}
}

// A capture stopped and started again on the same session ignores what
// the first one still sends.
func TestAStoppedCaptureCallsBackInVain(t *testing.T) {
	m := NewModel(newFakeCore())
	fv := &fakeVoice{}
	m.SetVoiceRecognizer(fv)
	m.startVoice("s-claude")
	old, oldErr := fv.onPartial, fv.onError
	m.StopVoice()
	m.startVoice("s-claude")
	old("from the first capture")
	oldErr("first capture failed")
	if got := *m.draft("s-claude"); got != "" {
		t.Fatalf("draft = %q", got)
	}
	if !m.voice.active || len(m.toasts) != 0 {
		t.Fatalf("active %v, toasts %+v", m.voice.active, m.toasts)
	}
	fv.onPartial("from the second")
	if got := *m.draft("s-claude"); got != "from the second" {
		t.Fatalf("draft = %q", got)
	}
}
