import AVFoundation
import Foundation
import Observation
import Speech

@MainActor
@Observable
final class SpeechTranscriber {
    enum Language: String, CaseIterable, Identifiable {
        case en = "EN"
        case it = "IT"

        var id: String { rawValue }
        var localeIdentifier: String {
            switch self {
            case .en: return "en-US"
            case .it: return "it-IT"
            }
        }
    }

    enum State: Equatable {
        case idle
        case recording
        case review
        case permissionDenied(String)
    }

    var state: State = .idle
    var language: Language = .en
    var transcript = ""
    var elapsedSeconds = 0
    var levels: [CGFloat] = Array(repeating: 0.14, count: 28)
    var errorMessage: String?

    private var committedPrefix = ""
    private var audioEngine: AVAudioEngine?
    private var recognitionRequest: SFSpeechAudioBufferRecognitionRequest?
    private var recognitionTask: SFSpeechRecognitionTask?
    private var timerTask: Task<Void, Never>?

    private static let langKey = "memtwig.voiceLanguage"

    init() {
        if let saved = UserDefaults.standard.string(forKey: Self.langKey),
           let parsed = Language(rawValue: saved)
        {
            language = parsed
        }
    }

    func setLanguage(_ newLang: Language) {
        guard language != newLang else { return }
        language = newLang
        UserDefaults.standard.set(newLang.rawValue, forKey: Self.langKey)
        if state == .recording {
            let existing = transcript.trimmingCharacters(in: .whitespacesAndNewlines)
            stopEngineOnly()
            committedPrefix = existing
            Task { await beginAudioSession() }
        }
    }

    func start(appending: Bool = false) async {
        errorMessage = nil
        if appending {
            committedPrefix = transcript.trimmingCharacters(in: .whitespacesAndNewlines)
        } else {
            committedPrefix = ""
            transcript = ""
            elapsedSeconds = 0
        }

        let speechOK = await Self.requestSpeechAuthorization()
        guard speechOK else {
            state = .permissionDenied("Enable Speech Recognition in Settings to transcribe voice notes.")
            return
        }

        let micOK = await Self.requestMicAuthorization()
        guard micOK else {
            state = .permissionDenied("Enable Microphone access in Settings to record voice notes.")
            return
        }

        await beginAudioSession()
    }

    func stop() {
        stopEngineOnly()
        Haptics.medium()
        state = .review
    }

    func cancel() {
        stopEngineOnly()
        transcript = ""
        committedPrefix = ""
        elapsedSeconds = 0
        state = .idle
    }

    private func beginAudioSession() async {
        stopEngineOnly()

        let locale = Locale(identifier: language.localeIdentifier)
        guard let recognizer = SFSpeechRecognizer(locale: locale), recognizer.isAvailable else {
            errorMessage = "Speech recognition is temporarily unavailable for \(language.rawValue)."
            state = .review
            return
        }

        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.record, mode: .measurement, options: .duckOthers)
            try session.setActive(true, options: .notifyOthersOnDeactivation)

            let engine = AVAudioEngine()
            let request = SFSpeechAudioBufferRecognitionRequest()
            request.shouldReportPartialResults = true
            if recognizer.supportsOnDeviceRecognition {
                request.requiresOnDeviceRecognition = true
            }

            // Install tap in a nonisolated helper so Swift 6 NEVER injects a MainActor
            // executor assertion onto CoreAudio's realtime audio thread!
            Self.installAudioTap(on: engine, request: request) { [weak self] rms in
                Task { @MainActor [weak self] in
                    self?.pushLevel(rms)
                }
            }

            engine.prepare()
            try engine.start()

            self.audioEngine = engine
            self.recognitionRequest = request
            self.state = .recording
            Haptics.light()

            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled else { break }
                    self?.elapsedSeconds += 1
                }
            }

            // Start recognition task in a nonisolated helper so Speech's background callback
            // NEVER triggers a Swift 6 MainActor runtime crash!
            recognitionTask = Self.beginRecognitionTask(recognizer: recognizer, request: request) { [weak self] text, isFinal, hadError in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    if let text, !text.isEmpty {
                        if self.committedPrefix.isEmpty {
                            self.transcript = text
                        } else {
                            self.transcript = self.committedPrefix + " " + text
                        }
                    }
                    if isFinal || hadError {
                        if self.state == .recording {
                            self.stopEngineOnly()
                            self.state = .review
                        }
                    }
                }
            }
        } catch {
            errorMessage = error.localizedDescription
            stopEngineOnly()
            state = .review
        }
    }

    private func stopEngineOnly() {
        timerTask?.cancel()
        timerTask = nil
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine?.stop()
        audioEngine = nil
        recognitionRequest?.endAudio()
        recognitionRequest = nil
        recognitionTask?.cancel()
        recognitionTask = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        levels = Array(repeating: 0.14, count: 28)
    }

    private func pushLevel(_ rms: CGFloat) {
        let clamped = min(1.0, max(0.12, rms * 3.8))
        levels.removeFirst()
        levels.append(clamped)
    }

    private nonisolated static func requestSpeechAuthorization() async -> Bool {
        await withCheckedContinuation { cont in
            SFSpeechRecognizer.requestAuthorization { status in
                cont.resume(returning: status == .authorized)
            }
        }
    }

    private nonisolated static func requestMicAuthorization() async -> Bool {
        await AVAudioApplication.requestRecordPermission()
    }

    private nonisolated static func installAudioTap(
        on engine: AVAudioEngine,
        request: SFSpeechAudioBufferRecognitionRequest,
        onLevel: @escaping @Sendable (CGFloat) -> Void
    ) {
        let inputNode = engine.inputNode
        inputNode.removeTap(onBus: 0)
        let outFormat = inputNode.outputFormat(forBus: 0)
        let format: AVAudioFormat? = (outFormat.sampleRate > 0 && outFormat.channelCount > 0) ? outFormat : nil
        inputNode.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
            request.append(buffer)
            guard let channelData = buffer.floatChannelData?[0] else { return }
            let count = Int(buffer.frameLength)
            guard count > 0 else { return }
            var sum: Float = 0
            var i = 0
            while i < count {
                let s = channelData[i]
                sum += s * s
                i += 4
            }
            let rms = sqrt(sum / Float(max(1, count / 4)))
            onLevel(CGFloat(rms))
        }
    }

    private nonisolated static func beginRecognitionTask(
        recognizer: SFSpeechRecognizer,
        request: SFSpeechAudioBufferRecognitionRequest,
        onUpdate: @escaping @Sendable (String?, Bool, Bool) -> Void
    ) -> SFSpeechRecognitionTask {
        recognizer.recognitionTask(with: request) { result, error in
            let text = result?.bestTranscription.formattedString
            let isFinal = result?.isFinal ?? false
            let hadError = error != nil
            onUpdate(text, isFinal, hadError)
        }
    }
}

/// Thread-safe audio tap helper (runs on AVAudioEngine's realtime thread).
private final class AudioBufferSink: @unchecked Sendable {
    private let request: SFSpeechAudioBufferRecognitionRequest
    private let onLevel: @Sendable (CGFloat) -> Void

    init(request: SFSpeechAudioBufferRecognitionRequest, onLevel: @escaping @Sendable (CGFloat) -> Void) {
        self.request = request
        self.onLevel = onLevel
    }

    func handle(_ buffer: AVAudioPCMBuffer) {
        request.append(buffer)
        guard let channelData = buffer.floatChannelData?[0] else { return }
        let count = Int(buffer.frameLength)
        guard count > 0 else { return }
        var sum: Float = 0
        var i = 0
        while i < count {
            let s = channelData[i]
            sum += s * s
            i += 4
        }
        let rms = sqrt(sum / Float(max(1, count / 4)))
        onLevel(CGFloat(rms))
    }
}
