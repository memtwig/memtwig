import SwiftUI

struct ProposalsSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                if let error = store.proposalsError {
                    VStack(alignment: .leading, spacing: 10) {
                        Text(error).foregroundStyle(Color.mtRemove)
                        Button("Try Again") { Task { await store.loadProposals() } }
                    }
                }
                ForEach(store.proposals) { item in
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
                }
            }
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

private struct ProposalDetail: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    let item: AgentProposal
    @State private var preview: ProposalPreview?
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
                    ForEach(preview.lines.indices, id: \.self) { index in
                        diffLine(preview.lines[index])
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
            if let preview {
                VStack {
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
        let color: Color? = line.hasPrefix("+ ") ? .mtAdd : line.hasPrefix("- ") ? .mtRemove : nil
        return Text(verbatim: line)
            .font(.system(.footnote, design: .monospaced))
            .foregroundStyle(color ?? (line.hasPrefix("@@") ? Color.mtInk2 : Color.mtInk))
            .padding(.horizontal, 8).padding(.vertical, 4)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(color?.opacity(0.10) ?? Color.clear)
    }

    private func load() async {
        failure = nil
        do {
            preview = try await store.api.previewProposal(item.id)
        } catch {
            failure = error.localizedDescription
            if case MemtwigAPIError.serverError(404, _, _) = error {
                await store.loadProposals()
            }
        }
    }

    private func decide(_ decision: ProposalDecision) {
        guard !busy else { return }
        busy = true
        Haptics.medium()
        Task {
            defer { busy = false }
            do {
                try await store.decide(item, decision)
                Haptics.success()
                dismiss()
            } catch {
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
