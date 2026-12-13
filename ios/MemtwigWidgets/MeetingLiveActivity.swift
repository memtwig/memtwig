import ActivityKit
import AppIntents
import SwiftUI
import WidgetKit

struct MeetingLiveActivity: Widget {
    private let amber = Color(red: 232 / 255, green: 169 / 255, blue: 98 / 255)
    private let navy = Color(red: 27 / 255, green: 38 / 255, blue: 54 / 255)

    var body: some WidgetConfiguration {
        ActivityConfiguration(for: MeetingActivityAttributes.self) { context in
            // Lock Screen / StandBy Live Activity banner
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 10) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .fill(navy)
                            .frame(width: 30, height: 30)
                        Image(systemName: context.state.isPaused ? "pause.fill" : "waveform")
                            .font(.system(size: 13, weight: .bold))
                            .foregroundStyle(amber)
                    }

                    VStack(alignment: .leading, spacing: 1) {
                        Text(context.attributes.title)
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .lineLimit(1)
                        Text(context.state.isPaused ? "Paused" : "Listening in background")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }

                    Spacer(minLength: 8)

                    VStack(alignment: .trailing, spacing: 2) {
                        if context.state.isPaused {
                            Text(Self.formatDuration(context.state.elapsedSeconds))
                                .font(.system(.headline, design: .rounded, weight: .semibold))
                                .monospacedDigit()
                        } else {
                            Text(context.state.timerStart, style: .timer)
                                .font(.system(.headline, design: .rounded, weight: .semibold))
                                .monospacedDigit()
                                .multilineTextAlignment(.trailing)
                                .frame(minWidth: 52, alignment: .trailing)
                        }

                        if context.state.highlightCount > 0 {
                            Label("\(context.state.highlightCount)", systemImage: "star.fill")
                                .font(.caption2.weight(.semibold))
                                .foregroundStyle(amber)
                        }
                    }
                }

                if !context.state.lastSnippet.isEmpty {
                    Text(context.state.lastSnippet)
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                MeetingControls(session: context.attributes.session, paused: context.state.isPaused)
            }
            .fontDesign(.rounded)
            .padding(12)
            .widgetURL(URL(string: "memtwig://meeting"))
            .activityBackgroundTint(Color.black.opacity(0.72))
            .activitySystemActionForegroundColor(amber)

        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    HStack(spacing: 6) {
                        Circle()
                            .fill(context.state.isPaused ? Color.secondary : amber)
                            .frame(width: 8, height: 8)
                        Text(context.attributes.title)
                            .font(.system(.caption, design: .rounded, weight: .semibold))
                            .lineLimit(1)
                    }
                }

                DynamicIslandExpandedRegion(.trailing) {
                    if context.state.isPaused {
                        Text(Self.formatDuration(context.state.elapsedSeconds))
                            .font(.system(.caption, design: .rounded, weight: .semibold))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                    } else {
                        Text(context.state.timerStart, style: .timer)
                            .font(.system(.caption, design: .rounded, weight: .semibold))
                            .monospacedDigit()
                            .foregroundStyle(amber)
                            .frame(maxWidth: 54, alignment: .trailing)
                    }
                }

                DynamicIslandExpandedRegion(.bottom) {
                    VStack(spacing: 6) {
                        HStack(spacing: 10) {
                            Text(context.state.lastSnippet.isEmpty
                                 ? (context.state.isPaused ? "Meeting paused" : "Recording transcript on-device…")
                                 : context.state.lastSnippet)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                            Spacer(minLength: 4)
                            if context.state.highlightCount > 0 {
                                Label("\(context.state.highlightCount)", systemImage: "star.fill")
                                    .font(.caption2.weight(.semibold))
                                    .foregroundStyle(amber)
                            }
                        }
                        .padding(.top, 4)
                        MeetingControls(session: context.attributes.session, paused: context.state.isPaused)
                    }
                }
            } compactLeading: {
                Image(systemName: context.state.isPaused ? "pause.fill" : "waveform")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(context.state.isPaused ? Color.secondary : amber)
            } compactTrailing: {
                if context.state.isPaused {
                    Text(Self.formatDuration(context.state.elapsedSeconds))
                        .font(.system(.caption2, design: .rounded, weight: .semibold))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                } else {
                    Text(context.state.timerStart, style: .timer)
                        .font(.system(.caption2, design: .rounded, weight: .semibold))
                        .monospacedDigit()
                        .foregroundStyle(amber)
                        .frame(maxWidth: 42, alignment: .trailing)
                }
            } minimal: {
                Image(systemName: context.state.isPaused ? "pause.fill" : "waveform")
                    .font(.system(size: 12, weight: .bold))
                    .foregroundStyle(context.state.isPaused ? Color.secondary : amber)
            }
            .widgetURL(URL(string: "memtwig://meeting"))
            .keylineTint(amber)
        }
    }

    private static func formatDuration(_ seconds: Int) -> String {
        let m = seconds / 60
        let s = seconds % 60
        return String(format: "%d:%02d", m, s)
    }
}

private struct MeetingControls: View {
    let session: String
    let paused: Bool

    var body: some View {
        HStack(spacing: 10) {
            if paused {
                Button(intent: ResumeMeetingIntent(session: session)) {
                    Label("Resume", systemImage: "play.fill").frame(maxWidth: .infinity)
                }
            } else {
                Button(intent: MeetingControlIntent(session: session)) {
                    Label("Pause", systemImage: "pause.fill").frame(maxWidth: .infinity)
                }
            }
            Button(intent: MeetingControlIntent(session: session, highlight: true)) {
                Label("Highlight", systemImage: "star.fill").frame(maxWidth: .infinity)
            }
            .tint(Color(red: 232/255, green: 169/255, blue: 98/255))
        }
        .buttonStyle(.glass)
        .font(.system(.subheadline, design: .rounded, weight: .semibold))
        .lineLimit(1)
        .minimumScaleFactor(0.8)
    }
}
