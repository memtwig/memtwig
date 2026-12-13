import SwiftUI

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
