import SwiftUI

struct NotesListView: View {
    @Environment(AppStore.self) private var store
    @Binding var showingProfile: Bool

    @State private var selectedFolder: String? = nil
    @State private var filterText = ""
    @State private var showingNewNote = false
    @State private var newlyCreatedPath: String?
    @State private var navigationPath = NavigationPath()

    private var filteredNotes: [NoteSummary] {
        store.notes.filter { note in
            if let folder = selectedFolder {
                if folder == "__root__" {
                    if !note.folder.isEmpty { return false }
                } else if note.folder != folder {
                    return false
                }
            }
            let q = filterText.trimmingCharacters(in: .whitespacesAndNewlines)
            if !q.isEmpty {
                let low = q.lowercased()
                return note.displayTitle.lowercased().contains(low)
                    || note.path.lowercased().contains(low)
                    || note.excerpt.lowercased().contains(low)
            }
            return true
        }
        .sorted { lhs, rhs in
            if lhs.updated != rhs.updated {
                return lhs.updated > rhs.updated
            }
            return lhs.path < rhs.path
        }
    }

    private var availableFolders: [String] {
        let fromNotes = Set(store.notes.map(\.folder).filter { !$0.isEmpty })
        let all = fromNotes.union(store.folders.filter { !$0.isEmpty })
        return all.sorted()
    }

    var body: some View {
        NavigationStack(path: $navigationPath) {
            Group {
                if store.isLoadingNotes && store.notes.isEmpty {
                    ProgressView("Carico le note…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let err = store.notesError, store.notes.isEmpty {
                    ContentUnavailableView {
                        Label("Impossibile caricare le note", systemImage: "wifi.exclamationmark")
                    } description: {
                        Text(err)
                    } actions: {
                        Button("Riprova") {
                            Task { await store.loadNotes() }
                        }
                        .buttonStyle(.borderedProminent)
                    }
                } else if filteredNotes.isEmpty {
                    ContentUnavailableView {
                        Label(
                            filterText.isEmpty ? "Nessuna nota" : "Nessun risultato",
                            systemImage: "doc.text"
                        )
                    } description: {
                        Text(filterText.isEmpty
                             ? "Tocca + per creare la tua prima nota nel vault."
                             : "Nessuna nota corrisponde a \"\(filterText)\".")
                    } actions: {
                        if filterText.isEmpty {
                            Button("Nuova nota") { showingNewNote = true }
                                .buttonStyle(.borderedProminent)
                        }
                    }
                } else {
                    List {
                        ForEach(filteredNotes) { note in
                            NavigationLink(value: note.path) {
                                NoteRowView(note: note)
                            }
                            .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                                Button(role: .destructive) {
                                    Task { await store.deleteNote(path: note.path) }
                                } label: {
                                    Label("Elimina", systemImage: "trash")
                                }
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                }
            }
            .navigationTitle(selectedFolderTitle)
            .navigationDestination(for: String.self) { path in
                NoteEditorView(notePath: path)
            }
            .searchable(text: $filterText, prompt: "Filtra note")
            .refreshable {
                await store.loadNotes()
            }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Menu {
                        Button {
                            selectedFolder = nil
                        } label: {
                            Label("Tutte le note (\(store.notes.count))", systemImage: selectedFolder == nil ? "checkmark" : "tray.full")
                        }
                        if store.notes.contains(where: { $0.folder.isEmpty }) {
                            Button {
                                selectedFolder = "__root__"
                            } label: {
                                Label("Radice", systemImage: selectedFolder == "__root__" ? "checkmark" : "folder")
                            }
                        }
                        if !availableFolders.isEmpty {
                            Divider()
                            ForEach(availableFolders, id: \.self) { folder in
                                Button {
                                    selectedFolder = folder
                                } label: {
                                    Label(
                                        folder,
                                        systemImage: selectedFolder == folder
                                            ? "checkmark"
                                            : (folder.hasPrefix("private") ? "lock.fill" : "folder")
                                    )
                                }
                            }
                        }
                    } label: {
                        Label("Cartelle", systemImage: "folder")
                    }
                }

                ToolbarItemGroup(placement: .topBarTrailing) {
                    Button {
                        showingNewNote = true
                    } label: {
                        Image(systemName: "square.and.pencil")
                    }
                    .accessibilityLabel("Nuova nota")

                    Button {
                        showingProfile = true
                    } label: {
                        Image(systemName: "person.crop.circle")
                    }
                    .accessibilityLabel("Account")
                }
            }
            .sheet(isPresented: $showingNewNote) {
                NewNoteSheet(folders: availableFolders, defaultFolder: selectedFolder == "__root__" ? "" : (selectedFolder ?? "")) { createdPath in
                    navigationPath.append(createdPath)
                }
            }
        }
    }

    private var selectedFolderTitle: String {
        switch selectedFolder {
        case nil: return "Note"
        case "__root__": return "Radice"
        case let f?: return f
        }
    }
}

private struct NoteRowView: View {
    let note: NoteSummary

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(note.displayTitle)
                    .font(.headline)
                    .lineLimit(1)
                Spacer(minLength: 4)
                if !note.inAIContext {
                    Image(systemName: "lock.fill")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .accessibilityLabel("Privata, esclusa dal contesto AI")
                }
                if !note.updated.isEmpty {
                    Text(note.updated)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
            }

            if !note.excerpt.isEmpty {
                Text(note.excerpt)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }

            HStack(spacing: 8) {
                Label(note.displayFolder, systemImage: note.inAIContext ? "folder" : "lock")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .lineLimit(1)

                if !note.status.isEmpty {
                    Text(note.status)
                        .font(.caption2.weight(.medium))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 1)
                        .background(.quaternary, in: Capsule())
                        .foregroundStyle(.secondary)
                }
            }
        }
        .padding(.vertical, 3)
    }
}

private struct NewNoteSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let folders: [String]
    let defaultFolder: String
    let onCreated: (String) -> Void

    @State private var title = ""
    @State private var folder = ""
    @State private var initialBody = ""
    @State private var isSaving = false
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            Form {
                Section("Dettagli") {
                    TextField("Titolo nota", text: $title)
                    TextField("Cartella (es. progetti, private)", text: $folder)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    if !folders.isEmpty {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 8) {
                                ForEach(folders, id: \.self) { f in
                                    Button(f) { folder = f }
                                        .buttonStyle(.bordered)
                                        .controlSize(.small)
                                }
                            }
                            .padding(.vertical, 2)
                        }
                    }
                }

                Section("Contenuto iniziale") {
                    TextEditor(text: $initialBody)
                        .frame(minHeight: 160)
                }

                if let errorMessage {
                    Section {
                        Text(errorMessage)
                            .foregroundStyle(.red)
                            .font(.subheadline)
                    }
                }
            }
            .navigationTitle("Nuova nota")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Annulla") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Crea") {
                        Task { await createNote() }
                    }
                    .fontWeight(.semibold)
                    .disabled(isSaving || title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .onAppear {
                folder = defaultFolder
            }
        }
    }

    private func createNote() async {
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }

        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let slug = cleanTitle
            .lowercased()
            .replacingOccurrences(of: "[^a-z0-9]+", with: "-", options: .regularExpression)
            .trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        let filename = (slug.isEmpty ? "nota" : slug) + ".md"
        let cleanFolder = folder.trimmingCharacters(in: CharacterSet(charactersIn: "/ "))
        let path = cleanFolder.isEmpty ? filename : "\(cleanFolder)/\(filename)"

        let today = ISO8601DateFormatter.dayString()
        let body = initialBody.trimmingCharacters(in: .whitespacesAndNewlines)
        let markdown = """
        # \(cleanTitle)
        stato: attivo
        Aggiornato: \(today)

        \(body)
        """

        do {
            let saved = try await store.api.saveNote(path: path, content: markdown)
            await store.loadNotes()
            dismiss()
            onCreated(saved.path)
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

extension ISO8601DateFormatter {
    static func dayString(from date: Date = Date()) -> String {
        let df = DateFormatter()
        df.calendar = Calendar(identifier: .gregorian)
        df.locale = Locale(identifier: "en_US_POSIX")
        df.dateFormat = "yyyy-MM-dd"
        return df.string(from: date)
    }
}
