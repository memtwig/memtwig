import SwiftUI

struct SearchView: View {
    @Environment(AppStore.self) private var store

    @State private var query = ""
    @State private var results: [SearchResultItem] = []
    @State private var warning: String?
    @State private var isSearching = false
    @State private var errorMessage: String?
    @State private var hasSearched = false
    @State private var searchTask: Task<Void, Never>?

    var body: some View {
        NavigationStack {
            Group {
                if query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    ContentUnavailableView {
                        Label("Cerca nel vault", systemImage: "magnifyingglass")
                    } description: {
                        Text("Ricerca ibrida semantica + parole chiave su tutte le tue note.")
                    }
                } else if isSearching && results.isEmpty {
                    ProgressView("Cerco…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let errorMessage, results.isEmpty {
                    ContentUnavailableView {
                        Label("Errore ricerca", systemImage: "exclamationmark.triangle")
                    } description: {
                        Text(errorMessage)
                    } actions: {
                        Button("Riprova") { scheduleSearch(immediate: true) }
                            .buttonStyle(.borderedProminent)
                    }
                } else if hasSearched && results.isEmpty {
                    ContentUnavailableView.search(text: query)
                } else {
                    List {
                        if let warning {
                            Section {
                                Label(warning, systemImage: "info.circle")
                                    .font(.footnote)
                                    .foregroundStyle(.secondary)
                            }
                        }

                        Section {
                            ForEach(results) { item in
                                NavigationLink(value: item.path) {
                                    VStack(alignment: .leading, spacing: 5) {
                                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                                            Text(item.displayTitle)
                                                .font(.headline)
                                                .lineLimit(1)
                                            Spacer(minLength: 4)
                                            Text(String(format: "%.2f", item.score))
                                                .font(.caption2.monospacedDigit())
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 2)
                                                .background(.quaternary, in: Capsule())
                                                .foregroundStyle(.secondary)
                                        }

                                        if let headingPath = item.headingPath, !headingPath.isEmpty {
                                            Text(headingPath)
                                                .font(.caption)
                                                .foregroundStyle(Color.accentColor)
                                                .lineLimit(1)
                                        } else if !item.heading.isEmpty {
                                            Text(item.heading)
                                                .font(.caption)
                                                .foregroundStyle(Color.accentColor)
                                                .lineLimit(1)
                                        }

                                        if !item.snippet.isEmpty {
                                            Text(item.snippet)
                                                .font(.subheadline)
                                                .foregroundStyle(.secondary)
                                                .lineLimit(3)
                                        }

                                        Text(item.path)
                                            .font(.caption2)
                                            .foregroundStyle(.tertiary)
                                            .lineLimit(1)
                                    }
                                    .padding(.vertical, 3)
                                }
                            }
                        } header: {
                            Text("\(results.count) risultati")
                        }
                    }
                    .listStyle(.insetGrouped)
                }
            }
            .navigationTitle("Cerca")
            .navigationDestination(for: String.self) { path in
                NoteEditorView(notePath: path)
            }
            .searchable(text: $query, prompt: "Cerca per concetto o parola chiave")
            .onChange(of: query) { _, _ in
                scheduleSearch(immediate: false)
            }
            .onSubmit(of: .search) {
                scheduleSearch(immediate: true)
            }
        }
    }

    private func scheduleSearch(immediate: Bool) {
        searchTask?.cancel()
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            results = []
            warning = nil
            errorMessage = nil
            hasSearched = false
            isSearching = false
            return
        }

        searchTask = Task {
            if !immediate {
                try? await Task.sleep(for: .milliseconds(320))
            }
            guard !Task.isCancelled else { return }
            isSearching = true
            errorMessage = nil
            do {
                let resp = try await store.api.search(query: trimmed, limit: 25)
                guard !Task.isCancelled else { return }
                results = resp.results
                warning = resp.warning
                hasSearched = true
            } catch {
                guard !Task.isCancelled else { return }
                errorMessage = error.localizedDescription
            }
            isSearching = false
        }
    }
}
