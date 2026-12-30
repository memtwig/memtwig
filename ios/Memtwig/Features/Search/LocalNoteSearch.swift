import Foundation

/// A snapshot for one query. Only drafts contain the whole document on device.
struct LocalNoteSearch: Equatable, Sendable {
    let query: String
    let notes: [NoteSummary]
    let drafts: [String: NoteDraft]
    let deleting: Set<String>

    @concurrent
    func matches(limit: Int = 25) async throws -> [SearchResultItem] {
        let terms = query.split(whereSeparator: \.isWhitespace).map(String.init)
        guard !terms.isEmpty, limit > 0 else { return [] }
        let options: String.CompareOptions = [.caseInsensitive, .diacriticInsensitive]
        var hits: [(rank: Int, date: String, path: String, title: String, content: String)] = []
        func check(path: String, title: String, content: String, updated: String, draft: Bool) {
            guard !deleting.contains(path) else { return }
            let titleOnly = terms.allSatisfy { title.range(of: $0, options: options) != nil }
            guard titleOnly || terms.allSatisfy({
                title.range(of: $0, options: options) != nil ||
                path.range(of: $0, options: options) != nil ||
                content.range(of: $0, options: options) != nil
            }) else { return }
            let rank = (draft ? 2 : 0) + (titleOnly ? 1 : 0)
            hits.append((rank, updated, path, title, content))
        }
        for draft in drafts.values {
            try Task.checkCancellation()
            let line = draft.content.prefix(180).prefix(while: { !$0.isNewline })
            let title = line.hasPrefix("# ") ? String(line.dropFirst(2)) : ""
            check(path: draft.path, title: title, content: draft.content, updated: "", draft: true)
        }
        for note in notes where drafts[note.path] == nil {
            try Task.checkCancellation()
            check(path: note.path, title: note.displayTitle, content: note.excerpt, updated: note.updated, draft: false)
        }
        hits.sort {
            if $0.rank != $1.rank { return $0.rank > $1.rank }
            if $0.date != $1.date { return $0.date > $1.date }
            return $0.path < $1.path
        }
        return try hits.prefix(limit).map { hit in
            try Task.checkCancellation()
            let text = hit.content
            // The title and path already show their own matches. Center a long
            // draft on a matching body word instead of repeating its heading.
            let bodyTerms = terms.filter {
                hit.title.range(of: $0, options: options) == nil &&
                hit.path.range(of: $0, options: options) == nil
            }
            let first = bodyTerms.compactMap { text.range(of: $0, options: options)?.lowerBound }.min() ?? text.startIndex
            let start = text.index(first, offsetBy: -45, limitedBy: text.startIndex) ?? text.startIndex
            let snippet = (start == text.startIndex ? "" : "…") + text[start...].prefix(420)
            return SearchResultItem(vault: nil, path: hit.path, title: hit.title, heading: hit.path,
                                    snippet: String(snippet), score: 0, trust: nil, cosine: nil,
                                    status: nil, updatedAt: hit.date, headingPath: nil, lineStart: nil, lineEnd: nil)
        }
    }

    /// A pending edit supersedes every server hit for that path, even if the
    /// words being searched were just deleted from the local text.
    func merged(local: [SearchResultItem], server: [SearchResultItem]) -> [SearchResultItem] {
        var seen = Set<String>()
        let remote = server.filter {
            drafts[$0.path] == nil && !deleting.contains($0.path) && seen.insert($0.id).inserted
        }
        let remotePaths = Set(remote.map(\.path))
        let visible = local.filter { !remotePaths.contains($0.path) && !deleting.contains($0.path) }
        return visible.filter { drafts[$0.path] != nil } + remote + visible.filter { drafts[$0.path] == nil }
    }
}
