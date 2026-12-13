import Network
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

    private(set) var proposals: [AgentProposal] = []
    private(set) var proposalsError: String?
    private(set) var proposalsLoading = false
    private var proposalsRequest = UUID()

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
    var undoToasts: [UndoToast] = []
    private var undoActions: [UUID: () -> Void] = [:]
    private var commits: [UUID: Task<Void, Never>] = [:]
    private var deleting: Set<String> = []
    private let network = NWPathMonitor()
    private(set) var scope = ""
    var drafts: [String: NoteBuffer] = [:]
    var recoveryError: String?
    private var accountKey: String { "memtwig.account." + LocalFiles.key(baseURL) }

    private static let pinnedKey = "memtwig.pinnedPaths"
    private static let recentSearchKey = "memtwig.recentSearches"

    var userName: String {
        me?.user.displayName ?? "You"
    }

    init() {
        UserDefaults.standard.removeObject(forKey: Self.pinnedKey)
        UserDefaults.standard.removeObject(forKey: Self.recentSearchKey)
        network.pathUpdateHandler = { [weak self] path in
            guard path.status == .satisfied else { return }
            Task { @MainActor in await self?.reconnect() }
        }
        network.start(queue: DispatchQueue(label: "memtwig.network"))
    }

    private func activate(_ id: String) {
        guard scope != id else { return }
        resetSession()
        scope = id
        let defaults = UserDefaults.standard
        defaults.set(id, forKey: accountKey)
        pinnedPaths = Set(defaults.stringArray(forKey: Self.pinnedKey + id) ?? [])
        recentSearches = defaults.stringArray(forKey: Self.recentSearchKey + id) ?? []
        restoreDrafts()
    }

    func bootstrap() async {
        baseURL = await api.currentBaseURL
        guard await api.hasStoredCredentials else {
            authState = .signedOut
            authConfig = try? await api.fetchAuthConfig()
            return
        }
        if let id = UserDefaults.standard.string(forKey: accountKey) {
            activate(id)
            authState = .signedIn
        }
        await reconnect(bootstrap: true)
    }

    private var reconnecting = false
    private var retryRequested = false
    private var sessionID = UUID()
    func reconnect(bootstrap: Bool = false) async {
        ParakeetModelManager.shared.resumePending()
        guard bootstrap || authState == .signedIn, await api.hasStoredCredentials else { return }
        if reconnecting {
            retryRequested = true
            return
        }
        reconnecting = true
        defer { reconnecting = false }
        repeat {
            retryRequested = false
            do {
                try await completeLogin()
            } catch MemtwigAPIError.unauthorized {
                await signOut()
            } catch {
                if authState != .signedOut { authState = .signedIn }
            }
        } while retryRequested && authState == .signedIn
    }

    func handleIncomingURL(_ url: URL) async {
        guard authState != .signedIn else { return }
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
        let session = sessionID
        let profile = try await api.fetchMe()
        guard await api.hasStoredCredentials, session == sessionID else { return }
        activate(LocalFiles.key(baseURL, profile.tenant.id, profile.user.id))
        me = profile
        authState = .signedIn
        retryDrafts()
        await refreshAll()
    }

    func signOut() async {
        sessionID = UUID()
        authState = .signedOut
        let defaults = UserDefaults.standard
        defaults.removeObject(forKey: Self.pinnedKey + scope)
        defaults.removeObject(forKey: Self.recentSearchKey + scope)
        defaults.removeObject(forKey: accountKey)
        resetSession()
        await api.logout()
    }

    private func resetSession() {
        commits.values.forEach { $0.cancel() }
        commits = [:]
        undoActions = [:]
        undoToasts = []
        deleting = []
        drafts = [:]
        recoveryError = nil
        pinnedPaths = []
        recentSearches = []
        scope = ""
        vaultChange = VaultChange()
        me = nil
        notes = []
        folders = []
        proposalsRequest = UUID()
        proposals = []
        proposalsError = nil
        proposalsLoading = false
        episodeSpans = []
        curatorRuns = []
        activeCuratorJob = nil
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
        async let p: () = loadProposals()
        _ = await (n, e, c, p)
    }

    func loadProposals() async {
        let request = UUID()
        proposalsRequest = request
        proposalsLoading = true
        proposalsError = nil
        defer { if proposalsRequest == request { proposalsLoading = false } }
        do {
            let items = try await api.listProposals()
            guard proposalsRequest == request else { return }
            proposals = items
        } catch {
            guard proposalsRequest == request, !Task.isCancelled else { return }
            proposalsError = error.localizedDescription
            handlePossibleAuthError(error)
        }
    }

    func decide(_ proposal: AgentProposal, _ decision: ProposalDecision) async throws {
        let account = scope
        guard !account.isEmpty else { throw DraftError.noAccount }
        if decision == .approve {
            guard drafts[proposal.path] == nil else { throw DraftError.occupied }
            guard !deleting.contains(proposal.path) else { throw DraftError.pendingDelete }
        }
        try await api.decideProposal(proposal.id, decision: decision)
        guard scope == account else { return }
        proposalsRequest = UUID()
        proposalsLoading = false
        proposalsError = nil
        proposals.removeAll { $0.id == proposal.id }
        if decision == .approve {
            vaultChange = VaultChange()
            Task { await loadNotes() }
        }
    }

    struct VaultChange: Equatable {
        let id = UUID()
        var moved: [String: String] = [:]
    }
    var vaultChange = VaultChange()
    private var notesRequest = UUID()

    func moveNote(from: String, to: String) async throws {
        let account = scope
        if let draft = drafts[from] {
            await sync(draft)
            guard account == scope else { throw DraftError.noAccount }
            if draft.conflict { throw DraftError.conflict }
        }
        guard drafts[from] == nil, drafts[to] == nil else { throw DraftError.occupied }
        guard !deleting.contains(from), !deleting.contains(to) else { throw DraftError.pendingDelete }
        let path = try await api.moveNote(from: from, to: to)
        guard account == scope else { return }
        if pinnedPaths.remove(from) != nil {
            pinnedPaths.insert(path)
            UserDefaults.standard.set(Array(pinnedPaths), forKey: Self.pinnedKey + scope)
        }
        notes.removeAll { $0.path == from }
        vaultChange = VaultChange(moved: [from: path])
        await loadNotes()
    }

    func loadNotes() async {
        let request = UUID()
        notesRequest = request
        let account = scope
        isLoadingNotes = true
        notesError = nil
        defer { if request == notesRequest { isLoadingNotes = false } }
        do {
            let resp = try await api.listNotes()
            guard request == notesRequest, account == scope else { return }
            notes = resp.notes.filter { !deleting.contains($0.path) }
            folders = resp.folders
        } catch {
            guard request == notesRequest, account == scope else { return }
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
        guard !scope.isEmpty else { return }
        Haptics.light()
        if pinnedPaths.contains(path) {
            pinnedPaths.remove(path)
        } else {
            pinnedPaths.insert(path)
        }
        UserDefaults.standard.set(Array(pinnedPaths), forKey: Self.pinnedKey + scope)
    }

    func recordSearch(_ q: String) {
        guard !scope.isEmpty else { return }
        let trimmed = q.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        recentSearches.removeAll { $0.caseInsensitiveCompare(trimmed) == .orderedSame }
        recentSearches.insert(trimmed, at: 0)
        if recentSearches.count > 8 {
            recentSearches = Array(recentSearches.prefix(8))
        }
        UserDefaults.standard.set(recentSearches, forKey: Self.recentSearchKey + scope)
    }

    /// Reversible delete: removes optimistically, waits 5s with Undo toast before hitting DELETE /api/v1/note.
    func scheduleDeleteNote(path: String) {
        guard let idx = notes.firstIndex(where: { $0.path == path }) else { return }
        guard drafts[path] == nil else {
            recoveryError = "Sync or resolve the draft before deleting this note."
            return
        }
        deleting.insert(path)
        let removed = notes.remove(at: idx)
        Haptics.medium()

        presentUndoToast(
            message: "Deleted \"\(removed.displayTitle)\"",
            actionLabel: "Undo",
            onUndo: { [weak self] in
                guard let self else { return }
                self.deleting.remove(path)
                let insertIdx = min(idx, self.notes.count)
                self.notes.insert(removed, at: insertIdx)
            },
            onCommit: { [weak self] in
                guard let self else { return }
                do {
                    try await self.api.deleteNote(path: path)
                    self.deleting.remove(path)
                } catch {
                    self.deleting.remove(path)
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
        let toast = UndoToast(message: message, actionLabel: actionLabel)
        let id = toast.id
        undoToasts.append(toast)
        undoActions[id] = onUndo
        commits[id] = Task {
            try? await Task.sleep(for: .seconds(5))
            guard !Task.isCancelled else { return }
            undoToasts.removeAll { $0.id == id }
            undoActions[id] = nil
            commits[id] = nil
            await onCommit()
        }
    }

    func triggerUndo(_ id: UUID) {
        commits.removeValue(forKey: id)?.cancel()
        undoToasts.removeAll { $0.id == id }
        undoActions.removeValue(forKey: id)?()
    }

    private func handlePossibleAuthError(_ error: Error) {
        if case MemtwigAPIError.unauthorized = error {
            Task { await signOut() }
        }
    }
}
