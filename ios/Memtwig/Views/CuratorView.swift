import SwiftUI

struct CuratorView: View {
    @Environment(AppStore.self) private var store
    @Binding var showingProfile: Bool

    @State private var isTriggering = false
    @State private var isReverting = false
    @State private var showRevertConfirm = false
    @State private var feedbackMessage: String?

    private var canRevert: Bool {
        store.curatorRuns.contains { $0.status == "completed" && ($0.revertedBySHA?.isEmpty ?? true) }
    }

    var body: some View {
        NavigationStack {
            List {
                if let job = store.activeCuratorJob {
                    Section {
                        HStack(spacing: 12) {
                            ProgressView()
                            VStack(alignment: .leading, spacing: 2) {
                                Text("Curator \(job.status == "running" ? "in esecuzione" : "in coda")")
                                    .font(.headline)
                                if let created = job.createdAt {
                                    Text(created)
                                        .font(.caption)
                                        .foregroundStyle(.secondary)
                                }
                            }
                        }
                        .padding(.vertical, 4)
                    }
                }

                Section {
                    Button {
                        Task { await runCurator() }
                    } label: {
                        HStack {
                            Label("Avvia Curator adesso", systemImage: "sparkles")
                                .fontWeight(.medium)
                            Spacer()
                            if isTriggering {
                                ProgressView()
                            }
                        }
                    }
                    .disabled(isTriggering || store.activeCuratorJob != nil || store.me?.isReadOnly == true)

                    if canRevert {
                        Button(role: .destructive) {
                            showRevertConfirm = true
                        } label: {
                            HStack {
                                Label("Annulla ultimo run", systemImage: "arrow.uturn.backward")
                                Spacer()
                                if isReverting {
                                    ProgressView()
                                }
                            }
                        }
                        .disabled(isReverting || store.me?.isReadOnly == true)
                    }
                } footer: {
                    Text("Il Curator ripulisce le note, aggiorna i profili e applica le proposte pendenti con un commit git reversibile.")
                }

                if let feedbackMessage {
                    Section {
                        Text(feedbackMessage)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }
                }

                if let err = store.curatorError {
                    Section {
                        Label(err, systemImage: "exclamationmark.triangle.fill")
                            .foregroundStyle(.red)
                            .font(.subheadline)
                    }
                }

                Section("Cronologia") {
                    if store.isLoadingCurator && store.curatorRuns.isEmpty {
                        ProgressView("Carico la cronologia…")
                            .frame(maxWidth: .infinity)
                    } else if store.curatorRuns.isEmpty {
                        ContentUnavailableView {
                            Label("Nessun run registrato", systemImage: "sparkles")
                        } description: {
                            Text("I passaggi del Curator compariranno qui con i file toccati.")
                        }
                    } else {
                        ForEach(store.curatorRuns) { run in
                            CuratorRunRow(run: run)
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("Curator")
            .refreshable {
                await store.loadCurator()
            }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        showingProfile = true
                    } label: {
                        Image(systemName: "person.crop.circle")
                    }
                    .accessibilityLabel("Account")
                }
            }
            .confirmationDialog("Annullare l'ultimo run del Curator?", isPresented: $showRevertConfirm, titleVisibility: .visible) {
                Button("Annulla run (git revert)", role: .destructive) {
                    Task { await revertLatest() }
                }
                Button("Chiudi", role: .cancel) {}
            } message: {
                Text("Verrà creato un commit di revert sull'ultimo passaggio completato.")
            }
        }
    }

    private func runCurator() async {
        isTriggering = true
        feedbackMessage = nil
        defer { isTriggering = false }
        do {
            try await store.api.triggerCuratorRun()
            feedbackMessage = "Curator messo in coda."
            await store.loadCurator()
        } catch {
            store.curatorError = error.localizedDescription
        }
    }

    private func revertLatest() async {
        isReverting = true
        feedbackMessage = nil
        defer { isReverting = false }
        do {
            try await store.api.revertLatestCuratorRun()
            feedbackMessage = "Ultimo run annullato."
            await store.loadCurator()
            await store.loadNotes()
        } catch {
            store.curatorError = error.localizedDescription
        }
    }
}

private struct CuratorRunRow: View {
    let run: CuratorRunItem
    @State private var expanded = false

    private var statusColor: Color {
        switch run.status {
        case "completed": return .green
        case "failed": return .red
        case "reverted": return .orange
        default: return .accentColor
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(run.status.capitalized)
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(statusColor.opacity(0.15), in: Capsule())
                    .foregroundStyle(statusColor)

                Spacer()

                if let started = run.startedAt {
                    Text(String(started.prefix(16)).replacingOccurrences(of: "T", with: " "))
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.secondary)
                }
            }

            HStack(spacing: 12) {
                Label("\(run.notesTouched) note", systemImage: "doc.text")
                if run.proposalsOpened > 0 {
                    Label("\(run.proposalsOpened) proposte", systemImage: "tray")
                }
            }
            .font(.footnote)
            .foregroundStyle(.secondary)

            if let err = run.errorMessage, !err.isEmpty {
                Text(err)
                    .font(.footnote)
                    .foregroundStyle(.red)
            }

            if let summary = run.summaryMD, !summary.isEmpty {
                Text(summary)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .lineLimit(expanded ? nil : 3)
            }

            if let files = run.filesTouched, !files.isEmpty {
                DisclosureGroup("File modificati (\(files.count))", isExpanded: $expanded) {
                    ForEach(files, id: \.self) { file in
                        Text(file)
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                    }
                }
                .font(.caption)
            }
        }
        .padding(.vertical, 4)
    }
}
