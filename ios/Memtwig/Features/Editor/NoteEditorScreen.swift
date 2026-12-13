import SwiftUI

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
    @State private var confirmReload = false
    @State private var errorMessage: String?

    @State private var showAgentEdits = true
    @State private var showingCoauthors = false
    @State private var showingLinkPicker = false
    @State private var showDeleteConfirm = false
    @State private var activeBlockID: UUID?
    @State private var linkedNoteToOpen: String?

    @State private var autosaveTask: Task<Void, Never>?
    @FocusState private var focusedBlock: UUID?

    private var coauthors: [Author] {
        var list: [Author] = document.agentsInDocument.map { .agent($0) }
        list.append(.me(name: store.userName))
        return list
    }

    private var isEditing: Bool {
        focusedBlock != nil
    }

    var body: some View {
        ZStack {
            Color.mtPaper.ignoresSafeArea()

            if isLoading {
                ProgressView()
                    .tint(.mtInk2)
            } else if let errorMessage, buffer == nil {
                ContentUnavailableView {
                    Label("Couldn't open note", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(errorMessage)
                } actions: {
                    Button("Try again") { Task { await load() } }
                        .buttonStyle(.glassProminent)
                        .tint(Color.mtCTA)
                        .foregroundStyle(Color.mtCTAInk)
                }
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        VStack(alignment: .leading, spacing: 14) {
                            // Borderless Apple Notes–style rounded title
                            TextField("Title", text: $document.title, axis: .vertical)
                                .font(.system(size: 30, weight: .semibold, design: .rounded))
                                .foregroundStyle(Color.mtInk)
                                .onChange(of: document.title) { _, _ in scheduleAutosave() }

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
                                if buffer?.syncing == true {
                                    ProgressView().controlSize(.mini)
                                } else if buffer?.saved == true {
                                    Label("Saved", systemImage: "checkmark")
                                        .font(.caption.weight(.medium))
                                        .foregroundStyle(Color.mtAdd)
                                        .transition(.opacity)
                                }

                                Spacer()

                                if !document.agentsInDocument.isEmpty {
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

                            if let errorMessage = errorMessage ?? buffer?.message {
                                Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                                    .font(.footnote)
                                    .foregroundStyle(Color.mtRemove)
                            }

                            if let buffer, store.drafts[notePath] === buffer {
                                Label("Local draft", systemImage: "doc")
                                Button("Retry sync") {
                                    Task {
                                        if store.me == nil { await store.reconnect() }
                                        else { await flushSave() }
                                    }
                                }
                                if buffer.conflict {
                                    Button("Copy Markdown") { UIPasteboard.general.string = document.toMarkdown() }
                                    Button("Discard draft and reload", role: .destructive) { confirmReload = true }
                                }
                            }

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
                                .id(block.id)
                            }

                            // Generous tap area & keyboard clearance so bottom blocks always scroll well above keyboard
                            Color.clear
                                .frame(height: 280)
                                .contentShape(Rectangle())
                                .onTapGesture {
                                    appendBlock(.paragraph)
                                }
                        }
                        .padding(.horizontal, MTSpace.screen)
                        .padding(.top, 12)
                        .padding(.bottom, 60)
                    }
                    .scrollDismissesKeyboard(.interactively)
                    .onChange(of: focusedBlock) { _, newID in
                        guard let id = newID else { return }
                        Task {
                            try? await Task.sleep(for: .milliseconds(120))
                            withAnimation(.snappy(duration: 0.25)) {
                                proxy.scrollTo(id, anchor: .center)
                            }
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
                Button {
                    Haptics.light()
                    showingCoauthors = true
                } label: {
                    HStack(spacing: 7) {
                        AvatarStack(authors: coauthors, size: 22, maxVisible: 3, ringColor: .mtSurface)
                        if coauthors.count > 1 {
                            Text(coauthors.prefix(2).map(\.displayName).joined(separator: " + "))
                                .font(.system(.caption, design: .rounded, weight: .semibold))
                                .foregroundStyle(Color.mtInk)
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
                }
                .buttonStyle(.glass)
                .popover(isPresented: $showingCoauthors) {
                    CoauthorsPopover(
                        notePath: notePath,
                        detail: detail,
                        coauthors: coauthors
                    )
                    .presentationCompactAdaptation(.popover)
                }
            }

            ToolbarItemGroup(placement: .topBarTrailing) {
                if isEditing {
                    Button("Done") {
                        focusedBlock = nil
                        Task { await flushSave() }
                    }
                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                    .foregroundStyle(Color.mtCTAInk)
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                }

                Menu {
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
                store.scheduleDeleteNote(path: notePath)
                dismiss()
            }
            Button("Cancel", role: .cancel) {}
        }
        .task(id: store.vaultChange.id) {
            if buffer != nil, let moved = store.vaultChange.moved[notePath] {
                notePath = moved
            }
            await load()
        }
        .confirmationDialog("Discard local changes?", isPresented: $confirmReload, titleVisibility: .visible) {
            Button("Discard draft", role: .destructive) {
                guard let buffer, !buffer.syncing else { return }
                do {
                    try store.removeDraft(buffer)
                    self.buffer = nil
                    Task { await load() }
                } catch { errorMessage = error.localizedDescription }
            }
        }
        .onDisappear {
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

    private func load() async {
        let scope = store.scope
        isLoading = true
        buffer = nil
        detail = nil
        errorMessage = nil
        defer { if !Task.isCancelled { isLoading = false } }
        if let local = store.drafts[notePath] {
            buffer = local
            document = .parse(markdown: local.draft.content, fallbackTitle: (notePath as NSString).lastPathComponent)
            return
        }
        do {
            let loaded = try await store.api.fetchNote(path: notePath)
            guard scope == store.scope, !Task.isCancelled else { return }
            detail = loaded
            buffer = NoteBuffer(NoteDraft(path: notePath, base: loaded.content, content: loaded.content), scope: scope)
            document = .parse(markdown: loaded.content, fallbackTitle: loaded.displayTitle)
        } catch {
            guard scope == store.scope, !Task.isCancelled else { return }
            errorMessage = error.localizedDescription
        }
    }

    private func scheduleAutosave() {
        guard let buffer else { return }
        let content = document.toMarkdown()
        guard content != buffer.draft.content else { return }
        autosaveTask?.cancel()
        do {
            try store.stage(buffer, content: content)
            errorMessage = nil
        } catch {
            errorMessage = "Local save failed. " + error.localizedDescription
            return
        }
        autosaveTask = Task {
            try? await Task.sleep(for: .milliseconds(800))
            guard !Task.isCancelled else { return }
            Task { await store.sync(buffer) }
        }
    }

    private func flushSave() async {
        guard let buffer else { return }
        errorMessage = nil
        await store.sync(buffer)
    }

    private func appendBlock(_ kind: NoteBlock.Kind) {
        Haptics.light()
        let newBlock = NoteBlock(kind: kind, text: "")
        if let activeID = activeBlockID ?? focusedBlock,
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
        guard let id = activeBlockID ?? focusedBlock,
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

    private func insertNoteLink(_ note: NoteSummary) {
        let ref = "[[\(note.path)|\(note.displayTitle)]]"
        if let id = activeBlockID ?? focusedBlock,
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
        let low = target.lowercased()
        if let match = store.notes.first(where: {
            $0.path.lowercased() == low
                || $0.path.lowercased() == "\(low).md"
                || $0.displayTitle.lowercased() == low
        }) {
            linkedNoteToOpen = match.path
        }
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

            if !block.links.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(block.links) { link in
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
                }
                .buttonStyle(.plain)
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
        .padding(18)
        .frame(minWidth: 250)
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
