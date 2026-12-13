import ActivityKit
@preconcurrency import AVFoundation
import FluidAudio
import Foundation
import Observation

struct MeetingSegment: Identifiable, Equatable, Sendable, Codable {
    var id = UUID()
    let elapsedSeconds: Int
    var text: String
    var isHighlighted: Bool = false

    var timestampLabel: String {
        let m = elapsedSeconds / 60
        let s = elapsedSeconds % 60
        return String(format: "%02d:%02d", m, s)
    }
}

/// Long-running background meeting recorder with continuous segmented on-device transcription
/// and Dynamic Island / Lock Screen Live Activity via ActivityKit.
@MainActor
@Observable
final class MeetingRecorder {
    enum Phase: Equatable {
        case idle
        case recording
        case paused
        case review
        case permissionDenied(String)
    }

    var phase: Phase = .idle
    var title: String = MeetingRecorder.defaultTitle() { didSet { checkpoint() } }
    var segments: [MeetingSegment] = []
    private(set) var liveTranscript = LiveTranscript()
    var livePartial: String { liveTranscript.text }
    var elapsedSeconds = 0
    var levels: [CGFloat] = Array(repeating: 0.14, count: 28)
    var errorMessage: String?

    private var sessionActive = false
    private var audioEngine: AVAudioEngine?
    private var asrManager: SlidingWindowAsrManager?
    private var updatesTask: Task<Void, Never>?
    private var timerTask: Task<Void, Never>?
    private var segmentRollTask: Task<Void, Never>?
    private var currentSegmentStartSeconds = 0
    private var lastActivitySyncSeconds = 0
    private var liveActivityID: String?

    private(set) var busy = false
    private var recoveryURL: URL?
    private var observers: [NSObjectProtocol] = []
    private var suspended = false
    private var highlighted = false
    private var input: AsyncStream<Input>.Continuation?
    private var consumer: Task<Void, Never>?

    // Each tap buffer is copied once and transferred exclusively to the consumer.
    private enum Input: @unchecked Sendable {
        case audio(AVAudioPCMBuffer)
        case boundary(Int, Bool)
    }

    private struct Recovery: Codable {
        let title: String
        let elapsed: Int
        let segments: [MeetingSegment]
    }

    func restore(scope: String) -> Bool {
        suspended = false
        guard recoveryURL == nil, !scope.isEmpty else { return false }
        do {
            let url = try LocalFiles.directory(scope).appending(path: "meeting.json")
            if FileManager.default.fileExists(atPath: url.path) {
                let draft = try JSONDecoder().decode(Recovery.self, from: Data(contentsOf: url))
                title = draft.title
                elapsedSeconds = draft.elapsed
                segments = draft.segments
                phase = .review
                errorMessage = "Recovered an unsaved meeting. Review it before saving."
            }
            recoveryURL = url
            return phase == .review
        } catch {
            errorMessage = "Couldn’t open meeting recovery. " + error.localizedDescription
            return true
        }
    }

    private func checkpoint() {
        guard phase == .recording || phase == .paused || phase == .review, let recoveryURL else { return }
        var snapshot = segments
        if !livePartial.isEmpty {
            snapshot.append(.init(elapsedSeconds: currentSegmentStartSeconds, text: livePartial, isHighlighted: highlighted))
        }
        do {
            let draft = Recovery(title: title, elapsed: elapsedSeconds, segments: snapshot)
            try JSONEncoder().encode(draft).write(to: recoveryURL, options: .atomic)
        } catch { errorMessage = "Meeting recovery failed. " + error.localizedDescription }
    }

    func suspend() {
        suspended = true
        if phase == .recording { endMeeting() }
        else { endLiveActivity() }
    }

    var isActiveInBackground: Bool {
        phase == .recording || phase == .paused
    }

    var highlightCount: Int {
        segments.filter(\.isHighlighted).count
    }

    var formattedDuration: String {
        let h = elapsedSeconds / 3600
        let m = (elapsedSeconds % 3600) / 60
        let s = elapsedSeconds % 60
        if h > 0 {
            return String(format: "%d:%02d:%02d", h, m, s)
        }
        return String(format: "%d:%02d", m, s)
    }

    static func defaultTitle() -> String {
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US")
        df.dateFormat = "EEE HH:mm"
        return "Meeting · \(df.string(from: Date()))"
    }

    func startNewMeeting() async {
        guard !busy, phase == .idle else { return }
        guard recoveryURL != nil else {
            if errorMessage == nil { errorMessage = DraftError.noAccount.localizedDescription }
            return
        }
        busy = true
        defer { busy = false }
        title = Self.defaultTitle()
        lastActivitySyncSeconds = 0
        guard await Self.requestMicAuthorization() else {
            phase = .permissionDenied("Enable Microphone access in Settings to record meetings.")
            return
        }
        await startAudioAndRecognition()
        if phase == .recording { startLiveActivity() }
    }

    func pause() { _ = stop(review: false) }

    func resume() async {
        guard phase == .paused, !busy else { return }
        busy = true
        defer { busy = false }
        await startAudioAndRecognition()
        if phase == .recording { updateLiveActivity() }
    }

    func markHighlight() {
        guard !busy else { return }
        Haptics.medium()
        if phase == .recording, !livePartial.isEmpty {
            input?.yield(.boundary(elapsedSeconds, true))
        } else if !segments.isEmpty {
            segments[segments.count - 1].isHighlighted.toggle()
        } else {
            segments.append(MeetingSegment(elapsedSeconds: elapsedSeconds, text: "Key moment marked", isHighlighted: true))
        }
        checkpoint()
        updateLiveActivity()
    }

    func endMeeting() { _ = stop(review: true) }

    private func stop(review: Bool) -> Task<Void, Never>? {
        guard !busy, isActiveInBackground else { return nil }
        busy = true
        stopCapture()
        checkpoint()
        return Task {
            await consumer?.value
            consumer = nil
            phase = review || suspended ? .review : .paused
            checkpoint()
            if phase == .review { endLiveActivity() } else { updateLiveActivity() }
            Haptics.light()
            busy = false
        }
    }

    @discardableResult
    func discard() -> Bool {
        guard !busy, !isActiveInBackground else { return false }
        if let recoveryURL, FileManager.default.fileExists(atPath: recoveryURL.path) {
            do { try FileManager.default.removeItem(at: recoveryURL) }
            catch {
                errorMessage = "Couldn’t clear recovery. " + error.localizedDescription
                return false
            }
        }
        phase = .idle
        segments = []
        liveTranscript = LiveTranscript()
        elapsedSeconds = 0
        errorMessage = nil
        return true
    }

    func buildMarkdown() -> String {
        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            ? Self.defaultTitle()
            : title.trimmingCharacters(in: .whitespacesAndNewlines)

        var lines: [String] = [
            "# \(cleanTitle)",
            "Date: \(ISO8601DateFormatter.dayString())",
            "Duration: \(formattedDuration)",
            "",
        ]

        let highlights = segments.filter(\.isHighlighted)
        if !highlights.isEmpty {
            lines.append("## Highlights")
            lines.append("")
            for h in highlights {
                lines.append("- [\(h.timestampLabel)] \(h.text)")
            }
            lines.append("")
        }

        lines.append("## Transcript")
        lines.append("")
        if segments.isEmpty {
            lines.append("(No speech captured)")
        } else {
            for seg in segments {
                lines.append("- [\(seg.timestampLabel)] \(seg.text)")
            }
        }
        lines.append("")
        return lines.joined(separator: "\n")
    }

    // MARK: - Background Audio + Segmented Continuous Recognition

    private func startAudioAndRecognition() async {
        errorMessage = nil
        do {
            let models = try await ParakeetModelManager.shared.ensureLoaded()
            try Task.checkCancellation()
            let manager = try await makeManager(models)
            await attach(manager, at: elapsedSeconds)
            guard !suspended, !Task.isCancelled else { throw CancellationError() }
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(
                .playAndRecord,
                mode: .measurement,
                options: [.defaultToSpeaker, .allowBluetoothHFP, .mixWithOthers]
            )
            try session.setActive(true)
            sessionActive = true

            let engine = AVAudioEngine()
            let format = engine.inputNode.outputFormat(forBus: 0)
            guard format.sampleRate > 0, format.channelCount > 0 else {
                throw NSError(domain: "Meeting", code: 1, userInfo: [NSLocalizedDescriptionKey: "No microphone input available."])
            }
            let (stream, continuation) = AsyncStream<Input>.makeStream()
            input = continuation
            audioEngine = engine
            Self.installParakeetTap(on: engine, input: continuation) { [weak self] rms in
                Task { @MainActor in self?.pushLevel(rms) }
            }

            engine.prepare()
            try engine.start()

            consumer = Task { await consume(stream, models: models) }
            phase = .recording
            observeAudio()
            checkpoint()
            Haptics.light()

            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled, let self else { break }
                    self.elapsedSeconds += 1
                    if self.elapsedSeconds.isMultiple(of: 5) { self.checkpoint() }
                    if self.elapsedSeconds - self.lastActivitySyncSeconds >= 10 {
                        self.lastActivitySyncSeconds = self.elapsedSeconds
                        self.updateLiveActivity()
                    }
                }
            }

            // Roll transcript segment every 45s so meetings stay structured with clean timestamps
            segmentRollTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(45))
                    guard !Task.isCancelled, let self, self.phase == .recording else { break }
                    self.input?.yield(.boundary(self.elapsedSeconds, false))
                }
            }
        } catch {
            stopCapture()
            updatesTask?.cancel()
            await asrManager?.cleanup()
            asrManager = nil
            errorMessage = "Couldn’t start transcription. " + error.localizedDescription
        }
    }

    private func makeManager(_ models: AsrModels) async throws -> SlidingWindowAsrManager {
        let manager = SlidingWindowAsrManager(config: .liveCapture)
        do {
            try await manager.loadModels(models)
            try await manager.startStreaming(source: .microphone)
        } catch {
            await manager.cleanup()
            throw error
        }
        return manager
    }

    private func attach(_ manager: SlidingWindowAsrManager, at start: Int) async {
        asrManager = manager
        currentSegmentStartSeconds = start
        let updates = await manager.transcriptionUpdates
        updatesTask = Task { [weak self] in
            for await update in updates {
                guard !Task.isCancelled, let self else { return }
                self.liveTranscript = LiveTranscript(update)
            }
        }
    }

    // Boundaries share the PCM queue. While finish drains the old recognizer,
    // the tap keeps buffering audio for the next one.
    private func consume(_ stream: AsyncStream<Input>, models: AsrModels) async {
        for await event in stream {
            switch event {
            case .audio(let buffer):
                await asrManager?.streamAudio(buffer)
            case let .boundary(start, mark):
                do {
                    let next = try await makeManager(models)
                    highlighted = mark
                    await finishSegment()
                    await attach(next, at: start)
                } catch {
                    errorMessage = "Transcription paused. " + error.localizedDescription
                    pause()
                }
            }
        }
        await finishSegment()
    }

    private func finishSegment() async {
        guard let manager = asrManager else { return }
        var text = ""
        do { text = try await manager.finish().trimmingCharacters(in: .whitespacesAndNewlines) }
        catch { errorMessage = "Couldn’t finalize transcription. Kept available text. " + error.localizedDescription }
        updatesTask?.cancel()
        updatesTask = nil
        if text.isEmpty { text = livePartial }
        if !text.isEmpty {
            segments.append(.init(elapsedSeconds: currentSegmentStartSeconds, text: text, isHighlighted: highlighted))
        }
        highlighted = false
        liveTranscript = LiveTranscript()
        asrManager = nil
        checkpoint()
        updateLiveActivity()
        await manager.cleanup()
    }

    private func observeAudio() {
        let center = NotificationCenter.default
        observers = [AVAudioSession.interruptionNotification, AVAudioSession.routeChangeNotification].map { name in
            center.addObserver(forName: name, object: nil, queue: .main) { [weak self] note in
                let type = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt
                let reason = note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt
                guard type == AVAudioSession.InterruptionType.began.rawValue ||
                        reason == AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue ||
                        reason == AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue else { return }
                Task { @MainActor in
                    guard let self, self.phase == .recording else { return }
                    self.errorMessage = "Audio interrupted or device changed. Check your microphone and resume."
                    self.pause()
                }
            }
        }
    }

    private func stopCapture() {
        for observer in observers { NotificationCenter.default.removeObserver(observer) }
        observers = []
        timerTask?.cancel()
        segmentRollTask?.cancel()
        audioEngine?.stop()
        audioEngine?.inputNode.removeTap(onBus: 0)
        audioEngine = nil
        input?.finish()
        input = nil
        if sessionActive {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            sessionActive = false
        }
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

    private nonisolated static func installParakeetTap(
        on engine: AVAudioEngine,
        input: AsyncStream<Input>.Continuation,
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
                input.yield(.audio(copy))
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

    // MARK: - ActivityKit Live Activity

    private func currentSnippet() -> String {
        let p = livePartial.trimmingCharacters(in: .whitespacesAndNewlines)
        if !p.isEmpty { return String(p.suffix(120)) }
        return String((segments.last?.text ?? "").suffix(120))
    }

    private func makeActivityState() -> MeetingActivityAttributes.ContentState {
        MeetingActivityAttributes.ContentState(
            isPaused: phase == .paused,
            elapsedSeconds: elapsedSeconds,
            timerStart: Date().addingTimeInterval(TimeInterval(-elapsedSeconds)),
            highlightCount: highlightCount,
            lastSnippet: currentSnippet()
        )
    }

    private func startLiveActivity() {
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        endLiveActivity()
        let attrs = MeetingActivityAttributes(title: title, session: UUID().uuidString)
        let content = ActivityContent(state: makeActivityState(), staleDate: nil)
        if let created = try? Activity.request(attributes: attrs, content: content, pushType: nil) {
            let id = created.id
            liveActivityID = id
            MeetingCommand.send = { [weak self] session, command in
                guard session == attrs.session else { return }
                await MeetingCommandCenter.shared.submit { [weak self] in
                    guard let self, self.liveActivityID == id, !self.busy, self.isActiveInBackground else { return }
                    switch command {
                    case .pause:
                        guard self.phase == .recording else { return }
                        await self.stop(review: false)?.value
                    case .resume:
                        await self.resume()
                    case .highlight:
                        self.markHighlight()
                    }
                }
            }
        }
    }

    private func updateLiveActivity() {
        guard let id = liveActivityID else { return }
        let state = makeActivityState()
        Task.detached {
            await Self.applyActivityUpdate(id: id, state: state)
        }
    }

    private func endLiveActivity() {
        guard let id = liveActivityID else { return }
        liveActivityID = nil
        MeetingCommand.send = nil
        let state = makeActivityState()
        Task.detached {
            await Self.applyActivityEnd(id: id, state: state)
        }
    }

    private nonisolated static func requestMicAuthorization() async -> Bool {
        await AVAudioApplication.requestRecordPermission()
    }

    private nonisolated static func applyActivityUpdate(id: String, state: MeetingActivityAttributes.ContentState) async {
        guard let activity = Activity<MeetingActivityAttributes>.activities.first(where: { $0.id == id }) else { return }
        await activity.update(ActivityContent(state: state, staleDate: nil))
    }

    private nonisolated static func applyActivityEnd(id: String, state: MeetingActivityAttributes.ContentState) async {
        guard let activity = Activity<MeetingActivityAttributes>.activities.first(where: { $0.id == id }) else { return }
        await activity.end(ActivityContent(state: state, staleDate: nil), dismissalPolicy: .immediate)
    }
}
