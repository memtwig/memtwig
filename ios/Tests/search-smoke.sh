#!/bin/bash
# Runs against the real Foundation search and note models. No API or device required.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
{ echo 'import Foundation'
  sed -n '/^struct NoteDraft: /,/^}/p' Memtwig/Data/NoteDrafts.swift
  # Keep the actual agent names and tag matching without iOS color tokens.
  awk '/^enum Author: / {sub(/, Identifiable/, ""); active=1}
       /var gradientColors/ {active=0}
       /static func match\(/ {active=1}
       active {print}
       /    var id: String/ {exit}' Memtwig/DesignSystem/AuthorComponents.swift | sed '$d'
  echo '}'
} >"$tmp/Types.swift"
cat >"$tmp/main.swift" <<'SWIFT'
import Foundation
func note(_ path: String, _ title: String, _ body: String) -> NoteSummary {
    NoteSummary(path:path, title:title, status:"active", updated:"2026-10-24", folder:"", sizeBytes:0, excerpt:body, inAIContext:true)
}
let draft = NoteDraft(path: "a.md", base: "outdated", content: "# Budget\n" + String(repeating: "abc ", count: 500) + "caffè")
let notes = [note("a.md","A","outdated"),note("gone.md","Budget","caffè"),note("budget/b.md","Caffè","new")]
let input = LocalNoteSearch(query:"CAFFE budget",notes:notes,drafts:[draft.path:draft],deleting:["gone.md"])
let items = try await input.matches()
precondition(items.map(\.path) == ["a.md","budget/b.md"])
precondition(items[0].snippet.contains("caffè"))
let stale = try await LocalNoteSearch(query:"outdated",notes:notes,drafts:[:],deleting:[]).matches()
let edited = LocalNoteSearch(query:"outdated",notes:notes,drafts:[draft.path:draft],deleting:[])
let fresh = try await edited.matches()
precondition(edited.merged(local:fresh,server:stale).isEmpty)
precondition(input.merged(local:items,server:items+items).map(\.path) == items.map(\.path))
let bulk = (0..<10000).map { note("inbox/\($0).md","Budget \($0)",String(repeating:"data ",count:75)) }
let clock = ContinuousClock()
let start = clock.now
let found = try await LocalNoteSearch(query:"budget",notes:bulk,drafts:[:],deleting:[]).matches()
precondition(found.count == 25)
print("Local search OK. 10,000 notes, 25 matches in", start.duration(to: clock.now))
SWIFT
swiftc -swift-version 6 -O Memtwig/Data/Models.swift Memtwig/Features/Search/LocalNoteSearch.swift "$tmp/Types.swift" "$tmp/main.swift" -o "$tmp/check"
"$tmp/check"
