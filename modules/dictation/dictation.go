// Package dictation provides native macOS speech-to-text voice dictation via
// Apple's Speech (SFSpeechRecognizer) and AVFoundation (AVAudioEngine).
package dictation

// Recognizer streams live speech-to-text dictation from the system microphone.
//
//mygo:native
type Recognizer interface {
	// Start begins listening in locale (empty uses the system locale), calling
	// onPartial with cumulative recognized text and onError if dictation fails.
	Start(locale string, onPartial func(text string), onError func(message string)) error
	// Stop ends active dictation and releases the microphone.
	Stop()
}
