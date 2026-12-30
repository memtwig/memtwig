import SwiftUI

struct ProposalsSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    @State private var query = ""

    private var results: [AgentProposal] {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !term.isEmpty else { return store.proposals }
        return store.proposals.filter { item in
            [item.path, item.kind, item.author, item.reason].contains { $0.localizedStandardContains(term) }
        }
    }

    var body: some View {
        let matches = results
        NavigationStack {
            List {
                if let error = store.proposalsError {
                    VStack(alignment: .leading, spacing: 10) {
                        Text(error).foregroundStyle(Color.mtRemove)
                        Button("Try Again") { Task { await store.loadProposals() } }
                    }
                }
                ForEach(matches) { item in
                    NavigationLink {
                        ProposalDetail(item: item)
                    } label: {
                        ProposalSummary(item: item)
                    }
                    .listRowBackground(Color.mtSurface)
                }
            }
            .scrollContentBackground(.hidden)
            .background(Color.mtCanvas)
            .overlay {
                if store.proposals.isEmpty && store.proposalsError == nil {
                    if store.proposalsLoading {
                        ProgressView()
                    } else {
                        ContentUnavailableView("No Open Proposals", systemImage: "tray",
                                               description: Text("New suggestions from agents will appear here."))
                    }
                } else if matches.isEmpty && store.proposalsError == nil {
                    ContentUnavailableView.search(text: query)
                }
            }
            .searchable(text: $query, placement: .navigationBarDrawer(displayMode: .automatic),
                        prompt: "Note, agent or reason")
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle("Proposals")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Close", systemImage: "xmark") { dismiss() }
                }
            }
            .refreshable { await store.loadProposals() }
            .task { await store.loadProposals() }
        }
        .fontDesign(.rounded)
    }
}

private struct ProposalSummary: View {
    let item: AgentProposal

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(item.kind.capitalized)
                    .foregroundStyle(Color.mtAmberInk)
                    .padding(.horizontal, 9).padding(.vertical, 4)
                    .background(Color.mtAmberSoft, in: Capsule())
                Text(item.author.isEmpty ? "Agent" : item.author)
                Spacer(minLength: 4)
                Text(item.age())
            }
            .font(.caption.weight(.semibold))
            Text(item.path).mtRounded(.headline).foregroundStyle(Color.mtInk)
            Text(item.reason.isEmpty ? "No reason provided." : item.reason).font(.subheadline)
        }
        .foregroundStyle(Color.mtInk2)
        .padding(.vertical, 6)
    }
}

// Keep original offsets so identical lines in different hunks stay distinct.
private struct ReviewDiff {
    let lines: [String]
    let changed: [Int]
    let additions: Int
    let deletions: Int
    let stale: Bool

    init(_ preview: ProposalPreview) {
        lines = preview.lines
        stale = preview.stale
        var plus = 0, minus = 0
        changed = preview.lines.indices.filter { index in
            let line = preview.lines[index]
            if line.hasPrefix("+") { plus += 1; return true }
            if line.hasPrefix("-") { minus += 1; return true }
            return line.hasPrefix("@@")
        }
        additions = plus
        deletions = minus
    }
}

private struct ProposalDetail: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    let item: AgentProposal
    @State private var preview: ReviewDiff?
    @State private var changesOnly = false
    @State private var loading = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var busy = false
    @State private var failure: String?

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                ProposalSummary(item: item).padding(.bottom)
                if let preview {
                    if preview.stale {
                        Label("The note has changed. You can still reject this proposal.",
                              systemImage: "exclamationmark.triangle")
                            .foregroundStyle(Color.mtRemove).padding(.bottom)
                    }
                    if preview.additions + preview.deletions > 0 {
                        HStack(spacing: 10) {
                            Text("+\(preview.additions)").foregroundStyle(Color.mtAdd)
                                .accessibilityLabel("Added lines: \(preview.additions)")
                            Text("−\(preview.deletions)").foregroundStyle(Color.mtRemove)
                                .accessibilityLabel("Removed lines: \(preview.deletions)")
                            Spacer()
                            if preview.changed.count < preview.lines.count {
                                Button {
                                    Haptics.light()
                                    withAnimation(reduceMotion ? nil : .snappy) { changesOnly.toggle() }
                                } label: {
                                    Label(changesOnly ? "Show context" : "Changes only",
                                          systemImage: changesOnly ? "text.alignleft" : "line.3.horizontal.decrease")
                                        .frame(minHeight: 44)
                                }
                                .foregroundStyle(Color.mtAmberInk)
                            }
                        }
                        .font(.subheadline.weight(.semibold))
                        .monospacedDigit()
                        .padding(.bottom, 6)
                    } else if preview.lines.isEmpty {
                        Text("No text changes to show.").foregroundStyle(Color.mtInk2)
                    }
                    if changesOnly {
                        ForEach(preview.changed, id: \.self) { diffLine(preview.lines[$0]) }
                    } else {
                        ForEach(preview.lines.indices, id: \.self) { diffLine(preview.lines[$0]) }
                    }
                } else if let failure {
                    Text(failure).foregroundStyle(Color.mtRemove)
                    Button("Try Again") { Task { await load() } }.padding(.top)
                } else {
                    ProgressView().frame(maxWidth: .infinity)
                }
            }
            .padding(MTSpace.cardInset)
            .textSelection(.enabled)
        }
        .background(Color.mtCanvas)
        .navigationTitle("Review Changes")
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(busy)
        .interactiveDismissDisabled(busy)
        .safeAreaInset(edge: .bottom) {
            if store.me?.isReadOnly == true {
                Label("Read-only access", systemImage: "lock")
                    .font(.subheadline).padding().frame(maxWidth: .infinity).background(.bar)
            } else if let preview {
                VStack {
                    if busy { ProgressView().controlSize(.small) }
                    if let failure {
                        Text(failure).font(.callout).foregroundStyle(Color.mtRemove)
                    }
                    HStack {
                        Button { decide(.reject) } label: {
                            Label("Reject", systemImage: "xmark").frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.glass)
                        .tint(Color.mtRemove)
                        Button { decide(.approve) } label: {
                            Label("Approve", systemImage: "checkmark").frame(maxWidth: .infinity)
                                .foregroundStyle(Color.mtCTAInk)
                        }
                        .buttonStyle(.glassProminent)
                        .tint(Color.mtCTA)
                        .disabled(preview.stale)
                    }
                    .controlSize(.large)
                    .disabled(busy)
                }
                .padding()
                .background(.bar)
            }
        }
        .task { await load() }
    }

    private func diffLine(_ line: String) -> some View {
        let color: Color? = line.hasPrefix("+") ? .mtAdd : line.hasPrefix("-") ? .mtRemove : nil
        return Text(verbatim: line)
            .font(.system(.footnote, design: .monospaced))
            .foregroundStyle(color ?? (line.hasPrefix("@@") ? Color.mtInk2 : Color.mtInk))
            .padding(.horizontal, 8).padding(.vertical, 4)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(color?.opacity(0.10) ?? Color.clear)
    }

    private func load() async {
        guard !loading else { return }
        let account = store.scope
        loading = true
        failure = nil
        defer { loading = false }
        do {
            let response = try await store.api.previewProposal(item.id)
            guard account == store.scope, !Task.isCancelled else { return }
            changesOnly = false
            preview = ReviewDiff(response)
        } catch {
            guard account == store.scope, !Task.isCancelled else { return }
            failure = error.localizedDescription
            if case MemtwigAPIError.serverError(404, _, _) = error {
                await store.loadProposals()
            }
        }
    }

    private func decide(_ decision: ProposalDecision) {
        guard !busy, !loading, store.me?.isReadOnly != true,
              let current = preview, decision != .approve || !current.stale else { return }
        let account = store.scope
        busy = true
        Haptics.medium()
        Task {
            defer { busy = false }
            do {
                guard account == store.scope else { return }
                try await store.decide(item, decision)
                guard account == store.scope else { return }
                Haptics.success()
                dismiss()
            } catch {
                guard account == store.scope else { return }
                if case MemtwigAPIError.serverError(let status, _, _) = error, status == 409 || status == 404 {
                    preview = nil
                    if status == 409 { await load() }
                    else { await store.loadProposals() }
                }
                failure = error.localizedDescription
            }
        }
    }
}
