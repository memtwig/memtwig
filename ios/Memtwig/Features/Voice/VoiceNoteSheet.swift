import SwiftUI
import UIKit
import AVFoundation

struct VoiceNoteSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @Environment(\.colorScheme) private var colorScheme

    var initiallyPrivate: Bool = false
    let onSavedNote: (String) -> Void

    enum Destination: String, CaseIterable, Identifiable {
        case note = "Note"
        case episode = "Episode"

        var id: String { rawValue }
    }

    @Environment(\.scenePhase) private var scenePhase
    @State private var confirmDiscard = false
    @State private var copyID: UUID?
    @State private var transcriber = SpeechTranscriber()
    private var parakeet: ParakeetModelManager { ParakeetModelManager.shared }
    @State private var destination: Destination = .note
    @State private var didChooseDestinationManually = false
    @State private var isPrivate = false
    @State private var isSaving = false
    @State private var saveError: String?
    @State private var titleOverride: String?
    @State private var episodeScope = ""
    @State private var day = ISO8601DateFormatter.dayString()
    @State private var session = VoiceDraftSession()
    @State private var unavailable: String?
    @State private var recovered = false
    @State private var hasCheckpoint = false
    @State private var recoveryError: String?
    @State private var finished = false

    private var noteTitle: String {
        let custom = titleOverride?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return custom.isEmpty ? derivedTitle : custom
    }

    private var draft: VoiceDraft {
        VoiceDraft(text: transcriber.transcript, title: titleOverride, isPrivate: isPrivate,
                   isEpisode: destination == .episode, episodeScope: episodeScope, day: day)
    }

    private var hasDraft: Bool { !cleanText.isEmpty || !(titleOverride ?? "").isEmpty }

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
                if let unavailable {
                    ContentUnavailableView("Voice note unavailable", systemImage: "mic.slash",
                                           description: Text(unavailable))
                } else if transcriber.state == .review {
                    reviewView
                } else if !parakeet.isReady {
                    ParakeetDownloadCard(manager: parakeet)
                } else {
                    switch transcriber.state {
                    case let .permissionDenied(message):
                        permissionView(message: message)

                    case .idle, .starting:
                        ProgressView("Preparing microphone…")

                    case .finishing, .recording:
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
                        if transcriber.state == .recording || hasDraft || hasCheckpoint {
                            confirmDiscard = true
                        } else {
                            discard()
                        }
                    }
                    .foregroundStyle(Color.mtInk2)
                }

                ToolbarItem(placement: .topBarTrailing) {
                    if transcriber.state == .review && !cleanText.isEmpty {
                        Button {
                            TranscriptClipboard.write(cleanText, isPrivate: isPrivate)
                            copyID = UUID()
                        } label: {
                            Label(copyID == nil ? "Copy transcript" : "Copied", systemImage: copyID == nil ? "doc.on.doc" : "checkmark")
                        }
                        .task(id: copyID) {
                            guard copyID != nil else { return }
                            do { try await Task.sleep(for: .seconds(1.4)) } catch { return }
                            copyID = nil
                        }
                    } else if transcriber.state == .recording {
                        Text(formattedTimer)
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .monospacedDigit()
                            .foregroundStyle(Color.mtInk2)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 4)
                            .background(Color.mtPill, in: Capsule())
                    }
                }
            }
            .disabled(isSaving || transcriber.state == .finishing)
            .interactiveDismissDisabled(isSaving || transcriber.state == .recording || transcriber.state == .finishing || hasDraft || hasCheckpoint)
            .confirmationDialog("Close voice note?", isPresented: $confirmDiscard, titleVisibility: .visible) {
                if transcriber.state == .review, !cleanText.isEmpty {
                    Button("Keep draft on this device") {
                        if checkpoint() { dismiss() }
                    }
                }
                Button("Discard", role: .destructive) { discard() }
                Button("Cancel", role: .cancel) {}
            }
            .onAppear { restore() }
            .task(id: draft) {
                guard !finished, hasDraft else { return }
                do { try await Task.sleep(for: .milliseconds(250)) } catch { return }
                checkpoint()
            }
            .onChange(of: scenePhase) { _, phase in
                if phase != .active { checkpoint() }
                guard phase == .active, case .permissionDenied = transcriber.state,
                      AVAudioApplication.shared.recordPermission == .granted else { return }
                transcriber.state = .idle
                Task { await transcriber.start() }
            }
            .task(id: parakeet.isReady) {
                restore()
                if parakeet.isReady, unavailable == nil, !finished, session.scope == store.scope, transcriber.state == .idle {
                    await transcriber.start(appending: false)
                }
            }
            .onDisappear {
                checkpoint()
                session.close()
                if transcriber.state == .recording { transcriber.stop() }
                if transcriber.state == .starting { transcriber.cancel() }
            }
            .onChange(of: transcriber.state) { _, newState in
                if newState == .review && !didChooseDestinationManually {
                    // Suggest Episode automatically for short single-thought captures (<= 220 bytes)
                    destination = (byteCount > 0 && byteCount <= 220 && !cleanText.contains("\n")) ? .episode : .note
                }
                if newState == .review { checkpoint() }
            }
        }
        .presentationDetents((parakeet.isReady || parakeet.openingLocalPack || transcriber.state == .review) ? [.medium, .large] : [.large])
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
                        LiveTranscriptText(transcript: transcriber.liveTranscript)
                            .font(.system(size: 21, weight: .regular, design: .default))
                            .foregroundStyle(Color.mtInk)
                            .lineSpacing(4)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, MTSpace.screen)
                .padding(.top, 16)
            }
            .defaultScrollAnchor(.bottom, for: .sizeChanges)

            Spacer(minLength: 8)

            // Live organic waveform driven by real microphone RMS levels
            VoiceWaveform(meter: transcriber.meter, active: transcriber.state == .recording)
                .frame(height: 50)
                .padding(.horizontal, MTSpace.screen)

            if transcriber.state == .finishing {
                ProgressView("Finishing transcript…")
                    .frame(height: 68)
                    .padding(.bottom, 26)
            } else {
                stopButton
            }
        }
    }

    private var stopButton: some View {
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

    // MARK: - Review & Save View

    private var reviewView: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if recovered {
                        Label("Recovered voice draft · " + day, systemImage: "clock.arrow.circlepath")
                            .font(.footnote).foregroundStyle(Color.mtInk2)
                    }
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
                            .disabled(isPrivate && dest == .episode)
                        }

                        if destination == .note {
                            Button {
                                Haptics.light()
                                didChooseDestinationManually = true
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

                    if destination == .note {
                        TextField("Note title", text: Binding(
                            get: { titleOverride ?? derivedTitle },
                            set: { titleOverride = $0; didChooseDestinationManually = true }
                        ))
                            .accessibilityLabel("Note title")
                            .submitLabel(.done)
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
                            Text("Timeline · " + episodeScope + " · " + day)
                                .font(.caption)
                                .foregroundStyle(Color.mtInk3)
                            Spacer()
                            Text("\(byteCount)/280 bytes")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(byteCount > 280 ? Color.mtRemove : Color.mtInk3)
                        }
                    } else {
                        Text(isPrivate ? "Private · hidden from agents. Unlock to use Episode." : "Saved in inbox/ · Curator will organize it")
                            .font(.caption)
                            .foregroundStyle(isPrivate ? Color.mtAmberInk : Color.mtInk3)
                    }

                    if let err = saveError ?? recoveryError ?? transcriber.errorMessage {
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
                    Task {
                        guard !isSaving, !finished, session.scope == store.scope else { return }
                        checkpoint()
                        saveError = nil
                        await transcriber.start(appending: true)
                    }
                } label: {
                    Image(systemName: "mic")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                        .frame(width: 50, height: 50)
                }
                .buttonStyle(.glass)
                .clipShape(Circle())
                .accessibilityLabel("Record more")
                .disabled(!parakeet.isReady && !parakeet.isCachedOnDisk)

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

    private func restore() {
        guard session.scope == nil, !finished, unavailable == nil else { return }
        do {
            if let saved = try session.open(scope: store.scope) {
                titleOverride = saved.title
                isPrivate = saved.isPrivate
                destination = saved.isEpisode && !saved.isPrivate ? .episode : .note
                didChooseDestinationManually = true
                episodeScope = saved.episodeScope
                day = saved.day
                transcriber.transcript = saved.text
                transcriber.state = .review
                recovered = true
                hasCheckpoint = true
            } else {
                isPrivate = initiallyPrivate
                didChooseDestinationManually = initiallyPrivate
                episodeScope = store.episodeScope
            }
        } catch { unavailable = error.localizedDescription }
    }

    @discardableResult
    private func checkpoint() -> Bool {
        guard !finished, unavailable == nil, session.scope == store.scope, hasDraft else { return false }
        do {
            try session.write(draft)
            if !hasCheckpoint { hasCheckpoint = true }
            recoveryError = nil
            return true
        } catch {
            recoveryError = "Couldn’t keep draft. " + error.localizedDescription
            return false
        }
    }

    private func discard() {
        do {
            if unavailable == nil { try session.clear() }
            finished = true
            transcriber.cancel()
            dismiss()
        } catch {
            if transcriber.state == .recording { transcriber.stop() }
            saveError = "Couldn’t discard draft. " + error.localizedDescription
        }
    }

    private func finishDraft() {
        finished = true
        do { try session.clear() }
        catch {
            if session.scope == store.scope {
                store.recoveryError = "Saved, but the voice draft could not be removed. Discard it when you reopen Voice."
            }
        }
    }

    private func save() async {
        guard !isSaving, !finished, session.scope == store.scope, transcriber.state == .review, !cleanText.isEmpty,
              destination != .episode || byteCount <= 280 else { return }
        checkpoint()
        isSaving = true
        saveError = nil
        defer { isSaving = false }

        do {
            switch destination {
            case .note:
                let title = noteTitle.isEmpty ? "Voice note" : noteTitle
                let folder = isPrivate ? "private" : "inbox"
                let existing = Set(store.notes.map(\.path)).union(store.drafts.keys).union(store.deleting)
                let path = MemtwigAPI.uniquePath(title: title, folder: folder, existingPaths: existing)
                let today = ISO8601DateFormatter.dayString()
                let markdown = "---\nstatus: active\nupdated: \(today)\n---\n\n# \(title)\n\n\(cleanText)\n"
                try store.createNote(path: path, content: markdown)
                finishDraft()
                Haptics.success()
                dismiss()
                onSavedNote(path)

            case .episode:
                guard !isPrivate else { return }
                let oneLine = cleanText.replacingOccurrences(of: "\n", with: " ")
                try await store.api.addEpisode(
                    scope: episodeScope,
                    date: day,
                    text: oneLine
                )
                finishDraft()
                guard session.scope == store.scope else { return }
                await store.loadEpisodes()
                Haptics.success()
                dismiss()
            }
        } catch {
            saveError = error.localizedDescription
        }
    }
}

@MainActor
enum TranscriptClipboard {
    static func write(_ text: String, isPrivate: Bool) {
        if isPrivate {
            UIPasteboard.general.setItems([["public.utf8-plain-text": text]],
                                         options: [.localOnly: true, .expirationDate: Date().addingTimeInterval(120)])
        } else {
            UIPasteboard.general.string = text
        }
        Haptics.success()
    }
}

/// Local transcript only. Never store microphone samples or sync a draft to the vault.
private struct VoiceDraft: Equatable, Codable {
    let text: String
    let title: String?
    let isPrivate: Bool
    let isEpisode: Bool
    let episodeScope: String
    let day: String
}

@MainActor
private final class VoiceDraftSession {
    private static weak var current: VoiceDraftSession?
    private(set) var scope: String?
    private var file: URL?
    private var persisted: VoiceDraft?

    func open(scope: String) throws -> VoiceDraft? {
        guard Self.current == nil else {
            throw NSError(domain: "Voice", code: 2, userInfo: [
                NSLocalizedDescriptionKey: "Close Voice in the other window first."
            ])
        }
        let directory = try LocalFiles.directory(scope).appending(path: "Voice", directoryHint: .isDirectory)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        var folder = directory
        var flags = URLResourceValues()
        flags.isExcludedFromBackup = true
        try folder.setResourceValues(flags)
        let url = folder.appending(path: "transcript.json")
        if FileManager.default.fileExists(atPath: url.path) {
            persisted = try JSONDecoder().decode(VoiceDraft.self, from: Data(contentsOf: url))
        }
        self.scope = scope
        file = url
        Self.current = self
        return persisted
    }

    func write(_ value: VoiceDraft) throws {
        guard Self.current === self, let file else { throw DraftError.noAccount }
        if persisted == value { return }
        try JSONEncoder().encode(value).write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        persisted = value
    }

    func clear() throws {
        guard Self.current === self, let file else { return }
        if FileManager.default.fileExists(atPath: file.path) { try FileManager.default.removeItem(at: file) }
        persisted = nil
    }

    func close() {
        if Self.current === self { Self.current = nil }
        scope = nil
        file = nil
        persisted = nil
    }
}
