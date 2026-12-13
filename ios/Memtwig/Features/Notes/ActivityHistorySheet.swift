import SwiftUI

struct ActivityHistorySheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var entries: [ActivityHistory.Entry] = []
    @State private var selected: ActivityHistory.Entry?
    @State private var loading = false
    @State private var undoing: String?
    @State private var failure: String?
    @State private var undoError: String?

    var body: some View {
        NavigationStack {
            List {
                if let failure {
                    Section {
                        Text(failure).foregroundStyle(Color.mtRemove)
                        Button("Try again") { Task { await refresh() } }
                    }
                }
                if entries.isEmpty {
                    if loading {
                        ProgressView().frame(maxWidth: .infinity)
                    } else if failure == nil {
                        ContentUnavailableView("No recent changes", systemImage: "clock")
                    }
                } else {
                    Section {
                        ForEach(entries) { entry in
                            row(entry)
                        }
                    } footer: {
                        Text("Recent changes that support undo, including agent activity. Manual edits are excluded.")
                    }
                }
            }
            .scrollContentBackground(.hidden)
            .background(Color.mtCanvas)
            .navigationTitle("Activity History")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }.disabled(undoing != nil)
                }
            }
            .task { await refresh() }
            .refreshable { await refresh() }
            .alert("Couldn’t confirm undo", isPresented: Binding(
                get: { undoError != nil }, set: { if !$0 { undoError = nil } }
            )) {
                Button("OK", role: .cancel) {}
            } message: {
                Text(undoError ?? "")
            }
            .alert("Undo this change?", isPresented: Binding(
                get: { selected != nil }, set: { if !$0 { selected = nil } }
            ), presenting: selected) { entry in
                Button("Undo", role: .destructive) { Task { await undo(entry) } }
                Button("Cancel", role: .cancel) {}
            } message: { entry in
                Text("“\(entry.subject)”\n\nThis will reverse the entire change across all affected notes and sync it to every device.")
            }
        }
        .fontDesign(.rounded)
        .interactiveDismissDisabled(undoing != nil)
    }

    private func row(_ entry: ActivityHistory.Entry) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(entry.subject).font(.headline).foregroundStyle(Color.mtInk)
            HStack {
                VStack(alignment: .leading) {
                    if let date = try? Date(entry.date, strategy: .iso8601) {
                        Text(date.formatted(date: .abbreviated, time: .shortened))
                    } else {
                        Text(entry.date)
                    }
                    Text(entry.short).monospaced()
                }
                .font(.caption)
                .foregroundStyle(Color.mtInk2)
                Spacer()
                if entry.reverted {
                    Label("Undone", systemImage: "checkmark").font(.caption)
                } else if undoing == entry.sha {
                    ProgressView()
                } else if store.me?.isReadOnly != true {
                    Button("Undo", systemImage: "arrow.uturn.backward") {
                        selected = entry
                    }
                    .buttonStyle(.glass)
                    .disabled(loading || undoing != nil)
                }
            }
        }
        .padding(.vertical, 4)
    }

    private func refresh() async {
        guard !loading, undoing == nil else { return }
        loading = true
        failure = nil
        defer { loading = false }
        let scope = store.scope
        do {
            let recent = try await store.api.history()
            guard scope == store.scope, !Task.isCancelled else { return }
            entries = recent
        } catch { failure = error.localizedDescription }
    }

    private func undo(_ entry: ActivityHistory.Entry) async {
        guard !entry.reverted, undoing == nil, !loading else { return }
        let scope = store.scope
        undoing = entry.sha
        failure = nil
        Haptics.medium()
        do {
            try await store.api.undo(sha: entry.sha)
            guard scope == store.scope else { undoing = nil; return }
            if let index = entries.firstIndex(where: { $0.sha == entry.sha }) {
                entries[index].reverted = true
            }
            Haptics.success()
            store.vaultChange = AppStore.VaultChange()
            await store.refreshAll()
            undoing = nil
            await refresh()
        } catch {
            undoing = nil
            guard scope == store.scope else { return }
            undoError = error.localizedDescription
            await refresh()
        }
    }
}
