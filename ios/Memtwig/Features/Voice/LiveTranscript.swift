import FluidAudio
import Foundation

struct LiveTranscript: Equatable {
    let confirmed: String
    let text: String

    init(prefix: String = "", confirmed: String = "", volatile: String = "") {
        func join(_ parts: String...) -> String {
            parts.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                .filter { !$0.isEmpty }.joined(separator: " ")
        }
        self.confirmed = join(prefix, confirmed)
        text = join(self.confirmed, volatile)
    }

    // Promotion from volatile to confirmed must never replay the entrance.
    func stablePrefix(after previous: String) -> String {
        let common = text.commonPrefix(with: previous)
        return common.count > confirmed.count ? common : confirmed
    }
}
