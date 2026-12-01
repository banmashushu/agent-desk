import Foundation
import AVFoundation
import Speech

func makeRecognizer() throws -> any Recognizer {
    NativeRecognizer()
}

final class NativeRecognizer: Recognizer {
    private let lock = NSLock()
    private var audioEngine: AVAudioEngine?
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var task: SFSpeechRecognitionTask?
    private var active = false

    func start(locale: String, onPartial: @escaping (String) -> Void, onError: @escaping (String) -> Void) throws {
        stop()

        lock.lock()
        active = true
        lock.unlock()

        SFSpeechRecognizer.requestAuthorization { [weak self] authStatus in
            guard let self = self else { return }
            guard self.isActive() else { return }
            guard authStatus == .authorized else {
                self.stop()
                onError("Speech recognition permission not granted")
                return
            }
            AVCaptureDevice.requestAccess(for: .audio) { [weak self] granted in
                guard let self = self else { return }
                guard self.isActive() else { return }
                guard granted else {
                    self.stop()
                    onError("Microphone permission not granted")
                    return
                }
                DispatchQueue.main.async {
                    self.beginCapture(locale: locale, onPartial: onPartial, onError: onError)
                }
            }
        }
    }

    func stop() {
        lock.lock()
        active = false
        let eng = audioEngine
        let req = request
        let t = task
        audioEngine = nil
        request = nil
        task = nil
        lock.unlock()

        req?.endAudio()
        t?.cancel()
        if let eng = eng {
            eng.inputNode.removeTap(onBus: 0)
            if eng.isRunning {
                eng.stop()
            }
        }
    }

    private func isActive() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return active
    }

    private func beginCapture(locale: String, onPartial: @escaping (String) -> Void, onError: @escaping (String) -> Void) {
        guard isActive() else { return }

        let recognizer: SFSpeechRecognizer?
        if !locale.isEmpty {
            recognizer = SFSpeechRecognizer(locale: Locale(identifier: locale)) ?? SFSpeechRecognizer()
        } else {
            recognizer = SFSpeechRecognizer(locale: Locale.current) ?? SFSpeechRecognizer()
        }
        guard let speechRecognizer = recognizer, speechRecognizer.isAvailable else {
            stop()
            onError("Speech recognizer is currently unavailable")
            return
        }

        let engine = AVAudioEngine()
        let req = SFSpeechAudioBufferRecognitionRequest()
        req.shouldReportPartialResults = true
        if #available(macOS 13.0, *) {
            req.addsPunctuation = true
        }

        let inputNode = engine.inputNode
        let format = inputNode.outputFormat(forBus: 0)
        guard format.sampleRate > 0 && format.channelCount > 0 else {
            stop()
            onError("No audio input device available")
            return
        }

        inputNode.removeTap(onBus: 0)
        inputNode.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
            req.append(buffer)
        }

        let recognitionTask = speechRecognizer.recognitionTask(with: req) { [weak self] result, error in
            guard let self = self, self.isActive() else { return }
            if let result = result {
                let text = result.bestTranscription.formattedString
                if !text.isEmpty {
                    onPartial(text)
                }
            }
            if let error = error {
                if self.isActive() {
                    self.stop()
                    onError(error.localizedDescription)
                }
            }
        }

        lock.lock()
        guard active else {
            lock.unlock()
            req.endAudio()
            recognitionTask.cancel()
            inputNode.removeTap(onBus: 0)
            return
        }
        audioEngine = engine
        request = req
        task = recognitionTask
        lock.unlock()

        engine.prepare()
        do {
            try engine.start()
        } catch {
            stop()
            onError(error.localizedDescription)
        }
    }
}
