@preconcurrency import AVFoundation
import FluidAudio
import Foundation
import Observation

/// On-device Fluid Speech Pro transcription. Each capture owns its input
/// stream and recognizer until all queued buffers have drained.
@MainActor
@Observable
final class SpeechTranscriber {
    enum Language: String, CaseIterable, Identifiable {
        case en = "EN"
        case it = "IT"

        var id: String { rawValue }
        var localeIdentifier: String { self == .it ? "it-IT" : "en-US" }
    }

    enum State: Equatable {
        case idle
        case starting
        case recording
        case finishing
        case review
        case permissionDenied(String)
    }

    var state: State = .idle
    var language: Language = .en
    var transcript = ""
    private(set) var liveTranscript = LiveTranscript()
    var elapsedSeconds = 0
    let meter = VoiceLevelMeter()
    var errorMessage: String?

    private var committedPrefix = ""
    private var sessionID: UUID?
    private var audioEngine: AVAudioEngine?
    private var sessionActive = false
    private var asrManager: FluidSpeechSession?
    private var updatesTask: Task<Void, Never>?
    private var timerTask: Task<Void, Never>?
    private var observers: [NSObjectProtocol] = []

    // Every tap buffer has exactly one owner after being copied.
    private struct Sample: @unchecked Sendable {
        let buffer: AVAudioPCMBuffer
        let capturedAt = ProcessInfo.processInfo.systemUptime
    }
    private var input: AsyncStream<Sample>.Continuation?
    private var consumer: Task<Void, Never>?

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
    }

    func start(appending: Bool = false) async {
        guard sessionID == nil, state == (appending ? .review : .idle) else { return }
        let id = UUID()
        sessionID = id
        state = .starting
        errorMessage = nil
        let prefix = appending ? transcript.trimmingCharacters(in: .whitespacesAndNewlines) : ""
        if !appending { elapsedSeconds = 0 }
        liveTranscript = LiveTranscript(prefix: prefix)
        let allowed = await Self.requestMicAuthorization()
        guard sessionID == id else { return }
        guard allowed else {
            sessionID = nil
            let message = "Enable Microphone access in Settings to record voice notes."
            if appending {
                errorMessage = message
                state = .review
            } else {
                state = .permissionDenied(message)
            }
            return
        }

        let manager = FluidSpeechSession()
        do {
            try Task.checkCancellation()
            let models = try await ParakeetModelManager.shared.ensureLoaded()
            guard sessionID == id else { return }
            try await manager.start(models: models)
            let updates = await manager.transcriptionUpdates
            try Task.checkCancellation()
            guard sessionID == id else { throw CancellationError() }
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playAndRecord, mode: .measurement,
                                    options: [.defaultToSpeaker, .allowBluetoothHFP, .mixWithOthers])
            try session.setActive(true)
            sessionActive = true

            let engine = AVAudioEngine()
            let format = engine.inputNode.outputFormat(forBus: 0)
            guard format.sampleRate > 0, format.channelCount > 0,
                  format.commonFormat == .pcmFormatFloat32, !format.isInterleaved else {
                throw NSError(domain: "Voice", code: 1, userInfo: [NSLocalizedDescriptionKey: "No microphone input available."])
            }
            let (stream, continuation) = AsyncStream<Sample>.makeStream()
            input = continuation
            audioEngine = engine
            Self.installAudioTap(on: engine, input: continuation) { [meter] rms in
                meter.feed(rms)
            }

            engine.prepare()
            try engine.start()

            asrManager = manager
            state = .recording
            observeAudio(id: id)
            consumer = Task.detached(priority: .userInitiated) {
                for await sample in stream {
                    guard !Task.isCancelled else { return }
                    await manager.streamAudio(sample.buffer, capturedAt: sample.capturedAt)
                }
            }
            updatesTask = Task { [weak self] in
                for await _ in updates {
                    let snapshot = await manager.snapshot(prefix: prefix)
                    guard !Task.isCancelled, let self, self.sessionID == id else { return }
                    guard !snapshot.text.isEmpty, snapshot.text != prefix else { continue }
                    self.liveTranscript = snapshot
                    self.transcript = snapshot.text
                }
            }
            committedPrefix = prefix
            Haptics.light()
            let started = ProcessInfo.processInfo.systemUptime
            let prior = elapsedSeconds
            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled, let self, self.sessionID == id else { break }
                    self.elapsedSeconds = prior + Int(ProcessInfo.processInfo.systemUptime - started)
                }
            }
        } catch {
            if sessionID == id {
                stopCapture()
                sessionID = nil
                state = .review
                if !(error is CancellationError) { errorMessage = error.localizedDescription }
            }
            await manager.cancel()
        }
    }

    func stop() {
        guard state == .recording, let manager = asrManager, let id = sessionID else { return }
        state = .finishing
        stopCapture()
        Haptics.medium()
        asrManager = nil
        let drain = consumer
        consumer = nil
        Task {
            await drain?.value
            defer { completeReview(id) }
            do {
                let text = try await manager.finish().trimmingCharacters(in: .whitespacesAndNewlines)
                if sessionID == id {
                    updatesTask?.cancel()
                    if !text.isEmpty {
                        transcript = LiveTranscript(prefix: committedPrefix, confirmed: text).text
                    }
                }
            } catch {
                if sessionID == id { errorMessage = "Couldn’t finalize transcription. Kept available text." }
            }
            await manager.cancel()
        }
    }

    private func completeReview(_ id: UUID) {
        guard sessionID == id else { return }
        updatesTask?.cancel()
        updatesTask = nil
        sessionID = nil
        state = .review
    }

    func cancel() {
        sessionID = nil
        stopCapture()
        consumer?.cancel()
        consumer = nil
        updatesTask?.cancel()
        updatesTask = nil
        if let manager = asrManager {
            asrManager = nil
            Task {
                await manager.cancel()
            }
        }
        liveTranscript = LiveTranscript()
        transcript = ""
        committedPrefix = ""
        elapsedSeconds = 0
        state = .idle
    }

    private func observeAudio(id: UUID) {
        let names = [AVAudioSession.interruptionNotification, AVAudioSession.routeChangeNotification,
                     Notification.Name.AVAudioEngineConfigurationChange, AVAudioSession.mediaServicesWereResetNotification]
        observers = names.map { name in
            NotificationCenter.default.addObserver(forName: name, object: nil, queue: .main) { [weak self] note in
                let interrupted = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.began.rawValue
                Task { @MainActor in
                    guard let self, self.sessionID == id, self.state == .recording else { return }
                    guard interrupted || name == AVAudioSession.mediaServicesWereResetNotification ||
                            self.audioEngine?.isRunning != true || !AVAudioSession.sharedInstance().isInputAvailable else { return }
                    self.errorMessage = "Recording interrupted. Tap the microphone to continue."
                    self.stop()
                }
            }
        }
    }

    private func stopCapture() {
        for observer in observers { NotificationCenter.default.removeObserver(observer) }
        observers.removeAll()
        timerTask?.cancel()
        timerTask = nil
        audioEngine?.stop()
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine = nil
        input?.finish()
        input = nil
        if sessionActive {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            sessionActive = false
        }
        meter.reset()
    }

    private nonisolated static func requestMicAuthorization() async -> Bool {
        await AVAudioApplication.requestRecordPermission()
    }

    private nonisolated static func installAudioTap(
        on engine: AVAudioEngine,
        input: AsyncStream<Sample>.Continuation,
        onLevel: @escaping @Sendable (CGFloat) -> Void
    ) {
        let inputNode = engine.inputNode
        inputNode.removeTap(onBus: 0)
        let outFormat = inputNode.outputFormat(forBus: 0)
        let format: AVAudioFormat? = (outFormat.sampleRate > 0 && outFormat.channelCount > 0) ? outFormat : nil
        inputNode.installTap(onBus: 0, bufferSize: 2048, format: format) { buffer, _ in
            guard buffer.frameLength > 0 else { return }
            if let copy = AVAudioPCMBuffer(pcmFormat: buffer.format, frameCapacity: buffer.frameLength) {
                copy.frameLength = buffer.frameLength
                if let src = buffer.floatChannelData, let dst = copy.floatChannelData {
                    let channels = Int(buffer.format.channelCount)
                    let frames = Int(buffer.frameLength)
                    for ch in 0..<channels {
                        dst[ch].update(from: src[ch], count: frames)
                    }
                }
                input.yield(Sample(buffer: copy))
            }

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
}
