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

    // Global feedback
    var bannerMessage: String?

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

    func deleteNote(path: String) async {
        do {
            try await api.deleteNote(path: path)
            notes.removeAll { $0.path == path }
        } catch {
            handlePossibleAuthError(error)
            notesError = error.localizedDescription
        }
    }

    private func handlePossibleAuthError(_ error: Error) {
        if case MemtwigAPIError.unauthorized = error {
            Task { await signOut() }
        }
    }
}
