import CryptoKit
import Foundation
import Observation

enum LocalFiles {
    static func key(_ parts: String...) -> String {
        SHA256.hash(data: Data(parts.joined(separator: "\0").utf8))
            .map { String(format: "%02x", $0) }.joined()
    }

    static func directory(_ scope: String) throws -> URL {
        guard !scope.isEmpty else { throw DraftError.noAccount }
        let url = URL.applicationSupportDirectory.appending(path: "Recovery").appending(path: scope)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        return url
    }
}

enum DraftError: LocalizedError {
    case noAccount, conflict, occupied, pendingDelete
    var errorDescription: String? {
        switch self {
        case .noAccount: "Connect once to verify your account before saving."
        case .conflict: "The server copy changed. Your draft is safe here. Copy your Markdown before reloading the server version."
        case .pendingDelete: "Wait for the pending deletion to finish or undo it first."
        case .occupied: "Another draft exists for this path. Open it in Notes."
        }
    }
}

struct NoteDraft: Codable, Sendable {
    let path: String
    var base: String?
    var content: String
}

@MainActor @Observable
final class NoteBuffer {
    let scope: String
    var draft: NoteDraft
    var message: String?
    var syncing = false
    var conflict = false
    var saved = false

    init(_ draft: NoteDraft, scope: String) {
        self.scope = scope
        self.draft = draft
    }
}

extension AppStore {
    private func file(for path: String) throws -> URL {
        try LocalFiles.directory(scope).appending(path: LocalFiles.key(path) + ".draft")
    }

    func restoreDrafts() {
        do {
            let directory = try LocalFiles.directory(scope)
            for url in try FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: nil)
                where url.pathExtension == "draft" {
                do {
                    let draft = try JSONDecoder().decode(NoteDraft.self, from: Data(contentsOf: url))
                    drafts[draft.path] = NoteBuffer(draft, scope: scope)
                } catch { recoveryError = "Couldn’t read \(url.lastPathComponent). \(error.localizedDescription)" }
            }
        } catch { recoveryError = error.localizedDescription }
    }

    func stage(_ buffer: NoteBuffer, content: String) throws {
        let path = buffer.draft.path
        guard !scope.isEmpty, scope == buffer.scope else { throw DraftError.noAccount }
        guard drafts[path] == nil || drafts[path] === buffer else { throw DraftError.occupied }
        buffer.draft.content = content
        buffer.saved = false
        drafts[path] = buffer
        do {
            try JSONEncoder().encode(buffer.draft).write(to: file(for: path), options: .atomic)
        } catch {
            buffer.message = "Couldn’t write local draft. \(error.localizedDescription)"
            throw error
        }
    }

    func createNote(path: String, content: String) throws {
        let buffer = NoteBuffer(NoteDraft(path: path, base: nil, content: content), scope: scope)
        do { try stage(buffer, content: content) }
        catch {
            // The creation sheet still owns the original input on failure.
            if drafts[path] === buffer { drafts[path] = nil }
            throw error
        }
        Task { await sync(buffer) }
    }

    func removeDraft(_ buffer: NoteBuffer) throws {
        let path = buffer.draft.path
        guard drafts[path] === buffer else { return }
        try FileManager.default.removeItem(at: file(for: path))
        drafts[path] = nil
    }

    func retryDrafts() {
        for buffer in drafts.values { Task { await sync(buffer) } }
    }

    func sync(_ buffer: NoteBuffer) async {
        let path = buffer.draft.path
        guard drafts[path] === buffer, !buffer.syncing, me != nil else { return }
        buffer.syncing = true
        defer { buffer.syncing = false }
        do {
            while drafts[path] === buffer {
                let draft = buffer.draft
                do { try stage(buffer, content: draft.content) }
                catch { return } // stage published the disk error. Never PUT an unwritten draft.
                let remote: String?
                do { remote = try await api.fetchNote(path: path).content }
                catch MemtwigAPIError.serverError(404, "not_found", _) { remote = nil }
                guard drafts[path] === buffer else { return }
                // A previous PUT may have succeeded even if its response was lost.
                if remote != draft.content {
                    guard remote == draft.base else {
                        buffer.conflict = true
                        throw DraftError.conflict
                    }
                    if buffer.draft.content != draft.content { continue }
                    _ = try await api.saveNote(path: path, content: draft.content)
                }
                guard drafts[path] === buffer else { return }
                buffer.draft.base = draft.content
                buffer.conflict = false
                buffer.message = nil
                if buffer.draft.content != draft.content { continue }
                try removeDraft(buffer)
                buffer.saved = true
                Task { await loadNotes() }
            }
        } catch {
            buffer.message = buffer.conflict ? DraftError.conflict.localizedDescription :
                "Saved locally. Sync pending. \(error.localizedDescription)"
        }
    }
}
