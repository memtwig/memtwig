import AppIntents

struct MemtwigShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: NewNoteIntent(), phrases: ["Create a note in \(.applicationName)"],
                    shortTitle: "New Note", systemImageName: "square.and.pencil")
        AppShortcut(intent: VoiceNoteIntent(), phrases: ["Record a voice note in \(.applicationName)"],
                    shortTitle: "Voice Note", systemImageName: "mic.fill")
        AppShortcut(intent: MeetingIntent(), phrases: ["Start a meeting in \(.applicationName)"],
                    shortTitle: "Meeting", systemImageName: "waveform")
    }
}
