@preconcurrency import AVFoundation
import FluidAudio
import Foundation
import Observation

/// On-device multilingual voice transcriber powered by NVIDIA Parakeet TDT 0.6B v3
/// via FluidAudio CoreML (Apple Neural Engine, 100% offline, EN + IT + 23 languages).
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
    private var asrManager: SlidingWindowAsrManager?
    private var updatesTask: Task<Void, Never>?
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

        let micOK = await Self.requestMicAuthorization()
        guard micOK else {
            state = .permissionDenied("Enable Microphone access in Settings to record voice notes.")
            return
        }

        guard let models = ParakeetModelManager.shared.loadedModels else {
            state = .idle
            return
        }

        await beginParakeetSession(models: models)
    }

    func stop() {
        let manager = asrManager
        stopAudioOnly()
        Haptics.medium()
        state = .review

        if let manager {
            Task { [weak self] in
                if let finalText = try? await manager.finish() {
                    let trimmed = finalText.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !trimmed.isEmpty {
                        await MainActor.run { [weak self] in
                            guard let self else { return }
                            self.transcript = self.committedPrefix.isEmpty
                                ? trimmed
                                : "\(self.committedPrefix) \(trimmed)"
                        }
                    }
                }
                await manager.cleanup()
            }
        }
    }

    func cancel() {
        let manager = asrManager
        stopAudioOnly()
        transcript = ""
        committedPrefix = ""
        elapsedSeconds = 0
        state = .idle
        if let manager {
            Task {
                await manager.cancel()
                await manager.cleanup()
            }
        }
    }

    private func beginParakeetSession(models: AsrModels) async {
        stopAudioOnly()

        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.record, mode: .measurement, options: .duckOthers)
            try session.setActive(true, options: .notifyOthersOnDeactivation)

            let manager = SlidingWindowAsrManager()
            try await manager.loadModels(models)
            try await manager.startStreaming(source: .microphone)
            self.asrManager = manager

            updatesTask = Task { [weak self] in
                for await update in await manager.transcriptionUpdates {
                    let text = update.text.trimmingCharacters(in: .whitespacesAndNewlines)
                    guard !text.isEmpty else { continue }
                    await MainActor.run { [weak self] in
                        guard let self else { return }
                        self.transcript = self.committedPrefix.isEmpty
                            ? text
                            : "\(self.committedPrefix) \(text)"
                    }
                }
            }

            let engine = AVAudioEngine()
            Self.installAudioTap(on: engine, manager: manager) { [weak self] rms in
                Task { @MainActor [weak self] in
                    self?.pushLevel(rms)
                }
            }

            engine.prepare()
            try engine.start()

            self.audioEngine = engine
            self.state = .recording
            Haptics.light()

            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled else { break }
                    self?.elapsedSeconds += 1
                }
            }
        } catch {
            errorMessage = error.localizedDescription
            stopAudioOnly()
            state = .review
        }
    }

    private func stopAudioOnly() {
        timerTask?.cancel()
        timerTask = nil
        updatesTask?.cancel()
        updatesTask = nil
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine?.stop()
        audioEngine = nil
        asrManager = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        levels = Array(repeating: 0.14, count: 28)
    }

    private func pushLevel(_ rms: CGFloat) {
        let safeRms = max(Float(rms), 1e-6)
        let db = 20.0 * log10f(safeRms)
        let normalized = CGFloat((db + 52.0) / 40.0)
        let clamped = min(1.0, max(0.10, normalized))
        levels.removeFirst()
        levels.append(clamped)
    }

    private nonisolated static func requestMicAuthorization() async -> Bool {
        await AVAudioApplication.requestRecordPermission()
    }

    private nonisolated static func installAudioTap(
        on engine: AVAudioEngine,
        manager: SlidingWindowAsrManager,
        onLevel: @escaping @Sendable (CGFloat) -> Void
    ) {
        let inputNode = engine.inputNode
        inputNode.removeTap(onBus: 0)
        let outFormat = inputNode.outputFormat(forBus: 0)
        let format: AVAudioFormat? = (outFormat.sampleRate > 0 && outFormat.channelCount > 0) ? outFormat : nil
        inputNode.installTap(onBus: 0, bufferSize: 2048, format: format) { buffer, _ in
            if let copy = AVAudioPCMBuffer(pcmFormat: buffer.format, frameCapacity: buffer.frameLength) {
                copy.frameLength = buffer.frameLength
                if let src = buffer.floatChannelData, let dst = copy.floatChannelData {
                    let channels = Int(buffer.format.channelCount)
                    let frames = Int(buffer.frameLength)
                    for ch in 0..<channels {
                        dst[ch].update(from: src[ch], count: frames)
                    }
                }
                Task { await manager.streamAudio(copy) }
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
