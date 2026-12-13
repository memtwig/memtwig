import SwiftUI
import UIKit

struct VoiceNoteSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @Environment(\.colorScheme) private var colorScheme

    let onSavedNote: (String) -> Void

    enum Destination: String, CaseIterable, Identifiable {
        case note = "Note"
        case episode = "Episode"

        var id: String { rawValue }
    }

    @State private var transcriber = SpeechTranscriber()
    private var parakeet: ParakeetModelManager { ParakeetModelManager.shared }
    @State private var destination: Destination = .note
    @State private var didChooseDestinationManually = false
    @State private var isPrivate = false
    @State private var isSaving = false
    @State private var saveError: String?

    private var cleanText: String {
        transcriber.transcript.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var byteCount: Int {
        cleanText.replacingOccurrences(of: "\n", with: " ").utf8.count
    }

    private var derivedTitle: String {
        let firstSentence = cleanText
            .components(separatedBy: CharacterSet(charactersIn: ".!?\n"))
            .first?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let base = firstSentence.isEmpty ? cleanText : firstSentence
        return String(base.prefix(56)).trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var formattedTimer: String {
        let m = transcriber.elapsedSeconds / 60
        let s = transcriber.elapsedSeconds % 60
        return String(format: "%d:%02d", m, s)
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if !parakeet.isReady {
                    ParakeetDownloadCard(manager: parakeet) {
                        Task { await transcriber.start(appending: false) }
                    }
                } else {
                    switch transcriber.state {
                    case let .permissionDenied(message):
                        permissionView(message: message)

                    case .idle, .recording:
                        listeningView

                    case .review:
                        reviewView
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color.mtPaper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") {
                        transcriber.cancel()
                        dismiss()
                    }
                    .foregroundStyle(Color.mtInk2)
                }

                ToolbarItem(placement: .topBarTrailing) {
                    HStack(spacing: 8) {
                        if transcriber.state == .recording {
                            Text(formattedTimer)
                                .font(.system(.caption, design: .rounded, weight: .semibold))
                                .monospacedDigit()
                                .foregroundStyle(Color.mtInk2)
                        }

                        // Discrete EN / IT switcher
                        HStack(spacing: 2) {
                            ForEach(SpeechTranscriber.Language.allCases) { lang in
                                Button {
                                    Haptics.light()
                                    transcriber.setLanguage(lang)
                                } label: {
                                    Text(lang.rawValue)
                                        .font(.system(.caption2, design: .rounded, weight: .bold))
                                        .foregroundStyle(transcriber.language == lang ? Color.mtSurface : Color.mtInk2)
                                        .padding(.horizontal, 8)
                                        .padding(.vertical, 4)
                                        .background(
                                            Capsule().fill(transcriber.language == lang ? Color.mtInk : Color.clear)
                                        )
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(3)
                        .background(Color.mtPill, in: Capsule())
                    }
                }
            }
            .task {
                if parakeet.isReady {
                    await transcriber.start(appending: false)
                }
            }
            .onDisappear {
                if transcriber.state == .recording {
                    transcriber.cancel()
                }
            }
            .onChange(of: transcriber.state) { _, newState in
                if newState == .review && !didChooseDestinationManually {
                    // Suggest Episode automatically for short single-thought captures (<= 220 bytes)
                    destination = (byteCount > 0 && byteCount <= 220 && !cleanText.contains("\n")) ? .episode : .note
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    // MARK: - Listening View

    private var listeningView: some View {
        VStack(spacing: 20) {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if cleanText.isEmpty {
                        Text("Listening…")
                            .font(.system(size: 24, weight: .medium, design: .rounded))
                            .foregroundStyle(Color.mtInk3)
                    } else {
                        Text(transcriber.transcript)
                            .font(.system(size: 21, weight: .regular, design: .default))
                            .foregroundStyle(Color.mtInk)
                            .lineSpacing(4)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, MTSpace.screen)
                .padding(.top, 16)
            }

            Spacer(minLength: 8)

            // Live organic waveform driven by real microphone RMS levels
            HStack(alignment: .center, spacing: 4) {
                ForEach(Array(transcriber.levels.enumerated()), id: \.offset) { idx, level in
                    let isCenter = abs(idx - transcriber.levels.count / 2) < 6
                    Capsule()
                        .fill(isCenter ? Color.mtCTA : Color.mtInk.opacity(0.28))
                        .frame(width: 4, height: max(6, level * 46))
                        .animation(.easeOut(duration: 0.09), value: level)
                }
            }
            .frame(height: 50)
            .padding(.horizontal, MTSpace.screen)

            // Tactile Stop control
            Button {
                transcriber.stop()
            } label: {
                ZStack {
                    Circle()
                        .fill(Color.mtCTA)
                        .frame(width: 68, height: 68)
                        .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.14), radius: 14, y: 6)
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(Color.mtCTAInk)
                        .frame(width: 22, height: 22)
                }
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Stop recording")
            .padding(.bottom, 26)
        }
    }

    // MARK: - Review & Save View

    private var reviewView: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    // Destination pills + Private lock
                    HStack(spacing: 8) {
                        ForEach(Destination.allCases) { dest in
                            let selected = destination == dest
                            Button {
                                Haptics.light()
                                didChooseDestinationManually = true
                                withAnimation(.snappy(duration: 0.2)) {
                                    destination = dest
                                }
                            } label: {
                                Text(dest.rawValue)
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(selected ? Color.mtSurface : Color.mtInk2)
                                    .padding(.horizontal, 16)
                                    .frame(height: 36)
                                    .background(Capsule().fill(selected ? Color.mtInk : Color.mtPill))
                            }
                            .buttonStyle(.plain)
                        }

                        if destination == .note {
                            Button {
                                Haptics.light()
                                withAnimation(.snappy(duration: 0.2)) {
                                    isPrivate.toggle()
                                }
                            } label: {
                                Label("Private", systemImage: isPrivate ? "lock.fill" : "lock.open")
                                    .font(.system(.caption, design: .rounded, weight: .semibold))
                                    .foregroundStyle(isPrivate ? Color.mtAmberInk : Color.mtInk2)
                                    .padding(.horizontal, 12)
                                    .frame(height: 36)
                                    .background(Capsule().fill(isPrivate ? Color.mtAmberSoft : Color.mtPill))
                            }
                            .buttonStyle(.plain)
                        }

                        Spacer()
                    }

                    if destination == .note && !derivedTitle.isEmpty {
                        Text(derivedTitle)
                            .font(.system(size: 22, weight: .semibold, design: .rounded))
                            .foregroundStyle(Color.mtInk)
                            .lineLimit(2)
                    }

                    // Editable clean text (Apple Notes feel)
                    TextField("Tap to edit your words…", text: $transcriber.transcript, axis: .vertical)
                        .font(.body)
                        .foregroundStyle(Color.mtInk)
                        .lineSpacing(4)
                        .padding(16)
                        .frame(minHeight: 130, alignment: .topLeading)
                        .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                        .mtCardShadow(colorScheme)

                    if destination == .episode {
                        HStack {
                            Text("Added to today's timeline")
                                .font(.caption)
                                .foregroundStyle(Color.mtInk3)
                            Spacer()
                            Text("\(byteCount)/280 bytes")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(byteCount > 280 ? Color.mtRemove : Color.mtInk3)
                        }
                    } else {
                        Text(isPrivate ? "Saved in private/ · hidden from agents" : "Saved in inbox/ · Curator will organize it")
                            .font(.caption)
                            .foregroundStyle(isPrivate ? Color.mtAmberInk : Color.mtInk3)
                    }

                    if let err = saveError ?? transcriber.errorMessage {
                        Label(err, systemImage: "exclamationmark.triangle.fill")
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                    }
                }
                .padding(.horizontal, MTSpace.screen)
                .padding(.top, 12)
                .padding(.bottom, 20)
            }

            // Bottom action bar: Resume mic + Save CTA
            HStack(spacing: 12) {
                Button {
                    Task { await transcriber.start(appending: true) }
                } label: {
                    Image(systemName: "mic")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                        .frame(width: 50, height: 50)
                }
                .buttonStyle(.glass)
                .clipShape(Circle())
                .accessibilityLabel("Record more")

                Button {
                    Task { await save() }
                } label: {
                    HStack {
                        if isSaving {
                            ProgressView().tint(Color.mtCTAInk)
                        } else {
                            Text(destination == .note ? "Save note" : "Save episode")
                                .font(.system(.headline, design: .rounded, weight: .semibold))
                        }
                    }
                    .foregroundStyle(Color.mtCTAInk)
                    .frame(maxWidth: .infinity)
                    .frame(height: 50)
                }
                .buttonStyle(.glassProminent)
                .tint(Color.mtCTA)
                .disabled(isSaving || cleanText.isEmpty || (destination == .episode && byteCount > 280))
            }
            .padding(.horizontal, MTSpace.screen)
            .padding(.bottom, 20)
        }
    }

    private func permissionView(message: String) -> some View {
        ContentUnavailableView {
            Label("Microphone needed", systemImage: "mic.slash")
        } description: {
            Text(message)
        } actions: {
            Button("Open Settings") {
                if let url = URL(string: UIApplication.openSettingsURLString) {
                    openURL(url)
                }
            }
            .buttonStyle(.glassProminent)
            .tint(Color.mtCTA)
            .foregroundStyle(Color.mtCTAInk)
        }
    }

    private func save() async {
        isSaving = true
        saveError = nil
        defer { isSaving = false }

        do {
            switch destination {
            case .note:
                let title = derivedTitle.isEmpty ? "Voice note" : derivedTitle
                let folder = isPrivate ? "private" : "inbox"
                let existing = Set(store.notes.map(\.path))
                let path = MemtwigAPI.uniquePath(title: title, folder: folder, existingPaths: existing)
                let markdown = "# \(title)\n\n\(cleanText)\n"
                let saved = try await store.api.saveNote(path: path, content: markdown)
                await store.loadNotes()
                Haptics.success()
                dismiss()
                onSavedNote(saved.path)

            case .episode:
                let oneLine = cleanText.replacingOccurrences(of: "\n", with: " ")
                try await store.api.addEpisode(
                    scope: store.episodeScope,
                    date: ISO8601DateFormatter.dayString(),
                    text: oneLine
                )
                await store.loadEpisodes()
                Haptics.success()
                dismiss()
            }
        } catch {
            saveError = error.localizedDescription
        }
    }
}
