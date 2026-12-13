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
    @State private var searchTask: Task<Void, Never>?

    private var visibleResults: [SearchResultItem] {
        switch scopeFilter {
        case .all:
            return results
        case .notes:
            return results.filter { $0.agent == nil }
        case .agents:
            return results.filter { $0.agent != nil }
        }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        if !store.recentSearches.isEmpty {
                            VStack(alignment: .leading, spacing: 10) {
                                Text("Recent")
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(Color.mtInk2)
                                    .padding(.horizontal, MTSpace.screen)

                                ForEach(store.recentSearches, id: \.self) { recent in
                                    Button {
                                        query = recent
                                        scheduleSearch(immediate: true)
                                    } label: {
                                        HStack(spacing: 12) {
                                            Image(systemName: "clock")
                                                .foregroundStyle(Color.mtInk3)
                                            Text(recent)
                                                .font(.body)
                                                .foregroundStyle(Color.mtInk)
                                            Spacer()
                                            Image(systemName: "arrow.up.left")
                                                .font(.caption)
                                                .foregroundStyle(Color.mtInk3)
                                        }
                                        .padding(16)
                                        .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
                                        .mtCardShadow(colorScheme)
                                    }
                                    .buttonStyle(.plain)
                                    .padding(.horizontal, MTSpace.cardInset)
                                }
                            }
                            .padding(.top, 8)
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

                        if isSearching && visibleResults.isEmpty {
                            ProgressView()
                                .frame(maxWidth: .infinity)
                                .padding(.top, 48)
                        } else if let errorMessage, visibleResults.isEmpty {
                            ContentUnavailableView("Search failed", systemImage: "exclamationmark.triangle", description: Text(errorMessage))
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
                                        isBestMatch: index == 0,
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
            .searchable(text: $query, prompt: "Search notes by meaning or words")
            .onChange(of: query) { _, _ in
                scheduleSearch(immediate: false)
            }
            .onChange(of: store.vaultChange) { _, _ in
                scheduleSearch(immediate: true)
            }
            .onSubmit(of: .search) {
                store.recordSearch(query)
                scheduleSearch(immediate: true)
            }
        }
    }

    private func scheduleSearch(immediate: Bool) {
        searchTask?.cancel()
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        results = []
        warning = nil
        errorMessage = nil
        hasSearched = false
        isSearching = !trimmed.isEmpty
        guard isSearching else { return }

        searchTask = Task {
            if !immediate {
                try? await Task.sleep(for: .milliseconds(320))
            }
            guard !Task.isCancelled else { return }
            do {
                let resp = try await store.api.search(query: trimmed, limit: 25)
                guard !Task.isCancelled else { return }
                results = resp.results
                warning = resp.warning
                hasSearched = true
            } catch {
                guard !Task.isCancelled else { return }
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
    let userName: String
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let agent = item.agent
        let authors: [Author] = agent.map { [.agent($0), .me(name: userName)] } ?? [.me(name: userName)]
        let primary = authors.first ?? .me(name: userName)

        VStack(alignment: .leading, spacing: 8) {
            if isBestMatch {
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
