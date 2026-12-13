import Foundation
import AppIntents
import Observation

enum CaptureDestination: String, Sendable {
    case note, voice, meeting
}

// Keep the destination until the signed-in scene is ready, including cold launches.
@MainActor @Observable
final class CaptureRouter {
    static let shared = CaptureRouter()
    var pending: CaptureDestination?
}

struct NewNoteIntent: AppIntent {
    static var title: LocalizedStringResource { "New Note" }
    static var supportedModes: IntentModes { .foreground }

    @MainActor
    func perform() async throws -> some IntentResult {
        CaptureRouter.shared.pending = .note
        return .result()
    }
}

struct VoiceNoteIntent: AppIntent {
    static var title: LocalizedStringResource { "Voice Note" }
    static var supportedModes: IntentModes { .foreground }

    @MainActor
    func perform() async throws -> some IntentResult {
        CaptureRouter.shared.pending = .voice
        return .result()
    }
}

struct MeetingIntent: AppIntent {
    static var title: LocalizedStringResource { "Meeting" }
    static var supportedModes: IntentModes { .foreground }

    @MainActor
    func perform() async throws -> some IntentResult {
        CaptureRouter.shared.pending = .meeting
        return .result()
    }
}
