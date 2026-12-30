@preconcurrency import AVFoundation
import FluidAudio
import Foundation

/// One serial PCM consumer per capture. Re-decode the open phrase for previews
/// instead of stitching short hypotheses together into the saved transcript.
actor FluidSpeechSession {
    private let recognizer = AsrManager()
    private let converter = AudioConverter(sampleRate: 16_000)
    private let updates = AsyncStream<Void>.makeStream(bufferingPolicy: .bufferingNewest(1))
    var transcriptionUpdates: AsyncStream<Void> { updates.stream }
    private var samples: [Float] = []
    private var confirmed = ""
    private var preview = ""
    private var lastPreview = 0
    private var silence = 0
    private var nextPreviewTime: TimeInterval = 0
    private var retryCommitAt = 0
    private var decodedCount = 0
    private var closed = false
    private var conversionError: Error?
    private var hasSpeech = false

    func start(models: AsrModels) async throws {
        try await recognizer.initialize(models: models)
    }

    func snapshot(prefix: String = "") -> LiveTranscript {
        LiveTranscript(prefix: prefix, confirmed: confirmed, volatile: preview)
    }

    func streamAudio(_ buffer: AVAudioPCMBuffer, capturedAt: TimeInterval? = nil) async {
        guard !closed else { return }
        let block: [Float]
        do { block = try converter.resampleBuffer(buffer) }
        catch { conversionError = error; return }
        guard !block.isEmpty else { return }
        samples.append(contentsOf: block)
        let energy = block.reduce(Float.zero) { $0 + $1 * $1 }
        silence = energy < Float(block.count) * 0.000025 ? silence + block.count : 0
        // Avoid repeated inference and invented words over digital silence.
        if energy > Float(block.count) * 0.00000001 { hasSpeech = true }
        // Commit at a pause after 6s. The cap bounds memory even for continuous
        // speech. FluidAudio handles overlap internally for longer batch input.
        let commit = (samples.count >= 96_000 && silence >= 5_600) || samples.count >= 480_000
        let now = ProcessInfo.processInfo.systemUptime
        if commit {
            guard samples.count >= retryCommitAt else { return }
        } else {
            // Capture and commit every block. Skip only speculative inference
            // while draining old PCM or while the previous decode is still costly.
            let cadence = samples.count < 48_000 ? 6_400 : samples.count < 144_000 ? 12_800 : 24_000
            guard hasSpeech, samples.count - lastPreview >= cadence,
                  now >= nextPreviewTime, now - (capturedAt ?? now) < 0.3,
                  silence < 8_000 else { return }
        }
        lastPreview = samples.count
        do {
            try await decode(commit: commit)
        } catch {
            // A failed commit must not erase a phrase. Retry from the retained
            // PCM after a short cooldown, or immediately on explicit finish.
            if commit { retryCommitAt = samples.count + 16_000 }
        }
        let end = ProcessInfo.processInfo.systemUptime
        nextPreviewTime = end + min(1.5, (end - now) * 1.5)
    }

    private func decode(commit: Bool) async throws {
        guard !samples.isEmpty else { return }
        guard hasSpeech else {
            if commit {
                samples.removeAll(keepingCapacity: true)
                lastPreview = 0
                silence = 0
            }
            return
        }
        // Stop immediately after a preview does not require the same inference twice.
        let text: String
        if commit && decodedCount == samples.count {
            text = preview
        } else {
            text = try await recognizer.transcribe(samples).text
                .trimmingCharacters(in: .whitespacesAndNewlines)
        }
        guard !closed else { return }
        if commit {
            confirmed = LiveTranscript(confirmed: confirmed, volatile: text).text
            hasSpeech = false
            decodedCount = 0
            retryCommitAt = 0
            preview = ""
            samples.removeAll(keepingCapacity: true)
            lastPreview = 0
            silence = 0
        } else {
            guard !text.isEmpty else { return }
            decodedCount = samples.count
            guard text != preview else { return }
            preview = text
        }
        updates.continuation.yield()
    }

    func finish() async throws -> String {
        defer { updates.continuation.finish() }
        try await decode(commit: true)
        if let conversionError { throw conversionError }
        return confirmed
    }

    func cancel() async {
        closed = true
        updates.continuation.finish()
        samples.removeAll()
        await recognizer.cleanup()
    }
}
