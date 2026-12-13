import AppIntents
import Foundation

enum MeetingCommand: Sendable {
    case pause, resume, highlight

    // Both system intents execute in the app process. The extension only
    // constructs them and never links the audio engine.
    @MainActor static var send: (@MainActor (String, MeetingCommand) async -> Void)?
}

struct MeetingControlIntent: LiveActivityIntent {
    static var title: LocalizedStringResource { "Control Meeting" }
    static var isDiscoverable: Bool { false }

    @Parameter(title: "Meeting ID") var session: String
    @Parameter(title: "Highlight") var highlight: Bool

    init() {}

    init(session: String, highlight: Bool = false) {
        self.session = session
        self.highlight = highlight
    }

    @MainActor
    func perform() async throws -> some IntentResult {
        await MeetingCommand.send?(session, highlight ? .highlight : .pause)
        return .result()
    }
}

// Resuming reactivates the microphone while the phone may still be locked.
struct ResumeMeetingIntent: AudioRecordingIntent {
    static var title: LocalizedStringResource { "Resume Meeting" }
    static var isDiscoverable: Bool { false }

    @Parameter(title: "Meeting ID") var session: String

    init() {}

    init(session: String) {
        self.session = session
    }

    @MainActor
    func perform() async throws -> some IntentResult {
        await MeetingCommand.send?(session, .resume)
        return .result()
    }
}
