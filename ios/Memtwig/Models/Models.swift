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
        folder.isEmpty ? "Radice" : folder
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
    let status: String?
    let updatedAt: String?
    let headingPath: String?
    let lineStart: Int?
    let lineEnd: Int?

    enum CodingKeys: String, CodingKey {
        case vault, path, title, heading, snippet, score, status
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
        if pending == true { return "In attesa di sintesi (\(size) episodi)" }
        return "Blocco [\(start)..\(end))"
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
