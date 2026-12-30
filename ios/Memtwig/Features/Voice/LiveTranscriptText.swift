import SwiftUI
import os

struct LiveTranscriptText: View {
    let transcript: LiveTranscript
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var displayed = ""
    @State private var stable = ""

    var body: some View {
        if reduceMotion {
            Text(verbatim: transcript.text)
        } else {
            let prefix = Text(verbatim: stable)
            let incoming = Text(verbatim: String(displayed.dropFirst(stable.count)))
                .customAttribute(Incoming())
            Text("\(prefix)\(incoming)")
                .keyframeAnimator(initialValue: CGFloat(1), trigger: displayed) { content, progress in
                    content.textRenderer(Reveal(progress: progress))
                } keyframes: { _ in
                    MoveKeyframe(CGFloat.zero)
                    CubicKeyframe(CGFloat(1), duration: 0.28)
                }
                .onChange(of: transcript, initial: true) { _, value in
                    stable = value.stablePrefix(after: displayed)
                    displayed = value.text
                }
        }
    }

    private struct Incoming: TextAttribute {}

    private struct Reveal: TextRenderer {
        let progress: CGFloat

        func draw(layout: Text.Layout, in context: inout GraphicsContext) {
            for line in layout {
                for run in line {
                    var copy = context
                    if run[Incoming.self] != nil && progress < 1 {
                        copy.opacity = Double(progress)
                        copy.translateBy(x: 0, y: 4 * (1 - progress))
                        copy.addFilter(.blur(radius: 6 * (1 - progress)))
                    }
                    copy.draw(run)
                }
            }
        }
    }
}


/// Only coalesce display peaks. PCM always travels through a separate ordered queue.
final class VoiceLevelMeter: Sendable {
    private let peak = OSAllocatedUnfairLock(initialState: CGFloat.zero)

    func feed(_ value: CGFloat) {
        _ = peak.withLockIfAvailable { $0 = max($0, value) }
    }

    func reset() { peak.withLock { $0 = .zero } }

    func read() -> CGFloat {
        let rms = peak.withLock { rms in
            defer { rms = 0 }
            return rms
        }
        let db = 20 * log10f(max(0.000001, Float(rms)))
        return min(1, max(0.1, CGFloat((db + 52) / 40)))
    }
}

/// Keep waveform redraws independent of transcript, toolbar and meeting history.
struct VoiceWaveform: View {
    let meter: VoiceLevelMeter
    let active: Bool
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var levels = Array(repeating: CGFloat(0.14), count: 28)
    private var running: Bool { active && scenePhase == .active }

    var body: some View {
        GeometryReader { geometry in
            HStack(spacing: 4) {
                ForEach(levels.indices, id: \.self) { i in
                    let center = abs(i - levels.count / 2) < 6
                    Capsule()
                        .fill(active ? (center ? Color.mtCTA : Color.mtInk.opacity(0.28)) : Color.mtInk3.opacity(0.25))
                        .frame(width: 4, height: max(5, levels[i] * (geometry.size.height - 4)))
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .animation(reduceMotion ? nil : .linear(duration: 0.085), value: levels)
        }
        .accessibilityHidden(true)
        .task(id: running) {
            meter.reset()
            levels = Array(repeating: 0.14, count: 28)
            guard running else { return }
            while !Task.isCancelled {
                do { try await Task.sleep(for: .milliseconds(80)) } catch { break }
                let previous = levels.last ?? 0.14
                let target = meter.read()
                let next = previous + (target - previous) * (target > previous ? 0.8 : 0.42)
                levels = levels.dropFirst() + [next]
            }
        }
    }
}
