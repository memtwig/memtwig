import SwiftUI

struct EpisodesView: View {
    @Environment(AppStore.self) private var store
    @Binding var showingProfile: Bool

    @State private var showingAddEpisode = false
    @State private var zoomedSpan: EpisodeSpan?

    var body: some View {
        NavigationStack {
            Group {
                if store.isLoadingEpisodes && store.episodeSpans.isEmpty {
                    ProgressView("Carico gli episodi…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let err = store.episodesError, store.episodeSpans.isEmpty {
                    ContentUnavailableView {
                        Label("Impossibile caricare gli episodi", systemImage: "exclamationmark.triangle")
                    } description: {
                        Text(err)
                    } actions: {
                        Button("Riprova") {
                            Task { await store.loadEpisodes() }
                        }
                        .buttonStyle(.borderedProminent)
                    }
                } else if store.episodeSpans.isEmpty {
                    ContentUnavailableView {
                        Label("Nessun episodio", systemImage: "clock.arrow.trianglehead.counterclockwise.rotate.90")
                    } description: {
                        Text("Gli episodi tracciano eventi e traguardi con compressione logaritmica nel tempo.")
                    } actions: {
                        Button("Aggiungi episodio") { showingAddEpisode = true }
                            .buttonStyle(.borderedProminent)
                    }
                } else {
                    List {
                        Section {
                            HStack {
                                Label("\(store.episodeTotal) episodi totali", systemImage: "timeline.selection")
                                    .font(.subheadline)
                                Spacer()
                                if store.episodePendingCount > 0 {
                                    Text("\(store.episodePendingCount) da comprimere")
                                        .font(.caption.weight(.medium))
                                        .padding(.horizontal, 8)
                                        .padding(.vertical, 3)
                                        .background(Color.accentColor.opacity(0.15), in: Capsule())
                                        .foregroundStyle(Color.accentColor)
                                }
                            }
                        }

                        Section("Timeline (\(store.episodeScope))") {
                            ForEach(store.episodeSpans.reversed()) { span in
                                if span.isBlock {
                                    Button {
                                        zoomedSpan = span
                                    } label: {
                                        EpisodeRowView(span: span)
                                    }
                                    .buttonStyle(.plain)
                                } else {
                                    EpisodeRowView(span: span)
                                        .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                                            if span.forgotten != true {
                                                Button(role: .destructive) {
                                                    Task { await forgetEpisode(idx: span.start) }
                                                } label: {
                                                    Label("Dimentica", systemImage: "eye.slash")
                                                }
                                            }
                                        }
                                }
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                }
            }
            .navigationTitle("Episodi")
            .refreshable {
                await store.loadEpisodes()
            }
            .toolbar {
                if store.episodeScopes.count > 1 {
                    ToolbarItem(placement: .topBarLeading) {
                        Menu {
                            ForEach(store.episodeScopes, id: \.self) { sc in
                                Button {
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

                ToolbarItemGroup(placement: .topBarTrailing) {
                    Button {
                        showingAddEpisode = true
                    } label: {
                        Image(systemName: "plus")
                    }
                    .accessibilityLabel("Nuovo episodio")

                    Button {
                        showingProfile = true
                    } label: {
                        Image(systemName: "person.crop.circle")
                    }
                    .accessibilityLabel("Account")
                }
            }
            .sheet(isPresented: $showingAddEpisode) {
                AddEpisodeSheet(scope: store.episodeScope)
            }
            .sheet(item: $zoomedSpan) { span in
                EpisodeZoomSheet(scope: store.episodeScope, span: span)
            }
        }
    }

    private func forgetEpisode(idx: Int) async {
        do {
            try await store.api.forgetEpisode(scope: store.episodeScope, idx: idx)
            await store.loadEpisodes()
        } catch {
            store.episodesError = error.localizedDescription
        }
    }
}

private struct EpisodeRowView: View {
    let span: EpisodeSpan

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                if span.isBlock {
                    Label("\(span.size) episodi", systemImage: "rectangle.compress.vertical")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Color.accentColor)
                } else {
                    Text(span.date?.isEmpty == false ? (span.date ?? "") : "#\(span.start)")
                        .font(.caption.monospacedDigit().weight(.medium))
                        .foregroundStyle(.secondary)
                }

                Spacer()

                if span.isBlock {
                    Image(systemName: "chevron.right")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.tertiary)
                } else if span.forgotten == true {
                    Text("dimenticato")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
            }

            Text(span.displayText)
                .font(.body)
                .foregroundStyle(span.forgotten == true ? .tertiary : .primary)
                .strikethrough(span.forgotten == true)
        }
        .padding(.vertical, 3)
    }
}

private struct AddEpisodeSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let scope: String
    @State private var text = ""
    @State private var date = Date()
    @State private var isSaving = false
    @State private var errorMessage: String?

    private var byteCount: Int { text.utf8.count }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    DatePicker("Data", selection: $date, displayedComponents: .date)
                    TextField("Cosa è successo (1 riga, max 280 byte)", text: $text, axis: .vertical)
                        .lineLimit(3 ... 6)
                } footer: {
                    HStack {
                        Text("Scope: \(scope)")
                        Spacer()
                        Text("\(byteCount)/280 byte")
                            .monospacedDigit()
                            .foregroundStyle(byteCount > 280 ? .red : .secondary)
                    }
                }

                if let errorMessage {
                    Section {
                        Text(errorMessage)
                            .foregroundStyle(.red)
                            .font(.subheadline)
                    }
                }
            }
            .navigationTitle("Nuovo episodio")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Annulla") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Salva") {
                        Task { await save() }
                    }
                    .fontWeight(.semibold)
                    .disabled(isSaving || text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || byteCount > 280)
                }
            }
        }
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
            await store.loadEpisodes()
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

private struct EpisodeZoomSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let scope: String
    let span: EpisodeSpan

    @State private var children: [EpisodeSpan] = []
    @State private var isLoading = true
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            Group {
                if isLoading {
                    ProgressView("Espando il blocco…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let errorMessage {
                    ContentUnavailableView("Errore", systemImage: "exclamationmark.triangle", description: Text(errorMessage))
                } else {
                    List {
                        if let summary = span.summary, !summary.isEmpty {
                            Section("Sintesi") {
                                Text(summary)
                                    .font(.subheadline)
                            }
                        }
                        Section("Dettaglio [\(span.start)..\(span.end))") {
                            ForEach(children.reversed()) { child in
                                EpisodeRowView(span: child)
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                }
            }
            .navigationTitle("Blocco \(span.size) episodi")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Chiudi") { dismiss() }
                }
            }
            .task {
                isLoading = true
                errorMessage = nil
                do {
                    let resp = try await store.api.zoomEpisode(scope: scope, start: span.start, end: span.end)
                    children = resp.spans
                } catch {
                    errorMessage = error.localizedDescription
                }
                isLoading = false
            }
        }
    }
}
