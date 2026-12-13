import Foundation

/// A single WYSIWYG block inside Memtwig's Apple Notes–style editor.
/// Users never see raw Markdown characters (`#`, `**`, `- [ ]`, `[[...]]`, ```).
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
    var links: [NoteLinkRef]
    var attribution: AgentAttribution?

    init(
        id: UUID = UUID(),
        kind: Kind,
        text: String,
        links: [NoteLinkRef] = [],
        attribution: AgentAttribution? = nil
    ) {
        self.id = id
        self.kind = kind
        self.text = text
        self.links = links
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

    var agentsInDocument: [Author.Agent] {
        var seen: [Author.Agent] = []
        for b in blocks {
            if let a = b.attribution?.agent, !seen.contains(a) {
                seen.append(a)
            }
        }
        return seen
    }

    static func parse(markdown: String, fallbackTitle: String) -> RichNoteDocument {
        let lines = markdown.components(separatedBy: .newlines)
        var title = ""
        var headers: [String] = []
        var blocks: [NoteBlock] = []
        var i = 0

        // 1. Preserve YAML frontmatter if present
        if i < lines.count && lines[i].trimmingCharacters(in: .whitespaces) == "---" {
            headers.append(lines[i])
            i += 1
            while i < lines.count {
                headers.append(lines[i])
                if lines[i].trimmingCharacters(in: .whitespaces) == "---" {
                    i += 1
                    break
                }
                i += 1
            }
        }

        // Skip leading blank lines
        while i < lines.count && lines[i].trimmingCharacters(in: .whitespaces).isEmpty {
            i += 1
        }

        // 2. First H1 becomes the document title
        if i < lines.count {
            let trimmed = lines[i].trimmingCharacters(in: .whitespaces)
            if trimmed.hasPrefix("# ") {
                title = stripInlineMarkdown(String(trimmed.dropFirst(2)))
                i += 1
            }
        }

        // 3. Preserve Memtwig top-of-file metadata lines (`stato:`, `valido dal:`, `Aggiornato:`, `proprietario:`, etc.)
        let metaKeys = ["stato:", "status:", "valido dal:", "aggiornato:", "updated:", "proprietario:", "owner:", "descrizione:", "parte di:"]
        while i < lines.count {
            let trimmed = lines[i].trimmingCharacters(in: .whitespaces)
            if trimmed.isEmpty {
                i += 1
                break
            }
            let low = trimmed.lowercased()
            if metaKeys.contains(where: { low.hasPrefix($0) }) {
                headers.append(lines[i])
                i += 1
            } else {
                break
            }
        }

        // 4. Parse body blocks into clean WYSIWYG blocks (zero raw Markdown syntax)
        while i < lines.count {
            let rawLine = lines[i]
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)

            if trimmed.isEmpty {
                i += 1
                continue
            }

            // Code fence
            if trimmed.hasPrefix("```") {
                let lang = String(trimmed.dropFirst(3)).trimmingCharacters(in: .whitespaces)
                i += 1
                var codeLines: [String] = []
                while i < lines.count && !lines[i].trimmingCharacters(in: .whitespaces).hasPrefix("```") {
                    codeLines.append(lines[i])
                    i += 1
                }
                if i < lines.count { i += 1 }
                blocks.append(NoteBlock(kind: .code(language: lang), text: codeLines.joined(separator: "\n")))
                continue
            }

            // Headings
            if trimmed.hasPrefix("### ") {
                blocks.append(makeBlock(kind: .heading(level: 3), raw: String(trimmed.dropFirst(4))))
                i += 1
                continue
            }
            if trimmed.hasPrefix("## ") {
                blocks.append(makeBlock(kind: .heading(level: 2), raw: String(trimmed.dropFirst(3))))
                i += 1
                continue
            }
            if trimmed.hasPrefix("# ") {
                blocks.append(makeBlock(kind: .heading(level: 2), raw: String(trimmed.dropFirst(2))))
                i += 1
                continue
            }

            // Checklist items
            if trimmed.hasPrefix("- [x] ") || trimmed.hasPrefix("- [X] ") || trimmed.hasPrefix("* [x] ") || trimmed.hasPrefix("* [X] ") {
                blocks.append(makeBlock(kind: .checklist(checked: true), raw: String(trimmed.dropFirst(6))))
                i += 1
                continue
            }
            if trimmed.hasPrefix("- [ ] ") || trimmed.hasPrefix("* [ ] ") {
                blocks.append(makeBlock(kind: .checklist(checked: false), raw: String(trimmed.dropFirst(6))))
                i += 1
                continue
            }

            // Bullet items
            if trimmed.hasPrefix("- ") || trimmed.hasPrefix("* ") {
                blocks.append(makeBlock(kind: .bullet, raw: String(trimmed.dropFirst(2))))
                i += 1
                continue
            }

            // Quote
            if trimmed.hasPrefix("> ") {
                blocks.append(makeBlock(kind: .quote, raw: String(trimmed.dropFirst(2))))
                i += 1
                continue
            }

            // Paragraph (coalesce contiguous plain lines)
            var paraLines: [String] = [trimmed]
            i += 1
            while i < lines.count {
                let next = lines[i].trimmingCharacters(in: .whitespaces)
                if next.isEmpty || next.hasPrefix("#") || next.hasPrefix("- ") || next.hasPrefix("* ") || next.hasPrefix("> ") || next.hasPrefix("```") {
                    break
                }
                paraLines.append(next)
                i += 1
            }
            blocks.append(makeBlock(kind: .paragraph, raw: paraLines.joined(separator: " ")))
        }

        if blocks.isEmpty {
            blocks.append(NoteBlock(kind: .paragraph, text: ""))
        }

        return RichNoteDocument(
            title: title.isEmpty ? fallbackTitle : title,
            preservedHeaders: headers,
            blocks: blocks
        )
    }

    func toMarkdown() -> String {
        var out: [String] = []

        // Restore YAML frontmatter if it started with ---
        var remainingHeaders = preservedHeaders
        if remainingHeaders.first?.trimmingCharacters(in: .whitespaces) == "---" {
            var yaml: [String] = []
            while !remainingHeaders.isEmpty {
                let line = remainingHeaders.removeFirst()
                yaml.append(line)
                if yaml.count > 1 && line.trimmingCharacters(in: .whitespaces) == "---" {
                    break
                }
            }
            out.append(contentsOf: yaml)
        }

        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if !cleanTitle.isEmpty {
            out.append("# \(cleanTitle)")
        }

        if !remainingHeaders.isEmpty {
            out.append(contentsOf: remainingHeaders)
        }

        out.append("")

        for block in blocks {
            let trimmed = block.text.trimmingCharacters(in: .whitespacesAndNewlines)
            let linkSuffix = block.links.isEmpty
                ? ""
                : " " + block.links.map { $0.target == $0.label ? "[[\($0.label)]]" : "[[\($0.target)|\($0.label)]]" }.joined(separator: " ")

            let tagPrefix: String = {
                guard let attr = block.attribution, !attr.kept else { return "" }
                return "[\(attr.date) · \(attr.sourceLabel)] "
            }()

            switch block.kind {
            case let .heading(level):
                guard !trimmed.isEmpty else { continue }
                let hashes = level <= 2 ? "##" : "###"
                out.append("")
                out.append("\(hashes) \(trimmed)")
                out.append("")

            case .paragraph:
                if trimmed.isEmpty && linkSuffix.isEmpty { continue }
                out.append("\(tagPrefix)\(trimmed)\(linkSuffix)")
                out.append("")

            case let .checklist(checked):
                let mark = checked ? "x" : " "
                out.append("- [\(mark)] \(tagPrefix)\(trimmed)\(linkSuffix)")

            case .bullet:
                out.append("- \(tagPrefix)\(trimmed)\(linkSuffix)")

            case .quote:
                out.append("> \(trimmed)\(linkSuffix)")
                out.append("")

            case let .code(lang):
                out.append("```\(lang)")
                out.append(block.text)
                out.append("```")
                out.append("")
            }
        }

        return out.joined(separator: "\n")
            .replacingOccurrences(of: "\n{3,}", with: "\n\n", options: .regularExpression)
            .trimmingCharacters(in: .newlines) + "\n"
    }

    private static func makeBlock(kind: NoteBlock.Kind, raw: String) -> NoteBlock {
        var working = raw
        var attribution: NoteBlock.AgentAttribution?

        if let tag = AuthorInference.extractTag(from: working) {
            attribution = NoteBlock.AgentAttribution(agent: tag.agent, sourceLabel: tag.source, date: tag.date)
            working = tag.cleanLine
        }

        // Extract [[target|label]] or [[title]] wikilinks into native tappable pills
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
            working = re.stringByReplacingMatches(in: working, range: NSRange(working.startIndex..., in: working), withTemplate: "")
        }

        let clean = stripInlineMarkdown(working)
        return NoteBlock(kind: kind, text: clean, links: links, attribution: attribution)
    }

    private static func stripInlineMarkdown(_ s: String) -> String {
        var text = s
        text = text.replacingOccurrences(of: #"\[([^\]]+)\]\([^\)]+\)"#, with: "$1", options: .regularExpression)
        text = text.replacingOccurrences(of: #"(\*\*|__|~~|`)"#, with: "", options: .regularExpression)
        return text.trimmingCharacters(in: .whitespaces)
    }
}
