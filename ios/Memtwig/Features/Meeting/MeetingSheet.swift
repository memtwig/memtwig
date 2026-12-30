import SwiftUI
import UIKit
import AVFoundation

struct MeetingSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @Environment(\.colorScheme) private var colorScheme

    let recorder: MeetingRecorder
    let onSavedNote: (String) -> Void

    private var parakeet: ParakeetModelManager { .shared }
    @State private var startAttempt = 0
    @Environment(\.scenePhase) private var scenePhase
    @State private var followsLive = true
    @State private var isSaving = false
    @State private var saveError: String?
    @State private var showDiscardConfirm = false
    @State private var editing: MeetingSegment?
    @State private var copyID: UUID?

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                switch recorder.phase {
                case let .permissionDenied(message):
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

                case .idle where !parakeet.isReady:
                    ParakeetDownloadCard(manager: parakeet)

                case .idle, .recording, .paused:
                    if let message = recorder.errorMessage {
                        Text(message).foregroundStyle(Color.mtRemove).padding()
                    }
                    if recorder.phase == .idle {
                        if recorder.busy || recorder.errorMessage == nil {
                            ProgressView("Preparing on-device transcription…")
                        } else {
                            Button("Try again") { startAttempt += 1 }
                        }
                    } else {
                        liveMeetingView.disabled(recorder.busy)
                    }

                case .review:
                    reviewView
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color.mtPaper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    if recorder.phase == .idle {
                        Button("Close") { dismiss() }
                    } else if recorder.isActiveInBackground {
                        Button("Hide") {
                            dismiss()
                        }
                        .foregroundStyle(Color.mtInk2)
                    } else {
                        Button("Discard") {
                            if !recorder.segments.isEmpty {
                                showDiscardConfirm = true
                            } else {
                                if recorder.discard() { dismiss() }
                            }
                        }
                        .foregroundStyle(Color.mtInk2)
                    }
                }

                ToolbarItem(placement: .topBarTrailing) {
                    if recorder.phase == .review && !recorder.segments.isEmpty {
                        Menu {
                            Button("Copy transcript", systemImage: "doc.on.doc") {
                                copy(recorder.transcriptText())
                            }
                            if recorder.highlightCount > 0 {
                                Button("Copy highlights", systemImage: "star") {
                                    copy(recorder.transcriptText(highlightsOnly: true))
                                }
                            }
                        } label: {
                            Label(copyID == nil ? "Copy" : "Copied", systemImage: copyID == nil ? "doc.on.doc" : "checkmark")
                        }
                    } else if recorder.phase == .recording || recorder.phase == .paused {
                        HStack(spacing: 8) {
                            HStack(spacing: 5) {
                                Circle()
                                    .fill(recorder.phase == .paused ? Color.mtInk3 : Color.mtCTA)
                                    .frame(width: 7, height: 7)
                                Text(recorder.formattedDuration)
                                    .font(.system(.caption, design: .rounded, weight: .semibold))
                                    .monospacedDigit()
                                    .foregroundStyle(Color.mtInk)
                            }

                        }
                    }
                }
            }
            .disabled((recorder.busy && recorder.phase != .idle) || isSaving)
            .interactiveDismissDisabled((recorder.busy && recorder.phase != .idle) || isSaving)
            .task(id: copyID) {
                guard copyID != nil else { return }
                do { try await Task.sleep(for: .seconds(1.4)) } catch { return }
                copyID = nil
            }
            .sheet(item: $editing) { segment in
                SegmentCorrection(segment: segment) { edited in
                    recorder.revise(edited)
                    Haptics.light()
                }
            }
            .confirmationDialog("Discard this meeting?", isPresented: $showDiscardConfirm, titleVisibility: .visible) {
                Button("Discard", role: .destructive) {
                    saveError = nil
                    if recorder.discard() { dismiss() }
                }
                Button("Cancel", role: .cancel) {}
            }
            .onChange(of: scenePhase) { _, value in
                guard value == .active, case .permissionDenied = recorder.phase,
                      AVAudioApplication.shared.recordPermission == .granted else { return }
                recorder.phase = .idle
                startAttempt += 1
            }
            .task(id: parakeet.isReady ? startAttempt : nil) {
                if parakeet.isReady, recorder.phase == .idle {
                    await recorder.startNewMeeting()
                }
            }
        }
    }

    // MARK: - Live Meeting View

    private var liveMeetingView: some View {
        @Bindable var rec = recorder
        return VStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 6) {
                TextField("Meeting title", text: $rec.title)
                    .font(.system(size: 26, weight: .semibold, design: .rounded))
                    .foregroundStyle(Color.mtInk)

                Text(recorder.phase == .paused
                     ? "Paused · microphone off"
                     : "Recording continues with the screen locked")
                    .font(.caption)
                    .foregroundStyle(Color.mtInk3)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, MTSpace.screen)
            .padding(.top, 12)
            .padding(.bottom, 10)

            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 12) {
                        if recorder.segments.isEmpty && recorder.livePartial.isEmpty {
                            Text("Listening to the room…")
                                .font(.body)
                                .foregroundStyle(Color.mtInk3)
                                .padding(.top, 18)
                        }

                        ForEach(recorder.segments) { seg in
                            HStack(alignment: .top, spacing: 10) {
                                Text(seg.timestampLabel)
                                    .font(.caption.monospacedDigit())
                                    .foregroundStyle(seg.isHighlighted ? Color.mtAmberInk : Color.mtInk3)
                                    .padding(.top, 3)

                                Text(seg.text)
                                    .font(.body)
                                    .foregroundStyle(Color.mtInk)
                                    .lineSpacing(3)
                                    .frame(maxWidth: .infinity, alignment: .leading)

                                if seg.isHighlighted {
                                    Image(systemName: "star.fill")
                                        .font(.caption)
                                        .foregroundStyle(Color.mtCTA)
                                        .padding(.top, 4)
                                }
                            }
                            .padding(seg.isHighlighted ? 12 : 4)
                            .background {
                                if seg.isHighlighted {
                                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                                        .fill(Color.mtAmberSoft)
                                }
                            }
                            .id(seg.id)
                        }

                        if !recorder.livePartial.isEmpty {
                            HStack(alignment: .top, spacing: 10) {
                                Text("Live")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(Color.mtAmberInk)
                                    .padding(.top, 3)

                                LiveTranscriptText(transcript: recorder.liveTranscript)
                                    .font(.body)
                                    .foregroundStyle(Color.mtInk2)
                                    .lineSpacing(3)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                            .padding(4)
                            .id("live-partial")
                        }
                    }
                    .padding(.horizontal, MTSpace.screen)
                    .padding(.bottom, 24)
                }
                .onScrollGeometryChange(for: Bool.self) { geometry in
                    geometry.contentSize.height - geometry.visibleRect.maxY < 60
                } action: { _, nearBottom in
                    if nearBottom { followsLive = true }
                }
                .onScrollPhaseChange { _, phase, context in
                    if phase == .interacting || phase == .decelerating || phase == .idle {
                        let geometry = context.geometry
                        followsLive = geometry.contentSize.height - geometry.visibleRect.maxY < 60
                    }
                }
                .onAppear {
                    followsLive = true
                    if !recorder.livePartial.isEmpty { proxy.scrollTo("live-partial", anchor: .bottom) }
                    else if let last = recorder.segments.last { proxy.scrollTo(last.id, anchor: .bottom) }
                }
                .onChange(of: recorder.segments.count) { _, _ in
                    if followsLive, let last = recorder.segments.last {
                        withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
                    }
                }
                .onChange(of: recorder.livePartial) { _, _ in
                    if followsLive, !recorder.livePartial.isEmpty { proxy.scrollTo("live-partial", anchor: .bottom) }
                }
            }

            // Live waveform
            VoiceWaveform(meter: recorder.meter, active: recorder.phase == .recording)
                .frame(height: 40)
                .padding(.horizontal, MTSpace.screen)
                .padding(.bottom, 12)

            // Bottom Liquid Glass meeting controls: Highlight + Pause/Resume + End
            HStack(spacing: 12) {
                Button {
                    recorder.markHighlight()
                } label: {
                    Label("Highlight", systemImage: "star")
                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                        .padding(.horizontal, 16)
                        .frame(height: 50)
                }
                .buttonStyle(.glass)

                Button {
                    if recorder.phase == .paused {
                        Task { await recorder.resume() }
                    } else {
                        recorder.pause()
                    }
                } label: {
                    Image(systemName: recorder.phase == .paused ? "play.fill" : "pause.fill")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                        .frame(width: 50, height: 50)
                }
                .buttonStyle(.glass)
                .clipShape(Circle())
                .accessibilityLabel(recorder.phase == .paused ? "Resume" : "Pause")

                Button {
                    recorder.endMeeting()
                } label: {
                    Text("End")
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtCTAInk)
                        .frame(maxWidth: .infinity)
                        .frame(height: 50)
                }
                .buttonStyle(.glassProminent)
                .tint(Color.mtCTA)
            }
            .padding(.horizontal, MTSpace.screen)
            .padding(.bottom, 22)
        }
    }

    // MARK: - Post-Meeting Review

    private var reviewView: some View {
        @Bindable var rec = recorder
        return VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if recorder.recovered {
                        Button {
                            Task { await recorder.continueRecoveredMeeting() }
                        } label: {
                            Label(recorder.busy ? "Resuming…" : "Continue recording", systemImage: "mic.fill")
                                .frame(maxWidth: .infinity, minHeight: 44)
                        }
                        .buttonStyle(.glass)
                    }

                    TextField("Meeting title", text: $rec.title)
                        .font(.system(size: 28, weight: .semibold, design: .rounded))
                        .foregroundStyle(Color.mtInk)

                    HStack(spacing: 8) {
                        Label(recorder.formattedDuration, systemImage: "clock")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(Color.mtInk2)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                            .background(Color.mtPill, in: Capsule())

                        if recorder.highlightCount > 0 {
                            Label("\(recorder.highlightCount) highlights", systemImage: "star.fill")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(Color.mtAmberInk)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(Color.mtAmberSoft, in: Capsule())
                        }

                        Button {
                            Haptics.light()
                            withAnimation(.snappy) { recorder.isPrivate.toggle() }
                        } label: {
                            Label(recorder.isPrivate ? "Private" : "meetings/", systemImage: recorder.isPrivate ? "lock.fill" : "folder")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(recorder.isPrivate ? Color.mtAmberInk : Color.mtInk2)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(recorder.isPrivate ? Color.mtAmberSoft : Color.mtPill, in: Capsule())
                        }
                        .buttonStyle(.plain)

                        Spacer()
                    }

                    Text(recorder.isPrivate
                         ? "Saved in private/ · hidden from agents."
                         : "Saved in meetings/ · your agents can extract decisions and action items.")
                        .font(.footnote)
                        .foregroundStyle(Color.mtInk2)

                    VStack(alignment: .leading, spacing: 10) {
                        if recorder.segments.isEmpty {
                            Text("No speech captured in this meeting.")
                                .font(.subheadline)
                                .foregroundStyle(Color.mtInk3)
                        } else {
                            ForEach(recorder.segments) { segment in
                                segmentRow(segment)
                            }
                        }
                    }
                    .padding(16)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .mtCardShadow(colorScheme)

                    if let err = saveError ?? recorder.errorMessage {
                        Label(err, systemImage: "exclamationmark.triangle.fill")
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                    }
                }
                .padding(.horizontal, MTSpace.screen)
                .padding(.top, 12)
                .padding(.bottom, 24)
            }

            Button {
                Task { await saveMeeting() }
            } label: {
                HStack {
                    if isSaving {
                        ProgressView().tint(Color.mtCTAInk)
                    } else {
                        Text("Save meeting")
                            .font(.system(.headline, design: .rounded, weight: .semibold))
                    }
                }
                .foregroundStyle(Color.mtCTAInk)
                .frame(maxWidth: .infinity)
                .frame(height: 52)
            }
            .buttonStyle(.glassProminent)
            .tint(Color.mtCTA)
            .disabled(isSaving)
            .padding(.horizontal, MTSpace.screen)
            .padding(.bottom, 22)
        }
    }

    private func copy(_ text: String) {
        TranscriptClipboard.write(text, isPrivate: recorder.isPrivate)
        copyID = UUID()
    }

    private func segmentRow(_ segment: MeetingSegment) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Button {
                var updated = segment
                updated.isHighlighted.toggle()
                recorder.revise(updated)
                Haptics.light()
            } label: {
                VStack(spacing: 4) {
                    Text(segment.timestampLabel).font(.caption.monospacedDigit())
                    Image(systemName: segment.isHighlighted ? "star.fill" : "star")
                        .font(.caption)
                }
                .foregroundStyle(segment.isHighlighted ? Color.mtAmberInk : Color.mtInk3)
                .frame(minWidth: 44, minHeight: 44)
                .contentShape(Rectangle())
            }
            .accessibilityLabel(segment.isHighlighted ? "Remove highlight at \(segment.timestampLabel)" : "Highlight at \(segment.timestampLabel)")

            Button {
                editing = segment
            } label: {
                Text(verbatim: segment.text)
                    .font(.subheadline)
                    .foregroundStyle(Color.mtInk)
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .accessibilityHint("Edit this part of the transcript")
            .contextMenu {
                Button("Edit", systemImage: "pencil") { editing = segment }
                Button("Copy", systemImage: "doc.on.doc") { copy(segment.text) }
            }
        }
        .buttonStyle(.plain)
    }

    private func saveMeeting() async {
        guard !isSaving, !recorder.busy, recorder.phase == .review else { return }
        isSaving = true
        saveError = nil
        defer { isSaving = false }

        let folder = recorder.isPrivate ? "private" : "meetings"
        let existing = Set(store.notes.map(\.path)).union(store.drafts.keys).union(store.deleting)
        let path = MemtwigAPI.uniquePath(title: recorder.title, folder: folder, existingPaths: existing)
        let markdown = recorder.buildMarkdown()

        do {
            try store.createNote(path: path, content: markdown)
            Haptics.success()
            guard recorder.discard() else {
                saveError = "Note saved. Couldn’t remove meeting recovery. Use Discard to retry cleanup."
                return
            }
            dismiss()
            onSavedNote(path)
        } catch {
            saveError = error.localizedDescription
        }
    }
}

private struct SegmentCorrection: View {
    let segment: MeetingSegment
    let apply: (MeetingSegment) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var text: String
    @FocusState private var focused: Bool
    @State private var showDiscard = false

    init(segment: MeetingSegment, apply: @escaping (MeetingSegment) -> Void) {
        self.segment = segment
        self.apply = apply
        _text = State(initialValue: segment.text)
    }

    var body: some View {
        NavigationStack {
            TextEditor(text: $text)
                .focused($focused)
                .font(.body)
                .foregroundStyle(Color.mtInk)
                .scrollContentBackground(.hidden)
                .padding()
                .background(Color.mtPaper)
                .navigationTitle("Edit · \(segment.timestampLabel)")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("Cancel") {
                            if text == segment.text { dismiss() } else { showDiscard = true }
                        }
                    }
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") {
                            var updated = segment
                            updated.text = text
                            apply(updated)
                            dismiss()
                        }
                        .disabled(text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                }
                .confirmationDialog("Discard your changes?", isPresented: $showDiscard, titleVisibility: .visible) {
                    Button("Discard changes", role: .destructive) { dismiss() }
                    Button("Keep editing", role: .cancel) {}
                }
                .interactiveDismissDisabled(text != segment.text)
                .onAppear { focused = true }
        }
    }
}
