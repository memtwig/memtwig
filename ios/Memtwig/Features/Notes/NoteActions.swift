import SwiftUI
import UniformTypeIdentifiers

@MainActor
enum NoteClipboard {
    static func copy(_ text: String) {
        UIPasteboard.general.setItems([[UTType.utf8PlainText.identifier: text]], options: [.localOnly: true])
        Haptics.success()
        UIAccessibility.post(notification: .announcement, argument: "Copied")
    }
}

struct CopyNoteLink: View {
    let path: String
    let title: String

    var body: some View {
        if let link = RichNoteDocument.wikilink(path: path, title: title) {
            Button("Copy wikilink", systemImage: "link") { NoteClipboard.copy(link) }
        } else {
            Button("Copy path", systemImage: "doc.on.doc") { NoteClipboard.copy(path) }
        }
    }
}


struct NoteAction: Identifiable {
    enum Kind: String {
        case rename = "Rename"
        case move = "Move"
        case folder = "New Folder"
    }

    let id = UUID()
    let kind: Kind
    let path: String

    var parent: String {
        kind == .folder ? path : (path as NSString).deletingLastPathComponent
    }

    func destination(name: String, folder: String) -> String? {
        var file = name.trimmingCharacters(in: .whitespacesAndNewlines)
        if kind == .move {
            file = (path as NSString).lastPathComponent
        } else {
            guard !file.isEmpty, !file.hasPrefix("."), !file.contains("/"), !file.contains("\\"),
                  file.rangeOfCharacter(from: .controlCharacters) == nil else { return nil }
            if kind == .folder && ["index.db", "index.db-wal", "index.db-shm"].contains(file.lowercased()) {
                return nil
            }
            if kind == .rename && !file.lowercased().hasSuffix(".md") { file += ".md" }
        }
        let target = folder.isEmpty ? file : folder + "/" + file
        return kind != .folder && target == path ? nil : target
    }
}

struct NoteActions: View {
    @Environment(AppStore.self) private var store
    let path: String
    @Binding var action: NoteAction?

    var body: some View {
        Group {
            Button("Rename", systemImage: "pencil") { action = NoteAction(kind: .rename, path: path) }
            Button("Move", systemImage: "folder") { action = NoteAction(kind: .move, path: path) }
            Button("New Folder", systemImage: "folder.badge.plus") {
                action = NoteAction(kind: .folder, path: (path as NSString).deletingLastPathComponent)
            }
        }
        .disabled(store.me?.isReadOnly == true)
    }
}

struct NoteActionSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    let action: NoteAction
    @State private var folder: String
    @State private var name: String
    @State private var saving = false
    @State private var failure: String?

    init(action: NoteAction) {
        self.action = action
        _folder = State(initialValue: action.parent)
        let file = (action.path as NSString).lastPathComponent
        _name = State(initialValue: action.kind == .rename ? (file as NSString).deletingPathExtension : "")
    }

    private var folders: [String] {
        Set(store.folders + store.notes.map(\.folder) + [action.parent, ""]).sorted()
    }

    private var target: String? { action.destination(name: name, folder: folder) }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    if action.kind != .move {
                        TextField(action.kind == .folder ? "Folder name" : "File name", text: $name)
                            .autocorrectionDisabled()
                            .textInputAutocapitalization(.never)
                    }
                    if action.kind != .rename {
                        Picker(action.kind == .folder ? "Parent folder" : "Destination", selection: $folder) {
                            ForEach(folders, id: \.self) { path in
                                Text(path.isEmpty ? "Vault root" : path).tag(path)
                            }
                        }
                        .pickerStyle(.navigationLink)
                    }
                } footer: {
                    if action.kind == .rename {
                        Text("Renaming the file keeps the title inside the note.")
                    } else if action.kind == .move && action.path.lowercased().hasPrefix("private/") &&
                                !(folder + "/").lowercased().hasPrefix("private/") {
                        Label("Moving this note out of Private makes it available to agents.", systemImage: "lock.open")
                            .foregroundStyle(Color.mtAmberInk)
                    }
                }
                if let target {
                    Text(target).font(.footnote).foregroundStyle(Color.mtInk2)
                }
                if let failure { Text(failure).foregroundStyle(Color.mtRemove) }
            }
            .disabled(saving)
            .scrollContentBackground(.hidden)
            .background(Color.mtCanvas)
            .navigationTitle(action.kind.rawValue)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }.disabled(saving)
                }
                ToolbarItem(placement: .confirmationAction) {
                    if saving { ProgressView() }
                    else {
                        Button(action.kind == .folder ? "Create" : action.kind.rawValue) {
                            Task { await save() }
                        }
                        .disabled(target == nil || store.me?.isReadOnly == true)
                    }
                }
            }
        }
        .fontDesign(.rounded)
        .presentationDetents([.medium, .large])
        .interactiveDismissDisabled(saving)
    }

    private func save() async {
        guard !saving, let target else { return }
        saving = true
        failure = nil
        defer { saving = false }
        let scope = store.scope
        do {
            if action.kind == .folder {
                try await store.api.createFolder(path: target)
                guard scope == store.scope else { return }
                await store.loadNotes()
            } else {
                try await store.moveNote(from: action.path, to: target)
            }
            guard scope == store.scope else { return }
            Haptics.success()
            dismiss()
        } catch { failure = error.localizedDescription }
    }
}
