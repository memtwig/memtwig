import SwiftUI

enum SearchScopeFilter: String, CaseIterable, Identifiable {
    case all = "All"
    case notes = "Notes"
    case agents = "Agents"

    var id: String { rawValue }
}

struct SearchScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme

    @State private var query = ""
    @State private var scopeFilter: SearchScopeFilter = .all
    @State private var results: [SearchResultItem] = []
    @State private var warning: String?
    @State private var isSearching = false
    @State private var errorMessage: String?
    @State private var hasSearched = false
    @State private var recentSelection: String?
    @State private var searchTask: Task<Void, Never>?

    @State private var localResults: [SearchResultItem] = []
    @State private var completedInput: LocalNoteSearch?
    @State private var lastRevision: UUID?
    @State private var active = false
    @State private var confirmClear = false

    private var snapshot: LocalNoteSearch {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        return LocalNoteSearch(query: term, notes: term.isEmpty ? [] : store.notes,
                               drafts: term.isEmpty ? [:] : store.drafts.mapValues(\.draft),
                               deleting: store.deleting)
    }

    private func hits(for input: LocalNoteSearch) -> [SearchResultItem] {
        let local = completedInput == input ? localResults : []
        let items = input.merged(local: local, server: results)
        switch scopeFilter {
        case .all: return items
        case .notes: return items.filter { $0.agent == nil }
        case .agents: return items.filter { $0.agent != nil }
        }
    }

    private var recent: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text("Recent")
                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtInk2)
                Spacer()
                Button("Clear") { confirmClear = true }
                    .font(.subheadline)
                    .frame(minHeight: 44)
                    .confirmationDialog("Clear recent searches?", isPresented: $confirmClear) {
                        Button("Clear recent searches", role: .destructive) { store.removeRecentSearch() }
                    }
            }
            .padding(.horizontal, MTSpace.screen)
            VStack(spacing: 0) {
                ForEach(store.recentSearches, id: \.self) { recent in
                    HStack(spacing: 0) {
                        Button {
                            recentSelection = recent
                            query = recent
                            store.recordSearch(recent)
                        } label: {
                            HStack(spacing: 12) {
                                Image(systemName: "clock").foregroundStyle(Color.mtInk3)
                                Text(recent).lineLimit(1).foregroundStyle(Color.mtInk)
                                Spacer()
                            }
                            .padding(.leading, 16)
                            .frame(minHeight: 50)
                            .contentShape(Rectangle())
                        }
                        Button {
                            store.removeRecentSearch(recent)
                        } label: {
                            Image(systemName: "xmark")
                                .font(.footnote.weight(.medium))
                                .foregroundStyle(Color.mtInk3)
                                .frame(width: 44, height: 44)
                                .contentShape(Rectangle())
                        }
                        .accessibilityLabel("Remove \(recent) from recent searches")
                    }
                    .buttonStyle(.plain)
                }
            }
            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
            .mtCardShadow(colorScheme)
            .padding(.horizontal, MTSpace.cardInset)
        }
    }

    var body: some View {
        let input = snapshot
        let visibleResults = hits(for: input)
        let searching = isSearching || completedInput != input
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        if !store.recentSearches.isEmpty {
                            recent
                        } else {
                            ContentUnavailableView {
                                Label("Search your shared brain", systemImage: "magnifyingglass")
                            } description: {
                                Text("Find notes by meaning or exact words across everything you and your agents wrote.")
                            }
                            .padding(.top, 56)
                        }
                    } else {
                        FilterPillRow(options: SearchScopeFilter.allCases, selection: $scopeFilter) { $0.rawValue }
                            .padding(.vertical, -6)

                        if let warning {
                            Text(warning)
                                .font(.footnote)
                                .foregroundStyle(Color.mtInk2)
                                .padding(.horizontal, MTSpace.screen)
                        }

                        if errorMessage != nil && !visibleResults.isEmpty {
                            HStack {
                                Label("Showing drafts and saved previews", systemImage: "iphone")
                                    .foregroundStyle(Color.mtInk2)
                                Spacer()
                                Button("Retry") { scheduleSearch(immediate: true) }
                                    .frame(minHeight: 44)
                            }
                            .font(.footnote)
                            .padding(.horizontal, MTSpace.screen)
                        }

                        if searching && visibleResults.isEmpty {
                            ProgressView()
                                .frame(maxWidth: .infinity)
                                .padding(.top, 48)
                        } else if let errorMessage, visibleResults.isEmpty {
                            ContentUnavailableView {
                                Label("Search failed", systemImage: "exclamationmark.triangle")
                            } description: {
                                Text(errorMessage)
                            } actions: {
                                Button("Try again") { scheduleSearch(immediate: true) }
                            }
                                .padding(.top, 36)
                        } else if hasSearched && visibleResults.isEmpty {
                            ContentUnavailableView.search(text: query)
                                .padding(.top, 36)
                        } else {
                            ForEach(Array(visibleResults.enumerated()), id: \.element.id) { index, item in
                                NavigationLink(value: item.path) {
                                    SearchResultCard(
                                        item: item,
                                        query: query,
                                        isBestMatch: index == 0 && results.first?.id == item.id,
                                        isDraft: input.drafts[item.path] != nil,
                                        userName: store.userName
                                    )
                                }
                                .buttonStyle(.plain)
                                .padding(.horizontal, MTSpace.cardInset)
                            }
                        }
                    }
                }
                .padding(.top, 8)
                .padding(.bottom, 100)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .navigationTitle("Search")
            .navigationBarTitleDisplayMode(.large)
            .navigationDestination(for: String.self) { path in
                NoteEditorScreen(notePath: path)
            }
            .scrollDismissesKeyboard(.interactively)
            .searchable(text: $query, prompt: "Search notes by meaning or words")
            .task(id: input) {
                guard !input.query.isEmpty else {
                    localResults = []
                    completedInput = nil
                    return
                }
                do {
                    try await Task.sleep(for: .milliseconds(65))
                    let matches = try await input.matches()
                    try Task.checkCancellation()
                    localResults = matches
                    completedInput = input
                } catch { /* Replaced by a newer query or vault snapshot. */ }
            }
            .onChange(of: query) { _, value in
                scheduleSearch(immediate: value == recentSelection)
                recentSelection = nil
            }
            .onChange(of: store.vaultChange) { _, _ in
                scheduleSearch(immediate: true)
            }
            .onChange(of: store.searchRevision) { _, _ in
                if active { scheduleSearch(immediate: false) }
            }
            .onDisappear {
                active = false
                searchTask?.cancel()
            }
            .onAppear {
                active = true
                if isSearching || lastRevision != store.searchRevision { scheduleSearch(immediate: true) }
            }
            .onSubmit(of: .search) {
                store.recordSearch(query)
                scheduleSearch(immediate: true)
            }
        }
    }

    private func scheduleSearch(immediate: Bool) {
        searchTask?.cancel()
        lastRevision = store.searchRevision
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        results = []
        warning = nil
        errorMessage = nil
        hasSearched = false
        isSearching = !trimmed.isEmpty
        guard isSearching, active else { return }

        let account = store.scope
        searchTask = Task {
            if !immediate {
                try? await Task.sleep(for: .milliseconds(320))
            }
            guard !Task.isCancelled, store.scope == account else { return }
            do {
                let resp = try await store.api.search(query: trimmed, limit: 25)
                guard !Task.isCancelled, store.scope == account else { return }
                results = resp.results
                warning = resp.warning
                hasSearched = true
            } catch {
                guard !Task.isCancelled, store.scope == account else { return }
                results = []
                warning = nil
                errorMessage = error.localizedDescription
            }
            isSearching = false
        }
    }
}

private struct SearchResultCard: View {
    let item: SearchResultItem
    let query: String
    let isBestMatch: Bool
    let isDraft: Bool
    let userName: String
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let agent = item.agent
        let authors: [Author] = agent.map { [.agent($0), .me(name: userName)] } ?? [.me(name: userName)]
        let primary = authors.first ?? .me(name: userName)

        VStack(alignment: .leading, spacing: 8) {
            if isDraft {
                Label("Local draft", systemImage: "doc.badge.clock")
                    .font(.system(.caption, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtAmberInk)
            } else if isBestMatch {
                Text("Best match")
                    .font(.system(.caption, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtAmberInk)
            }

            Text(highlighted(item.displayTitle))
                .font(.system(size: 17.5, weight: .semibold, design: .rounded))
                .foregroundStyle(Color.mtInk)
                .lineLimit(1)

            if let hp = item.headingPath, !hp.isEmpty {
                Text(hp)
                    .font(.caption)
                    .foregroundStyle(Color.mtInk3)
                    .lineLimit(1)
            } else if !item.heading.isEmpty {
                Text(item.heading)
                    .font(.caption)
                    .foregroundStyle(Color.mtInk3)
                    .lineLimit(1)
            }

            if !item.cleanSnippet.isEmpty {
                Text(highlighted(item.cleanSnippet, excerpt: true))
                    .font(.subheadline)
                    .foregroundStyle(Color.mtInk2)
                    .lineLimit(2)
            }

            HStack(spacing: 8) {
                AvatarStack(authors: authors, size: 20, maxVisible: 2, ringColor: .mtSurface)
                Text(primary.displayName)
                    .font(.footnote.weight(.medium))
                    .foregroundStyle(Color.mtInk2)
                Spacer()
                Text(item.matchReason)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(Color.mtInk3)
            }
            .padding(.top, 2)
        }
        .padding(MTSpace.cardPadding)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
        .mtCardShadow(colorScheme)
    }

    private func highlighted(_ source: String, excerpt: Bool = false) -> AttributedString {
        let terms = query.split(whereSeparator: { $0.isWhitespace }).map(String.init)
        let options: String.CompareOptions = [.caseInsensitive, .diacriticInsensitive]
        var text = source
        if excerpt, let first = terms.compactMap({ source.range(of: $0, options: options)?.lowerBound }).min(),
           let start = source.index(first, offsetBy: -35, limitedBy: source.startIndex), start > source.startIndex {
            text = "…" + source[start...]
        }
        var result = AttributedString(text)
        for term in terms {
            var start = text.startIndex
            while start < text.endIndex,
                  let match = text.range(of: term, options: options, range: start..<text.endIndex),
                  !match.isEmpty {
                if let range = Range(match, in: result) {
                    result[range].backgroundColor = Color.mtAmberSoft
                    result[range].foregroundColor = Color.mtAmberInk
                }
                start = match.upperBound
            }
        }
        return result
    }
}
