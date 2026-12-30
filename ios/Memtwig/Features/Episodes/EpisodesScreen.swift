import SwiftUI

struct EpisodesScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Binding var showingProfile: Bool
    let onAddEpisode: () -> Void

    @State private var query = ""
    @State private var expandedBlocks: [String: [EpisodeSpan]] = [:]
    @State private var loadingBlocks: [String: UUID] = [:]
    @State private var pendingForget: Set<String> = []
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var term: String { query.trimmingCharacters(in: .whitespacesAndNewlines) }

    // Only search the visible tree. A summary is kept as context for matching
    // descendants, and a collapsed branch never triggers a network request.
    private func matches(_ span: EpisodeSpan) -> Bool {
        guard span.forgotten != true, !pendingForget.contains(key(span)) else { return false }
        if span.displayText.localizedStandardContains(term) { return true }
        if let date = span.date, date.localizedStandardContains(term)
            || NoteDayGroup.relativeLabel(from: date).localizedStandardContains(term) { return true }
        if !span.isBlock, span.inferredAuthor(userName: store.userName).displayName.localizedStandardContains(term) {
            return true
        }
        return expandedBlocks[key(span)]?.contains(where: matches) == true
    }

    var body: some View {
        let visible = term.isEmpty ? store.episodeSpans : store.episodeSpans.filter(matches)
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if let error = store.episodesError, !store.episodeSpans.isEmpty {
                        Label(error, systemImage: "exclamationmark.triangle")
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                    }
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
                    } else if visible.isEmpty {
                        ContentUnavailableView {
                            Label("No matching episodes", systemImage: "magnifyingglass")
                        } description: {
                            Text("Search covers loaded episodes and summaries. Expand a summary to include its episodes.")
                        } actions: {
                            Button("Clear search") { query = "" }
                        }
                    } else {
                        ForEach(visible.reversed()) { span in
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
                if store.me?.isReadOnly != true {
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
            }
            .searchable(text: $query, placement: .navigationBarDrawer(displayMode: .automatic),
                        prompt: "Loaded episodes and summaries")
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle("Episodes")
            .navigationBarTitleDisplayMode(.large)
            .refreshable {
                resetExpansion()
                await store.loadEpisodes()
            }
            .onChange(of: store.episodeScope) {
                query = ""
                resetExpansion()
            }
            .toolbar {
                if store.episodeScopes.count > 1 {
                    ToolbarItem(placement: .topBarLeading) {
                        Menu {
                            ForEach(store.episodeScopes, id: \.self) { sc in
                                Button {
                                    guard sc != store.episodeScope else { return }
                                    resetExpansion()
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
        .opacity(pendingForget.contains(key(span)) ? 0.4 : 1)
        .contextMenu {
            if span.forgotten != true, span.size == 1, store.me?.isReadOnly != true,
               !pendingForget.contains(key(span)) {
                Button(role: .destructive) {
                    scheduleForget(span: span)
                } label: {
                    Label("Forget episode", systemImage: "eye.slash")
                }
            }
        }
    }

    @ViewBuilder
    private func summaryBlockView(span: EpisodeSpan, depth: Int = 0) -> some View {
        let isExpanded = expandedBlocks[key(span)] != nil
        let isLoading = loadingBlocks[key(span)] != nil

        VStack(alignment: .leading, spacing: 10) {
            Button {
                Haptics.light()
                let scope = store.episodeScope
                Task { await toggleExpand(span: span, scope: scope) }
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
            .disabled(isLoading)
            .accessibilityHint(isExpanded ? "Collapses this summary" : "Shows the episodes in this summary")
            .accessibilityValue(isLoading ? "Loading" : isExpanded ? "Expanded" : "Collapsed")

            if let children = expandedBlocks[key(span)] {
                VStack(alignment: .leading, spacing: 10) {
                    let nested = term.isEmpty ? children : children.filter { child in
                        guard child.forgotten != true, !pendingForget.contains(key(child)) else { return false }
                        return span.displayText.localizedStandardContains(term) || matches(child)
                    }
                    ForEach(nested.reversed()) { child in
                        if child.isBlock {
                            // Zoom halves an interval. A child can itself be a summary.
                            AnyView(summaryBlockView(span: child, depth: depth + 1))
                        } else {
                            leafEpisodeRow(span: child)
                        }
                    }
                }
                .padding(.leading, depth < 2 ? 12 : 0)
                .transition(.opacity)
            }
        }
    }

    private func key(_ span: EpisodeSpan) -> String {
        "\(store.episodeScope):\(span.id)"
    }

    private func resetExpansion() {
        expandedBlocks.removeAll()
        loadingBlocks.removeAll()
    }

    private func toggleExpand(span: EpisodeSpan, scope: String) async {
        let id = key(span)
        guard scope == store.episodeScope, loadingBlocks[id] == nil else { return }
        if expandedBlocks[id] != nil {
            withAnimation(reduceMotion ? nil : .snappy) { _ = expandedBlocks.removeValue(forKey: id) }
            return
        }
        let request = UUID()
        loadingBlocks[id] = request
        store.episodesError = nil
        defer { if loadingBlocks[id] == request { loadingBlocks[id] = nil } }
        do {
            let response = try await store.api.zoomEpisode(scope: scope, start: span.start, end: span.end)
            guard loadingBlocks[id] == request, scope == store.episodeScope,
                  response.scope == scope, response.start == span.start, response.end == span.end else { return }
            guard !response.spans.isEmpty, response.spans.allSatisfy({
                $0.start >= span.start && $0.end <= span.end && $0.size > 0 && $0.size < span.size
            }) else {
                store.episodesError = "Couldn’t expand this summary. Pull to refresh."
                return
            }
            withAnimation(reduceMotion ? nil : .snappy) { expandedBlocks[id] = response.spans }
        } catch {
            guard loadingBlocks[id] == request, scope == store.episodeScope else { return }
            store.episodesError = error.localizedDescription
        }
    }

    private func scheduleForget(span: EpisodeSpan) {
        let id = key(span)
        guard span.size == 1, store.me?.isReadOnly != true, pendingForget.insert(id).inserted else { return }
        let scope = store.episodeScope
        let account = store.scope
        store.presentUndoToast(
            message: "Hiding episode…",
            actionLabel: "Undo",
            onUndo: { pendingForget.remove(id) },
            onCommit: {
                defer { pendingForget.remove(id) }
                guard account == store.scope, store.me?.isReadOnly != true else { return }
                do {
                    try await store.api.forgetEpisode(scope: scope, idx: span.start)
                    guard account == store.scope, scope == store.episodeScope else { return }
                    resetExpansion()
                    await store.loadEpisodes()
                } catch {
                    guard account == store.scope, scope == store.episodeScope else { return }
                    store.episodesError = error.localizedDescription
                }
            }
        )
    }
}

private struct EpisodeDraft: Codable, Equatable {
    let text: String
    let date: Date

    static func location(account: String, scope: String) throws -> URL {
        try LocalFiles.directory(account).appending(path: LocalFiles.key("episode", scope) + ".episode")
    }

    static func read(_ file: URL) throws -> Self? {
        guard FileManager.default.fileExists(atPath: file.path) else { return nil }
        return try JSONDecoder().decode(Self.self, from: Data(contentsOf: file))
    }

    func write(_ file: URL) throws {
        try JSONEncoder().encode(self).write(to: file, options: [.atomic, .completeFileProtection])
        var url = file
        var flags = URLResourceValues()
        flags.isExcludedFromBackup = true
        try url.setResourceValues(flags)
    }
}

struct AddEpisodeSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let scope: String
    @State private var text = ""
    @State private var date = Date()
    @Environment(\.dynamicTypeSize) private var dynamicType
    @State private var isSaving = false
    @State private var errorMessage: String?
    @FocusState private var fieldFocused: Bool

    @Environment(\.scenePhase) private var scenePhase
    @State private var confirmDiscard = false
    @State private var owner: String?
    @State private var originalScope: String?
    @State private var recoveryFile: URL?
    @State private var persisted: EpisodeDraft?
    @State private var restored = false
    @State private var completed = false
    @State private var draftError: String?
    private var draft: EpisodeDraft { EpisodeDraft(text: text, date: date) }
    private var singleLine: String { text.split(whereSeparator: { $0.isWhitespace }).joined(separator: " ") }
    private var byteCount: Int { singleLine.utf8.count }
    private var canSave: Bool { !completed && owner == store.scope && originalScope == scope && !isSaving && !singleLine.isEmpty && byteCount <= 280 && store.me?.isReadOnly != true }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    let layout = dynamicType.isAccessibilitySize ? AnyLayout(VStackLayout(alignment: .leading)) : AnyLayout(HStackLayout())
                    layout {
                        DatePicker("Episode date", selection: $date, displayedComponents: .date)
                            .labelsHidden()
                        if !dynamicType.isAccessibilitySize { Spacer() }
                        Text("\(byteCount)/280 bytes")
                            .font(.caption.monospacedDigit())
                            .foregroundStyle(byteCount > 280 ? Color.mtRemove : Color.mtInk3)
                    }

                    if restored {
                        Label("Draft restored on this device", systemImage: "clock.arrow.circlepath")
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(Color.mtInk2)
                    }

                    TextField("What happened today?", text: $text, axis: .vertical)
                        .font(.body)
                        .foregroundStyle(Color.mtInk)
                        .lineLimit(3 ... 6)
                        .focused($fieldFocused)
                        .accessibilityHint("Up to 280 UTF-8 bytes")
                        .privacySensitive()

                    if let draftError {
                        Text(draftError).font(.footnote).foregroundStyle(Color.mtRemove)
                    }

                    if let errorMessage {
                        Text(errorMessage)
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                    }

                }
                .disabled(isSaving || completed)
                .padding(MTSpace.screen)
            }
            .scrollBounceBehavior(.basedOnSize)
            .scrollDismissesKeyboard(.interactively)
            .background(Color.mtPaper.ignoresSafeArea())
            .navigationTitle("Log an episode")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(completed ? "Done" : "Cancel") {
                        if completed { dismiss() }
                        else if singleLine.isEmpty { discard() } else { confirmDiscard = true }
                    }
                    .disabled(isSaving)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(isSaving ? "Saving…" : "Save") {
                        Task { await save() }
                    }
                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtCTAInk)
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                    .disabled(!canSave)
                }
            }
            .onAppear {
                restore()
                fieldFocused = true
            }
            .task(id: draft) {
                do { try await Task.sleep(for: .milliseconds(300)) } catch { return }
                checkpoint()
            }
            .onChange(of: scenePhase) { _, phase in
                if phase != .active { checkpoint() }
            }
            .onDisappear { checkpoint() }
        }
        .presentationDetents([.medium, .large])
        .interactiveDismissDisabled(isSaving || (!completed && !singleLine.isEmpty))
        .confirmationDialog("Close this episode?", isPresented: $confirmDiscard, titleVisibility: .visible) {
            if recoveryFile != nil {
                Button("Keep draft") {
                    checkpoint()
                    if draftError == nil { dismiss() }
                }
            }
            Button("Discard", role: .destructive) { discard() }
            Button("Keep editing", role: .cancel) {}
        }
    }

    private func restore() {
        guard owner == nil, !store.scope.isEmpty else { return }
        owner = store.scope
        originalScope = scope
        do {
            let file = try EpisodeDraft.location(account: store.scope, scope: scope)
            let saved = try EpisodeDraft.read(file)
            recoveryFile = file
            if let saved {
                persisted = saved
                text = saved.text
                date = saved.date
                restored = true
            }
        } catch {
            draftError = "Local draft unavailable. Save before closing."
        }
    }

    private func checkpoint() {
        guard !completed, owner == store.scope, originalScope == scope, let recoveryFile else { return }
        let current = singleLine.isEmpty ? nil : draft
        do {
            guard try EpisodeDraft.read(recoveryFile) == persisted else {
                draftError = "This draft changed in another window. Copy your text before closing."
                return
            }
            guard current != persisted else { draftError = nil; return }
            if let current { try current.write(recoveryFile) }
            else { try FileManager.default.removeItem(at: recoveryFile) }
            persisted = current
            draftError = nil
        } catch {
            draftError = "Couldn’t update your local draft. Save before closing."
        }
    }

    private func clearDraft() throws {
        guard let recoveryFile, let persisted, try EpisodeDraft.read(recoveryFile) == persisted else { return }
        try FileManager.default.removeItem(at: recoveryFile)
    }

    private func discard() {
        do {
            try clearDraft()
            completed = true
            dismiss()
        } catch {
            draftError = "Couldn’t remove the local draft. Please try again."
        }
    }

    private func save() async {
        guard canSave else { return }
        checkpoint()
        isSaving = true
        fieldFocused = false
        errorMessage = nil
        defer { isSaving = false }
        do {
            try await store.api.addEpisode(
                scope: scope,
                date: ISO8601DateFormatter.dayString(from: date),
                text: singleLine
            )
            completed = true
            draftError = nil
            do { try clearDraft() }
            catch {
                draftError = "Episode saved, but the local draft couldn’t be removed."
            }
            guard owner == store.scope else { return }
            Haptics.success()
            if draftError == nil { dismiss() }
            await store.loadEpisodes()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
