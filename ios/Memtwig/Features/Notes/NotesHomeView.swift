import SwiftUI

enum NotesFilter: String, CaseIterable, Identifiable {
    case all = "All"
    case mine = "Mine"
    case agents = "Agents"
    case `private` = "Private"

    var id: String { rawValue }
}

struct NotesHomeView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme

    @Binding var showingProfile: Bool
    @Binding var pendingOpenPath: String?
    let meetingRecorder: MeetingRecorder
    let onNewNote: () -> Void
    let onVoiceNote: () -> Void
    let onStartMeeting: () -> Void

    @State private var selectedFilter: NotesFilter = .all
    @State private var selectedFolder: String? = nil
    @State private var noteAction: NoteAction?
    @State private var showingProposals = false
    @State private var showingHistory = false
    @State private var showingFolders = false
    @State private var navigationPath = NavigationPath()
    @State private var micMenuExpanded = false
    @State private var micRipple = false

    private let captureDiameter: CGFloat = 56

    private func captureIcon(_ symbol: String, size: CGFloat) -> some View {
        Image(systemName: symbol)
            .font(.system(size: size, weight: .semibold, design: .rounded))
            .foregroundStyle(Color.mtInk)
            .contentTransition(.symbolEffect(.replace))
            .frame(width: captureDiameter, height: captureDiameter)
            .glassEffect(.regular.tint(Color.mtAmberInk.opacity(colorScheme == .dark ? 0.34 : 0.24)).interactive(), in: Circle())
            .shadow(color: .black.opacity(colorScheme == .dark ? 0.32 : 0.10), radius: 14, y: 5)
    }

    private var floatingCaptureButtons: some View {
        GlassEffectContainer(spacing: 12) {
            VStack(alignment: .trailing, spacing: 12) {
                HStack(spacing: 10) {
                    if micMenuExpanded {
                        Button {
                            Haptics.medium()
                            withAnimation(.spring(response: 0.34, dampingFraction: 0.78)) {
                                micMenuExpanded = false
                            }
                            onStartMeeting()
                        } label: {
                            HStack(spacing: 6) {
                                Image(systemName: "waveform")
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(Color.mtAmberInk)
                                Text("Meeting")
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(Color.mtInk)
                            }
                            .padding(.horizontal, 14)
                            .frame(height: 42)
                            .glassEffect(.regular.interactive(), in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .transition(.scale(scale: 0.7, anchor: .trailing).combined(with: .opacity))

                        Button {
                            Haptics.medium()
                            withAnimation(.spring(response: 0.34, dampingFraction: 0.78)) {
                                micMenuExpanded = false
                            }
                            onVoiceNote()
                        } label: {
                            HStack(spacing: 6) {
                                Image(systemName: "mic.fill")
                                    .font(.system(size: 13, weight: .semibold))
                                    .foregroundStyle(Color.mtInk)
                                Text("Voice")
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(Color.mtInk)
                            }
                            .padding(.horizontal, 14)
                            .frame(height: 42)
                            .glassEffect(.regular.interactive(), in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .transition(.scale(scale: 0.7, anchor: .trailing).combined(with: .opacity))
                    }

                    ZStack {
                        if micRipple {
                            Circle()
                                .stroke(Color.mtAmberInk.opacity(0.65), lineWidth: 2.5)
                                .frame(width: captureDiameter, height: captureDiameter)
                                .scaleEffect(micRipple ? 1.65 : 1.0)
                                .opacity(micRipple ? 0 : 0.9)
                        }

                        captureIcon(micMenuExpanded ? "xmark" : "mic.fill", size: micMenuExpanded ? 18 : 22)
                    }
                    .scaleEffect(micRipple ? 0.90 : 1.0)
                    .contentShape(Circle())
                    .onTapGesture {
                        if micMenuExpanded {
                            Haptics.light()
                            withAnimation(.spring(response: 0.34, dampingFraction: 0.78)) {
                                micMenuExpanded = false
                            }
                        } else {
                            Haptics.medium()
                            withAnimation(.easeOut(duration: 0.32)) {
                                micRipple = true
                            }
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.14) {
                                onVoiceNote()
                                micRipple = false
                            }
                        }
                    }
                    .onLongPressGesture(minimumDuration: 0.24) {
                        Haptics.medium()
                        withAnimation(.spring(response: 0.36, dampingFraction: 0.76)) {
                            micMenuExpanded.toggle()
                        }
                    }
                    .accessibilityLabel("Voice note")
                }

                Button {
                    Haptics.medium()
                    if micMenuExpanded {
                        withAnimation(.spring(response: 0.3, dampingFraction: 0.8)) {
                            micMenuExpanded = false
                        }
                    }
                    onNewNote()
                } label: {
                    captureIcon("plus", size: 22)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("New note")
            }
        }
        .padding(.trailing, 20)
        .padding(.bottom, 16)
    }

    private var availableFolders: [String] {
        let fromNotes = Set(store.notes.map(\.folder).filter { !$0.isEmpty })
        return fromNotes.union(store.folders.filter { !$0.isEmpty }).sorted()
    }

    private var filteredNotes: [NoteSummary] {
        store.notes.filter { note in
            if let folder = selectedFolder {
                if folder == "__root__" {
                    if !note.folder.isEmpty { return false }
                } else if note.folder != folder && !note.folder.hasPrefix(folder + "/") {
                    return false
                }
            }
            switch selectedFilter {
            case .all:
                return true
            case .mine:
                return !note.hasAgentAuthor
            case .agents:
                return note.hasAgentAuthor
            case .private:
                return !note.inAIContext
            }
        }
        .sorted { lhs, rhs in
            if lhs.updated != rhs.updated { return lhs.updated > rhs.updated }
            return lhs.path < rhs.path
        }
    }

    private var pinnedNotes: [NoteSummary] {
        filteredNotes.filter { store.pinnedPaths.contains($0.path) }
    }

    private var unpinnedGroups: [(NoteDayGroup, [NoteSummary])] {
        let unpinned = filteredNotes.filter { !store.pinnedPaths.contains($0.path) }
        return NoteDayGroup.allCases.compactMap { group in
            let items = unpinned.filter { $0.dayGroup == group }
            return items.isEmpty ? nil : (group, items)
        }
    }

    /// Agents that touched notes updated today — powers the calm multiplayer presence strip.
    private var todayAgentActivity: (agents: [Author], count: Int)? {
        let todayNotes = store.notes.filter { $0.dayGroup == .today && $0.hasAgentAuthor }
        guard !todayNotes.isEmpty else { return nil }
        var seen: [Author.Agent] = []
        for n in todayNotes {
            if let a = AuthorInference.primaryAgent(in: n.excerpt) ?? AuthorInference.primaryAgent(in: n.path),
               !seen.contains(a)
            {
                seen.append(a)
            }
        }
        guard !seen.isEmpty else { return nil }
        return (seen.map { .agent($0) }, todayNotes.count)
    }

    var body: some View {
        NavigationStack(path: $navigationPath) {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: MTSpace.group) {
                    if !store.proposals.isEmpty {
                        Button {
                            Haptics.light()
                            showingProposals = true
                        } label: {
                            HStack {
                                Label("Proposals", systemImage: "tray.full")
                                Spacer()
                                Text(store.proposals.count, format: .number)
                                    .monospacedDigit()
                                    .padding(.horizontal, 10).padding(.vertical, 3)
                                    .background(Color.mtCTA, in: Capsule())
                                    .foregroundStyle(Color.mtCTAInk)
                                Image(systemName: "chevron.right").font(.caption)
                            }
                            .mtRounded(.subheadline)
                            .foregroundStyle(Color.mtInk)
                            .padding(.horizontal, 8)
                        }
                        .buttonStyle(.glass)
                        .padding(.horizontal, MTSpace.screen)
                    }
                    // Active background meeting return banner
                    if meetingRecorder.isActiveInBackground {
                        Button {
                            Haptics.light()
                            onStartMeeting()
                        } label: {
                            HStack(spacing: 12) {
                                Image(systemName: meetingRecorder.phase == .paused ? "pause.circle.fill" : "waveform")
                                    .font(.system(size: 16, weight: .bold))
                                    .foregroundStyle(Color.mtCTAInk)
                                    .frame(width: 30, height: 30)
                                    .background(Color.mtCTA, in: Circle())
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(meetingRecorder.title)
                                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtInk)
                                        .lineLimit(1)
                                    Text(meetingRecorder.phase == .paused ? "Meeting paused · tap to resume" : "Recording in background")
                                        .font(.caption)
                                        .foregroundStyle(Color.mtInk2)
                                }
                                Spacer()
                                Text(meetingRecorder.formattedDuration)
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .monospacedDigit()
                                    .foregroundStyle(Color.mtAmberInk)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 12)
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 20, style: .continuous)
                                    .strokeBorder(Color.mtCTA.opacity(0.45), lineWidth: 1)
                            )
                            .mtCardShadow(colorScheme)
                        }
                        .buttonStyle(.plain)
                        .padding(.horizontal, MTSpace.cardInset)
                    }

                    // Calm multiplayer presence strip (only shown when agents wrote today)
                    if let activity = todayAgentActivity, selectedFolder == nil {
                        Button {
                            Haptics.light()
                            withAnimation(.snappy) { selectedFilter = .agents }
                        } label: {
                            HStack(spacing: 12) {
                                AvatarStack(authors: activity.agents, size: 26, maxVisible: 3, ringColor: .mtSurface)
                                let names = activity.agents.prefix(2).map(\.displayName).joined(separator: " & ")
                                Text("\(names) · \(activity.count) \(activity.count == 1 ? "note" : "notes") today")
                                    .font(.system(.subheadline, design: .rounded, weight: .medium))
                                    .foregroundStyle(Color.mtInk)
                                    .lineLimit(1)
                                Spacer()
                                Image(systemName: "chevron.right")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(Color.mtInk3)
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 12)
                            .background(Color.mtSurface, in: Capsule())
                            .mtCardShadow(colorScheme)
                        }
                        .buttonStyle(.plain)
                        .padding(.horizontal, MTSpace.cardInset)
                    }

                    // Airy multiplayer filter pills
                    FilterPillRow(options: NotesFilter.allCases, selection: $selectedFilter) { $0.rawValue }
                        .padding(.vertical, -8)

                    if let folder = selectedFolder {
                        HStack(spacing: 8) {
                            Label(folder == "__root__" ? "Vault root" : folder, systemImage: "folder.fill")
                                .font(.system(.footnote, design: .rounded, weight: .semibold))
                                .foregroundStyle(Color.mtAmberInk)
                            Button {
                                withAnimation(.snappy) { selectedFolder = nil }
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .foregroundStyle(Color.mtInk3)
                            }
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 7)
                        .background(Color.mtAmberSoft, in: Capsule())
                        .padding(.horizontal, MTSpace.screen)
                    }

                    if let message = store.recoveryError {
                        Text(message).foregroundStyle(Color.mtRemove)
                    }
                    ForEach(store.drafts.keys.sorted(), id: \.self) { path in
                        NavigationLink(value: path) {
                            Label("Local draft · " + path, systemImage: "doc.badge.clock")
                        }
                    }
                    if store.isLoadingNotes && store.notes.isEmpty {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                            .padding(.top, 60)
                    } else if let err = store.notesError, store.notes.isEmpty {
                        ContentUnavailableView {
                            Label("Couldn't load notes", systemImage: "wifi.exclamationmark")
                        } description: {
                            Text(err)
                        } actions: {
                            Button("Try again") { Task { await store.loadNotes() } }
                                .buttonStyle(.glassProminent)
                                .tint(Color.mtCTA)
                                .foregroundStyle(Color.mtCTAInk)
                        }
                        .padding(.top, 36)
                    } else if filteredNotes.isEmpty {
                        ContentUnavailableView {
                            Label(emptyTitle, systemImage: selectedFilter == .private ? "lock" : "doc.text")
                        } description: {
                            Text(emptyDescription)
                        }
                        .padding(.top, 36)
                    } else {
                        if !pinnedNotes.isEmpty {
                            noteSection(title: "Pinned", items: pinnedNotes)
                        }
                        ForEach(unpinnedGroups, id: \.0.id) { group, items in
                            noteSection(title: group.title, items: items)
                        }
                    }
                }
                .padding(.top, 8)
                .padding(.bottom, 100)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .overlay(alignment: .bottomTrailing) {
                floatingCaptureButtons
            }
            .navigationTitle(selectedFolderTitle)
            .navigationBarTitleDisplayMode(.large)
            .navigationDestination(for: String.self) { path in
                NoteEditorScreen(notePath: path)
            }
            .refreshable {
                async let notes: () = store.loadNotes()
                async let proposals: () = store.loadProposals()
                _ = await (notes, proposals)
            }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Proposals", systemImage: "tray.full") { showingProposals = true }
                }
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        Haptics.light()
                        showingFolders = true
                    } label: {
                        Label("Folders", systemImage: "folder")
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Activity History", systemImage: "clock.arrow.circlepath") { showingHistory = true }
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
            .sheet(item: $noteAction) { NoteActionSheet(action: $0) }
            .sheet(isPresented: $showingProposals) { ProposalsSheet() }
            .sheet(isPresented: $showingHistory) { ActivityHistorySheet() }
            .sheet(isPresented: $showingFolders) {
                FoldersSheet(
                    notes: store.notes,
                    folders: availableFolders,
                    selectedFolder: $selectedFolder
                )
            }
            .onChange(of: pendingOpenPath) { _, newPath in
                if let path = newPath {
                    pendingOpenPath = nil
                    navigationPath.append(path)
                }
            }
        }
    }

    @ViewBuilder
    private func noteSection(title: String, items: [NoteSummary]) -> some View {
        VStack(alignment: .leading, spacing: MTSpace.cardGap) {
            Text(title)
                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                .foregroundStyle(Color.mtInk2)
                .padding(.horizontal, MTSpace.screen)

            ForEach(items) { note in
                NavigationLink(value: note.path) {
                    MultiplayerNoteCard(
                        note: note,
                        userName: store.userName,
                        isPinned: store.pinnedPaths.contains(note.path)
                    )
                }
                .buttonStyle(.plain)
                .contextMenu {
                    Button {
                        store.togglePin(path: note.path)
                    } label: {
                        Label(
                            store.pinnedPaths.contains(note.path) ? "Unpin" : "Pin",
                            systemImage: store.pinnedPaths.contains(note.path) ? "pin.slash" : "pin"
                        )
                    }
                    NoteActions(path: note.path, action: $noteAction)
                    Button(role: .destructive) {
                        store.scheduleDeleteNote(path: note.path)
                    } label: {
                        Label("Delete", systemImage: "trash")
                    }
                }
                .padding(.horizontal, MTSpace.cardInset)
            }
        }
    }

    private var selectedFolderTitle: String {
        switch selectedFolder {
        case nil: return "Notes"
        case "__root__": return "Vault"
        case let f?: return f.capitalized
        }
    }

    private var emptyTitle: String {
        switch selectedFilter {
        case .all: return "No notes yet"
        case .mine: return "No personal notes here"
        case .agents: return "No agent edits yet"
        case .private: return "No private notes"
        }
    }

    private var emptyDescription: String {
        switch selectedFilter {
        case .all: return "Tap New note below to start writing."
        case .mine: return "Notes you write yourself appear here."
        case .agents: return "Notes written or updated by Claude, Hermes, Codex or Gemini appear here."
        case .private: return "Notes saved in private/ stay out of every agent's reach."
        }
    }
}

private struct MultiplayerNoteCard: View {
    let note: NoteSummary
    let userName: String
    let isPinned: Bool
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let authors = note.inferredAuthors(userName: userName)
        let primary = authors.first ?? .me(name: userName)

        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(note.displayTitle)
                    .font(.system(size: 17.5, weight: .semibold, design: .rounded))
                    .foregroundStyle(Color.mtInk)
                    .lineLimit(1)

                if !note.inAIContext {
                    Image(systemName: "lock.fill")
                        .font(.caption2)
                        .foregroundStyle(Color.mtAmberInk)
                }

                if isPinned {
                    Image(systemName: "pin.fill")
                        .font(.caption2)
                        .foregroundStyle(Color.mtInk3)
                }

                Spacer(minLength: 4)
            }

            if !note.cleanPreview.isEmpty {
                Text(note.cleanPreview)
                    .font(.subheadline)
                    .foregroundStyle(Color.mtInk2)
                    .lineLimit(1)
            }

            HStack(spacing: 8) {
                AvatarStack(authors: authors, size: 22, maxVisible: 2, ringColor: .mtSurface)
                Text(primary.displayName)
                    .font(.footnote.weight(.medium))
                    .foregroundStyle(Color.mtInk2)
                Text("·")
                    .font(.footnote)
                    .foregroundStyle(Color.mtInk3)
                Text(note.calmDateLabel)
                    .font(.footnote)
                    .foregroundStyle(Color.mtInk3)
                    .monospacedDigit()
                Spacer()
            }
            .padding(.top, 2)
        }
        .padding(MTSpace.cardPadding)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
        .mtCardShadow(colorScheme)
    }
}

private struct FolderTreeNode: Identifiable {
    let id: String // full path like "progetti/memtwig"
    let name: String
    let count: Int
    var children: [FolderTreeNode]

    var isPrivate: Bool {
        id == "private" || id.hasPrefix("private/")
    }

    static func build(from folders: [String], notes: [NoteSummary]) -> [FolderTreeNode] {
        var allPaths = Set(folders.filter { !$0.isEmpty })
        for n in notes where !n.folder.isEmpty {
            allPaths.insert(n.folder)
            var parts = n.folder.split(separator: "/").map(String.init)
            while parts.count > 1 {
                parts.removeLast()
                allPaths.insert(parts.joined(separator: "/"))
            }
        }

        func countFor(_ prefix: String) -> Int {
            notes.filter { $0.folder == prefix || $0.folder.hasPrefix(prefix + "/") }.count
        }

        func childrenOf(_ parent: String?) -> [FolderTreeNode] {
            let direct = allPaths.filter { path in
                if let parent {
                    guard path.hasPrefix(parent + "/") else { return false }
                    let rest = String(path.dropFirst(parent.count + 1))
                    return !rest.contains("/")
                } else {
                    return !path.contains("/")
                }
            }.sorted()

            return direct.map { path in
                let name = path.split(separator: "/").last.map(String.init) ?? path
                return FolderTreeNode(
                    id: path,
                    name: name,
                    count: countFor(path),
                    children: childrenOf(path)
                )
            }
        }

        return childrenOf(nil)
    }
}

private struct FoldersSheet: View {
    @Environment(AppStore.self) private var store
    @State private var action: NoteAction?
    let notes: [NoteSummary]
    let folders: [String]
    @Binding var selectedFolder: String?
    @Environment(\.dismiss) private var dismiss

    private var tree: [FolderTreeNode] {
        FolderTreeNode.build(from: folders, notes: notes)
    }

    private var rootCount: Int {
        notes.filter { $0.folder.isEmpty }.count
    }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Button {
                        Haptics.light()
                        selectedFolder = nil
                        dismiss()
                    } label: {
                        HStack {
                            Label("All notes", systemImage: "tray.full")
                                .foregroundStyle(Color.mtInk)
                            Spacer()
                            Text("\(notes.count)")
                                .font(.subheadline.monospacedDigit())
                                .foregroundStyle(Color.mtInk3)
                            if selectedFolder == nil {
                                Image(systemName: "checkmark")
                                    .foregroundStyle(Color.mtAmberInk)
                            }
                        }
                    }

                    if rootCount > 0 {
                        Button {
                            Haptics.light()
                            selectedFolder = "__root__"
                            dismiss()
                        } label: {
                            HStack {
                                Label("Vault root", systemImage: "doc.text")
                                    .foregroundStyle(Color.mtInk)
                                Spacer()
                                Text("\(rootCount)")
                                    .font(.subheadline.monospacedDigit())
                                    .foregroundStyle(Color.mtInk3)
                                if selectedFolder == "__root__" {
                                    Image(systemName: "checkmark")
                                        .foregroundStyle(Color.mtAmberInk)
                                }
                            }
                        }
                    }
                }

                if !tree.isEmpty {
                    Section("Folders") {
                        ForEach(tree) { node in
                            FolderTreeRow(node: node, selectedFolder: $selectedFolder, dismiss: dismiss)
                        }
                    }
                }
            }
            .sheet(item: $action) { NoteActionSheet(action: $0) }
            .navigationTitle("Folders")
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button("New Folder", systemImage: "folder.badge.plus") {
                        let parent = selectedFolder == "__root__" ? "" : (selectedFolder ?? "")
                        action = NoteAction(kind: .folder, path: parent)
                    }
                    .disabled(store.me?.isReadOnly == true)
                }
            }
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
        }
        .presentationDetents([.medium, .large])
    }
}

private struct FolderTreeRow: View {
    let node: FolderTreeNode
    @Binding var selectedFolder: String?
    let dismiss: DismissAction
    @State private var isExpanded = false

    var body: some View {
        if node.children.isEmpty {
            rowButton
        } else {
            DisclosureGroup(isExpanded: $isExpanded) {
                ForEach(node.children) { child in
                    FolderTreeRow(node: child, selectedFolder: $selectedFolder, dismiss: dismiss)
                }
            } label: {
                rowButton
            }
        }
    }

    private var rowButton: some View {
        Button {
            Haptics.light()
            selectedFolder = node.id
            dismiss()
        } label: {
            HStack {
                Label(
                    node.name,
                    systemImage: node.isPrivate ? "lock.fill" : "folder.fill"
                )
                .foregroundStyle(node.isPrivate ? Color.mtAmberInk : Color.mtInk)
                Spacer()
                Text("\(node.count)")
                    .font(.subheadline.monospacedDigit())
                    .foregroundStyle(Color.mtInk3)
                if selectedFolder == node.id {
                    Image(systemName: "checkmark")
                        .foregroundStyle(Color.mtAmberInk)
                }
            }
        }
        .buttonStyle(.plain)
    }
}

/// Instant WYSIWYG capture sheet — first line is title, saves safely with Unicode slug + anti-collision.
struct CaptureSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let onCreated: (String) -> Void

    @State private var title = ""
    @State private var noteBody = ""
    @State private var folder = "inbox"
    @State private var isPrivate = false
    @State private var isSaving = false
    @State private var errorMessage: String?
    @FocusState private var titleFocused: Bool

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    TextField("Title", text: $title, axis: .vertical)
                        .font(.system(size: 28, weight: .semibold, design: .rounded))
                        .foregroundStyle(Color.mtInk)
                        .focused($titleFocused)

                    HStack(spacing: 10) {
                        Menu {
                            Button {
                                Haptics.light()
                                folder = "inbox"
                                isPrivate = false
                            } label: {
                                Label("inbox", systemImage: folder == "inbox" ? "checkmark" : "tray")
                            }

                            Button {
                                Haptics.light()
                                folder = "private"
                                isPrivate = true
                            } label: {
                                Label("private", systemImage: isPrivate ? "checkmark" : "lock.fill")
                            }

                            if !availableFolders.isEmpty {
                                Divider()
                                ForEach(availableFolders, id: \.self) { dir in
                                    Button {
                                        Haptics.light()
                                        folder = dir
                                        isPrivate = (dir == "private" || dir.hasPrefix("private/"))
                                    } label: {
                                        Label(dir, systemImage: folder == dir ? "checkmark" : "folder")
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: isPrivate ? "lock.fill" : (folder == "inbox" ? "tray" : "folder"))
                                Text(isPrivate ? "Private" : folder)
                                Image(systemName: "chevron.up.chevron.down")
                                    .font(.system(size: 9, weight: .semibold))
                                    .opacity(0.7)
                            }
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(isPrivate ? Color.mtAmberInk : Color.mtInk2)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(isPrivate ? Color.mtAmberSoft : Color.mtPill, in: Capsule())
                        }
                        .buttonStyle(.plain)

                        Spacer()
                    }

                    TextField("Start writing…", text: $noteBody, axis: .vertical)
                        .font(.body)
                        .foregroundStyle(Color.mtInk)
                        .lineSpacing(4)
                        .frame(minHeight: 220, alignment: .topLeading)

                    if let errorMessage {
                        Text(errorMessage)
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                    }
                }
                .padding(MTSpace.screen)
            }
            .background(Color.mtPaper.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button {
                        Task { await create() }
                    } label: {
                        if isSaving {
                            ProgressView()
                        } else {
                            Text("Save")
                                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                .foregroundStyle(Color.mtCTAInk)
                        }
                    }
                    .buttonStyle(.glassProminent)
                    .tint(Color.mtCTA)
                    .disabled(isSaving || (title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && noteBody.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                }
            }
            .onAppear { titleFocused = true }
        }
        .presentationDetents([.medium, .large])
    }

    private var availableFolders: [String] {
        var dirs = Set(store.folders.map { $0.trimmingCharacters(in: CharacterSet(charactersIn: "/")) })
        for note in store.notes {
            let parent = (note.path as NSString).deletingLastPathComponent
            if !parent.isEmpty && parent != "." {
                dirs.insert(parent)
            }
        }
        dirs.remove("")
        dirs.remove("inbox")
        dirs.remove("private")
        return dirs.sorted()
    }

    private func create() async {
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }

        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let effectiveTitle = cleanTitle.isEmpty
            ? String(noteBody.trimmingCharacters(in: .whitespacesAndNewlines).prefix(48))
            : cleanTitle
        let existing = Set(store.notes.map(\.path)).union(store.drafts.keys)
        let targetFolder = isPrivate ? "private" : folder
        let path = MemtwigAPI.uniquePath(title: effectiveTitle, folder: targetFolder, existingPaths: existing)

        let today = ISO8601DateFormatter.dayString()
        let frontmatter = "---\nstatus: active\nupdated: \(today)\n---\n\n"
        let bodyText = noteBody.trimmingCharacters(in: .whitespacesAndNewlines)
        let markdown = bodyText.isEmpty
            ? "\(frontmatter)# \(effectiveTitle)\n"
            : "\(frontmatter)# \(effectiveTitle)\n\n\(bodyText)\n"

        do {
            try store.createNote(path: path, content: markdown)
            Haptics.success()
            dismiss()
            onCreated(path)
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
