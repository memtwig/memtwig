import SwiftUI
import WidgetKit

private struct CaptureEntry: TimelineEntry {
    let date = Date()
}

private struct CaptureProvider: TimelineProvider {
    func placeholder(in context: Context) -> CaptureEntry { CaptureEntry() }

    func getSnapshot(in context: Context, completion: @escaping (CaptureEntry) -> Void) {
        completion(CaptureEntry())
    }

    func getTimeline(in context: Context, completion: @escaping (Timeline<CaptureEntry>) -> Void) {
        completion(Timeline(entries: [CaptureEntry()], policy: .never))
    }
}

struct CaptureWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "MemtwigCapture", provider: CaptureProvider()) { _ in
            CaptureActions()
        }
        .configurationDisplayName("Quick Capture")
        .description("Write a note, record a voice note, or start a meeting.")
        .supportedFamilies([.systemSmall, .systemMedium])
        .contentMarginsDisabled()
    }
}

private struct CaptureActions: View {
    @Environment(\.widgetFamily) private var family
    @Environment(\.colorScheme) private var scheme
    @Environment(\.widgetRenderingMode) private var renderingMode
    private var small: Bool { family == .systemSmall }
    private var ink: Color { scheme == .dark ? WidgetPalette.paper : WidgetPalette.navy }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            if !small {
                Label("Orbit Atlas", systemImage: "circle.circle.fill")
                    .font(.system(.subheadline, design: .rounded, weight: .bold))
                    .padding(.leading, 5)
            }
            let layout = small ? AnyLayout(VStackLayout(spacing: 4)) : AnyLayout(HStackLayout(spacing: 8))
            layout {
                action("New Note", "square.and.pencil", .note)
                action("Voice Note", "mic.fill", .voice)
                action("Meeting", "waveform", .meeting)
            }
        }
        .buttonStyle(.plain)
        .padding(small ? 9 : 14)
        .foregroundStyle(ink)
        .containerBackground(for: .widget) {
            scheme == .dark ? WidgetPalette.night : WidgetPalette.paper
        }
    }

    // Deep links reach the main scene even when only the widget process is alive.
    private func action(_ title: String, _ symbol: String, _ destination: CaptureDestination) -> some View {
        let layout = small ? AnyLayout(HStackLayout(spacing: 9)) : AnyLayout(VStackLayout(spacing: 8))
        return Link(destination: URL(string: "memtwig://capture/\(destination.rawValue)")!) {
            layout {
                Image(systemName: symbol)
                    .font(small ? .subheadline.weight(.semibold) : .headline)
                    .frame(width: small ? 27 : 36, height: small ? 27 : 36)
                    .foregroundStyle(renderingMode == .fullColor ? WidgetPalette.navy : ink)
                    .background(renderingMode == .fullColor ? WidgetPalette.amber : ink.opacity(0.13), in: Circle())
                    .widgetAccentable()
                Text(title)
                    .font(.system(small ? .subheadline : .caption, design: .rounded, weight: .semibold))
                    .lineLimit(1).minimumScaleFactor(0.75)
            }
            .padding(.horizontal, small ? 7 : 4)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: small ? .leading : .center)
            .background(ink.opacity(0.07), in: RoundedRectangle(cornerRadius: 18))
            .contentShape(Rectangle())
        }
        .accessibilityLabel(title)
    }
}
