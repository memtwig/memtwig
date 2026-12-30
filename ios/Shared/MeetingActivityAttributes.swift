import ActivityKit
import Foundation

struct MeetingActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable {
        var isPaused: Bool
        var elapsedSeconds: Int
        var timerStart: Date
        var highlightCount: Int
        var lastSnippet: String
        var currentTitle: String? = nil
        var wouldRemoveHighlight: Bool? = nil
    }

    var title: String
    var session: String
}
