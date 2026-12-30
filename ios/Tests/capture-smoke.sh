#!/bin/bash
# macOS Swift 6. Use a throwaway file without iOS file protection for this test.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/main.swift" <<'SWIFT'
import Foundation
for (selection, expected) in [(nil as String?, "inbox"), ("__root__", ""), ("work/clients", "work/clients"),
                               ("private", "private"), ("private/trips", "private/trips"), ("privateer", "privateer")] {
    let normal = CaptureLocation(selection: selection, privateFilter: false)
    let restricted = CaptureLocation(selection: selection, privateFilter: true)
    precondition(normal.folder == expected)
    precondition(restricted.isPrivate)
    precondition(restricted.folder == (expected == "private/trips" ? expected : "private"))
}
let url = URL(fileURLWithPath: CommandLine.arguments[1])
let legacy = #"{"title":"Older","noteBody":"Text","folder":"private/2026"}"#
try Data(legacy.utf8).write(to: url)
let first = try CaptureDraft.read(url)!
precondition(first.hasText && first.folder == "private/2026")
var next = first
next.noteBody = "Via Roma, venerdì."
try CaptureDraft.replace(first, with: next, at: url, options: [.atomic])
for change in [nil, first] {
    do {
        try CaptureDraft.replace(first, with: change, at: url, options: [.atomic])
        fatalError("Stale window modified the current draft")
    } catch CocoaError.fileWriteFileExists {}
}
let restored = try CaptureDraft.read(url)
precondition(restored == next)
try CaptureDraft.replace(next, with: nil, at: url)
precondition(!FileManager.default.fileExists(atPath: url.path))
print("Capture destinations, legacy draft, stale writes and discard OK")
SWIFT
swiftc -swift-version 6 Memtwig/Features/Notes/CaptureLocation.swift "$tmp/main.swift" -o "$tmp/check"
"$tmp/check" "$tmp/capture.json"
