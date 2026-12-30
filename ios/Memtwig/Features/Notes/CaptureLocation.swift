import Foundation

/// A list filter is also a useful default for a new note. A restored draft
/// always keeps its original destination, including the vault root ("").
struct CaptureLocation: Equatable {
    let folder: String

    init(selection: String?, privateFilter: Bool) {
        let path = selection == "__root__" ? "" : (selection ?? "inbox")
        folder = privateFilter && !Self.isPrivate(path) ? "private" : path
    }

    var isPrivate: Bool { Self.isPrivate(folder) }

    static func isPrivate(_ path: String) -> Bool {
        path == "private" || path.hasPrefix("private/")
    }

    static func label(_ path: String) -> String {
        switch path {
        case "": "Vault root"
        case "private": "Private"
        default: path
        }
    }
}

struct CaptureDraft: Codable, Equatable {
    var title = ""
    var noteBody = ""
    var folder = "inbox"

    var hasText: Bool {
        !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ||
        !noteBody.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    static func read(_ url: URL) throws -> Self? {
        guard FileManager.default.fileExists(atPath: url.path) else { return nil }
        return try JSONDecoder().decode(Self.self, from: Data(contentsOf: url))
    }

    // All scenes share this file. Compare before updating it on the main actor
    // so an old sheet cannot erase a newer draft when it disappears.
    @MainActor
    static func replace(_ previous: Self?, with next: Self?, at url: URL,
                        options: Data.WritingOptions = [.atomic, .completeFileProtection]) throws {
        guard try read(url) == previous else { throw CocoaError(.fileWriteFileExists) }
        if let next {
            try JSONEncoder().encode(next).write(to: url, options: options)
        } else if previous != nil {
            try FileManager.default.removeItem(at: url)
        }
    }
}
