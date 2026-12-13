import ActivityKit
import AVFoundation
import Foundation
import Observation
import Speech

struct MeetingSegment: Identifiable, Equatable, Sendable {
    let id = UUID()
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
    var title: String = MeetingRecorder.defaultTitle()
    var language: SpeechTranscriber.Language = .en
    var segments: [MeetingSegment] = []
    var livePartial = ""
    var elapsedSeconds = 0
    var levels: [CGFloat] = Array(repeating: 0.14, count: 28)
    var errorMessage: String?

    private var audioEngine: AVAudioEngine?
    private var recognitionRequest: SFSpeechAudioBufferRecognitionRequest?
    private var recognitionTask: SFSpeechRecognitionTask?
    private var timerTask: Task<Void, Never>?
    private var segmentRollTask: Task<Void, Never>?
    private var currentSegmentStartSeconds = 0
    private var lastActivitySyncSeconds = 0
    private var liveActivityID: String?

    private static let langKey = "memtwig.voiceLanguage"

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

    init() {
        if let saved = UserDefaults.standard.string(forKey: Self.langKey),
           let parsed = SpeechTranscriber.Language(rawValue: saved)
        {
            language = parsed
        }
    }

    static func defaultTitle() -> String {
        let df = DateFormatter()
        df.locale = Locale(identifier: "en_US")
        df.dateFormat = "EEE HH:mm"
        return "Meeting · \(df.string(from: Date()))"
    }

    func setLanguage(_ newLang: SpeechTranscriber.Language) {
        guard language != newLang else { return }
        language = newLang
        UserDefaults.standard.set(newLang.rawValue, forKey: Self.langKey)
        if phase == .recording {
            commitLivePartial()
            restartRecognitionSegment()
        }
    }

    func startNewMeeting() async {
        errorMessage = nil
        title = Self.defaultTitle()
        segments = []
        livePartial = ""
        elapsedSeconds = 0
        currentSegmentStartSeconds = 0
        lastActivitySyncSeconds = 0

        let speechOK = await Self.requestSpeechAuthorization()
        guard speechOK else {
            phase = .permissionDenied("Enable Speech Recognition in Settings to transcribe meetings.")
            return
        }

        let micOK = await Self.requestMicAuthorization()
        guard micOK else {
            phase = .permissionDenied("Enable Microphone access in Settings to record meetings.")
            return
        }

        await startAudioAndRecognition()
        startLiveActivity()
    }

    func pause() {
        guard phase == .recording else { return }
        commitLivePartial()
        stopAudioAndRecognition()
        phase = .paused
        Haptics.light()
        updateLiveActivity()
    }

    func resume() async {
        guard phase == .paused else { return }
        await startAudioAndRecognition()
        updateLiveActivity()
    }

    func markHighlight() {
        Haptics.medium()
        let partial = livePartial.trimmingCharacters(in: .whitespacesAndNewlines)
        if !partial.isEmpty {
            segments.append(MeetingSegment(elapsedSeconds: currentSegmentStartSeconds, text: partial, isHighlighted: true))
            livePartial = ""
            restartRecognitionSegment()
        } else if !segments.isEmpty {
            segments[segments.count - 1].isHighlighted.toggle()
        } else {
            segments.append(MeetingSegment(elapsedSeconds: elapsedSeconds, text: "Key moment marked", isHighlighted: true))
        }
        updateLiveActivity()
    }

    func endMeeting() {
        commitLivePartial()
        stopAudioAndRecognition()
        endLiveActivity()
        Haptics.medium()
        phase = .review
    }

    func discard() {
        stopAudioAndRecognition()
        endLiveActivity()
        segments = []
        livePartial = ""
        elapsedSeconds = 0
        phase = .idle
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
        stopAudioAndRecognition()
        errorMessage = nil

        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(
                .playAndRecord,
                mode: .measurement,
                options: [.defaultToSpeaker, .allowBluetoothHFP, .mixWithOthers]
            )
            try session.setActive(true, options: .notifyOthersOnDeactivation)

            let engine = AVAudioEngine()
            self.audioEngine = engine
            startRecognitionTask(on: engine)

            engine.prepare()
            try engine.start()

            phase = .recording
            Haptics.light()

            timerTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(1))
                    guard !Task.isCancelled, let self else { break }
                    self.elapsedSeconds += 1
                    if self.elapsedSeconds - self.lastActivitySyncSeconds >= 10 {
                        self.lastActivitySyncSeconds = self.elapsedSeconds
                        self.updateLiveActivity()
                    }
                }
            }

            // Roll speech recognition task every 48s so meetings run seamlessly for 60+ minutes
            segmentRollTask = Task { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(48))
                    guard !Task.isCancelled, let self, self.phase == .recording else { break }
                    self.commitLivePartial()
                    self.restartRecognitionSegment()
                }
            }
        } catch {
            errorMessage = error.localizedDescription
            stopAudioAndRecognition()
            phase = .review
        }
    }

    private func startRecognitionTask(on engine: AVAudioEngine) {
        let locale = Locale(identifier: language.localeIdentifier)
        guard let recognizer = SFSpeechRecognizer(locale: locale), recognizer.isAvailable else {
            errorMessage = "Speech recognition unavailable for \(language.rawValue)."
            return
        }

        let request = SFSpeechAudioBufferRecognitionRequest()
        request.shouldReportPartialResults = true
        if recognizer.supportsOnDeviceRecognition {
            request.requiresOnDeviceRecognition = true
        }
        self.recognitionRequest = request
        self.currentSegmentStartSeconds = elapsedSeconds

        // Install audio tap & start recognition in nonisolated helpers so Swift 6
        // never injects MainActor executor assertions on CoreAudio/Speech threads.
        Self.installAudioTap(on: engine, request: request) { [weak self] rms in
            Task { @MainActor [weak self] in
                self?.pushLevel(rms)
            }
        }

        recognitionTask = Self.beginRecognitionTask(recognizer: recognizer, request: request) { [weak self] text, isFinal, hadError in
            Task { @MainActor [weak self] in
                guard let self, self.phase == .recording else { return }
                if let text, !text.isEmpty {
                    self.livePartial = text
                }
                if isFinal || hadError {
                    self.commitLivePartial()
                    if self.phase == .recording {
                        self.restartRecognitionSegment()
                    }
                }
            }
        }
    }

    private func restartRecognitionSegment() {
        recognitionRequest?.endAudio()
        recognitionRequest = nil
        recognitionTask?.cancel()
        recognitionTask = nil
        if let engine = audioEngine, engine.isRunning {
            startRecognitionTask(on: engine)
        }
    }

    private func commitLivePartial() {
        let trimmed = livePartial.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        segments.append(MeetingSegment(elapsedSeconds: currentSegmentStartSeconds, text: trimmed))
        livePartial = ""
        updateLiveActivity()
    }

    private func stopAudioAndRecognition() {
        timerTask?.cancel()
        timerTask = nil
        segmentRollTask?.cancel()
        segmentRollTask = nil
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

    // MARK: - ActivityKit Live Activity

    private func currentSnippet() -> String {
        let p = livePartial.trimmingCharacters(in: .whitespacesAndNewlines)
        if !p.isEmpty { return String(p.suffix(120)) }
        return segments.last?.text ?? ""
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
        let attrs = MeetingActivityAttributes(title: title)
        let content = ActivityContent(state: makeActivityState(), staleDate: nil)
        if let created = try? Activity.request(attributes: attrs, content: content, pushType: nil) {
            liveActivityID = created.id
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
        let state = makeActivityState()
        Task.detached {
            await Self.applyActivityEnd(id: id, state: state)
        }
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
            guard let ch = buffer.floatChannelData?[0] else { return }
            let count = Int(buffer.frameLength)
            guard count > 0 else { return }
            var sum: Float = 0
            var i = 0
            while i < count {
                let s = ch[i]
                sum += s * s
                i += 4
            }
            onLevel(CGFloat(sqrt(sum / Float(max(1, count / 4)))))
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

    private nonisolated static func applyActivityUpdate(id: String, state: MeetingActivityAttributes.ContentState) async {
        guard let activity = Activity<MeetingActivityAttributes>.activities.first(where: { $0.id == id }) else { return }
        await activity.update(ActivityContent(state: state, staleDate: nil))
    }

    private nonisolated static func applyActivityEnd(id: String, state: MeetingActivityAttributes.ContentState) async {
        guard let activity = Activity<MeetingActivityAttributes>.activities.first(where: { $0.id == id }) else { return }
        await activity.end(ActivityContent(state: state, staleDate: nil), dismissalPolicy: .immediate)
    }
}

private final class MeetingAudioSink: @unchecked Sendable {
    private let request: SFSpeechAudioBufferRecognitionRequest
    private let onLevel: @Sendable (CGFloat) -> Void

    init(request: SFSpeechAudioBufferRecognitionRequest, onLevel: @escaping @Sendable (CGFloat) -> Void) {
        self.request = request
        self.onLevel = onLevel
    }

    func handle(_ buffer: AVAudioPCMBuffer) {
        request.append(buffer)
        guard let ch = buffer.floatChannelData?[0] else { return }
        let count = Int(buffer.frameLength)
        guard count > 0 else { return }
        var sum: Float = 0
        var i = 0
        while i < count {
            let s = ch[i]
            sum += s * s
            i += 4
        }
        onLevel(CGFloat(sqrt(sum / Float(max(1, count / 4)))))
    }
}
