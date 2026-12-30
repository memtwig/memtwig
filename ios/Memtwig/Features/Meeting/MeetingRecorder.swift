import ActivityKit
@preconcurrency import AVFoundation
import FluidAudio
import Foundation
import Observation
import UIKit

struct MeetingSegment: Identifiable, Equatable, Sendable, Codable {
    var id = UUID()
    let elapsedSeconds: Int
    var text: String
    var isHighlighted: Bool = false

    var timestampLabel: String {
        let m = elapsedSeconds / 60
        let s = elapsedSeconds % 60
        if m >= 60 { return String(format: "%d:%02d:%02d", m / 60, m % 60, s) }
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
    private var titleUpdate: Task<Void, Never>?
    var title: String = MeetingRecorder.defaultTitle() {
        didSet {
            checkpoint()
            titleUpdate?.cancel()
            guard liveActivityID != nil else { return }
            titleUpdate = Task { [weak self] in
                do { try await Task.sleep(for: .milliseconds(500)) } catch { return }
                self?.updateLiveActivity()
            }
        }
    }
    var segments: [MeetingSegment] = []
    private(set) var liveTranscript = LiveTranscript()
    var livePartial: String { liveTranscript.text }
    var elapsedSeconds = 0
    let meter = VoiceLevelMeter()
    var errorMessage: String?

    private var sessionActive = false
    private var audioEngine: AVAudioEngine?
    private var asrManager: FluidSpeechSession?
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
    private var interruptionObserver: NSObjectProtocol?
    private var captureID: UUID?
    private var interruptedID: UUID?
    private var pendingPause: Task<Void, Never>?
    private var startedAt: TimeInterval?
    private var priorDuration: TimeInterval = 0
    private var lastCheckpointSeconds = 0
    private var finalizationID: UIBackgroundTaskIdentifier = .invalid
    private(set) var recovered = false
    var isPrivate = false { didSet { checkpoint() } }

    // ActivityKit can outlive a terminated recorder. Only sweep sessions once
    // per launch, never on a second scene appearance or a return from Settings.
    private static let retireOrphans: Void = {
        let staleIDs = Set(Activity<MeetingActivityAttributes>.activities.map(\.id))
        Task.detached {
            for activity in Activity<MeetingActivityAttributes>.activities where staleIDs.contains(activity.id) {
                await activity.end(nil, dismissalPolicy: .immediate)
            }
        }
    }()
    private var highlighted = false
    private var input: AsyncStream<Input>.Continuation?
    private var consumer: Task<Void, Never>?

    // Each tap buffer is copied once and transferred exclusively to the consumer.
    private enum Input: @unchecked Sendable {
        case audio(AVAudioPCMBuffer, TimeInterval)
        case boundary(Int, Bool)
    }

    private struct Recovery: Codable {
        let title: String
        let elapsed: Int
        let segments: [MeetingSegment]
        var isPrivate: Bool?
    }

    func restore(scope: String) -> Bool {
        _ = Self.retireOrphans
        suspended = false
        guard recoveryURL == nil, !scope.isEmpty else { return false }
        do {
            let url = try LocalFiles.directory(scope).appending(path: "meeting.json")
            if FileManager.default.fileExists(atPath: url.path) {
                let draft = try JSONDecoder().decode(Recovery.self, from: Data(contentsOf: url))
                title = draft.title
                elapsedSeconds = draft.elapsed
                priorDuration = TimeInterval(draft.elapsed)
                segments = draft.segments
                isPrivate = draft.isPrivate ?? false
                recovered = true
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

    func saveRecovery() {
        refreshDuration()
        checkpoint()
    }

    private func refreshDuration() {
        guard let startedAt else { return }
        elapsedSeconds = Int(priorDuration + max(0, ProcessInfo.processInfo.systemUptime - startedAt))
    }

    private func checkpoint() {
        guard phase == .recording || phase == .paused || phase == .review, let recoveryURL else { return }
        var snapshot = segments
        if !livePartial.isEmpty {
            snapshot.append(.init(elapsedSeconds: currentSegmentStartSeconds, text: livePartial, isHighlighted: highlighted))
        }
        do {
            let draft = Recovery(title: title, elapsed: elapsedSeconds, segments: snapshot, isPrivate: isPrivate)
            try JSONEncoder().encode(draft).write(to: recoveryURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        } catch { errorMessage = "Meeting recovery failed. " + error.localizedDescription }
    }

    func suspend() {
        suspended = true
        clearInterruption()
        if isActiveInBackground { endMeeting() }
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
        lastCheckpointSeconds = 0
        guard await Self.requestMicAuthorization() else {
            phase = .permissionDenied("Enable Microphone access in Settings to record meetings.")
            return
        }
        await startAudioAndRecognition()
        if phase == .recording { startLiveActivity() }
    }

    func continueRecoveredMeeting() async {
        guard !busy, recovered, phase == .review, !suspended else { return }
        busy = true
        defer { busy = false }
        guard await Self.requestMicAuthorization() else {
            errorMessage = "Enable Microphone access in Settings to continue."
            return
        }
        await startAudioAndRecognition()
        if phase == .recording {
            recovered = false
            startLiveActivity()
        }
    }

    func pause() { _ = stop(review: false) }

    func resume() async {
        guard phase == .paused, !busy, !suspended else { return }
        clearInterruption()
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

    // A correction is applied by stable ID, never by a recycled list position.
    // Review edits must survive both hiding the sheet and a cold launch.
    func revise(_ segment: MeetingSegment) {
        guard phase == .review, !busy,
              let index = segments.firstIndex(where: { $0.id == segment.id }) else { return }
        let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        segments[index].text = text
        segments[index].isHighlighted = segment.isHighlighted
        checkpoint()
    }

    func transcriptText(highlightsOnly: Bool = false) -> String {
        segments.compactMap { segment in
            if highlightsOnly && !segment.isHighlighted { return nil }
            return "[\(segment.timestampLabel)] \(segment.text)"
        }.joined(separator: "\n")
    }

    func endMeeting() { _ = stop(review: true) }

    private func endFinalization() {
        guard finalizationID != .invalid else { return }
        UIApplication.shared.endBackgroundTask(finalizationID)
        finalizationID = .invalid
    }

    private func stop(review: Bool, interrupted: Bool = false) -> Task<Void, Never>? {
        guard !busy, isActiveInBackground else { return nil }
        busy = true
        if !interrupted { clearInterruption() }
        // Once the audio session stops iOS may suspend us mid-ASR drain.
        finalizationID = UIApplication.shared.beginBackgroundTask(withName: "Finish meeting transcript") { [weak self] in
            Task { @MainActor in
                self?.checkpoint()
                self?.endFinalization()
            }
        }
        stopCapture()
        checkpoint()
        return Task {
            defer { endFinalization() }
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
        clearInterruption()
        phase = .idle
        isPrivate = false
        recovered = false
        priorDuration = 0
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

        let day = ISO8601DateFormatter.dayString()
        var lines: [String] = [
            "---", "status: active", "updated: \(day)", "---", "",
            "# \(cleanTitle)",
            "Date: \(day)",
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
            guard !suspended else { throw CancellationError() }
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
            guard format.sampleRate > 0, format.channelCount > 0, format.commonFormat == .pcmFormatFloat32, !format.isInterleaved else {
                throw NSError(domain: "Meeting", code: 1, userInfo: [NSLocalizedDescriptionKey: "No microphone input available."])
            }
            let (stream, continuation) = AsyncStream<Input>.makeStream()
            input = continuation
            audioEngine = engine
            let id = UUID()
            captureID = id
            Self.installParakeetTap(on: engine, input: continuation) { [meter] rms in
                meter.feed(rms)
            }

            engine.prepare()
            try engine.start()

            consumer = Task.detached(priority: .userInitiated) { [self] in
                await consume(stream, initial: manager, models: models)
            }
            startedAt = ProcessInfo.processInfo.systemUptime
            phase = .recording
            observeAudio(id: id)
            checkpoint()
            Haptics.light()

            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled, let self else { break }
                    self.refreshDuration()
                    if self.elapsedSeconds - self.lastCheckpointSeconds >= 3 {
                        self.lastCheckpointSeconds = self.elapsedSeconds
                        self.checkpoint()
                    }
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
            await asrManager?.cancel()
            asrManager = nil
            if !(error is CancellationError) { errorMessage = "Couldn’t start transcription. " + error.localizedDescription }
        }
    }

    private func makeManager(_ models: AsrModels) async throws -> FluidSpeechSession {
        let manager = FluidSpeechSession()
        do {
            try await manager.start(models: models)
        } catch {
            await manager.cancel()
            throw error
        }
        return manager
    }

    private func attach(_ manager: FluidSpeechSession, at start: Int) async {
        asrManager = manager
        currentSegmentStartSeconds = start
        let updates = await manager.transcriptionUpdates
        updatesTask = Task { [weak self] in
            for await _ in updates {
                let snapshot = await manager.snapshot()
                guard !Task.isCancelled, let self else { return }
                if !snapshot.text.isEmpty { self.liveTranscript = snapshot }
            }
        }
    }

    // Boundaries share the PCM queue. While finish drains the old recognizer,
    // the tap keeps buffering audio for the next one.
    private nonisolated func consume(_ stream: AsyncStream<Input>, initial: FluidSpeechSession, models: AsrModels) async {
        var current = initial
        for await event in stream {
            switch event {
            case .audio(let buffer, let capturedAt):
                await current.streamAudio(buffer, capturedAt: capturedAt)
            case let .boundary(start, mark):
                if let next = await rollSegment(models, at: start, marked: mark) {
                    current = next
                }
            }
        }
        await finishSegment()
    }

    private func rollSegment(_ models: AsrModels, at start: Int, marked: Bool) async -> FluidSpeechSession? {
        do {
            let next = try await makeManager(models)
            highlighted = marked
            await finishSegment()
            await attach(next, at: start)
            return next
        } catch {
            errorMessage = "Transcription paused. " + error.localizedDescription
            pause()
            return nil
        }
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
        await manager.cancel()
    }

    private func clearInterruption() {
        if let interruptionObserver { NotificationCenter.default.removeObserver(interruptionObserver) }
        interruptionObserver = nil
        interruptedID = nil
        pendingPause = nil
    }

    private func observeAudio(id: UUID) {
        let center = NotificationCenter.default
        // This observer must survive teardown of the interrupted engine, or the
        // matching .ended event is lost when the engine stops.
        interruptionObserver = center.addObserver(
            forName: AVAudioSession.interruptionNotification, object: nil, queue: .main
        ) { [weak self] note in
            let type = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt
            let options = note.userInfo?[AVAudioSessionInterruptionOptionKey] as? UInt ?? 0
            Task { @MainActor in
                guard let self else { return }
                if type == AVAudioSession.InterruptionType.began.rawValue {
                    guard self.captureID == id, !self.busy else { return }
                    self.errorMessage = "Microphone interrupted. Waiting for audio to return."
                    self.interruptedID = id
                    self.pendingPause = self.stop(review: false, interrupted: true)
                } else if type == AVAudioSession.InterruptionType.ended.rawValue {
                    guard self.interruptedID == id else { return }
                    await self.pendingPause?.value
                    guard self.interruptedID == id, self.phase == .paused, !self.suspended else { return }
                    self.clearInterruption()
                    if AVAudioSession.InterruptionOptions(rawValue: options).contains(.shouldResume) {
                        await self.resume()
                    } else {
                        self.errorMessage = "Audio interrupted. Tap Resume when ready."
                    }
                }
            }
        }
        let names = [AVAudioSession.routeChangeNotification, Notification.Name.AVAudioEngineConfigurationChange,
                     AVAudioSession.mediaServicesWereResetNotification]
        observers = names.map { name in
            center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                Task { @MainActor in
                    // Ignore output-only changes and allow interruption notifications to win.
                    try? await Task.sleep(for: .milliseconds(300))
                    guard let self, self.captureID == id, !self.busy, let engine = self.audioEngine else { return }
                    let reset = name == AVAudioSession.mediaServicesWereResetNotification
                    guard reset || !engine.isRunning || !AVAudioSession.sharedInstance().isInputAvailable else { return }
                    self.errorMessage = "Audio input changed. Tap Resume to reconnect."
                    await self.stop(review: false)?.value
                    // Media services reset requires explicit user action.
                    if !reset, !self.suspended, AVAudioSession.sharedInstance().isInputAvailable {
                        await self.resume()
                    }
                }
            }
        }
    }

    private func stopCapture() {
        captureID = nil
        if let startedAt {
            priorDuration += max(0, ProcessInfo.processInfo.systemUptime - startedAt)
            elapsedSeconds = Int(priorDuration)
            self.startedAt = nil
        }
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
        meter.reset()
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
                input.yield(.audio(copy, ProcessInfo.processInfo.systemUptime))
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
            lastSnippet: isPrivate ? "" : currentSnippet(),
            currentTitle: isPrivate ? "Private meeting" : String(title.prefix(96)),
            wouldRemoveHighlight: !(phase == .recording && !livePartial.isEmpty) && segments.last?.isHighlighted == true
        )
    }

    private func startLiveActivity() {
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        endLiveActivity()
        let attrs = MeetingActivityAttributes(title: "Meeting", session: UUID().uuidString)
        let content = ActivityContent(state: makeActivityState(), staleDate: Date().addingTimeInterval(180))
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
        await activity.update(ActivityContent(state: state, staleDate: state.isPaused ? nil : Date().addingTimeInterval(180)))
    }

    private nonisolated static func applyActivityEnd(id: String, state: MeetingActivityAttributes.ContentState) async {
        guard let activity = Activity<MeetingActivityAttributes>.activities.first(where: { $0.id == id }) else { return }
        await activity.end(ActivityContent(state: state, staleDate: nil), dismissalPolicy: .immediate)
    }
}
