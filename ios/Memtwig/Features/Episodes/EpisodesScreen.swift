import SwiftUI

struct EpisodesScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Binding var showingProfile: Bool
    let onAddEpisode: () -> Void

    @State private var expandedBlocks: [String: [EpisodeSpan]] = [:]
    @State private var loadingBlocks: Set<String> = []

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if store.isLoadingEpisodes && store.episodeSpans.isEmpty {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                            .padding(.top, 60)
                    } else if let err = store.episodesError, store.episodeSpans.isEmpty {
                        ContentUnavailableView {
                            Label("Couldn't load episodes", systemImage: "exclamationmark.triangle")
                        } description: {
                            Text(err)
                        } actions: {
                            Button("Try again") { Task { await store.loadEpisodes() } }
                                .buttonStyle(.glassProminent)
                                .tint(Color.mtCTA)
                                .foregroundStyle(Color.mtCTAInk)
                        }
                        .padding(.top, 36)
                    } else if store.episodeSpans.isEmpty {
                        ContentUnavailableView {
                            Label("No episodes yet", systemImage: "clock.arrow.trianglehead.counterclockwise.rotate.90")
                        } description: {
                            Text("Short memories from you and your agents live here and gently compress over time.")
                        }
                        .padding(.top, 48)
                    } else {
                        ForEach(store.episodeSpans.reversed()) { span in
                            if span.isBlock {
                                summaryBlockView(span: span)
                            } else {
                                leafEpisodeRow(span: span)
                            }
                        }
                    }
                }
                .padding(.horizontal, MTSpace.cardInset)
                .padding(.top, 10)
                .padding(.bottom, 110)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .overlay(alignment: .bottomTrailing) {
                Button {
                    Haptics.medium()
                    onAddEpisode()
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 22, weight: .semibold, design: .rounded))
                        .foregroundStyle(Color.mtCTAInk)
                        .frame(width: 56, height: 56)
                }
                .buttonStyle(.glassProminent)
                .tint(Color.mtCTA)
                .clipShape(Circle())
                .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.14), radius: 14, y: 6)
                .padding(.trailing, 20)
                .padding(.bottom, 16)
                .accessibilityLabel("Log an episode")
            }
            .navigationTitle("Episodes")
            .navigationBarTitleDisplayMode(.large)
            .refreshable {
                expandedBlocks = [:]
                await store.loadEpisodes()
            }
            .toolbar {
                if store.episodeScopes.count > 1 {
                    ToolbarItem(placement: .topBarLeading) {
                        Menu {
                            ForEach(store.episodeScopes, id: \.self) { sc in
                                Button {
                                    expandedBlocks = [:]
                                    Task { await store.loadEpisodes(scope: sc) }
                                } label: {
                                    Label(sc, systemImage: sc == store.episodeScope ? "checkmark" : "tag")
                                }
                            }
                        } label: {
                            Label(store.episodeScope, systemImage: "line.3.horizontal.decrease.circle")
                        }
                    }
                }

                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Haptics.light()
                        showingProfile = true
                    } label: {
                        AuthorAvatar(author: .me(name: store.userName), size: 30)
                    }
                    .accessibilityLabel("Account")
                }
            }
        }
    }

    @ViewBuilder
    private func leafEpisodeRow(span: EpisodeSpan) -> some View {
        let author = span.inferredAuthor(userName: store.userName)
        HStack(alignment: .top, spacing: 14) {
            VStack(spacing: 4) {
                AuthorAvatar(author: author, size: 30)
                Rectangle()
                    .fill(Color.mtInk.opacity(0.08))
                    .frame(width: 2)
                    .frame(maxHeight: .infinity)
            }

            VStack(alignment: .leading, spacing: 5) {
                Text(span.displayText)
                    .font(.body)
                    .foregroundStyle(span.forgotten == true ? Color.mtInk3 : Color.mtInk)
                    .strikethrough(span.forgotten == true)
                    .fixedSize(horizontal: false, vertical: true)

                HStack(spacing: 6) {
                    Text(author.displayName)
                        .font(.footnote.weight(.medium))
                        .foregroundStyle(Color.mtInk2)
                    if let date = span.date, !date.isEmpty {
                        Text("·")
                            .foregroundStyle(Color.mtInk3)
                        Text(NoteDayGroup.relativeLabel(from: date))
                            .font(.footnote)
                            .foregroundStyle(Color.mtInk3)
                    }
                    Spacer()
                }
            }
            .padding(.bottom, 10)
        }
        .padding(.horizontal, 6)
        .contextMenu {
            if span.forgotten != true {
                Button(role: .destructive) {
                    scheduleForget(span: span)
                } label: {
                    Label("Forget episode", systemImage: "eye.slash")
                }
            }
        }
    }

    @ViewBuilder
    private func summaryBlockView(span: EpisodeSpan) -> some View {
        let isExpanded = expandedBlocks[span.id] != nil
        let isLoading = loadingBlocks.contains(span.id)

        VStack(alignment: .leading, spacing: 10) {
            Button {
                Haptics.light()
                Task { await toggleExpand(span: span) }
            } label: {
                VStack(alignment: .leading, spacing: 8) {
                    HStack(spacing: 8) {
                        AvatarStack(
                            authors: [.agent(.curator), .me(name: store.userName)],
                            size: 22,
                            maxVisible: 2,
                            ringColor: .mtSurface
                        )
                        Text("\(span.size) episodes")
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtInk)
                        Spacer()
                        if isLoading {
                            ProgressView().controlSize(.small)
                        } else {
                            Image(systemName: isExpanded ? "chevron.up" : "chevron.down")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(Color.mtInk3)
                        }
                    }

                    Text(span.displayText)
                        .font(.subheadline)
                        .foregroundStyle(Color.mtInk2)
                        .multilineTextAlignment(.leading)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(MTSpace.cardPadding)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                .mtCardShadow(colorScheme)
            }
            .buttonStyle(.plain)

            if let children = expandedBlocks[span.id] {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(children.reversed()) { child in
                        leafEpisodeRow(span: child)
                    }
                }
                .padding(.leading, 14)
                .transition(.opacity.combined(with: .move(edge: .top)))
            }
        }
    }

    private func toggleExpand(span: EpisodeSpan) async {
        if expandedBlocks[span.id] != nil {
            withAnimation(.snappy) { _ = expandedBlocks.removeValue(forKey: span.id) }
            return
        }
        loadingBlocks.insert(span.id)
        defer { loadingBlocks.remove(span.id) }
        do {
            let resp = try await store.api.zoomEpisode(scope: store.episodeScope, start: span.start, end: span.end)
            withAnimation(.snappy) {
                expandedBlocks[span.id] = resp.spans
            }
        } catch {
            store.episodesError = error.localizedDescription
        }
    }

    private func scheduleForget(span: EpisodeSpan) {
        let idx = span.start
        let scope = store.episodeScope
        store.presentUndoToast(
            message: "Episode hidden",
            actionLabel: "Undo",
            onUndo: {},
            onCommit: {
                _ = try? await store.api.forgetEpisode(scope: scope, idx: idx)
                await store.loadEpisodes()
            }
        )
    }
}

struct AddEpisodeSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let scope: String
    @State private var text = ""
    @State private var date = Date()
    @State private var isSaving = false
    @State private var errorMessage: String?
    @FocusState private var fieldFocused: Bool

    private var byteCount: Int { text.utf8.count }

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 16) {
                HStack {
                    DatePicker("", selection: $date, displayedComponents: .date)
                        .labelsHidden()
                    Spacer()
                    Text("\(byteCount)/280")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(byteCount > 280 ? Color.mtRemove : Color.mtInk3)
                }

                TextField("What happened today?", text: $text, axis: .vertical)
                    .font(.body)
                    .foregroundStyle(Color.mtInk)
                    .lineLimit(3 ... 6)
                    .focused($fieldFocused)

                if let errorMessage {
                    Text(errorMessage)
                        .font(.footnote)
                        .foregroundStyle(Color.mtRemove)
                }

                Spacer()
            }
            .padding(MTSpace.screen)
            .background(Color.mtPaper.ignoresSafeArea())
            .navigationTitle("Log an episode")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        Task { await save() }
                    }
                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtCTAInk)
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                    .disabled(isSaving || text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || byteCount > 280)
                }
            }
            .onAppear { fieldFocused = true }
        }
        .presentationDetents([.medium])
    }

    private func save() async {
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }
        let singleLine = text
            .replacingOccurrences(of: "\n", with: " ")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            try await store.api.addEpisode(
                scope: scope,
                date: ISO8601DateFormatter.dayString(from: date),
                text: singleLine
            )
            Haptics.success()
            await store.loadEpisodes()
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
