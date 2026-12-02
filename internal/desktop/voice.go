package desktop

import (
	"sync"

	"agent-desk/modules/dictation"
)

// nativeVoice lazily instantiates the Swift SFSpeechRecognizer module so app
// startup pays zero audio/speech initialization cost until the user clicks Mic.
type nativeVoice struct {
	mu  sync.Mutex
	rec dictation.Recognizer
}

func newNativeVoice() *nativeVoice { return &nativeVoice{} }

func (v *nativeVoice) Start(locale string, onPartial func(text string), onError func(message string)) error {
	v.mu.Lock()
	if v.rec == nil {
		rec, err := dictation.NewRecognizer()
		if err != nil {
			v.mu.Unlock()
			return err
		}
		v.rec = rec
	}
	rec := v.rec
	v.mu.Unlock()
	return rec.Start(locale, onPartial, onError)
}

func (v *nativeVoice) Stop() {
	v.mu.Lock()
	rec := v.rec
	v.mu.Unlock()
	if rec != nil {
		rec.Stop()
	}
}
