import SwiftUI
import UIKit

struct MeetingSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @Environment(\.colorScheme) private var colorScheme

    let recorder: MeetingRecorder
    let onSavedNote: (String) -> Void

    @State private var startAttempt = 0
    @State private var isPrivate = false
    @State private var isSaving = false
    @State private var saveError: String?
    @State private var showDiscardConfirm = false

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

                case .idle, .recording, .paused:
                    if let message = recorder.errorMessage {
                        Text(message).foregroundStyle(Color.mtRemove).padding()
                    }
                    if recorder.phase == .idle {
                        if case let .downloading(progress, stage) = ParakeetModelManager.shared.status, recorder.busy {
                            VStack {
                                ProgressView(stage, value: progress)
                                Text("iOS may pause setup in the background. We’ll resume when you return.")
                                    .font(.footnote)
                            }.padding()
                        } else if recorder.busy { ProgressView("Preparing on-device transcription…") }
                        else { Button("Try again") { startAttempt += 1 } }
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
                    if recorder.phase == .recording || recorder.phase == .paused {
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
            .confirmationDialog("Discard this meeting?", isPresented: $showDiscardConfirm, titleVisibility: .visible) {
                Button("Discard", role: .destructive) {
                    saveError = nil
                    if recorder.discard() { dismiss() }
                }
                Button("Cancel", role: .cancel) {}
            }
            .task(id: startAttempt) {
                if recorder.phase == .idle {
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
                     ? "Paused · keeps recording when resumed"
                     : "Live · keeps running in background & Dynamic Island")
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

                                Text(recorder.livePartial)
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
                .onChange(of: recorder.segments.count) { _, _ in
                    if let last = recorder.segments.last {
                        withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
                    }
                }
                .onChange(of: recorder.livePartial) { _, _ in
                    proxy.scrollTo("live-partial", anchor: .bottom)
                }
            }

            // Live waveform
            HStack(alignment: .center, spacing: 4) {
                ForEach(Array(recorder.levels.enumerated()), id: \.offset) { idx, level in
                    let isCenter = abs(idx - recorder.levels.count / 2) < 6
                    Capsule()
                        .fill(recorder.phase == .paused
                              ? Color.mtInk3.opacity(0.25)
                              : (isCenter ? Color.mtCTA : Color.mtInk.opacity(0.26)))
                        .frame(width: 4, height: max(5, level * 36))
                        .animation(.easeOut(duration: 0.09), value: level)
                }
            }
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
                            withAnimation(.snappy) { isPrivate.toggle() }
                        } label: {
                            Label(isPrivate ? "Private" : "meetings/", systemImage: isPrivate ? "lock.fill" : "folder")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(isPrivate ? Color.mtAmberInk : Color.mtInk2)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(isPrivate ? Color.mtAmberSoft : Color.mtPill, in: Capsule())
                        }
                        .buttonStyle(.plain)

                        Spacer()
                    }

                    Text(isPrivate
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
                            ForEach(recorder.segments) { seg in
                                HStack(alignment: .top, spacing: 8) {
                                    Text(seg.timestampLabel)
                                        .font(.caption.monospacedDigit())
                                        .foregroundStyle(seg.isHighlighted ? Color.mtAmberInk : Color.mtInk3)
                                    Text(seg.text)
                                        .font(.subheadline)
                                        .foregroundStyle(Color.mtInk)
                                }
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

    private func saveMeeting() async {
        isSaving = true
        saveError = nil
        defer { isSaving = false }

        let folder = isPrivate ? "private" : "meetings"
        let existing = Set(store.notes.map(\.path)).union(store.drafts.keys)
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
