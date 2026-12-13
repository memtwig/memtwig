import Foundation
import Observation

@MainActor
@Observable
final class AppStore {
    let api = MemtwigAPI()

    enum AuthState: Equatable {
        case checking
        case signedOut
        case signedIn
    }

    var authState: AuthState = .checking
    var me: AuthMeResponse?
    var authConfig: AuthConfigResponse?
    var baseURL: String = MemtwigAPI.defaultBaseURL

    // Notes
    var notes: [NoteSummary] = []
    var folders: [String] = []
    var isLoadingNotes = false
    var notesError: String?
    var pinnedPaths: Set<String> = []

    // Episodes
    var episodeScope = "default"
    var episodeScopes: [String] = ["default"]
    var episodeSpans: [EpisodeSpan] = []
    var episodeTotal = 0
    var episodePendingCount = 0
    var isLoadingEpisodes = false
    var episodesError: String?

    // Curator
    var curatorRuns: [CuratorRunItem] = []
    var activeCuratorJob: ActiveCuratorJob?
    var isLoadingCurator = false
    var curatorError: String?

    // Search history
    var recentSearches: [String] = []

    // Reversible Undo Toast
    var undoToast: UndoToast?
    private var pendingUndoAction: (() -> Void)?
    private var pendingCommitTask: Task<Void, Never>?

    private static let pinnedKey = "memtwig.pinnedPaths"
    private static let recentSearchKey = "memtwig.recentSearches"

    var userName: String {
        me?.user.displayName ?? "You"
    }

    init() {
        if let saved = UserDefaults.standard.array(forKey: Self.pinnedKey) as? [String] {
            pinnedPaths = Set(saved)
        }
        if let savedSearches = UserDefaults.standard.array(forKey: Self.recentSearchKey) as? [String] {
            recentSearches = savedSearches
        }
    }

    func bootstrap() async {
        baseURL = await api.currentBaseURL
        authConfig = try? await api.fetchAuthConfig()
        guard await api.hasStoredCredentials else {
            authState = .signedOut
            return
        }
        do {
            let profile = try await api.fetchMe()
            me = profile
            authState = .signedIn
            await refreshAll()
        } catch {
            if case MemtwigAPIError.unauthorized = error {
                await api.clearCredentials()
            }
            authState = .signedOut
        }
    }

    func handleIncomingURL(_ url: URL) async {
        let raw = url.absoluteString
        let token = MemtwigAPI.extractMagicToken(from: raw)
        guard !token.isEmpty, token != raw else { return }
        do {
            try await api.verifyMagicLink(tokenOrURL: raw)
            try await completeLogin()
        } catch {
            // Silently ignore unrelated URLs
        }
    }

    func completeLogin() async throws {
        let profile = try await api.fetchMe()
        me = profile
        authState = .signedIn
        await refreshAll()
    }

    func signOut() async {
        await api.logout()
        me = nil
        notes = []
        folders = []
        episodeSpans = []
        curatorRuns = []
        activeCuratorJob = nil
        authState = .signedOut
    }

    func updateBaseURL(_ raw: String) async {
        await api.setBaseURL(raw)
        baseURL = await api.currentBaseURL
        authConfig = try? await api.fetchAuthConfig()
    }

    func refreshAll() async {
        async let n: () = loadNotes()
        async let e: () = loadEpisodes()
        async let c: () = loadCurator()
        _ = await (n, e, c)
    }

    func loadNotes() async {
        isLoadingNotes = true
        notesError = nil
        defer { isLoadingNotes = false }
        do {
            let resp = try await api.listNotes()
            notes = resp.notes
            folders = resp.folders
        } catch {
            handlePossibleAuthError(error)
            notesError = error.localizedDescription
        }
    }

    func loadEpisodes(scope: String? = nil) async {
        if let scope { episodeScope = scope }
        isLoadingEpisodes = true
        episodesError = nil
        defer { isLoadingEpisodes = false }
        do {
            let resp = try await api.fetchEpisodes(scope: episodeScope)
            episodeScope = resp.scope
            episodeScopes = resp.scopes.isEmpty ? ["default"] : resp.scopes
            episodeSpans = resp.spans
            episodeTotal = resp.total
            episodePendingCount = resp.pendingCount ?? 0
        } catch {
            handlePossibleAuthError(error)
            episodesError = error.localizedDescription
        }
    }

    func loadCurator() async {
        isLoadingCurator = true
        curatorError = nil
        defer { isLoadingCurator = false }
        do {
            let resp = try await api.fetchCuratorRuns()
            curatorRuns = resp.runs
            activeCuratorJob = resp.activeJob
        } catch {
            handlePossibleAuthError(error)
            curatorError = error.localizedDescription
        }
    }

    func togglePin(path: String) {
        Haptics.light()
        if pinnedPaths.contains(path) {
            pinnedPaths.remove(path)
        } else {
            pinnedPaths.insert(path)
        }
        UserDefaults.standard.set(Array(pinnedPaths), forKey: Self.pinnedKey)
    }

    func recordSearch(_ q: String) {
        let trimmed = q.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        recentSearches.removeAll { $0.caseInsensitiveCompare(trimmed) == .orderedSame }
        recentSearches.insert(trimmed, at: 0)
        if recentSearches.count > 8 {
            recentSearches = Array(recentSearches.prefix(8))
        }
        UserDefaults.standard.set(recentSearches, forKey: Self.recentSearchKey)
    }

    /// Reversible delete: removes optimistically, waits 5s with Undo toast before hitting DELETE /api/v1/note.
    func scheduleDeleteNote(path: String) {
        guard let idx = notes.firstIndex(where: { $0.path == path }) else { return }
        let removed = notes.remove(at: idx)
        Haptics.medium()

        presentUndoToast(
            message: "Deleted \"\(removed.displayTitle)\"",
            actionLabel: "Undo",
            onUndo: { [weak self] in
                guard let self else { return }
                let insertIdx = min(idx, self.notes.count)
                self.notes.insert(removed, at: insertIdx)
            },
            onCommit: { [weak self] in
                guard let self else { return }
                do {
                    try await self.api.deleteNote(path: path)
                } catch {
                    self.handlePossibleAuthError(error)
                    await self.loadNotes()
                }
            }
        )
    }

    func presentUndoToast(
        message: String,
        actionLabel: String = "Undo",
        onUndo: @escaping () -> Void,
        onCommit: @escaping () async -> Void
    ) {
        pendingCommitTask?.cancel()
        undoToast = UndoToast(message: message, actionLabel: actionLabel)
        pendingUndoAction = onUndo
        pendingCommitTask = Task {
            try? await Task.sleep(for: .seconds(5))
            guard !Task.isCancelled else { return }
            self.undoToast = nil
            self.pendingUndoAction = nil
            await onCommit()
        }
    }

    func triggerUndo() {
        pendingCommitTask?.cancel()
        pendingCommitTask = nil
        let action = pendingUndoAction
        pendingUndoAction = nil
        undoToast = nil
        action?()
    }

    private func handlePossibleAuthError(_ error: Error) {
        if case MemtwigAPIError.unauthorized = error {
            Task { await signOut() }
        }
    }
}
