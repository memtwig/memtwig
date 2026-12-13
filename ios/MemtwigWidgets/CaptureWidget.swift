import AppIntents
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
    }
}

private struct CaptureActions: View {
    @Environment(\.widgetFamily) private var family
    @Environment(\.colorScheme) private var scheme
    private let amber = Color(red: 232/255, green: 169/255, blue: 98/255)
    private let navy = Color(red: 27/255, green: 38/255, blue: 54/255)
    private let paper = Color(red: 246/255, green: 243/255, blue: 236/255)
    private var small: Bool { family == .systemSmall }

    var body: some View {
        VStack(alignment: .leading, spacing: small ? 5 : 12) {
            Label("Memtwig", systemImage: "leaf.fill")
                .font(.system(.subheadline, design: .rounded, weight: .bold))
            let layout = small ? AnyLayout(VStackLayout(spacing: 4)) : AnyLayout(HStackLayout(spacing: 8))
            layout {
                Button(intent: NewNoteIntent()) { action("New Note", "square.and.pencil") }
                Button(intent: VoiceNoteIntent()) { action("Voice Note", "mic.fill") }
                Button(intent: MeetingIntent()) { action("Meeting", "waveform") }
            }
            .buttonStyle(.plain)
        }
        .foregroundStyle(scheme == .dark ? paper : navy)
        .containerBackground(for: .widget) {
            scheme == .dark ? Color(red: 13/255, green: 16/255, blue: 21/255) : paper
        }
    }

    private func action(_ title: String, _ symbol: String) -> some View {
        let layout = small ? AnyLayout(HStackLayout(spacing: 7)) : AnyLayout(VStackLayout(spacing: 8))
        return layout {
            Image(systemName: symbol)
                .font(small ? .caption : .headline)
                .frame(width: small ? 22 : 36, height: small ? 22 : 36)
                .foregroundStyle(navy)
                .background(amber, in: Circle())
            Text(title)
                .font(.system(.caption, design: .rounded, weight: .semibold))
                .lineLimit(1).minimumScaleFactor(0.8)
        }
        .padding(.horizontal, 5)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: small ? .leading : .center)
        .background((scheme == .dark ? paper : navy).opacity(0.07), in: RoundedRectangle(cornerRadius: 16))
        .contentShape(Rectangle())
    }
}
