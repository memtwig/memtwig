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
    let id = UUID()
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

    var agentsInDocument: [Author.Agent] {
        var seen: [Author.Agent] = []
        for b in blocks {
            if let a = b.attribution?.agent, !seen.contains(a) {
                seen.append(a)
            }
        }
        return seen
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
            } else if let range = block.text.range(of: #"^\[\d{4}-\d{2}-\d{2}\s*[·•-]\s*[^\]]+\]\s*"#, options: .regularExpression),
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

    static func links(in working: String) -> [NoteLinkRef] {
        var links: [NoteLinkRef] = []
        if let re = try? NSRegularExpression(pattern: #"\[\[([^\]]+)\]\]"#) {
            let matches = re.matches(in: working, range: NSRange(working.startIndex..., in: working))
            for m in matches {
                if let r = Range(m.range(at: 1), in: working) {
                    let inner = String(working[r])
                    let parts = inner.split(separator: "|", maxSplits: 1).map(String.init)
                    if parts.count == 2 {
                        links.append(NoteLinkRef(target: parts[0].trimmingCharacters(in: .whitespaces), label: parts[1].trimmingCharacters(in: .whitespaces)))
                    } else {
                        let clean = inner.trimmingCharacters(in: .whitespaces)
                        links.append(NoteLinkRef(target: clean, label: clean))
                    }
                }
            }
        }
        return links
    }
}
