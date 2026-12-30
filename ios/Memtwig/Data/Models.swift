import Foundation

struct AuthConfigResponse: Codable, Sendable {
    let signupMode: String
    let passkeysEnabled: Bool

    enum CodingKeys: String, CodingKey {
        case signupMode = "signup_mode"
        case passkeysEnabled = "passkeys_enabled"
    }
}

struct CloudUser: Codable, Sendable, Identifiable {
    let id: String
    let email: String
    let name: String

    var displayName: String {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        return email.split(separator: "@").first.map(String.init) ?? "You"
    }
}

struct CloudTenant: Codable, Sendable, Identifiable {
    let id: String
    let slug: String
    let plan: String
    let status: String
    let storageBytes: Int64?

    enum CodingKeys: String, CodingKey {
        case id, slug, plan, status
        case storageBytes = "storage_bytes"
    }
}

struct StorageUsage: Codable, Sendable {
    let usedBytes: Int64
    let maxBytes: Int64

    enum CodingKeys: String, CodingKey {
        case usedBytes = "used_bytes"
        case maxBytes = "max_bytes"
    }
}

struct SubscriptionInfo: Codable, Sendable {
    let plan: String
    let status: String
    let hasCustomer: Bool?

    enum CodingKeys: String, CodingKey {
        case plan, status
        case hasCustomer = "has_customer"
    }
}

struct AuthMeResponse: Codable, Sendable {
    let user: CloudUser
    let tenant: CloudTenant
    let passkeysCount: Int?
    let mcpURL: String?
    let isReadOnly: Bool?
    let subscription: SubscriptionInfo?
    let storage: StorageUsage?

    enum CodingKeys: String, CodingKey {
        case user, tenant, subscription, storage
        case passkeysCount = "passkeys_count"
        case mcpURL = "mcp_url"
        case isReadOnly = "is_read_only"
    }
}

struct NoteSummary: Codable, Sendable, Identifiable, Hashable {
    var id: String { path }
    let path: String
    let title: String
    let status: String
    let updated: String
    let folder: String
    let sizeBytes: Int64
    let excerpt: String
    let inAIContext: Bool

    enum CodingKeys: String, CodingKey {
        case path, title, status, updated, folder, excerpt
        case sizeBytes = "size_bytes"
        case inAIContext = "in_ai_context"
    }

    var displayTitle: String {
        if !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return title
        }
        return (path as NSString).lastPathComponent.replacingOccurrences(of: ".md", with: "")
    }

    var displayFolder: String {
        folder.isEmpty ? "Vault" : folder
    }

    /// Plain-text preview with all Markdown syntax stripped so raw symbols never appear in cards.
    var cleanPreview: String {
        MarkdownStripper.plainPreview(from: excerpt)
    }

    /// Infers multiplayer co-authors from dated source tags (e.g. `[2026-12-12 · claude]`) in excerpt/path.
    func inferredAuthors(userName: String) -> [Author] {
        var found: [Author] = []
        if let agent = AuthorInference.primaryAgent(in: excerpt) ?? AuthorInference.primaryAgent(in: path) {
            found.append(.agent(agent))
        }
        found.append(.me(name: userName))
        return found
    }

    var hasAgentAuthor: Bool {
        AuthorInference.primaryAgent(in: excerpt) != nil || AuthorInference.primaryAgent(in: path) != nil
    }

    var dayGroup: NoteDayGroup {
        NoteDayGroup.from(dateString: updated)
    }

    var calmDateLabel: String {
        NoteDayGroup.relativeLabel(from: updated)
    }
}

enum NoteDayGroup: Int, CaseIterable, Identifiable {
    case today = 0
    case yesterday = 1
    case thisWeek = 2
    case earlier = 3

    var id: Int { rawValue }

    var title: String {
        switch self {
        case .today: return "Today"
        case .yesterday: return "Yesterday"
        case .thisWeek: return "This week"
        case .earlier: return "Earlier"
        }
    }

    static func parseDay(_ raw: String) -> Date? {
        let day = raw.prefix(10)
        let fields = day.split(separator: "-", omittingEmptySubsequences: false)
        guard fields.count == 3, fields[0].count == 4, fields[1].count == 2, fields[2].count == 2,
              let y = Int(fields[0]), let m = Int(fields[1]), let d = Int(fields[2]) else { return nil }
        let components = DateComponents(calendar: Calendar(identifier: .gregorian), year: y, month: m, day: d)
        return components.isValidDate ? components.date : nil
    }

    static func from(dateString: String) -> NoteDayGroup {
        guard let date = parseDay(dateString) else { return .earlier }
        let cal = Calendar.current
        if cal.isDateInToday(date) { return .today }
        if cal.isDateInYesterday(date) { return .yesterday }
        if cal.isDate(date, equalTo: Date(), toGranularity: .weekOfYear) {
            return .thisWeek
        }
        return .earlier
    }

    static func relativeLabel(from dateString: String) -> String {
        guard let date = parseDay(dateString) else { return dateString }
        let cal = Calendar.current
        if cal.isDateInToday(date) { return "Today" }
        if cal.isDateInYesterday(date) { return "Yesterday" }
        let style = Date.FormatStyle(calendar: cal).month(.abbreviated).day().locale(Locale(identifier: "en_US"))
        return date.formatted(cal.isDate(date, equalTo: Date(), toGranularity: .year) ? style : style.year())
    }
}

struct NotesListResponse: Codable, Sendable {
    let notes: [NoteSummary]
    let folders: [String]
}

struct NoteDetail: Codable, Sendable, Identifiable, Hashable {
    var id: String { path }
    let path: String
    let title: String
    let content: String
    let status: String
    let updated: String
    let sizeBytes: Int64
    let inAIContext: Bool

    enum CodingKeys: String, CodingKey {
        case path, title, content, status, updated
        case sizeBytes = "size_bytes"
        case inAIContext = "in_ai_context"
    }

    var displayTitle: String {
        if !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return title
        }
        return (path as NSString).lastPathComponent.replacingOccurrences(of: ".md", with: "")
    }
}

struct SearchResultItem: Codable, Sendable, Identifiable, Hashable {
    var id: String { "\(path)#\(lineStart ?? 0)#\(heading)" }
    let vault: String?
    let path: String
    let title: String
    let heading: String
    let snippet: String
    let score: Double
    let trust: String?
    var agent: Author.Agent? {
        AuthorInference.primaryAgent(in: snippet) ?? (trust == "agent" ? .other : nil)
    }
    let cosine: Double?
    let status: String?
    let updatedAt: String?
    let headingPath: String?
    let lineStart: Int?
    let lineEnd: Int?

    enum CodingKeys: String, CodingKey {
        case vault, path, title, heading, snippet, score, trust, cosine, status
        case updatedAt = "updated_at"
        case headingPath = "heading_path"
        case lineStart = "line_start"
        case lineEnd = "line_end"
    }

    var displayTitle: String {
        if !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return title
        }
        return (path as NSString).lastPathComponent.replacingOccurrences(of: ".md", with: "")
    }

    var cleanSnippet: String {
        MarkdownStripper.plainPreview(from: snippet)
    }

    var matchReason: String {
        if let cosine, cosine >= 0.45 {
            return "Same meaning"
        }
        return "Exact words"
    }
}

struct SearchResponse: Codable, Sendable {
    let query: String
    let results: [SearchResultItem]
    let warning: String?
}

struct EpisodeSpan: Codable, Sendable, Identifiable, Hashable {
    var id: String { "\(start)-\(end)-\(mode ?? "leaf")" }
    let start: Int
    let end: Int
    let text: String?
    let summary: String?
    let date: String?
    let pending: Bool?
    let mode: String?
    let forgotten: Bool?

    var size: Int { max(0, end - start) }
    var isBlock: Bool { size > 1 }
    var displayText: String {
        if let summary, !summary.isEmpty { return summary }
        if let text, !text.isEmpty { return text }
        if pending == true { return "Summary pending (\(size) episodes)" }
        return "\(size) episodes"
    }

    func inferredAuthor(userName: String) -> Author {
        if let agent = AuthorInference.primaryAgent(in: displayText) {
            return .agent(agent)
        }
        return .me(name: userName)
    }
}

struct EpisodesTimelineResponse: Codable, Sendable {
    let scope: String
    let scopes: [String]
    let total: Int
    let budget: Int
    let spans: [EpisodeSpan]
    let pendingCount: Int?

    enum CodingKeys: String, CodingKey {
        case scope, scopes, total, budget, spans
        case pendingCount = "pending_count"
    }
}

struct EpisodeZoomResponse: Codable, Sendable {
    let scope: String
    let start: Int
    let end: Int
    let spans: [EpisodeSpan]
}

struct CuratorRunItem: Codable, Sendable, Identifiable, Hashable {
    let id: String
    let status: String
    let startedAt: String?
    let finishedAt: String?
    let commitSHA: String?
    let revertedBySHA: String?
    let notesTouched: Int
    let proposalsOpened: Int
    let tokensIn: Int?
    let tokensOut: Int?
    let summaryMD: String?
    let errorMessage: String?
    let filesTouched: [String]?

    enum CodingKeys: String, CodingKey {
        case id, status
        case startedAt = "started_at"
        case finishedAt = "finished_at"
        case commitSHA = "commit_sha"
        case revertedBySHA = "reverted_by_sha"
        case notesTouched = "notes_touched"
        case proposalsOpened = "proposals_opened"
        case tokensIn = "tokens_in"
        case tokensOut = "tokens_out"
        case summaryMD = "summary_md"
        case errorMessage = "error_message"
        case filesTouched = "files_touched"
    }
}

struct ActiveCuratorJob: Codable, Sendable {
    let status: String
    let createdAt: String?

    enum CodingKeys: String, CodingKey {
        case status
        case createdAt = "created_at"
    }
}

struct CuratorRunsResponse: Codable, Sendable {
    let runs: [CuratorRunItem]
    let activeJob: ActiveCuratorJob?

    enum CodingKeys: String, CodingKey {
        case runs
        case activeJob = "active_job"
    }
}

struct APIErrorBody: Codable, Sendable {
    let error: String?
    let message: String?
}

// MARK: - Helpers (Markdown Stripping & Author Inference)

enum MarkdownStripper {
    static func plainPreview(from raw: String) -> String {
        var s = raw
        // Strip dated attribution brackets like [2026-12-12 · claude]
        s = s.replacingOccurrences(of: #"\[[0-9]{4}-[0-9]{2}-[0-9]{2}\s*[·•-]\s*[^\]]+\]\s*"#, with: "", options: .regularExpression)
        // Unwrap wikilinks [[path|Label]] or [[Title]] -> Label / Title
        s = s.replacingOccurrences(of: #"\[\[([^\]|]+)\|([^\]]+)\]\]"#, with: "$2", options: .regularExpression)
        s = s.replacingOccurrences(of: #"\[\[([^\]]+)\]\]"#, with: "$1", options: .regularExpression)
        // Strip markdown links [label](url) -> label
        s = s.replacingOccurrences(of: #"\[([^\]]+)\]\([^\)]+\)"#, with: "$1", options: .regularExpression)
        // Strip heading hashes, list markers, bold/italic/code punctuation
        s = s.replacingOccurrences(of: #"(?m)^\s{0,3}(#{1,6}\s+|[-*+]\s+\[[ xX]\]\s+|[-*+]\s+|>\s+)"#, with: "", options: .regularExpression)
        s = s.replacingOccurrences(of: #"(\*\*|__|~~|`)"#, with: "", options: .regularExpression)
        s = s.replacingOccurrences(of: #"\s+"#, with: " ", options: .regularExpression)
        return s.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

enum AuthorInference {
    private static let agentTags = try? NSRegularExpression(pattern: #"\[\d{4}-\d{2}-\d{2}\s*[·•-]\s*([^\]]+)\]"#)
    private static let datedSource = try? NSRegularExpression(pattern: #"\[(\d{4}-\d{2}-\d{2})\s*[·•-]\s*([^\]]+)\]\s*"#)
    /// Extracts ANY `[YYYY-MM-DD · source]` tags anywhere in a line, returning the most recent agent/date and clean human prose.
    static func extractTag(from line: String) -> (date: String, source: String, agent: Author.Agent, cleanLine: String)? {
        guard line.contains("["), let re = datedSource else { return nil }
        let matches = re.matches(in: line, range: NSRange(line.startIndex..., in: line))
        guard !matches.isEmpty else { return nil }

        var matchedDate = ""
        var matchedSrc = ""
        var matchedAgent: Author.Agent?

        for m in matches.reversed() {
            if let rDate = Range(m.range(at: 1), in: line),
               let rSrc = Range(m.range(at: 2), in: line)
            {
                let d = String(line[rDate])
                let src = String(line[rSrc]).trimmingCharacters(in: .whitespacesAndNewlines)
                if matchedDate.isEmpty {
                    matchedDate = d
                    matchedSrc = src
                }
                if matchedAgent == nil, let a = Author.Agent.match(src) {
                    matchedAgent = a
                    matchedDate = d
                    matchedSrc = src
                }
            }
        }

        let stripped = re.stringByReplacingMatches(
            in: line,
            range: NSRange(line.startIndex..., in: line),
            withTemplate: ""
        )
        .replacingOccurrences(of: #"\s{2,}"#, with: " ", options: .regularExpression)
        .trimmingCharacters(in: .whitespaces)

        return (matchedDate, matchedSrc, matchedAgent ?? .other, stripped)
    }

    static func primaryAgent(in text: String) -> Author.Agent? {
        if text.contains("["), let re = agentTags {
            let matches = re.matches(in: text, range: NSRange(text.startIndex..., in: text))
            for m in matches.reversed() {
                if let r = Range(m.range(at: 1), in: text),
                   let agent = Author.Agent.match(String(text[r]))
                {
                    return agent
                }
            }
        }
        return nil
    }

    static func allAgents(in text: String) -> [Author.Agent] {
        guard text.contains("["), let re = agentTags else { return [] }
        let matches = re.matches(in: text, range: NSRange(text.startIndex..., in: text))
        var seen: [Author.Agent] = []
        for m in matches.reversed() {
            if let r = Range(m.range(at: 1), in: text),
               let agent = Author.Agent.match(String(text[r])),
               !seen.contains(agent)
            {
                seen.append(agent)
            }
        }
        return seen
    }
}

extension ISO8601DateFormatter {
    static func dayString(from date: Date = Date()) -> String {
        let df = DateFormatter()
        df.calendar = Calendar(identifier: .gregorian)
        df.locale = Locale(identifier: "en_US_POSIX")
        df.dateFormat = "yyyy-MM-dd"
        return df.string(from: date)
    }
}

struct ActivityHistory: Decodable, Sendable {
    struct Entry: Decodable, Identifiable, Sendable {
        let sha, short, kind, subject, date: String
        var reverted: Bool
        var id: String { sha }
    }
    let commits: [Entry]
}

struct NoteGraph: Decodable, Sendable {
    struct Node: Decodable, Identifiable, Sendable {
        let id, path, label: String
    }
    struct Edge: Decodable, Sendable {
        let source, target: String
    }
    let nodes: [Node]
    let edges: [Edge]

    func connections(to path: String) -> (incoming: [Node], outgoing: [Node]) {
        guard let current = nodes.first(where: { $0.path == path }) else { return ([], []) }
        var incoming = Set<String>(), outgoing = Set<String>()
        for edge in edges {
            if edge.target == current.id { incoming.insert(edge.source) }
            if edge.source == current.id { outgoing.insert(edge.target) }
        }
        return (nodes.filter { incoming.contains($0.id) }, nodes.filter { outgoing.contains($0.id) })
    }
}
