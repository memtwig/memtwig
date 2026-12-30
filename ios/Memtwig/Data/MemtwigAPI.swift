import Foundation

enum MemtwigAPIError: LocalizedError, Sendable {
    case invalidURL
    case unauthorized
    case serverError(status: Int, code: String, message: String?)
    case decodingError(String)
    case networkError(String)

    var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "Invalid server URL."
        case .unauthorized:
            return "Your session expired. Sign in again."
        case let .serverError(status, code, message):
            switch code {
            case "proposal_stale": return "This note has changed. Ask the agent for a new proposal."
            case "proposal_closed", "proposal_not_found": return "This proposal is no longer open."
            case "already_exists": return "That name is already in use. Choose another."
            case "invalid_path": return "Choose a different file or folder name."
            case "already_reverted": return "This change was already undone."
            case "revert_conflict": return "Later edits conflict with this change. Nothing was undone."
            case "commit_not_reversible": return "This change can’t be undone."
            case "write_permission_required": return "You need write access to make this change."
            default: break
            }
            if let message, !message.isEmpty { return message }
            return "\(code) (HTTP \(status))"
        case let .decodingError(detail):
            return "Couldn't read server response: \(detail)"
        case let .networkError(detail):
            return detail
        }
    }
}

actor MemtwigAPI {
    static let defaultBaseURL = "https://app.memtwig.com"

    private let session: URLSession
    private var baseURLString: String
    private var sessionCookieHeader: String?
    private var bearerToken: String?

    init() {
        let config = URLSessionConfiguration.default
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.httpShouldSetCookies = false
        config.httpCookieAcceptPolicy = .never
        config.timeoutIntervalForRequest = 25
        config.timeoutIntervalForResource = 60
        self.session = URLSession(configuration: config)
        self.baseURLString = KeychainStore.read(.baseURL) ?? Self.defaultBaseURL
        self.sessionCookieHeader = KeychainStore.read(.sessionCookie)
        self.bearerToken = KeychainStore.read(.bearerToken)
    }

    var currentBaseURL: String { baseURLString }
    var hasStoredCredentials: Bool {
        (sessionCookieHeader?.isEmpty == false) || (bearerToken?.isEmpty == false)
    }

    func setBaseURL(_ raw: String) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            .trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        guard !trimmed.isEmpty, trimmed != baseURLString else { return }
        clearCredentials()
        baseURLString = trimmed
        KeychainStore.save(trimmed, for: .baseURL)
    }

    func setBearerToken(_ token: String) {
        let clean = token.trimmingCharacters(in: .whitespacesAndNewlines)
        bearerToken = clean
        sessionCookieHeader = nil
        KeychainStore.delete(.sessionCookie)
        KeychainStore.save(clean, for: .bearerToken)
    }

    func clearCredentials() {
        sessionCookieHeader = nil
        bearerToken = nil
        KeychainStore.clearAuth()
    }

    private func originHeader() -> String? {
        guard let u = URL(string: baseURLString), let scheme = u.scheme, let host = u.host else {
            return nil
        }
        if let port = u.port {
            return "\(scheme)://\(host):\(port)"
        }
        return "\(scheme)://\(host)"
    }

    private func makeURL(path: String, query: [URLQueryItem] = []) throws -> URL {
        guard var comps = URLComponents(string: baseURLString + path) else {
            throw MemtwigAPIError.invalidURL
        }
        if !query.isEmpty {
            comps.queryItems = query
        }
        guard let url = comps.url else {
            throw MemtwigAPIError.invalidURL
        }
        return url
    }

    private func performRaw(
        method: String,
        path: String,
        query: [URLQueryItem] = [],
        body: Data? = nil,
        captureCookie: Bool = false
    ) async throws -> Data {
        let url = try makeURL(path: path, query: query)
        var req = URLRequest(url: url)
        req.httpMethod = method
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if let origin = originHeader() {
            req.setValue(origin, forHTTPHeaderField: "Origin")
        }
        if let bearerToken, !bearerToken.isEmpty {
            req.setValue("Bearer \(bearerToken)", forHTTPHeaderField: "Authorization")
        } else if let sessionCookieHeader, !sessionCookieHeader.isEmpty {
            req.setValue(sessionCookieHeader, forHTTPHeaderField: "Cookie")
        }
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = body
        }

        if path == "/api/v1/auth/logout" { clearCredentials() }
        let (data, response): (Data, URLResponse)
        do {
            (data, response) = try await session.data(for: req)
        } catch {
            throw MemtwigAPIError.networkError(error.localizedDescription)
        }

        guard let http = response as? HTTPURLResponse else {
            throw MemtwigAPIError.networkError("Invalid HTTP response.")
        }

        if captureCookie, let fields = http.allHeaderFields as? [String: String] {
            let cookies = HTTPCookie.cookies(withResponseHeaderFields: fields, for: url)
            if let sessionCookie = cookies.first(where: { $0.name.contains("memtwig_session") }) {
                let header = "\(sessionCookie.name)=\(sessionCookie.value)"
                self.sessionCookieHeader = header
                self.bearerToken = nil
                KeychainStore.delete(.bearerToken)
                KeychainStore.save(header, for: .sessionCookie)
            }
        }

        if http.statusCode == 401 {
            throw MemtwigAPIError.unauthorized
        }

        guard (200 ..< 300).contains(http.statusCode) else {
            let errBody = try? JSONDecoder().decode(APIErrorBody.self, from: data)
            throw MemtwigAPIError.serverError(
                status: http.statusCode,
                code: errBody?.error ?? "http_\(http.statusCode)",
                message: errBody?.message
            )
        }

        return data
    }

    private func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw MemtwigAPIError.decodingError(error.localizedDescription)
        }
    }

    // MARK: - Auth

    func fetchAuthConfig() async throws -> AuthConfigResponse {
        let data = try await performRaw(method: "GET", path: "/api/v1/auth/config")
        return try decode(AuthConfigResponse.self, from: data)
    }

    func requestMagicLink(email: String, inviteCode: String?) async throws {
        var payload: [String: String] = ["email": email.trimmingCharacters(in: .whitespacesAndNewlines)]
        if let code = inviteCode?.trimmingCharacters(in: .whitespacesAndNewlines), !code.isEmpty {
            payload["invite_code"] = code
        }
        let body = try JSONEncoder().encode(payload)
        _ = try await performRaw(method: "POST", path: "/api/v1/auth/magic-link/request", body: body)
    }

    func verifyMagicLink(tokenOrURL: String) async throws {
        let token = Self.extractMagicToken(from: tokenOrURL)
        let body = try JSONEncoder().encode(["token": token])
        _ = try await performRaw(
            method: "POST",
            path: "/api/v1/auth/magic-link/verify",
            body: body,
            captureCookie: true
        )
    }

    func fetchMe() async throws -> AuthMeResponse {
        let data = try await performRaw(method: "GET", path: "/api/v1/auth/me")
        return try decode(AuthMeResponse.self, from: data)
    }

    func logout() async {
        _ = try? await performRaw(method: "POST", path: "/api/v1/auth/logout")
    }

    nonisolated static func extractMagicToken(from raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if let comps = URLComponents(string: trimmed),
           let token = comps.queryItems?.first(where: { $0.name == "token" })?.value,
           !token.isEmpty
        {
            return token
        }
        return trimmed
    }

    // MARK: - Notes

    func listNotes() async throws -> NotesListResponse {
        let data = try await performRaw(method: "GET", path: "/api/v1/notes")
        return try decode(NotesListResponse.self, from: data)
    }

    func fetchNote(path: String) async throws -> NoteDetail {
        let data = try await performRaw(
            method: "GET",
            path: "/api/v1/note",
            query: [URLQueryItem(name: "path", value: path)]
        )
        return try decode(NoteDetail.self, from: data)
    }

    func saveNote(path: String, content: String) async throws -> NoteDetail {
        struct PutReq: Encodable {
            let path: String
            let content: String
        }
        let body = try JSONEncoder().encode(PutReq(path: path, content: content))
        let data = try await performRaw(method: "PUT", path: "/api/v1/note", body: body)
        return try decode(NoteDetail.self, from: data)
    }

    func deleteNote(path: String) async throws {
        _ = try await performRaw(
            method: "DELETE",
            path: "/api/v1/note",
            query: [URLQueryItem(name: "path", value: path)]
        )
    }

    /// Generates a Unicode-safe slug and ensures no collision against existing paths.
    nonisolated static func uniquePath(title: String, folder: String, existingPaths: Set<String>) -> String {
        let folded = title.folding(options: [.diacriticInsensitive, .caseInsensitive], locale: .current)
        let slug = folded
            .lowercased()
            .replacingOccurrences(of: "[^a-z0-9]+", with: "-", options: .regularExpression)
            .trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        let baseSlug = slug.isEmpty ? "note-\(ISO8601DateFormatter.dayString())" : String(slug.prefix(64))
        let cleanFolder = folder.trimmingCharacters(in: CharacterSet(charactersIn: "/ "))

        func make(_ suffix: String) -> String {
            let file = "\(baseSlug)\(suffix).md"
            return cleanFolder.isEmpty ? file : "\(cleanFolder)/\(file)"
        }

        var candidate = make("")
        if !existingPaths.contains(candidate) { return candidate }
        for n in 2 ... 999 {
            candidate = make("-\(n)")
            if !existingPaths.contains(candidate) { return candidate }
        }
        return make("-\(Int(Date().timeIntervalSince1970))")
    }

    // MARK: - Search

    func search(query: String, limit: Int = 25) async throws -> SearchResponse {
        let data = try await performRaw(
            method: "GET",
            path: "/api/v1/search",
            query: [
                URLQueryItem(name: "q", value: query),
                URLQueryItem(name: "n", value: String(limit)),
            ]
        )
        return try decode(SearchResponse.self, from: data)
    }

    // MARK: - Episodes

    func fetchEpisodes(scope: String = "default", budget: Int = 30) async throws -> EpisodesTimelineResponse {
        let data = try await performRaw(
            method: "GET",
            path: "/api/v1/episodes",
            query: [
                URLQueryItem(name: "scope", value: scope),
                URLQueryItem(name: "budget", value: String(budget)),
            ]
        )
        return try decode(EpisodesTimelineResponse.self, from: data)
    }

    func addEpisode(scope: String = "default", date: String, text: String) async throws {
        struct AddReq: Encodable {
            let scope: String
            let date: String
            let text: String
        }
        let body = try JSONEncoder().encode(AddReq(scope: scope, date: date, text: text))
        _ = try await performRaw(method: "POST", path: "/api/v1/episodes", body: body)
    }

    func zoomEpisode(scope: String = "default", start: Int, end: Int) async throws -> EpisodeZoomResponse {
        let data = try await performRaw(
            method: "GET",
            path: "/api/v1/episodes/zoom",
            query: [
                URLQueryItem(name: "scope", value: scope),
                URLQueryItem(name: "start", value: String(start)),
                URLQueryItem(name: "end", value: String(end)),
            ]
        )
        return try decode(EpisodeZoomResponse.self, from: data)
    }

    func forgetEpisode(scope: String = "default", idx: Int) async throws {
        struct ForgetReq: Encodable {
            let scope: String
            let idx: Int
        }
        let body = try JSONEncoder().encode(ForgetReq(scope: scope, idx: idx))
        _ = try await performRaw(method: "POST", path: "/api/v1/episodes/forget", body: body)
    }

    // MARK: - Curator

    func fetchCuratorRuns(limit: Int = 20) async throws -> CuratorRunsResponse {
        let data = try await performRaw(
            method: "GET",
            path: "/api/v1/curator/runs",
            query: [URLQueryItem(name: "limit", value: String(limit))]
        )
        return try decode(CuratorRunsResponse.self, from: data)
    }

    func triggerCuratorRun() async throws {
        _ = try await performRaw(method: "POST", path: "/api/v1/curator/run")
    }

    func revertLatestCuratorRun() async throws {
        _ = try await performRaw(method: "POST", path: "/api/v1/curator/revert")
    }
}

extension MemtwigAPI {
    func moveNote(from: String, to: String) async throws -> String {
        struct Move: Decodable { let path: String }
        let body = try JSONEncoder().encode(["from": from, "to": to])
        let data = try await performRaw(method: "POST", path: "/api/v1/note/move", body: body)
        return try decode(Move.self, from: data).path
    }

    func createFolder(path: String) async throws {
        let body = try JSONEncoder().encode(["path": path])
        _ = try await performRaw(method: "POST", path: "/api/v1/folder", body: body)
    }

    func history() async throws -> [ActivityHistory.Entry] {
        let data = try await performRaw(method: "GET", path: "/api/v1/history")
        return try decode(ActivityHistory.self, from: data).commits
    }

    func undo(sha: String) async throws {
        guard sha.range(of: #"^[a-f0-9]{40}$"#, options: .regularExpression) != nil else {
            throw MemtwigAPIError.invalidURL
        }
        _ = try await performRaw(method: "POST", path: "/api/v1/undo/" + sha)
    }

    func graph() async throws -> NoteGraph {
        let data = try await performRaw(method: "GET", path: "/api/v1/graph")
        return try decode(NoteGraph.self, from: data)
    }
}

extension MemtwigAPI {
    func listProposals() async throws -> [AgentProposal] {
        let data = try await performRaw(method: "GET", path: "/api/v1/proposals")
        return try decode(ProposalInbox.self, from: data).proposals
    }

    func previewProposal(_ id: String) async throws -> ProposalPreview {
        let data = try await performRaw(method: "GET", path: "/api/v1/proposals/\(id)")
        return try decode(ProposalPreview.self, from: data)
    }

    func decideProposal(_ id: String, decision: ProposalDecision) async throws {
        _ = try await performRaw(method: "POST", path: "/api/v1/proposals/\(id)/\(decision.rawValue)")
    }
}
