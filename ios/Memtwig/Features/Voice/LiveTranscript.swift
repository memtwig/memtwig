import FluidAudio
import Foundation

extension SlidingWindowAsrConfig {
    // FluidAudio waits for chunk + right context before emitting the first update.
    // Keep the 2s of history and advance in multiples of Parakeet's 80ms frames.
    static let liveCapture = SlidingWindowAsrConfig(
        chunkSeconds: 0.48,
        hypothesisChunkSeconds: 0.24,
        leftContextSeconds: 2,
        rightContextSeconds: 0.24
    )
}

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

    init(_ update: SlidingWindowTranscriptionUpdate, prefix: String = "") {
        self.init(prefix: prefix, confirmed: update.confirmedTranscript, volatile: update.volatileTranscript)
    }

    // Promotion from volatile to confirmed must never replay the entrance.
    func stablePrefix(after previous: String) -> String {
        let common = text.commonPrefix(with: previous)
        return common.count > confirmed.count ? common : confirmed
    }
}
