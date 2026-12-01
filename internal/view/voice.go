package view

import (
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// VoiceRecognizer streams live speech-to-text into the prompt composer.
type VoiceRecognizer interface {
	Start(locale string, onPartial func(text string), onError func(message string)) error
	Stop()
}

type voiceState struct {
	recognizer VoiceRecognizer
	active     bool
	sessionID  string
	prefix     string
	// capture counts the captures started and stopped: a callback from an
	// earlier capture, which the recognizer may still send after Stop,
	// finds it moved on and is dropped.
	capture uint64
}

// SetVoiceRecognizer wires the platform's speech-to-text recognizer.
func (m *Model) SetVoiceRecognizer(r VoiceRecognizer) {
	m.voice.recognizer = r
}

// StopVoice stops any active microphone dictation cleanly.
func (m *Model) StopVoice() {
	if m.voice.recognizer != nil && m.voice.active {
		m.voice.recognizer.Stop()
	}
	m.voice.capture++
	m.voice.active = false
	m.voice.sessionID = ""
	m.voice.prefix = ""
}

func (m *Model) composerMicButton(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if m.voice.recognizer == nil {
		return
	}
	recording := m.voice.active && m.voice.sessionID == s.ID
	tip := locales.VoiceStart()
	if recording {
		tip = locales.VoiceStop()
	}
	btn := ui.ButtonBase(c.Key(menuKey{"mic-btn", s.ID})).Label(tip).
		Size(24, 24).Radius(12).Center().Shrink(0).Cursor(ui.CursorPointer)
	if recording {
		btn.Background(tk.ErrorBg).TextColor(tk.ErrorText)
	} else {
		btn.TextColor(tk.TextSecondary)
		if btn.Hovered() {
			btn.Background(tk.FillQuaternary).TextColor(tk.Text)
		}
	}
	btn.Children(func() {
		if recording {
			ui.Icon(c, lucide.MicOff()).FontSize(13)
		} else {
			ui.Icon(c, lucide.Mic()).FontSize(13)
		}
	})
	overlay.Tooltip(c, btn, tip, overlay.TooltipProps{})
	if btn.Clicked() {
		if recording {
			m.StopVoice()
		} else {
			m.startVoice(s.ID)
		}
	}
}

func (m *Model) startVoice(sessionID string) {
	if m.voice.recognizer == nil {
		return
	}
	if m.voice.active {
		m.StopVoice()
	}
	cur := strings.TrimSpace(*m.draft(sessionID))
	prefix := ""
	if cur != "" {
		prefix = cur + " "
	}
	m.voice.capture++
	capture := m.voice.capture
	m.voice.active = true
	m.voice.sessionID = sessionID
	m.voice.prefix = prefix
	current := func() bool {
		return m.voice.active && m.voice.capture == capture && m.voice.sessionID == sessionID
	}
	// The recognizer calls back on its own goroutine: the results go to
	// the window open when they come.
	post := m.post

	locale := ""
	if m.settings.hooks != nil && m.settings.hooks.Locale != nil {
		locale = m.settings.hooks.Locale()
	}

	onPartial := func(text string) {
		m.toMain(post, func() {
			if !current() {
				return
			}
			m.queueDraftReplace(sessionID, m.voice.prefix+text)
			m.focusComposer = true
		})
	}
	onError := func(msg string) {
		m.toMain(post, func() {
			if !current() {
				return
			}
			m.voice.active = false
			m.voice.sessionID = ""
			m.voice.prefix = ""
			slog.Warn("voice dictation failed", "error", msg)
			m.toast(feedback.ToastProps{Title: locales.VoiceFailed(), Description: msg, Type: feedback.ToastError})
		})
	}

	if err := m.voice.recognizer.Start(locale, onPartial, onError); err != nil {
		m.voice.active = false
		m.voice.sessionID = ""
		m.voice.prefix = ""
		slog.Warn("starting voice dictation failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.VoiceFailed(), Description: err.Error(), Type: feedback.ToastError})
	}
}

// stopVoiceIfGone stops dictation into a session that is no longer shown,
// archived or deleted: its words have no composer to go to.
func (m *Model) stopVoiceIfGone(live map[string]bool) {
	if m.voice.active && !live[m.voice.sessionID] {
		m.StopVoice()
	}
}
