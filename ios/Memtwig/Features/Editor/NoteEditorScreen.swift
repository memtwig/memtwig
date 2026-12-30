import SwiftUI
import UniformTypeIdentifiers

/// Capture a value snapshot. Serialize only if the user actually exports it.
private struct MarkdownExport: Transferable {
    let filename: String
    let document: RichNoteDocument

    static var transferRepresentation: some TransferRepresentation {
        DataRepresentation(exportedContentType: UTType(filenameExtension: "md") ?? .plainText) { item in
            Data(item.document.toMarkdown().utf8)
        }
        .suggestedFileName { $0.filename }
        ProxyRepresentation(exporting: { $0.document.toMarkdown() })
    }
}


struct NoteEditorScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme

    @State private var notePath: String
    @State private var noteAction: NoteAction?
    @State private var showingConnections = false

    init(notePath: String) {
        _notePath = State(initialValue: notePath)
    }

    @State private var detail: NoteDetail?
    @State private var document = RichNoteDocument(title: "", preservedHeaders: [], blocks: [])
    @State private var buffer: NoteBuffer?
    @State private var isLoading = true
    @State private var loadGeneration = 0
    @State private var errorMessage: String?

    @State private var showAgentEdits = true
    @State private var showingLinkPicker = false
    @State private var showDeleteConfirm = false
    @State private var activeBlockID: UUID?
    @State private var linkedNoteToOpen: String?
    @State private var actionError: String?
    @State private var showingFind = false
    @State private var findResult: UUID?
    @State private var titleID = UUID()

    @State private var autosaveTask: Task<Void, Never>?
    @FocusState private var focusedBlock: UUID?
    @FocusState private var titleFocused: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var coauthors: [Author] {
        var list: [Author] = document.agentsInDocument.map { .agent($0) }
        list.append(.me(name: store.userName))
        return list
    }

    private var isEditing: Bool {
        focusedBlock != nil
    }

    var body: some View {
        let coauthors = self.coauthors
        ZStack {
            Color.mtPaper.ignoresSafeArea()

            if isLoading {
                ProgressView()
                    .tint(.mtInk2)
            } else if let errorMessage, buffer == nil {
                unavailableNote(errorMessage)
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 14) {
                            // Borderless Apple Notes–style rounded title
                            TextField("Title", text: $document.title)
                                .focused($titleFocused)
                                .submitLabel(.next)
                                .onSubmit {
                                    if let first = document.blocks.first { focusedBlock = first.id }
                                    else { appendBlock(.paragraph) }
                                }
                                .font(.system(size: 30, weight: .semibold, design: .rounded))
                                .foregroundStyle(Color.mtInk)
                                .onChange(of: document.title) { _, _ in scheduleAutosave() }
                                .modifier(FindMarker(active: findResult == titleID))
                                .id(titleID)

                            // Calm metadata row + "Agent edits" toggle
                            HStack(spacing: 12) {
                                if let detail, !detail.updated.isEmpty {
                                    Text("Edited \(NoteDayGroup.relativeLabel(from: detail.updated))")
                                        .font(.footnote)
                                        .foregroundStyle(Color.mtInk3)
                                }
                                if let detail, !detail.inAIContext {
                                    Label("Private", systemImage: "lock.fill")
                                        .font(.caption.weight(.semibold))
                                        .foregroundStyle(Color.mtAmberInk)
                                }
                                Spacer()

                                if coauthors.count > 1 {
                                    Button {
                                        Haptics.light()
                                        withAnimation(.snappy(duration: 0.2)) {
                                            showAgentEdits.toggle()
                                        }
                                    } label: {
                                        HStack(spacing: 5) {
                                            Circle()
                                                .fill(showAgentEdits ? Color.mtCTA : Color.mtInk3.opacity(0.4))
                                                .frame(width: 7, height: 7)
                                            Text("Agent edits")
                                                .font(.caption.weight(.semibold))
                                                .foregroundStyle(showAgentEdits ? Color.mtInk : Color.mtInk3)
                                        }
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 5)
                                        .background(Color.mtPill, in: Capsule())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(.bottom, 6)

                            // Native blocks with lossless inline Markdown
                            ForEach($document.blocks) { $block in
                                WYSIWYGBlockView(
                                    block: $block,
                                    showAgentEdits: showAgentEdits,
                                    isEditing: isEditing,
                                    focusedBlock: $focusedBlock,
                                    onFocus: { activeBlockID = block.id },
                                    onMutated: {
                                        applyInstantShortcuts(for: block.id)
                                        scheduleAutosave()
                                    },
                                    onKeep: { keepAgentBlock(id: block.id) },
                                    onRevert: { revertAgentBlock(id: block.id) },
                                    onOpenLink: { target in openWikilink(target) }
                                )
                                .modifier(FindMarker(active: findResult == block.id))
                                .id(block.id)
                            }

                            // Generous tap area & keyboard clearance so bottom blocks always scroll well above keyboard
                            Color.clear
                                .frame(height: 280)
                                .contentShape(Rectangle())
                                .onTapGesture {
                                    if let last = document.blocks.last, last.text.isEmpty, last.kind == .paragraph {
                                        focusedBlock = last.id
                                    } else {
                                        activeBlockID = document.blocks.last?.id
                                        appendBlock(.paragraph, atEnd: true)
                                    }
                                }
                        }
                        .padding(.horizontal, MTSpace.screen)
                        .padding(.top, 12)
                        .padding(.bottom, 60)
                    }
                    .safeAreaInset(edge: .top, spacing: 0) {
                        if showingFind {
                            NoteFindBar(document: document, titleID: titleID, dismiss: closeFind) { id in
                                findResult = id
                                guard let id else { return }
                                withAnimation(reduceMotion ? nil : .snappy(duration: 0.22)) {
                                    proxy.scrollTo(id, anchor: .center)
                                }
                            }
                        }
                    }
                    .scrollDismissesKeyboard(.interactively)
                    .onChange(of: titleFocused) { _, focused in
                        if focused { closeFind() }
                    }
                    .task(id: focusedBlock) {
                        guard let id = focusedBlock else { return }
                        closeFind()
                        activeBlockID = id
                        do { try await Task.sleep(for: .milliseconds(120)) }
                        catch { return }
                        guard focusedBlock == id else { return }
                        withAnimation(reduceMotion ? nil : .snappy(duration: 0.25)) {
                            proxy.scrollTo(id)
                        }
                    }
                }
            }
        }
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(.hidden, for: .tabBar)
        .navigationDestination(item: $linkedNoteToOpen) { path in
            NoteEditorScreen(notePath: path)
        }
        .safeAreaInset(edge: .bottom) {
            if isEditing {
                HStack(spacing: 10) {
                    HStack(spacing: 2) {
                        formatButton("textformat.size", label: "Style") { cycleActiveBlockStyle() }
                        formatButton("checklist", label: "Checklist") { appendBlock(.checklist(checked: false)) }
                        formatButton("list.bullet", label: "Bullet") { appendBlock(.bullet) }
                        formatButton("chevron.left.forwardslash.chevron.right", label: "Code") { appendBlock(.code(language: "")) }
                        formatButton("link", label: "Link note") { showingLinkPicker = true }
                    }
                    .padding(.horizontal, 8)
                    .frame(height: 44)
                    .glassEffect(.regular, in: Capsule())

                    Button {
                        Haptics.light()
                        focusedBlock = nil
                        Task { await flushSave() }
                    } label: {
                        Image(systemName: "keyboard.chevron.compact.down")
                            .font(.system(size: 16, weight: .medium))
                            .foregroundStyle(Color.mtInk)
                            .frame(width: 44, height: 44)
                            .glassEffect(.regular, in: Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("Dismiss keyboard")
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .animation(.snappy(duration: 0.2), value: isEditing)
        .toolbar {
            ToolbarItem(placement: .principal) {
                if let buffer {
                    NoteInfoButton(
                        buffer: buffer, detail: detail, coauthors: coauthors, localError: errorMessage,
                        retry: { Task { await flushSave(reconnect: true) } },
                        copyMarkdown: { NoteClipboard.copy(document.toMarkdown()) },
                        discard: { discardAndReload(buffer) }
                    )
                }
            }

            ToolbarItemGroup(placement: .topBarTrailing) {
                if isEditing || titleFocused {
                    Button("Done") {
                        titleFocused = false
                        focusedBlock = nil
                        Task { await flushSave() }
                    }
                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtCTAInk)
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                }

                Menu {
                    Button("Find in note", systemImage: "magnifyingglass") {
                        titleFocused = false
                        focusedBlock = nil
                        showingFind = true
                    }
                    .keyboardShortcut("f", modifiers: .command)
                    Button {
                        appendBlock(.checklist(checked: false))
                    } label: {
                        Label("Add checklist", systemImage: "checklist")
                    }
                    Button {
                        appendBlock(.heading(level: 2))
                    } label: {
                        Label("Add heading", systemImage: "textformat.size")
                    }
                    Button {
                        showingLinkPicker = true
                    } label: {
                        Label("Link a note", systemImage: "link")
                    }
                    Button("Related Notes", systemImage: "point.3.connected.trianglepath.dotted") {
                        showingConnections = true
                    }
                    Divider()
                    Menu("Copy & share", systemImage: "square.and.arrow.up") {
                        CopyNoteLink(path: notePath, title: document.title)
                        Button("Copy Markdown", systemImage: "doc.on.doc") {
                            NoteClipboard.copy(document.toMarkdown())
                        }
                        let filename = (notePath as NSString).lastPathComponent
                        ShareLink(
                            item: MarkdownExport(filename: filename, document: document),
                            preview: SharePreview(filename)
                        ) {
                            Label("Share Markdown", systemImage: "square.and.arrow.up")
                        }
                    }
                    Button("Duplicate", systemImage: "plus.square.on.square") { duplicate() }
                        .disabled(store.me?.isReadOnly == true || linkedNoteToOpen != nil)
                    NoteActions(path: notePath, action: $noteAction)
                    Divider()
                    Button(role: .destructive) {
                        showDeleteConfirm = true
                    } label: {
                        Label("Delete note", systemImage: "trash")
                    }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
                .disabled(isLoading || buffer == nil)
            }
        }
        .alert("Notes", isPresented: Binding(
            get: { actionError != nil }, set: { if !$0 { actionError = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: { Text(actionError ?? "") }
        .sheet(item: $noteAction) { NoteActionSheet(action: $0) }
        .sheet(isPresented: $showingConnections) {
            RelatedNotesSheet(path: notePath) { linkedNoteToOpen = $0 }
        }
        .sheet(isPresented: $showingLinkPicker) {
            NoteLinkPickerSheet(notes: store.notes) { picked in
                insertNoteLink(picked)
            }
        }
        .confirmationDialog("Delete this note?", isPresented: $showDeleteConfirm, titleVisibility: .visible) {
            Button("Delete", role: .destructive) {
                guard store.drafts[notePath] == nil else {
                    actionError = "Sync or resolve this draft before deleting the note."
                    return
                }
                store.scheduleDeleteNote(path: notePath)
                dismiss()
            }
            Button("Cancel", role: .cancel) {}
        }
        .task(id: store.vaultChange.id) {
            if let moved = store.vaultChange.moved[notePath] {
                notePath = moved
            }
            await load()
        }
        .onDisappear {
            closeFind()
            autosaveTask?.cancel()
            if let buffer, store.drafts[notePath] === buffer {
                Task { await store.sync(buffer) }
            }
        }
    }

    private func formatButton(_ systemImage: String, label: String, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.light()
            action()
        } label: {
            Image(systemName: systemImage)
                .font(.system(size: 16, weight: .medium))
                .foregroundStyle(Color.mtInk)
                .frame(width: 40, height: 36)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    // MARK: - Actions

    private func closeFind() {
        guard showingFind || findResult != nil else { return }
        showingFind = false
        findResult = nil
    }

    private func load() async {
        closeFind()
        let scope = store.scope
        let path = notePath
        loadGeneration &+= 1
        let generation = loadGeneration
        func current() -> Bool {
            !Task.isCancelled && generation == loadGeneration && scope == store.scope && path == notePath
        }
        autosaveTask?.cancel()
        activeBlockID = nil
        isLoading = true
        buffer = nil
        detail = nil
        errorMessage = nil
        defer { if current() { isLoading = false } }

        do {
            var remote: NoteDetail?
            if store.drafts[path] == nil {
                do { remote = try await store.api.fetchNote(path: path) }
                catch { if store.drafts[path] == nil { throw error } }
            }
            // A linked editor or a retry can update a draft during fetch/parse.
            // Revalidate the exact source before installing its editable blocks.
            while current() {
                if let local = store.drafts[path] {
                    let content = local.draft.content
                    let parsed = await RichNoteDocument.prepare(
                        markdown: content, fallbackTitle: remote?.displayTitle ?? (path as NSString).lastPathComponent
                    )
                    guard current() else { return }
                    if let latest = store.drafts[path] {
                        guard latest === local, latest.draft.content == content else { continue }
                    } else if !local.saved || local.draft.content != content {
                        remote = try await store.api.fetchNote(path: path)
                        continue
                    }
                    buffer = local
                    document = parsed
                    return
                }
                guard let remote else { return }
                let parsed = await RichNoteDocument.prepare(markdown: remote.content, fallbackTitle: remote.displayTitle)
                guard current() else { return }
                if store.drafts[path] != nil { continue }
                detail = remote
                buffer = NoteBuffer(NoteDraft(path: path, base: remote.content, content: remote.content), scope: scope)
                document = parsed
                return
            }
        } catch {
            guard current() else { return }
            errorMessage = error.localizedDescription
        }
    }

    private func scheduleAutosave() {
        closeFind()
        guard let buffer else { return }
        let content = document.toMarkdown()
        guard content != buffer.draft.content else { return }
        autosaveTask?.cancel()
        guard stageChanges(buffer, content: content) else { return }
        autosaveTask = Task {
            try? await Task.sleep(for: .milliseconds(800))
            guard !Task.isCancelled else { return }
            Task { await store.sync(buffer) }
        }
    }

    private func discardAndReload(_ draft: NoteBuffer) {
        guard buffer === draft, store.drafts[notePath] === draft, draft.conflict, !draft.syncing else { return }
        do {
            try store.removeDraft(draft)
            buffer = nil
            Task { await load() }
        } catch { actionError = error.localizedDescription }
    }

    private func stageChanges(_ buffer: NoteBuffer, content: String) -> Bool {
        do {
            try store.stage(buffer, content: content)
            errorMessage = nil
            return true
        } catch {
            // Once staged, the buffer owns its disk error and clears it on a
            // successful background retry. Keep pre-staging errors separately.
            errorMessage = store.drafts[notePath] === buffer && buffer.message != nil
                ? nil : "Local save failed. " + error.localizedDescription
            return false
        }
    }

    private func flushSave(reconnect: Bool = false) async {
        guard let buffer else { return }
        if errorMessage != nil, !stageChanges(buffer, content: document.toMarkdown()) { return }
        if reconnect && store.me == nil { await store.reconnect() }
        else { await store.sync(buffer) }
    }

    private func appendBlock(_ kind: NoteBlock.Kind, atEnd: Bool = false) {
        Haptics.light()
        let newBlock = NoteBlock(kind: kind, text: "")
        if !atEnd, let activeID = focusedBlock ?? activeBlockID,
           let idx = document.blocks.firstIndex(where: { $0.id == activeID })
        {
            document.blocks.insert(newBlock, at: idx + 1)
        } else {
            document.blocks.append(newBlock)
        }
        activeBlockID = newBlock.id
        focusedBlock = newBlock.id
        scheduleAutosave()
    }

    private func cycleActiveBlockStyle() {
        guard let id = focusedBlock ?? activeBlockID,
              let idx = document.blocks.firstIndex(where: { $0.id == id })
        else { return }
        Haptics.light()
        switch document.blocks[idx].kind {
        case .code: return
        case .paragraph: document.blocks[idx].kind = .heading(level: 2)
        case .heading(2): document.blocks[idx].kind = .heading(level: 3)
        case .heading: document.blocks[idx].kind = .quote
        default: document.blocks[idx].kind = .paragraph
        }
        scheduleAutosave()
    }

    /// Instant Apple Notes–style transformations: typing `# `, `- `, `[] `, `> ` converts immediately and strips the symbols.
    private func applyInstantShortcuts(for id: UUID) {
        guard let idx = document.blocks.firstIndex(where: { $0.id == id }) else { return }
        if focusedBlock == id, let next = document.continueList(at: idx) {
            activeBlockID = next
            focusedBlock = next
            return
        }
        guard case .paragraph = document.blocks[idx].kind else { return }
        let t = document.blocks[idx].text
        guard ["## ", "# ", "- [ ] ", "[] ", "- ", "> "].contains(t) else { return }
        if t.hasPrefix("## ") {
            document.blocks[idx].kind = .heading(level: 2)
            document.blocks[idx].text = String(t.dropFirst(3))
        } else if t.hasPrefix("# ") {
            document.blocks[idx].kind = .heading(level: 1)
            document.blocks[idx].text = String(t.dropFirst(2))
        } else if t.hasPrefix("- [ ] ") || t.hasPrefix("[] ") {
            let drop = t.hasPrefix("- [ ] ") ? 6 : 3
            document.blocks[idx].kind = .checklist(checked: false)
            document.blocks[idx].text = String(t.dropFirst(drop))
        } else if t.hasPrefix("- ") {
            document.blocks[idx].kind = .bullet
            document.blocks[idx].text = String(t.dropFirst(2))
        } else if t.hasPrefix("> ") {
            document.blocks[idx].kind = .quote
            document.blocks[idx].text = String(t.dropFirst(2))
        }
    }

    private func keepAgentBlock(id: UUID) {
        guard let idx = document.blocks.firstIndex(where: { $0.id == id }) else { return }
        Haptics.success()
        withAnimation(.snappy) {
            document.blocks[idx].attribution?.kept = true
        }
        scheduleAutosave()
    }

    private func revertAgentBlock(id: UUID) {
        guard let idx = document.blocks.firstIndex(where: { $0.id == id }) else { return }
        let removed = document.blocks.remove(at: idx)
        scheduleAutosave()
        Haptics.medium()
        let agentName = removed.attribution?.agent.displayName ?? "Agent"
        store.presentUndoToast(
            message: "Reverted \(agentName) edit",
            actionLabel: "Undo",
            onUndo: {
                let insertIdx = min(idx, document.blocks.count)
                withAnimation(.snappy) {
                    document.blocks.insert(removed, at: insertIdx)
                }
                scheduleAutosave()
            },
            onCommit: {
                await flushSave()
            }
        )
    }

    private func unavailableNote(_ message: String) -> some View {
        ScrollView {
            ContentUnavailableView {
                Label("Couldn’t open note", systemImage: "exclamationmark.triangle")
            } description: {
                Text(message)
            } actions: {
                Button("Try again") { Task { await load() } }
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                    .foregroundStyle(Color.mtCTAInk)
            }
            if let summary = store.notes.first(where: { $0.path == notePath }),
               !summary.excerpt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    Label("Local preview · Read only", systemImage: "eye")
                        .font(.caption.weight(.medium)).foregroundStyle(Color.mtInk2)
                    Text(summary.displayTitle).font(.headline)
                    Text(summary.cleanPreview).textSelection(.enabled)
                }
                .foregroundStyle(Color.mtInk)
                .padding(MTSpace.cardPadding)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card))
                .padding(.horizontal, MTSpace.screen)
            }
        }
    }

    private func duplicate() {
        guard let buffer, buffer.scope == store.scope, buffer.draft.path == notePath,
              store.me?.isReadOnly != true, linkedNoteToOpen == nil else { return }
        let folder = (notePath as NSString).deletingLastPathComponent
        let stem = ((notePath as NSString).lastPathComponent as NSString).deletingPathExtension
        let reserved = Set(store.notes.map(\.path)).union(store.drafts.keys).union(store.deleting).union([notePath])
        let target = MemtwigAPI.uniquePath(title: "copy-" + stem, folder: folder, existingPaths: reserved)
        guard (target as NSString).deletingLastPathComponent == folder, !reserved.contains(target) else {
            actionError = "Couldn’t create a copy in this folder."
            return
        }
        do {
            try store.createNote(path: target, content: document.markdownForCopy())
            Haptics.success()
            linkedNoteToOpen = target
        } catch { actionError = error.localizedDescription }
    }

    private func insertNoteLink(_ note: NoteSummary) {
        guard let ref = RichNoteDocument.wikilink(path: note.path, title: note.displayTitle) else {
            actionError = "The file name contains a character that can’t be used in a wikilink."
            return
        }
        if let id = focusedBlock ?? activeBlockID,
           let idx = document.blocks.firstIndex(where: { $0.id == id })
        {
            document.blocks[idx].text += " " + ref
        } else {
            document.blocks.append(NoteBlock(kind: .paragraph, text: ref))
        }
        Haptics.light()
        scheduleAutosave()
    }

    private func openWikilink(_ target: String) {
        let paths = Set(store.notes.map(\.path)).union(store.drafts.keys)
        let candidates = [target, target + ".md"]
        if let exact = candidates.first(where: paths.contains) {
            linkedNoteToOpen = exact
            return
        }
        let matches = paths.filter { path in candidates.contains { $0.caseInsensitiveCompare(path) == .orderedSame } }
        let titles = matches.isEmpty ? store.notes.filter { $0.displayTitle.caseInsensitiveCompare(target) == .orderedSame }.map(\.path) : []
        let resolved = matches.isEmpty ? titles : Array(matches)
        if resolved.count == 1 { linkedNoteToOpen = resolved.first }
        else if resolved.isEmpty { actionError = "No note matches “\(target)”." }
        else { actionError = "Several notes match “\(target)”. Use the full path in the link." }
    }
}

// MARK: - In-note search

private struct FindMarker: ViewModifier {
    let active: Bool

    func body(content: Content) -> some View {
        content.overlay {
            if active {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(Color.mtAmberInk, lineWidth: 2)
                    .padding(-5)
                    .allowsHitTesting(false)
                    .accessibilityHidden(true)
            }
        }
        .accessibilityAddTraits(active ? .isSelected : [])
    }
}

private struct NoteFindBar: View {
    let document: RichNoteDocument
    let titleID: UUID
    let dismiss: () -> Void
    let select: (UUID?) -> Void

    @State private var query = ""
    @State private var hits: [UUID] = []
    @State private var index = 0
    @State private var searching = false
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 0) {
            TextField("Find in note", text: $query)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.next)
                .focused($focused)
                .onSubmit { move(1) }
                .padding(.leading, 14)
                .frame(minWidth: 65)
            if searching {
                ProgressView().controlSize(.small)
            } else if !query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                Text(hits.isEmpty ? "0" : "\(index + 1)/\(hits.count)")
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(Color.mtInk2)
                    .lineLimit(1)
                    .accessibilityLabel(hits.isEmpty ? "No matching blocks" : "Block \(index + 1) of \(hits.count)")
            }
            Button { move(-1) } label: { icon("chevron.up") }
                .disabled(hits.isEmpty)
                .accessibilityLabel("Previous matching block")
                .keyboardShortcut("g", modifiers: [.command, .shift])
            Button { move(1) } label: { icon("chevron.down") }
                .disabled(hits.isEmpty)
                .accessibilityLabel("Next matching block")
                .keyboardShortcut("g", modifiers: .command)
            Button(action: dismiss) { icon("xmark") }
                .accessibilityLabel("Close find")
                .keyboardShortcut(.cancelAction)
        }
        .buttonStyle(.borderless)
        .tint(Color.mtInk)
        .glassEffect(.regular, in: Capsule())
        .padding(.horizontal, 12).padding(.vertical, 6)
        .onAppear { focused = true }
        .onChange(of: query) { _, newValue in
            index = 0
            hits = []
            searching = !newValue.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            select(nil)
        }
        .task(id: query) {
            let term = query
            guard !term.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
            do {
                try await Task.sleep(for: .milliseconds(130))
                let matches = try await document.matchingBlocks(for: term, titleID: titleID)
                guard !Task.isCancelled, term == query else { return }
                index = 0
                hits = matches
                searching = false
                select(matches.first)
            } catch { /* The query changed or the bar closed. */ }
        }
    }

    private func icon(_ name: String) -> some View {
        Image(systemName: name)
            .font(.body.weight(.medium))
            .frame(width: 44, height: 44)
            .contentShape(Rectangle())
    }

    private func move(_ step: Int) {
        guard !hits.isEmpty else { return }
        index = (index + step + hits.count) % hits.count
        select(hits[index])
        Haptics.light()
    }
}

// MARK: - Single WYSIWYG Block View

private struct WYSIWYGBlockView: View {
    @Binding var block: NoteBlock
    let showAgentEdits: Bool
    let isEditing: Bool
    var focusedBlock: FocusState<UUID?>.Binding
    let onFocus: () -> Void
    let onMutated: () -> Void
    let onKeep: () -> Void
    let onRevert: () -> Void
    let onOpenLink: (String) -> Void

    @Environment(\.colorScheme) private var colorScheme

    private var activeAttribution: NoteBlock.AgentAttribution? {
        guard showAgentEdits, let attr = block.attribution, !attr.kept else { return nil }
        return attr
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            // Crisp top header inside agent card (no left vertical stripe, no nested pill)
            if let attr = activeAttribution {
                HStack(spacing: 8) {
                    AuthorAvatar(author: .agent(attr.agent), size: 20)
                    Text(attr.agent.displayName)
                        .font(.system(.caption, design: .rounded, weight: .semibold))
                        .foregroundStyle(attr.agent.inkColor)
                    Text("·")
                        .font(.caption)
                        .foregroundStyle(Color.mtInk3)
                    Text(NoteDayGroup.relativeLabel(from: attr.date))
                        .font(.caption)
                        .foregroundStyle(Color.mtInk3)

                    Spacer()

                    if !isEditing {
                        Menu {
                            Button {
                                onKeep()
                            } label: {
                                Label("Keep as mine", systemImage: "checkmark")
                            }
                            Button(role: .destructive) {
                                onRevert()
                            } label: {
                                Label("Revert edit", systemImage: "arrow.uturn.backward")
                            }
                        } label: {
                            Image(systemName: "ellipsis")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(Color.mtInk3)
                                .frame(width: 28, height: 24)
                                .contentShape(Rectangle())
                        }
                    }
                }
            }

            blockContent

            let links = block.links
            if !links.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(links) { link in
                            Button {
                                Haptics.light()
                                onOpenLink(link.target)
                            } label: {
                                Label(link.label, systemImage: "doc.text")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(Color.mtAmberInk)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 5)
                                    .background(Color.mtAmberSoft, in: Capsule())
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
        }
        .padding(activeAttribution != nil ? 16 : 0)
        .background {
            if activeAttribution != nil {
                RoundedRectangle(cornerRadius: 20, style: .continuous)
                    .fill(Color.mtSurface)
                    .mtCardShadow(colorScheme)
            }
        }
        .overlay {
            if let attr = activeAttribution {
                RoundedRectangle(cornerRadius: 20, style: .continuous)
                    .strokeBorder(attr.agent.lineColor.opacity(colorScheme == .dark ? 0.35 : 0.28), lineWidth: 1)
            }
        }
    }

    @ViewBuilder
    private var blockContent: some View {
        switch block.kind {
        case let .heading(level):
            TextField("Heading", text: $block.text, axis: .vertical)
                .font(.system(size: level == 2 ? 21 : 18, weight: .semibold, design: .rounded))
                .foregroundStyle(Color.mtInk)
                .padding(.top, 6)
                .focused(focusedBlock, equals: block.id)
                .onChange(of: block.text) { _, _ in onMutated() }
                .onTapGesture { onFocus() }

        case .paragraph:
            TextField("Write…", text: $block.text, axis: .vertical)
                .font(.body)
                .foregroundStyle(Color.mtInk)
                .lineSpacing(4)
                .focused(focusedBlock, equals: block.id)
                .onChange(of: block.text) { _, _ in onMutated() }
                .onTapGesture { onFocus() }

        case let .checklist(checked):
            HStack(alignment: .top, spacing: 10) {
                Button {
                    Haptics.light()
                    block.kind = .checklist(checked: !checked)
                    onMutated()
                } label: {
                    Image(systemName: checked ? "checkmark.circle.fill" : "circle")
                        .font(.system(size: 21))
                        .foregroundStyle(checked ? Color.mtCTA : Color.mtInk3)
                        .contentTransition(.symbolEffect(.replace))
                        .frame(width: 40, height: 40)
                        .contentShape(Rectangle())
                        .padding(-9)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(checked ? "Mark incomplete" : "Mark complete")
                .padding(.top, 1)

                TextField("To-do", text: $block.text, axis: .vertical)
                    .font(.body)
                    .foregroundStyle(checked ? Color.mtInk3 : Color.mtInk)
                    .strikethrough(checked)
                    .focused(focusedBlock, equals: block.id)
                    .onChange(of: block.text) { _, _ in onMutated() }
                    .onTapGesture { onFocus() }
            }

        case .bullet:
            // Inside an agent card, omit redundant bullet dot so it reads like clean prose
            if activeAttribution != nil {
                TextField("Write…", text: $block.text, axis: .vertical)
                    .font(.body)
                    .foregroundStyle(Color.mtInk)
                    .lineSpacing(4)
                    .focused(focusedBlock, equals: block.id)
                    .onChange(of: block.text) { _, _ in onMutated() }
                    .onTapGesture { onFocus() }
            } else {
                HStack(alignment: .top, spacing: 10) {
                    Circle()
                        .fill(Color.mtInk2)
                        .frame(width: 5.5, height: 5.5)
                        .padding(.top, 9)

                    TextField("List item", text: $block.text, axis: .vertical)
                        .font(.body)
                        .foregroundStyle(Color.mtInk)
                        .lineSpacing(4)
                        .focused(focusedBlock, equals: block.id)
                        .onChange(of: block.text) { _, _ in onMutated() }
                        .onTapGesture { onFocus() }
                }
            }

        case .quote:
            HStack(alignment: .top, spacing: 12) {
                Capsule()
                    .fill(Color.mtCTA.opacity(0.7))
                    .frame(width: 3)
                TextField("Quote", text: $block.text, axis: .vertical)
                    .font(.body)
                    .foregroundStyle(Color.mtInk2)
                    .lineSpacing(4)
                    .focused(focusedBlock, equals: block.id)
                    .onChange(of: block.text) { _, _ in onMutated() }
                    .onTapGesture { onFocus() }
            }
            .padding(.vertical, 2)

        case .code:
            TextField("Code", text: $block.text, axis: .vertical)
                .font(.system(.callout, design: .monospaced))
                .foregroundStyle(Color.mtInk)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .padding(14)
                .background(Color.mtCode, in: RoundedRectangle(cornerRadius: MTRadius.code, style: .continuous))
                .focused(focusedBlock, equals: block.id)
                .onChange(of: block.text) { _, _ in onMutated() }
                .onTapGesture { onFocus() }
        }
    }
}

// MARK: - Note status

private enum NoteSaveStatus: String, CaseIterable {
    case saved = "Saved"
    case draft = "Local draft"
    case syncing = "Syncing"
    case conflict = "Conflict"
    case failed = "Save issue"

    @MainActor
    init(buffer: NoteBuffer, pending: Bool, localError: String?) {
        if localError != nil { self = .failed }
        else if buffer.syncing { self = .syncing }
        else if buffer.conflict { self = .conflict }
        else if buffer.message != nil { self = .failed }
        else { self = pending ? .draft : .saved }
    }

    var symbol: String {
        switch self {
        case .saved: "checkmark.circle"
        case .draft: "doc.badge.clock"
        case .syncing: "arrow.triangle.2.circlepath"
        case .conflict, .failed: "exclamationmark.triangle.fill"
        }
    }

    var tint: Color {
        switch self {
        case .saved: .mtAdd
        case .draft, .syncing: .mtInk2
        case .conflict, .failed: .mtRemove
        }
    }
}

/// Keep observation of draft and network changes out of the editor's scrolling stack.
private struct NoteInfoButton: View {
    @Environment(AppStore.self) private var store
    let buffer: NoteBuffer
    let detail: NoteDetail?
    let coauthors: [Author]
    let localError: String?
    let retry: () -> Void
    let copyMarkdown: () -> Void
    let discard: () -> Void

    @State private var showingInfo = false
    @State private var confirmReload = false

    var body: some View {
        let path = buffer.draft.path
        let pending = store.drafts[path] === buffer
        let status = NoteSaveStatus(buffer: buffer, pending: pending, localError: localError)
        Button {
            Haptics.light()
            showingInfo = true
        } label: {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 6) {
                    avatars
                    statusIcon(status)
                    // Reserve the widest label at the user's font size. Switching
                    // states changes only the overlay, never the toolbar width.
                    ZStack {
                        ForEach(NoteSaveStatus.allCases, id: \.self) { state in
                            Text(state.rawValue)
                        }
                    }
                    .hidden()
                    .overlay(alignment: .leading) {
                        Text(status.rawValue).foregroundStyle(Color.mtInk)
                    }
                    .font(.system(.caption, design: .rounded, weight: .semibold))
                    .lineLimit(1)
                }
                .fixedSize()
                HStack(spacing: 6) { avatars; statusIcon(status) }.fixedSize()
                statusIcon(status)
            }
            .padding(.horizontal, 8)
            .frame(height: 32)
        }
        .buttonStyle(.glass)
        .accessibilityLabel("Note status and co-authors")
        .accessibilityValue(Text(status.rawValue))
        .popover(isPresented: $showingInfo) {
            ViewThatFits(in: .vertical) {
                info(status, pending: pending).fixedSize(horizontal: false, vertical: true)
                ScrollView { info(status, pending: pending) }
            }
            .frame(idealWidth: 284)
            .presentationCompactAdaptation(.popover)
        }
    }

    private var avatars: some View {
        AvatarStack(authors: coauthors, size: 22, maxVisible: 3, ringColor: .mtSurface)
    }

    private func statusIcon(_ status: NoteSaveStatus) -> some View {
        Image(systemName: status.symbol)
            .font(.system(size: 14, weight: .medium))
            .foregroundStyle(status.tint)
            .frame(width: 18, height: 22)
    }

    private func info(_ status: NoteSaveStatus, pending: Bool) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Label(status.rawValue, systemImage: status.symbol)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(status.tint)
            if let message = localError ?? buffer.message {
                Text(message).font(.footnote).foregroundStyle(Color.mtRemove)
            }
            if pending || localError != nil {
                Button("Retry sync", systemImage: "arrow.clockwise", action: retry)
                    .disabled(buffer.syncing)
            }
            if buffer.conflict || localError != nil {
                Button("Copy Markdown", systemImage: "doc.on.doc", action: copyMarkdown)
            }
            if pending && buffer.conflict {
                Button("Discard draft and reload", role: .destructive) { confirmReload = true }
                    .disabled(buffer.syncing)
                    .confirmationDialog("Discard local changes?", isPresented: $confirmReload, titleVisibility: .visible) {
                        Button("Discard draft", role: .destructive) {
                            showingInfo = false
                            discard()
                        }
                        Button("Cancel", role: .cancel) {}
                    }
            }
            Divider()
            CoauthorsPopover(notePath: buffer.draft.path, detail: detail, coauthors: coauthors)
        }
        .padding(18)
    }
}

// MARK: - Co-authors Popover & Note Link Picker

private struct CoauthorsPopover: View {
    let notePath: String
    let detail: NoteDetail?
    let coauthors: [Author]

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Co-authors")
                .font(.system(.headline, design: .rounded, weight: .semibold))
                .foregroundStyle(Color.mtInk)

            ForEach(coauthors) { author in
                HStack(spacing: 10) {
                    AuthorAvatar(author: author, size: 28)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(author.displayName)
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(Color.mtInk)
                        Text(author.isPerson ? "Owner" : "Contributed to this note")
                            .font(.caption)
                            .foregroundStyle(Color.mtInk2)
                    }
                    Spacer()
                }
            }

            Divider()

            VStack(alignment: .leading, spacing: 4) {
                Text(notePath)
                    .font(.caption.monospaced())
                    .foregroundStyle(Color.mtInk3)
                if let detail {
                    Text(detail.inAIContext ? "Shared with your agents" : "Private · hidden from agents")
                        .font(.caption)
                        .foregroundStyle(detail.inAIContext ? Color.mtInk2 : Color.mtAmberInk)
                }
            }
        }
    }
}

private struct NoteLinkPickerSheet: View {
    let notes: [NoteSummary]
    let onPick: (NoteSummary) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private var matches: [NoteSummary] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return Array(notes.prefix(30)) }
        return notes.filter { $0.displayTitle.lowercased().contains(q) || $0.path.lowercased().contains(q) }
    }

    var body: some View {
        NavigationStack {
            List(matches) { note in
                Button {
                    onPick(note)
                    dismiss()
                } label: {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(note.displayTitle)
                            .font(.system(.body, design: .rounded, weight: .medium))
                            .foregroundStyle(Color.mtInk)
                        Text(note.displayFolder)
                            .font(.caption)
                            .foregroundStyle(Color.mtInk3)
                    }
                }
            }
            .searchable(text: $query, prompt: "Find a note to link")
            .navigationTitle("Link a note")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
            }
        }
        .presentationDetents([.medium, .large])
    }
}
