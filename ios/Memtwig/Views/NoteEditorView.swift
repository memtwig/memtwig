import SwiftUI

struct NoteEditorView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let notePath: String

    enum Mode: String, CaseIterable {
        case read = "Lettura"
        case edit = "Modifica"
    }

    @State private var detail: NoteDetail?
    @State private var draft = ""
    @State private var mode: Mode = .read
    @State private var isLoading = true
    @State private var isSaving = false
    @State private var errorMessage: String?
    @State private var showDeleteConfirm = false

    private var isDirty: Bool {
        guard let detail else { return false }
        return draft != detail.content
    }

    var body: some View {
        Group {
            if isLoading {
                ProgressView("Apro la nota…")
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let errorMessage, detail == nil {
                ContentUnavailableView {
                    Label("Errore caricamento", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(errorMessage)
                } actions: {
                    Button("Riprova") {
                        Task { await load() }
                    }
                    .buttonStyle(.borderedProminent)
                }
            } else {
                VStack(spacing: 0) {
                    if let errorMessage {
                        HStack(spacing: 8) {
                            Image(systemName: "exclamationmark.triangle.fill")
                            Text(errorMessage)
                                .font(.footnote)
                            Spacer()
                        }
                        .foregroundStyle(.red)
                        .padding(.horizontal)
                        .padding(.vertical, 8)
                        .background(Color.red.opacity(0.1))
                    }

                    if mode == .read {
                        ScrollView {
                            VStack(alignment: .leading, spacing: 14) {
                                metadataBar
                                MarkdownReaderView(markdown: draft)
                            }
                            .padding(.horizontal, 20)
                            .padding(.vertical, 16)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        }
                    } else {
                        TextEditor(text: $draft)
                            .font(.system(.body, design: .monospaced))
                            .scrollContentBackground(.visible)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                    }
                }
            }
        }
        .navigationTitle(detail?.displayTitle ?? (notePath as NSString).lastPathComponent)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                Picker("Modalità", selection: $mode) {
                    ForEach(Mode.allCases, id: \.self) { m in
                        Text(m.rawValue).tag(m)
                    }
                }
                .pickerStyle(.segmented)
                .frame(maxWidth: 190)
            }

            ToolbarItemGroup(placement: .topBarTrailing) {
                if isDirty {
                    Button {
                        Task { await save() }
                    } label: {
                        if isSaving {
                            ProgressView()
                        } else {
                            Text("Salva").fontWeight(.semibold)
                        }
                    }
                    .disabled(isSaving)
                }

                Menu {
                    Button {
                        UIPasteboard.general.string = draft
                    } label: {
                        Label("Copia Markdown", systemImage: "doc.on.doc")
                    }
                    Button {
                        UIPasteboard.general.string = notePath
                    } label: {
                        Label("Copia percorso", systemImage: "link")
                    }
                    Divider()
                    Button(role: .destructive) {
                        showDeleteConfirm = true
                    } label: {
                        Label("Elimina nota", systemImage: "trash")
                    }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
            }
        }
        .confirmationDialog("Eliminare questa nota?", isPresented: $showDeleteConfirm, titleVisibility: .visible) {
            Button("Elimina", role: .destructive) {
                Task {
                    await store.deleteNote(path: notePath)
                    dismiss()
                }
            }
            Button("Annulla", role: .cancel) {}
        } message: {
            Text(notePath)
        }
        .task(id: notePath) {
            await load()
        }
    }

    @ViewBuilder
    private var metadataBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                Label(notePath, systemImage: "doc.text")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 5)
                    .background(.quaternary.opacity(0.6), in: Capsule())

                if let detail {
                    if !detail.inAIContext {
                        Label("Privata", systemImage: "lock.fill")
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.orange)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(Color.orange.opacity(0.14), in: Capsule())
                    }
                    if !detail.status.isEmpty {
                        Text(detail.status)
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.secondary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(.quaternary.opacity(0.6), in: Capsule())
                    }
                    if !detail.updated.isEmpty {
                        Label(detail.updated, systemImage: "calendar")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(.quaternary.opacity(0.6), in: Capsule())
                    }
                }
            }
        }
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        defer { isLoading = false }
        do {
            let loaded = try await store.api.fetchNote(path: notePath)
            detail = loaded
            draft = loaded.content
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func save() async {
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }
        do {
            let updated = try await store.api.saveNote(path: notePath, content: draft)
            detail = updated
            draft = updated.content
            await store.loadNotes()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

/// Lightweight native SwiftUI Markdown block renderer (headings, lists, quotes, code fences, inline formatting).
private struct MarkdownReaderView: View {
    let markdown: String

    private enum Block: Identifiable {
        case heading(id: Int, level: Int, text: String)
        case code(id: Int, content: String)
        case quote(id: Int, text: String)
        case bullet(id: Int, text: String)
        case paragraph(id: Int, text: String)

        var id: Int {
            switch self {
            case let .heading(id, _, _),
                 let .code(id, _),
                 let .quote(id, _),
                 let .bullet(id, _),
                 let .paragraph(id, _):
                return id
            }
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(parseBlocks()) { block in
                switch block {
                case let .heading(_, level, text):
                    inlineMarkdown(text)
                        .font(level == 1 ? .title.bold() : (level == 2 ? .title2.bold() : .title3.weight(.semibold)))
                        .padding(.top, level == 1 ? 4 : 8)

                case let .code(_, content):
                    ScrollView(.horizontal, showsIndicators: false) {
                        Text(content)
                            .font(.system(.footnote, design: .monospaced))
                            .textSelection(.enabled)
                            .padding(12)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 12, style: .continuous))

                case let .quote(_, text):
                    HStack(alignment: .top, spacing: 10) {
                        RoundedRectangle(cornerRadius: 2)
                            .fill(Color.accentColor.opacity(0.6))
                            .frame(width: 3)
                        inlineMarkdown(text)
                            .foregroundStyle(.secondary)
                    }
                    .padding(.vertical, 2)

                case let .bullet(_, text):
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text("•")
                            .foregroundStyle(.secondary)
                        inlineMarkdown(text)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }

                case let .paragraph(_, text):
                    inlineMarkdown(text)
                        .lineSpacing(3)
                }
            }
        }
        .textSelection(.enabled)
    }

    private func inlineMarkdown(_ raw: String) -> Text {
        if let attr = try? AttributedString(
            markdown: raw,
            options: AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        ) {
            return Text(attr)
        }
        return Text(raw)
    }

    private func parseBlocks() -> [Block] {
        let lines = markdown.components(separatedBy: .newlines)
        var blocks: [Block] = []
        var i = 0
        var nextID = 0

        while i < lines.count {
            let line = lines[i]
            let trimmed = line.trimmingCharacters(in: .whitespaces)

            if trimmed.isEmpty {
                i += 1
                continue
            }

            if trimmed.hasPrefix("```") {
                i += 1
                var codeLines: [String] = []
                while i < lines.count && !lines[i].trimmingCharacters(in: .whitespaces).hasPrefix("```") {
                    codeLines.append(lines[i])
                    i += 1
                }
                if i < lines.count { i += 1 }
                blocks.append(.code(id: nextID, content: codeLines.joined(separator: "\n")))
                nextID += 1
                continue
            }

            if trimmed.hasPrefix("### ") {
                blocks.append(.heading(id: nextID, level: 3, text: String(trimmed.dropFirst(4))))
                nextID += 1
                i += 1
                continue
            }
            if trimmed.hasPrefix("## ") {
                blocks.append(.heading(id: nextID, level: 2, text: String(trimmed.dropFirst(3))))
                nextID += 1
                i += 1
                continue
            }
            if trimmed.hasPrefix("# ") {
                blocks.append(.heading(id: nextID, level: 1, text: String(trimmed.dropFirst(2))))
                nextID += 1
                i += 1
                continue
            }
            if trimmed.hasPrefix("> ") {
                blocks.append(.quote(id: nextID, text: String(trimmed.dropFirst(2))))
                nextID += 1
                i += 1
                continue
            }
            if trimmed.hasPrefix("- ") || trimmed.hasPrefix("* ") {
                blocks.append(.bullet(id: nextID, text: String(trimmed.dropFirst(2))))
                nextID += 1
                i += 1
                continue
            }

            var paraLines: [String] = [line]
            i += 1
            while i < lines.count {
                let nextTrim = lines[i].trimmingCharacters(in: .whitespaces)
                if nextTrim.isEmpty || nextTrim.hasPrefix("#") || nextTrim.hasPrefix("- ") || nextTrim.hasPrefix("* ") || nextTrim.hasPrefix("> ") || nextTrim.hasPrefix("```") {
                    break
                }
                paraLines.append(lines[i])
                i += 1
            }
            blocks.append(.paragraph(id: nextID, text: paraLines.joined(separator: "\n")))
            nextID += 1
        }
        return blocks
    }
}
