import SwiftUI

enum NotesFilter: String, CaseIterable, Identifiable {
    case all = "All"
    case mine = "Mine"
    case agents = "Agents"
    case `private` = "Private"

    var id: String { rawValue }
}

// Memoize one source snapshot plus the last visible projection. Swift arrays and sets
// share storage until mutated, so opening sheets or moving focus is a cheap cache hit.
private final class VaultListIndex {
    struct Projection {
        var pinned: [NoteSummary] = []
        var groups: [NoteDayGroup: [NoteSummary]] = [:]
        var isEmpty: Bool { pinned.isEmpty && groups.isEmpty }
    }

    private struct Entry {
        let note: NoteSummary
        let day: NoteDayGroup
        let agent: Author.Agent?
    }

    private var source: [NoteSummary] = []
    private var sorted: [Entry] = []
    private var day: Date?
    private var calendar: Calendar?
    private var filter: NotesFilter?
    private var folder: String?
    private var pinned: Set<String> = []
    private var projection = Projection()
    private(set) var paths: Set<String> = []
    private(set) var today: (agents: [Author], count: Int)?

    func visible(_ notes: [NoteSummary], filter: NotesFilter, folder: String?, pinned: Set<String>) -> Projection {
        let current = Calendar.current
        let start = current.startOfDay(for: Date())
        if source != notes || day != start || calendar != current {
            day = start
            calendar = current
            source = notes
            rebuild()
            self.filter = nil
        }
        if filter == self.filter && folder == self.folder && pinned == self.pinned { return projection }
        self.filter = filter
        self.folder = folder
        self.pinned = pinned
        var next = Projection()
        for entry in sorted {
            let note = entry.note
            if let folder {
                if folder == "__root__" {
                    if !note.folder.isEmpty { continue }
                } else if note.folder != folder && !note.folder.hasPrefix(folder + "/") { continue }
            }
            switch filter {
            case .mine where entry.agent != nil, .agents where entry.agent == nil, .private where note.inAIContext:
                continue
            default: break
            }
            if pinned.contains(note.path) { next.pinned.append(note) }
            else { next.groups[entry.day, default: []].append(note) }
        }
        projection = next
        return next
    }

    private func rebuild() {
        var dates: [Substring: NoteDayGroup] = [:]
        var agents: [Author.Agent] = []
        var count = 0
        paths = Set(source.map(\.path))
        sorted = source.map { note in
            let key = note.updated.prefix(10)
            let day = dates[key] ?? note.dayGroup
            dates[key] = day
            let agent = AuthorInference.primaryAgent(in: note.excerpt) ?? AuthorInference.primaryAgent(in: note.path)
            if day == .today, let agent {
                if !agents.contains(agent) { agents.append(agent) }
                count += 1
            }
            return Entry(note: note, day: day, agent: agent)
        }
        sorted.sort {
            if $0.note.updated != $1.note.updated { return $0.note.updated > $1.note.updated }
            return $0.note.path < $1.note.path
        }
        today = count == 0 ? nil : (agents.map { .agent($0) }, count)
    }
}

struct NotesHomeView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme

    @Binding var showingProfile: Bool
    @Binding var pendingOpenPath: String?
    let meetingRecorder: MeetingRecorder
    let onNewNote: (String) -> Void
    let onVoiceNote: (Bool) -> Void
    let onStartMeeting: (Bool) -> Void

    @State private var selectedFilter: NotesFilter = .all
    @State private var selectedFolder: String? = nil
    @State private var noteAction: NoteAction?
    @State private var showingProposals = false
    @State private var showingHistory = false
    @State private var showingFolders = false
    @State private var navigationPath = NavigationPath()
    @State private var micMenuExpanded = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var location: CaptureLocation {
        CaptureLocation(selection: selectedFolder, privateFilter: selectedFilter == .private)
    }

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

    private func toggleCaptureMenu() {
        Haptics.light()
        withAnimation(reduceMotion ? nil : .snappy) { micMenuExpanded.toggle() }
    }

    private func activateMicrophone() {
        if micMenuExpanded { toggleCaptureMenu() }
        else { Haptics.medium(); onVoiceNote(location.isPrivate) }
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
                            onStartMeeting(location.isPrivate)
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
                            onVoiceNote(location.isPrivate)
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

                    captureIcon(micMenuExpanded ? "xmark" : "mic.fill", size: micMenuExpanded ? 18 : 22)
                        .contentShape(Circle())
                        .gesture(LongPressGesture(minimumDuration: 0.3)
                            .exclusively(before: TapGesture())
                            .onEnded { value in
                                switch value {
                                case .first: toggleCaptureMenu()
                                case .second: activateMicrophone()
                                }
                            })
                        .accessibilityAddTraits(.isButton)
                        .accessibilityLabel(micMenuExpanded ? "Close recording menu" : "Voice note")
                        .accessibilityAction { activateMicrophone() }
                        .accessibilityAction(named: "Recording options") { toggleCaptureMenu() }
                }

                Button {
                    Haptics.medium()
                    if micMenuExpanded {
                        withAnimation(.spring(response: 0.3, dampingFraction: 0.8)) {
                            micMenuExpanded = false
                        }
                    }
                    onNewNote(location.folder)
                } label: {
                    captureIcon("plus", size: 22)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("New note in \(CaptureLocation.label(location.folder))")
                .keyboardShortcut("n", modifiers: .command)
            }
        }
        .padding(.trailing, 20)
        .padding(.bottom, 16)
    }

    @State private var index = VaultListIndex()
    @State private var calendarRevision = 0

    var body: some View {
        let _ = calendarRevision
        let visible = index.visible(store.notes, filter: selectedFilter, folder: selectedFolder, pinned: store.pinnedPaths)
        let listed = index.paths
        let localPaths = store.drafts.keys.filter { path in
            guard !listed.contains(path) else { return false }
            let folder = (path as NSString).deletingLastPathComponent
            if let selectedFolder {
                if selectedFolder == "__root__" {
                    guard folder.isEmpty else { return false }
                } else if folder != selectedFolder && !folder.hasPrefix(selectedFolder + "/") { return false }
            }
            switch selectedFilter {
            case .all, .mine: return true
            case .agents: return false
            case .private: return folder == "private" || folder.hasPrefix("private/")
            }
        }.sorted()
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
                    if meetingRecorder.isActiveInBackground || meetingRecorder.phase == .review {
                        Button {
                            Haptics.light()
                            onStartMeeting(location.isPrivate)
                        } label: {
                            HStack(spacing: 12) {
                                Image(systemName: meetingRecorder.phase == .review ? "doc.text" : meetingRecorder.phase == .paused ? "pause.circle.fill" : "waveform")
                                    .font(.system(size: 16, weight: .bold))
                                    .foregroundStyle(Color.mtCTAInk)
                                    .frame(width: 30, height: 30)
                                    .background(Color.mtCTA, in: Circle())
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(meetingRecorder.isPrivate ? "Private meeting" : meetingRecorder.title)
                                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtInk)
                                        .lineLimit(1)
                                    Text(meetingRecorder.phase == .review ? "Review and save meeting" : meetingRecorder.phase == .paused ? "Meeting paused" : "Recording in background")
                                        .font(.caption)
                                        .foregroundStyle(Color.mtInk2)
                                }
                                Spacer()
                                MeetingElapsedLabel(recorder: meetingRecorder)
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
                    if selectedFolder == nil, selectedFilter == .all, let activity = index.today {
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
                    ForEach(localPaths, id: \.self) { path in
                        NavigationLink(value: path) {
                            Label("Local draft · " + path, systemImage: "doc.badge.clock")
                                .font(.subheadline.weight(.medium))
                                .lineLimit(2)
                                .foregroundStyle(Color.mtInk)
                                .padding(.horizontal, MTSpace.screen)
                                .frame(minHeight: 44)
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
                    } else if visible.isEmpty && localPaths.isEmpty {
                        ContentUnavailableView {
                            Label(emptyTitle, systemImage: selectedFilter == .private ? "lock" : "doc.text")
                        } description: {
                            Text(emptyDescription)
                        }
                        .padding(.top, 36)
                    } else {
                        if !visible.pinned.isEmpty {
                            noteSection(title: "Pinned", items: visible.pinned)
                        }
                        ForEach(NoteDayGroup.allCases) { group in
                            if let items = visible.groups[group] { noteSection(title: group.title, items: items) }
                        }
                    }
                }
                .padding(.top, 8)
                .padding(.bottom, 152)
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
                FoldersSheet(selectedFolder: $selectedFolder)
            }
            .onReceive(NotificationCenter.default.publisher(for: UIApplication.significantTimeChangeNotification)) { _ in
                calendarRevision &+= 1
            }
            .onChange(of: pendingOpenPath, initial: true) { _, newPath in
                if let path = newPath {
                    pendingOpenPath = nil
                    navigationPath.append(path)
                }
            }
        }
    }

    @ViewBuilder
    private func noteSection(title: String, items: [NoteSummary]) -> some View {
        LazyVStack(alignment: .leading, spacing: MTSpace.cardGap) {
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
                .accessibilityAction(named: store.pinnedPaths.contains(note.path) ? "Unpin" : "Pin") {
                    store.togglePin(path: note.path)
                }
                .contextMenu {
                    Button {
                        withAnimation(reduceMotion ? nil : .snappy) { store.togglePin(path: note.path) }
                    } label: {
                        Label(
                            store.pinnedPaths.contains(note.path) ? "Unpin" : "Pin",
                            systemImage: store.pinnedPaths.contains(note.path) ? "pin.slash" : "pin"
                        )
                    }
                    CopyNoteLink(path: note.path, title: note.displayTitle)
                    NoteActions(path: note.path, action: $noteAction)
                    Button(role: .destructive) {
                        store.scheduleDeleteNote(path: note.path)
                    } label: {
                        Label("Delete", systemImage: "trash")
                    }
                }
                .overlay(alignment: .bottomTrailing) {
                    if store.drafts[note.path] != nil {
                        Image(systemName: "doc.badge.clock")
                            .font(.caption).foregroundStyle(Color.mtAmberInk)
                            .padding(6).background(Color.mtSurface, in: Circle())
                            .padding(4).accessibilityLabel("Local draft")
                            .allowsHitTesting(false)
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

// Keep timer updates out of the parent’s note filtering and sorting.
private struct MeetingElapsedLabel: View {
    let recorder: MeetingRecorder

    var body: some View {
        Text(recorder.formattedDuration)
            .font(.system(.subheadline, design: .rounded, weight: .semibold))
            .monospacedDigit()
            .foregroundStyle(Color.mtAmberInk)
    }
}

private struct MultiplayerNoteCard: View {
    let note: NoteSummary
    let userName: String
    let isPinned: Bool
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let preview = note.cleanPreview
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

            if !preview.isEmpty {
                Text(preview)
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
        var children: [String: Set<String>] = [:]
        var counts: [String: Int] = [:]
        func register(_ path: String, increment: Int) {
            var parent = ""
            for part in path.split(separator: "/") {
                let key = parent.isEmpty ? String(part) : parent + "/" + String(part)
                children[parent, default: []].insert(key)
                counts[key, default: 0] += increment
                parent = key
            }
        }
        for folder in folders { register(folder, increment: 0) }
        for note in notes { register(note.folder, increment: 1) }

        func nodes(in parent: String) -> [FolderTreeNode] {
            (children[parent] ?? []).sorted().map { path in
                FolderTreeNode(
                    id: path,
                    name: (path as NSString).lastPathComponent,
                    count: counts[path, default: 0],
                    children: nodes(in: path)
                )
            }
        }
        return nodes(in: "")
    }
}

private struct FoldersSheet: View {
    @Environment(AppStore.self) private var store
    @State private var action: NoteAction?
    @Binding var selectedFolder: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            // Search text lives below the tree builder. Typing filters folders
            // without re-counting every note or rebuilding the hierarchy.
            FolderDirectory(tree: FolderTreeNode.build(from: store.folders, notes: store.notes),
                            count: store.notes.count,
                            rootCount: store.notes.lazy.filter { $0.folder.isEmpty }.count,
                            selectedFolder: $selectedFolder)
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

private struct FolderDirectory: View {
    let tree: [FolderTreeNode]
    let count: Int
    let rootCount: Int
    @Binding var selectedFolder: String?
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private func matches(in nodes: [FolderTreeNode], term: String) -> [FolderTreeNode] {
        nodes.flatMap { node in
            let hit = node.id.localizedStandardContains(term) ? [node] : []
            return hit + matches(in: node.children, term: term)
        }
    }

    var body: some View {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        List {
            if term.isEmpty {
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
                            Text("\(count)")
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
            } else {
                let hits = matches(in: tree, term: term)
                if hits.isEmpty {
                    ContentUnavailableView.search(text: term).listRowBackground(Color.clear)
                }
                ForEach(hits) { node in
                    FolderTreeRow(node: node, selectedFolder: $selectedFolder, dismiss: dismiss, showPath: true)
                }
            }
        }
        .searchable(text: $query, prompt: "Folder name or path")
        .scrollDismissesKeyboard(.interactively)
    }
}

private struct FolderTreeRow: View {
    let node: FolderTreeNode
    @Binding var selectedFolder: String?
    let dismiss: DismissAction
    var showPath = false
    @State private var isExpanded = false

    var body: some View {
        if node.children.isEmpty || showPath {
            rowButton
        } else {
            DisclosureGroup(isExpanded: $isExpanded) {
                ForEach(node.children) { child in
                    FolderTreeRow(node: child, selectedFolder: $selectedFolder, dismiss: dismiss)
                }
            } label: {
                rowButton
            }
            .onAppear {
                if selectedFolder?.hasPrefix(node.id + "/") == true { isExpanded = true }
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
                    showPath ? node.id : node.name,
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

    let initialFolder: String
    let onCreated: (String) -> Void

    private enum Field { case title, body }
    @Environment(\.scenePhase) private var capturePhase
    @State private var input = CaptureDraft()
    @State private var confirmDiscard = false
    @State private var saved = false
    @State private var recoveryScope = ""
    @State private var recoveryAvailable = false
    @State private var restored = false
    @State private var persisted: CaptureDraft?
    private var isPrivate: Bool { CaptureLocation.isPrivate(input.folder) }
    @State private var isSaving = false
    @State private var errorMessage: String?
    @FocusState private var field: Field?

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    TextField("Title", text: $input.title)
                        .font(.system(size: 28, weight: .semibold, design: .rounded))
                        .foregroundStyle(Color.mtInk)
                        .focused($field, equals: .title)
                        .submitLabel(.next)
                        .onSubmit { field = .body }

                    HStack(spacing: 10) {
                        Menu {
                            Button {
                                Haptics.light()
                                input.folder = "inbox"
                            } label: {
                                Label("inbox", systemImage: input.folder == "inbox" ? "checkmark" : "tray")
                            }

                            Button {
                                Haptics.light()
                                input.folder = "private"
                            } label: {
                                Label("private", systemImage: input.folder == "private" ? "checkmark" : "lock.fill")
                            }

                            Button {
                                Haptics.light()
                                input.folder = ""
                            } label: {
                                Label("Vault root", systemImage: input.folder.isEmpty ? "checkmark" : "doc.text")
                            }

                            let folders = availableFolders
                            if !folders.isEmpty {
                                Divider()
                                ForEach(folders, id: \.self) { dir in
                                    Button {
                                        Haptics.light()
                                        input.folder = dir
                                    } label: {
                                        Label(dir, systemImage: input.folder == dir ? "checkmark" : "folder")
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: isPrivate ? "lock.fill" : (input.folder == "inbox" ? "tray" : "folder"))
                                Text(CaptureLocation.label(input.folder)).lineLimit(1).truncationMode(.middle)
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

                    if restored {
                        Label(isPrivate ? "Private draft restored" : "Draft restored · shared with agents when saved",
                              systemImage: isPrivate ? "lock" : "doc.badge.clock")
                            .font(.footnote)
                            .foregroundStyle(Color.mtInk2)
                    }

                    TextField("Start writing…", text: $input.noteBody, axis: .vertical)
                        .focused($field, equals: .body)
                        .font(.body)
                        .foregroundStyle(Color.mtInk)
                        .lineSpacing(4)
                        .frame(minHeight: 220, alignment: .topLeading)
                        .contentShape(Rectangle())
                        .onTapGesture { field = .body }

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
                    Button("Cancel") {
                        if input.hasText { confirmDiscard = true }
                        else { clearRecovery(); dismiss() }
                    }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button {
                        create()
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
                    .keyboardShortcut("s", modifiers: .command)
                    .disabled(isSaving || saved || !input.hasText || recoveryScope != store.scope)
                }
            }
            .onAppear {
                guard recoveryScope.isEmpty else { return }
                recoveryScope = store.scope
                input.folder = initialFolder
                do {
                    let url = try recoveryURL()
                    if let recovered = try CaptureDraft.read(url) {
                        input = recovered
                        persisted = input
                        restored = input.hasText
                    }
                    recoveryAvailable = true
                } catch { errorMessage = "Couldn’t restore your draft. " + error.localizedDescription }
                field = input.hasText ? .body : .title
            }
            .task(id: input) {
                guard recoveryAvailable else { return }
                do { try await Task.sleep(for: .milliseconds(220)) } catch { return }
                persistCapture()
            }
            .onChange(of: capturePhase) { _, next in
                if next != .active { persistCapture() }
            }
            .onDisappear { persistCapture() }
            .interactiveDismissDisabled(!saved && input.hasText && persisted != input)
            .confirmationDialog("Leave this note?", isPresented: $confirmDiscard, titleVisibility: .visible) {
                if recoveryAvailable {
                    Button("Keep draft") {
                        persistCapture()
                        if persisted == input { dismiss() }
                    }
                }
                Button("Discard", role: .destructive) {
                    saved = true
                    clearRecovery()
                    dismiss()
                }
                Button("Keep writing", role: .cancel) {}
            }
        }
        .presentationDetents([.medium, .large])
    }

    private func recoveryURL() throws -> URL {
        guard store.scope == recoveryScope else { throw DraftError.noAccount }
        return try LocalFiles.directory(recoveryScope).appending(path: "capture.json")
    }

    private func persistCapture() {
        guard !saved, recoveryAvailable, store.scope == recoveryScope else { return }
        guard input.hasText else { clearRecovery(); return }
        guard input != persisted else { return }
        do {
            try CaptureDraft.replace(persisted, with: input, at: recoveryURL())
            persisted = input
            errorMessage = nil
        } catch CocoaError.fileWriteFileExists {
            errorMessage = "Another window changed this draft. Save your note before closing."
        } catch { errorMessage = "Couldn’t save draft. " + error.localizedDescription }
    }

    private func clearRecovery() {
        guard recoveryAvailable, let last = persisted, store.scope == recoveryScope else { return }
        do {
            try CaptureDraft.replace(last, with: nil, at: recoveryURL())
            persisted = nil
        } catch CocoaError.fileWriteFileExists {
            // Another window owns the current draft. Leave its copy untouched.
        } catch { store.recoveryError = error.localizedDescription }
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

    private func create() {
        guard !saved, !isSaving, input.hasText, store.scope == recoveryScope else { return }
        guard store.me?.isReadOnly != true else {
            errorMessage = "This account is read-only. You can keep a draft on this device."
            return
        }
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }

        let cleanTitle = input.title.split(whereSeparator: \.isNewline).joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        let effectiveTitle = cleanTitle.isEmpty
            ? String((input.noteBody.trimmingCharacters(in: .whitespacesAndNewlines).split(whereSeparator: \.isNewline).first ?? "").prefix(48))
            : cleanTitle
        let existing = Set(store.notes.map(\.path)).union(store.drafts.keys).union(store.deleting)
        let targetFolder = input.folder
        let path = MemtwigAPI.uniquePath(title: effectiveTitle, folder: targetFolder, existingPaths: existing)

        let today = ISO8601DateFormatter.dayString()
        let frontmatter = "---\nstatus: active\nupdated: \(today)\n---\n\n"
        let bodyText = input.noteBody.trimmingCharacters(in: .whitespacesAndNewlines)
        let markdown = bodyText.isEmpty
            ? "\(frontmatter)# \(effectiveTitle)\n"
            : "\(frontmatter)# \(effectiveTitle)\n\n\(bodyText)\n"

        do {
            try store.createNote(path: path, content: markdown)
            saved = true
            clearRecovery()
            Haptics.success()
            dismiss()
            onCreated(path)
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
