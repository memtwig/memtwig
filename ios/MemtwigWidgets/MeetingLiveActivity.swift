import ActivityKit
import AppIntents
import SwiftUI
import WidgetKit

enum WidgetPalette {
    static let amber = Color(red: 232/255, green: 169/255, blue: 98/255)
    static let navy = Color(red: 27/255, green: 38/255, blue: 54/255)
    static let paper = Color(red: 246/255, green: 243/255, blue: 236/255)
    static let night = Color(red: 13/255, green: 16/255, blue: 21/255)
}

private typealias MeetingContext = ActivityViewContext<MeetingActivityAttributes>

private extension ActivityViewContext where Attributes == MeetingActivityAttributes {
    var status: String { isStale ? "Check meeting" : state.isPaused ? "Paused" : "Recording" }
    var glyph: String { isStale ? "exclamationmark.circle" : state.isPaused ? "pause.fill" : "waveform" }
    var accent: Color { state.isPaused && !isStale ? WidgetPalette.paper : WidgetPalette.amber }
    var heading: String {
        let title = (state.currentTitle ?? attributes.title).trimmingCharacters(in: .whitespacesAndNewlines)
        return title.isEmpty ? "Meeting" : title
    }
}

struct MeetingLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: MeetingActivityAttributes.self) { context in
            VStack(spacing: 12) {
                HStack(spacing: 10) {
                    Image(systemName: context.glyph)
                        .font(.system(size: 19, weight: .semibold))
                        .foregroundStyle(context.accent)
                        .frame(width: 40, height: 40)
                        .background(context.accent.opacity(0.14), in: Circle())
                        .accessibilityHidden(true)

                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 6) {
                            Text(context.status).foregroundStyle(context.accent)
                            HighlightCount(count: context.state.highlightCount)
                        }
                        .font(.caption.weight(.semibold))
                        Text(context.heading)
                            .font(.headline)
                            .privacySensitive()
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    MeetingTime(context: context)
                        .font(.system(.title2, design: .rounded, weight: .semibold))
                        .frame(width: 101, alignment: .trailing)
                }
                if !context.isStale, !context.state.lastSnippet.isEmpty {
                    Text(context.state.lastSnippet)
                        .font(.subheadline)
                        .foregroundStyle(WidgetPalette.paper.opacity(0.78))
                        .truncationMode(.head)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .privacySensitive()
                }
                MeetingControls(context: context)
            }
            .fontDesign(.rounded)
            .foregroundStyle(WidgetPalette.paper)
            .lineLimit(1)
            .dynamicTypeSize(...DynamicTypeSize.large)
            .padding(.horizontal, 16)
            .padding(.vertical, 14)
            .widgetURL(URL(string: "memtwig://meeting"))
            .activityBackgroundTint(WidgetPalette.navy)
            .activitySystemActionForegroundColor(WidgetPalette.paper)
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    Label(context.status, systemImage: context.glyph)
                        .foregroundStyle(context.accent)
                        .font(.caption.weight(.semibold))
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)
                }
                DynamicIslandExpandedRegion(.trailing) {
                    MeetingTime(context: context)
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(context.accent)
                        .frame(width: 78, alignment: .trailing)
                }
                DynamicIslandExpandedRegion(.bottom) {
                    VStack(spacing: 10) {
                        HStack {
                            Text(context.heading)
                                .privacySensitive()
                                .font(.subheadline.weight(.semibold))
                                .lineLimit(1)
                            Spacer(minLength: 4)
                            HighlightCount(count: context.state.highlightCount)
                                .font(.caption.weight(.semibold))
                        }
                        MeetingControls(context: context)
                    }
                    .padding(.top, 4)
                    .foregroundStyle(WidgetPalette.paper)
                }
            } compactLeading: {
                indicator(context)
            } compactTrailing: {
                MeetingTime(context: context)
                    .font(.system(size: 12, weight: .semibold, design: .rounded))
                    .foregroundStyle(context.accent)
                    .frame(width: 48, alignment: .trailing)
            } minimal: {
                indicator(context)
            }
            .widgetURL(URL(string: "memtwig://meeting"))
            .keylineTint(context.accent)
        }
    }

    private func indicator(_ context: MeetingContext) -> some View {
        Image(systemName: context.glyph)
            .font(.system(size: 14, weight: .semibold))
            .foregroundStyle(context.accent)
            .accessibilityLabel(context.status)
    }
}

private struct HighlightCount: View {
    let count: Int

    var body: some View {
        if count > 0 {
            Label("\(count)", systemImage: "star.fill")
                .foregroundStyle(WidgetPalette.amber)
                .monospacedDigit()
                .accessibilityLabel(count == 1 ? "One highlight" : "\(count) highlights")
        }
    }
}

private struct MeetingTime: View {
    let context: MeetingContext

    var body: some View {
        Group {
            if context.isStale {
                Text("—").accessibilityLabel("Duration unavailable")
            } else if context.state.isPaused {
                let elapsed = max(0, context.state.elapsedSeconds)
                let hours = elapsed / 3600
                let minutes = (elapsed / 60) % 60
                let seconds = elapsed % 60
                Text(hours > 0 ? String(format: "%d:%02d:%02d", hours, minutes, seconds)
                               : String(format: "%d:%02d", minutes, seconds))
            } else {
                Text(context.state.timerStart, style: .timer)
            }
        }
        .multilineTextAlignment(.trailing)
        .monospacedDigit()
        .lineLimit(1)
        .minimumScaleFactor(0.74)
    }
}

private struct MeetingControls: View {
    let context: MeetingContext

    var body: some View {
        let session = context.attributes.session
        HStack(spacing: 10) {
            if context.isStale {
                // A stale timer must never imply that the microphone is still active.
                Link(destination: URL(string: "memtwig://meeting")!) {
                    action("Open meeting", "arrow.up.right", primary: true)
                }
            } else {
                if context.state.isPaused {
                    Button(intent: ResumeMeetingIntent(session: session)) {
                        action("Resume", "play.fill", primary: true)
                    }
                } else {
                    Button(intent: MeetingControlIntent(session: session)) {
                        action("Pause", "pause.fill", primary: true)
                    }
                }
                let marked = context.state.wouldRemoveHighlight == true
                Button(intent: MeetingControlIntent(session: session, highlight: true)) {
                    action(marked ? "Unmark" : "Highlight", marked ? "star.slash" : "star.fill", primary: false)
                }
            }
        }
        .buttonStyle(.plain)
        .font(.system(.subheadline, design: .rounded, weight: .semibold))
        .lineLimit(1)
        .minimumScaleFactor(0.8)
    }

    private func action(_ title: String, _ symbol: String, primary: Bool) -> some View {
        HStack(spacing: 7) {
            Image(systemName: symbol).accessibilityHidden(true)
            Text(title)
        }
        .foregroundStyle(primary ? WidgetPalette.navy : WidgetPalette.paper)
        .frame(maxWidth: .infinity, minHeight: 44)
        .background(primary ? WidgetPalette.amber : .white.opacity(0.13), in: Capsule())
        .contentShape(Capsule())
    }
}
