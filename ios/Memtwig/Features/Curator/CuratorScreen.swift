import SwiftUI

struct CuratorScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Binding var showingProfile: Bool

    @State private var isTriggering = false
    @State private var isReverting = false
    @State private var showRevertConfirm = false
    @Environment(\.scenePhase) private var scenePhase
    @State private var revertTarget: CuratorRunItem?
    @State private var selectedNotePath: String?

    private var latestRun: CuratorRunItem? { store.curatorRuns.first }
    private var olderRuns: [CuratorRunItem] { Array(store.curatorRuns.dropFirst()) }
    private var running: Bool {
        store.activeCuratorJob != nil || latestRun?.status == "running" || latestRun?.status == "queued"
    }
    private var busy: Bool { running || isTriggering || isReverting || store.isLoadingCurator }
    private var lastCommit: CuratorRunItem? {
        // Match the server’s latest completed run with a commit, even if a newer pass failed.
        store.curatorRuns.first { $0.status == "completed" && $0.commitSHA?.isEmpty == false }
    }
    private static func reverted(_ run: CuratorRunItem) -> Bool {
        run.status == "reverted" || run.revertedBySHA?.isEmpty == false
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: MTSpace.group) {
                    // Calm boxless Hero
                    VStack(spacing: 14) {
                        ZStack {
                            RoundedRectangle(cornerRadius: 22, style: .continuous)
                                .fill(
                                    LinearGradient(
                                        colors: Author.Agent.curator.gradientColors,
                                        startPoint: .topLeading,
                                        endPoint: .bottomTrailing
                                    )
                                )
                                .frame(width: 64, height: 64)
                            Image(systemName: heroIcon)
                                .font(.system(size: 28, weight: .semibold))
                                .foregroundStyle(.white)
                        }

                        Text(heroTitle)
                            .font(.system(.title, design: .rounded, weight: .semibold))
                            .multilineTextAlignment(.center)
                            .accessibilityAddTraits(.isHeader)
                            .foregroundStyle(Color.mtInk)

                        Text(heroSubtitle)
                            .font(.subheadline)
                            .foregroundStyle(Color.mtInk2)
                            .multilineTextAlignment(.center)

                        Button {
                            Haptics.medium()
                            Task { await runCurator() }
                        } label: {
                            HStack(spacing: 8) {
                                if isTriggering || running {
                                    ProgressView().tint(Color.mtCTAInk)
                                } else {
                                    Image(systemName: "sparkles")
                                }
                                Text(isTriggering ? "Starting…" : running ? "Running…" : "Run Curator")
                                    .font(.system(.headline, design: .rounded, weight: .semibold))
                            }
                            .foregroundStyle(Color.mtCTAInk)
                            .padding(.horizontal, 18)
                            .frame(minHeight: 48)
                        }
                        .buttonStyle(.glassProminent)
                        .tint(Color.mtCTA)
                        .disabled(busy || store.me?.isReadOnly == true)
                        .padding(.top, 4)
                    }
                    .padding(.top, 18)
                    .padding(.horizontal, MTSpace.screen)

                    if let err = store.curatorError {
                        Label(err, systemImage: "exclamationmark.triangle.fill")
                            .font(.footnote)
                            .foregroundStyle(Color.mtRemove)
                            .padding(.horizontal, MTSpace.screen)
                    }

                    // Latest run as a single calm card
                    if let latest = latestRun {
                        VStack(alignment: .leading, spacing: 10) {
                            Text("Recent")
                                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                .foregroundStyle(Color.mtInk2)
                                .padding(.horizontal, MTSpace.screen)

                            VStack(alignment: .leading, spacing: 12) {
                                HStack(spacing: 10) {
                                    AuthorAvatar(author: .agent(.curator), size: 28)
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text(Self.reverted(latest) ? "Reverted pass" : "Latest pass")
                                            .font(.system(.headline, design: .rounded, weight: .semibold))
                                            .foregroundStyle(Color.mtInk)
                                        if let started = latest.startedAt {
                                            Text("\(NoteDayGroup.relativeLabel(from: started)) · \(latest.notesTouched) \(latest.notesTouched == 1 ? "note" : "notes")")
                                                .font(.footnote)
                                                .foregroundStyle(Color.mtInk2)
                                        }
                                    }
                                    Spacer()
                                }

                                if latest.status == "failed", let error = latest.errorMessage, !error.isEmpty {
                                    Text(error).font(.footnote).foregroundStyle(Color.mtRemove)
                                } else if let summary = latest.summaryMD, !summary.isEmpty {
                                    Text(MarkdownStripper.plainPreview(from: summary))
                                        .font(.subheadline)
                                        .foregroundStyle(Color.mtInk2)
                                        .lineLimit(3)
                                }

                                if let files = latest.filesTouched, !files.isEmpty {
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 8) {
                                            ForEach(files, id: \.self) { file in
                                                Button {
                                                    selectedNotePath = file
                                                } label: {
                                                    let label = (file as NSString).lastPathComponent.replacingOccurrences(of: ".md", with: "")
                                                    Label(label, systemImage: "doc.text")
                                                        .font(.caption.weight(.semibold))
                                                        .foregroundStyle(Color.mtAmberInk)
                                                        .padding(.horizontal, 10)
                                                        .padding(.vertical, 6)
                                                        .background(Color.mtAmberSoft, in: Capsule())
                                                        .frame(minHeight: 44)
                                                        .contentShape(Rectangle())
                                                }
                                                .buttonStyle(.plain)
                                            }
                                        }
                                    }
                                }

                                if let target = lastCommit, !Self.reverted(target), store.me?.isReadOnly != true {
                                    HStack {
                                        Spacer()
                                        Button(isReverting ? "Reverting…" : target.id == latest.id ? "Revert pass" : "Revert last successful pass") {
                                            revertTarget = target
                                            showRevertConfirm = true
                                        }
                                        .font(.system(.footnote, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtRemove)
                                        .frame(minHeight: 44)
                                        .disabled(busy)
                                    }
                                }
                            }
                            .padding(MTSpace.cardPadding)
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                            .mtCardShadow(colorScheme)
                            .padding(.horizontal, MTSpace.cardInset)
                        }
                    }

                    // Older runs as clean compact rows
                    if !olderRuns.isEmpty {
                        VStack(alignment: .leading, spacing: 10) {
                            Text("Earlier")
                                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                .foregroundStyle(Color.mtInk2)
                                .padding(.horizontal, MTSpace.screen)

                            VStack(spacing: 8) {
                                ForEach(olderRuns) { run in
                                    HStack(spacing: 12) {
                                        AuthorAvatar(author: .agent(.curator), size: 22)
                                        Text(run.startedAt.map { NoteDayGroup.relativeLabel(from: $0) } ?? "Past run")
                                            .font(.subheadline.weight(.medium))
                                            .foregroundStyle(Self.reverted(run) ? Color.mtInk3 : Color.mtInk)
                                            .strikethrough(Self.reverted(run))
                                        Spacer()
                                        Text(Self.reverted(run) ? "Reverted" : run.status == "failed" ? "Failed" : run.notesTouched == 1 ? "1 note" : "\(run.notesTouched) notes")
                                            .font(.footnote)
                                            .foregroundStyle(Color.mtInk3)
                                    }
                                    .padding(.horizontal, 16)
                                    .padding(.vertical, 13)
                                    .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
                                }
                            }
                            .padding(.horizontal, MTSpace.cardInset)
                        }
                    }
                }
                .padding(.bottom, 110)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .navigationTitle("Curator")
            .navigationBarTitleDisplayMode(.large)
            .navigationDestination(item: $selectedNotePath) { path in
                NoteEditorScreen(notePath: path)
            }
            .refreshable {
                await store.loadCurator()
            }
            .onChange(of: running) { wasRunning, nowRunning in
                guard wasRunning, !nowRunning, store.authState == .signedIn else { return }
                Task { await store.loadNotes() }
            }
            .task(id: running && scenePhase == .active) {
                while running && scenePhase == .active && !Task.isCancelled {
                    do { try await Task.sleep(for: .seconds(5)) } catch { return }
                    guard !Task.isCancelled, running, !store.isLoadingCurator else { continue }
                    await store.loadCurator()
                }
            }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Haptics.light()
                        showingProfile = true
                    } label: {
                        AuthorAvatar(author: .me(name: store.userName), size: 30)
                    }
                    .accessibilityLabel("Account")
                }
            }
            .confirmationDialog("Revert the last successful Curator pass?", isPresented: $showRevertConfirm, titleVisibility: .visible) {
                Button("Revert pass", role: .destructive) {
                    if let target = revertTarget { Task { await revertLatest(target) } }
                }
                Button("Cancel", role: .cancel) {}
            } message: {
                if let target = revertTarget {
                    Text("This will undo changes to \(target.notesTouched) notes from pass \(String((target.commitSHA ?? "").prefix(7))).")
                }
            }
        }
    }

    private var heroIcon: String {
        if running || isTriggering || latestRun == nil { return "sparkles" }
        if let latestRun, Self.reverted(latestRun) { return "arrow.uturn.backward" }
        if latestRun?.status == "failed" { return "exclamationmark.triangle" }
        return "checkmark"
    }

    private var heroTitle: String {
        if isReverting { return "Reverting…" }
        if running || isTriggering { return "Tidying up…" }
        guard let latest = latestRun else { return store.isLoadingCurator ? "Checking…" : "Curator" }
        if Self.reverted(latest) { return "Pass reverted" }
        if latestRun?.status == "failed" { return "Last pass failed" }
        return "All tidy"
    }

    private var heroSubtitle: String {
        if let latest = latestRun, let started = latest.startedAt {
            return "Last pass \(NoteDayGroup.relativeLabel(from: started).lowercased()) · \(latest.notesTouched) \(latest.notesTouched == 1 ? "note" : "notes")"
        }
        return "Curator keeps notes fresh, links ideas and applies proposals safely."
    }

    private func runCurator() async {
        guard !busy, store.me?.isReadOnly != true else { return }
        let account = store.scope
        isTriggering = true
        defer { isTriggering = false }
        do {
            try await store.api.triggerCuratorRun()
            guard account == store.scope else { return }
            Haptics.success()
            await store.loadCurator()
            if account == store.scope, !running { await store.loadNotes() }
        } catch {
            guard account == store.scope else { return }
            store.curatorError = error.localizedDescription
        }
    }

    private func revertLatest(_ target: CuratorRunItem) async {
        guard !busy, store.me?.isReadOnly != true, !Self.reverted(target) else { return }
        let account = store.scope
        isReverting = true
        defer { isReverting = false }
        do {
            await store.loadCurator()
            guard account == store.scope, store.curatorError == nil else { return }
            guard !running, !store.isLoadingCurator, lastCommit?.id == target.id,
                  lastCommit?.commitSHA == target.commitSHA, lastCommit?.revertedBySHA?.isEmpty != false else {
                store.curatorError = "Curator history changed. Check the latest pass before reverting."
                return
            }
            try await store.api.revertLatestCuratorRun()
            guard account == store.scope else { return }
            Haptics.success()
            await store.loadCurator()
            if account == store.scope { await store.loadNotes() }
        } catch {
            guard account == store.scope else { return }
            store.curatorError = error.localizedDescription
        }
    }
}
