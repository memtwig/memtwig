import Foundation

struct NoteBlock: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable {
        case heading(level: Int) // 2 or 3
        case paragraph
        case checklist(checked: Bool)
        case bullet
        case quote
        case code(language: String)
    }

    struct AgentAttribution: Equatable, Sendable {
        let agent: Author.Agent
        let sourceLabel: String
        let date: String
        var kept: Bool = false
    }

    let id: UUID
    var kind: Kind
    var text: String
    var links: [NoteLinkRef] { RichNoteDocument.links(in: text) }
    var before = ""
    var after = ""
    var marker: String?
    var originalKind: Kind?
    var tag = ""
    var attribution: AgentAttribution?

    init(
        id: UUID = UUID(),
        kind: Kind,
        text: String,
        attribution: AgentAttribution? = nil
    ) {
        self.id = id
        self.kind = kind
        self.text = text
        self.attribution = attribution
    }
}

struct NoteLinkRef: Identifiable, Equatable, Sendable {
    let id: Int
    let target: String
    let label: String
}

/// Parsed WYSIWYG note document preserving invisible header metadata for clean Markdown round-trip.
struct RichNoteDocument: Equatable, Sendable {
    var title: String
    var preservedHeaders: [String] // YAML frontmatter or `stato:`/`Aggiornato:` lines kept out of sight
    var blocks: [NoteBlock]

    var titlePrefix = ""
    var titleEnding = ""
    var implicitTitle: String?

    /// Keep a full path even when another note has the same display title.
    static func wikilink(path: String, title: String) -> String? {
        guard !path.isEmpty, !path.contains(where: { $0 == "|" || $0 == "]" || $0.isNewline }),
              path == path.trimmingCharacters(in: .whitespaces) else { return nil }
        let label = title.split(whereSeparator: \.isNewline).joined(separator: " ").trimmingCharacters(in: .whitespaces)
        if label.isEmpty || label == path || label.contains("]") { return "[[\(path)]]" }
        return "[[\(path)|\(label)]]"
    }

    /// Keep the original file and metadata intact. Only rename an explicit H1.
    func markdownForCopy() -> String {
        var copy = self
        if title != implicitTitle { copy.title = title + " (copy)" }
        return copy.toMarkdown()
    }

    var agentsInDocument: [Author.Agent] {
        var seen: [Author.Agent] = []
        for b in blocks {
            if let a = b.attribution?.agent, !seen.contains(a) {
                seen.append(a)
            }
        }
        return seen
    }

    /// One hit per editor block, ordered like the rendered document. Never
    /// search hidden YAML or mutate Markdown to mark the current result.
    @concurrent func matchingBlocks(for query: String, titleID: UUID) async throws -> [UUID] {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !term.isEmpty else { return [] }
        let options: String.CompareOptions = [.caseInsensitive, .diacriticInsensitive, .widthInsensitive]
        func matches(_ text: String) -> Bool {
            guard let range = text.range(of: term, options: options) else { return false }
            return !range.isEmpty
        }
        var hits = matches(title) ? [titleID] : []
        for block in blocks {
            try Task.checkCancellation()
            if matches(block.text) { hits.append(block.id) }
        }
        return hits
    }

    @concurrent static func prepare(markdown: String, fallbackTitle: String) async -> RichNoteDocument {
        parse(markdown: markdown, fallbackTitle: fallbackTitle)
    }

    // Keep source delimiters separate from editable text. Inline syntax is editable
    // verbatim. Link pills are only a navigation index, never a serialization input.
    static func parse(markdown: String, fallbackTitle: String) -> RichNoteDocument {
        var lines: [(text: String, end: String)] = []
        var start = markdown.startIndex
        for index in markdown.indices where markdown[index].isNewline {
            lines.append((String(markdown[start..<index]), String(markdown[index])))
            start = markdown.index(after: index)
        }
        if start < markdown.endIndex { lines.append((String(markdown[start...]), "")) }

        var doc = RichNoteDocument(title: fallbackTitle, preservedHeaders: [], blocks: [])
        doc.implicitTitle = fallbackTitle
        var i = 0
        func whole(_ index: Int) -> String { lines[index].text + lines[index].end }
        if lines.first?.text == "---",
           let close = lines.indices.dropFirst().first(where: { lines[$0].text == "---" }) {
            for j in 0...close { doc.titlePrefix += whole(j) }
            i = close + 1
        }
        while i < lines.count, lines[i].text.allSatisfy(\.isWhitespace) {
            doc.titlePrefix += whole(i)
            i += 1
        }
        if i < lines.count, lines[i].text.hasPrefix("# ") {
            doc.title = String(lines[i].text.dropFirst(2))
            doc.implicitTitle = nil
            doc.titleEnding = lines[i].end
            i += 1
        }
        let keys = ["stato:", "status:", "valido dal:", "aggiornato:", "updated:", "proprietario:", "owner:", "descrizione:", "parte di:"]
        while i < lines.count, keys.contains(where: lines[i].text.lowercased().hasPrefix) {
            doc.preservedHeaders.append(whole(i))
            i += 1
        }

        let markers: [(String, NoteBlock.Kind)] = [
            ("### ", .heading(level: 3)), ("## ", .heading(level: 2)), ("# ", .heading(level: 1)),
            ("- [x] ", .checklist(checked: true)), ("* [x] ", .checklist(checked: true)),
            ("- [X] ", .checklist(checked: true)), ("* [X] ", .checklist(checked: true)),
            ("- [ ] ", .checklist(checked: false)), ("* [ ] ", .checklist(checked: false)),
            ("- ", .bullet), ("* ", .bullet), ("> ", .quote)
        ]
        var spacing = ""
        while i < lines.count {
            let line = lines[i]
            i += 1
            if line.text.allSatisfy(\.isWhitespace) {
                spacing += line.text + line.end
                continue
            }
            let indent = line.text.prefix(while: \.isWhitespace)
            let raw = String(line.text.dropFirst(indent.count))
            let (marker, kind) = markers.first { raw.hasPrefix($0.0) } ?? ("", .paragraph)
            var block = NoteBlock(kind: kind, text: String(raw.dropFirst(marker.count)))
            block.before = spacing + indent
            spacing = ""
            block.after = line.end
            block.marker = marker
            if raw.hasPrefix("```") {
                block.kind = .code(language: String(raw.dropFirst(3)))
                block.marker = raw + line.end
                block.text = ""
                block.after = ""
                let fence = raw.prefix { $0 == "`" }
                while i < lines.count {
                    let candidate = lines[i].text.trimmingCharacters(in: .whitespaces)
                    if candidate.hasPrefix(fence), candidate.allSatisfy({ $0 == "`" }) {
                        block.after = whole(i)
                        i += 1
                        break
                    }
                    block.text += whole(i)
                    i += 1
                }
                if let last = block.text.last, last.isNewline {
                    block.after = String(block.text.removeLast()) + block.after
                }
            } else if block.text.first == "[", let range = block.text.range(of: #"^\[\d{4}-\d{2}-\d{2}\s*[·•-]\s*[^\]]+\]\s*"#, options: .regularExpression),
                      let tag = AuthorInference.extractTag(from: String(block.text[range])) {
                block.tag = String(block.text[range])
                block.text.removeSubrange(range)
                block.attribution = .init(agent: tag.agent, sourceLabel: tag.source, date: tag.date)
            }
            block.originalKind = block.kind
            doc.blocks.append(block)
        }
        if doc.blocks.isEmpty { doc.blocks.append(NoteBlock(kind: .paragraph, text: "")) }
        doc.blocks[doc.blocks.count - 1].after += spacing
        return doc
    }

    func toMarkdown() -> String {
        var result = titlePrefix
        if title != implicitTitle {
            result += "# " + title + (implicitTitle == nil ? titleEnding : "\n")
        }
        result += preservedHeaders.joined()
        for block in blocks {
            let body = (block.attribution?.kept == true ? "" : block.tag) + block.text
            var source: String
            if block.kind == block.originalKind, let marker = block.marker {
                source = marker + body
                if case .code = block.kind, !body.isEmpty,
                   block.after.drop(while: { $0 == " " || $0 == "\t" }).hasPrefix("```") {
                    source += marker.hasSuffix("\r\n") ? "\r\n" : "\n"
                }
            } else {
                switch block.kind {
                case .heading(let level): source = String(repeating: "#", count: level) + " " + body
                case .paragraph: source = body
                case .checklist(let checked):
                    source = (block.marker?.first == "*" ? "*" : "-") + (checked ? " [x] " : " [ ] ") + body
                case .bullet: source = "- " + body
                case .quote: source = "> " + body
                case .code(let language): source = "```" + language + "\n" + body + "\n```"
                }
            }
            if !source.isEmpty, !result.isEmpty, result.last?.isNewline != true { result += "\n" }
            result += block.before + source + block.after
        }
        return result
    }

    /// Return continues the current list. Return again on a blank item exits it.
    mutating func continueList(at index: Int) -> UUID? {
        guard blocks.indices.contains(index), blocks[index].text.last?.isNewline == true else { return nil }
        let kind: NoteBlock.Kind
        switch blocks[index].kind {
        case .bullet: kind = .bullet
        case .checklist: kind = .checklist(checked: false)
        default: return nil
        }
        let text = String(blocks[index].text.dropLast())
        guard !text.contains(where: \.isNewline) else { return nil }
        blocks[index].text = text
        if text.isEmpty {
            blocks[index].kind = .paragraph
            return blocks[index].id
        }
        var next = NoteBlock(kind: kind, text: "")
        let current = blocks[index]
        next.before = String(current.before.reversed().prefix(while: { !$0.isNewline }).reversed())
        next.originalKind = kind
        next.marker = (current.marker?.first == "*" ? "*" : "-") + (kind == .bullet ? " " : " [ ] ")
        next.after = current.after
        blocks[index].after = current.after.hasPrefix("\r\n") ? "\r\n" : "\n"
        blocks.insert(next, at: index + 1)
        return next.id
    }

    private static let linkPattern = try? NSRegularExpression(pattern: #"\[\[([^\]]+)\]\]"#)

    static func links(in working: String) -> [NoteLinkRef] {
        guard working.contains("[["), let linkPattern else { return [] }
        return linkPattern.matches(in: working, range: NSRange(working.startIndex..., in: working)).compactMap { match in
            guard let r = Range(match.range(at: 1), in: working) else { return nil }
            let parts = working[r].split(separator: "|", maxSplits: 1, omittingEmptySubsequences: false)
            let target = parts[0].trimmingCharacters(in: .whitespaces)
            guard !target.isEmpty else { return nil }
            let label = parts.last?.trimmingCharacters(in: .whitespaces) ?? ""
            return NoteLinkRef(id: match.range.location, target: target, label: label.isEmpty ? target : label)
        }
    }
}
