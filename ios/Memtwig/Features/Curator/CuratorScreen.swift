import SwiftUI

struct CuratorScreen: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Binding var showingProfile: Bool

    @State private var isTriggering = false
    @State private var isReverting = false
    @State private var showRevertConfirm = false
    @State private var selectedNotePath: String?

    private var latestRun: CuratorRunItem? { store.curatorRuns.first }
    private var olderRuns: [CuratorRunItem] { Array(store.curatorRuns.dropFirst()) }
    private var canRevert: Bool {
        store.curatorRuns.contains { $0.status == "completed" && ($0.revertedBySHA?.isEmpty ?? true) }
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
                            .font(.system(size: 28, weight: .semibold, design: .rounded))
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
                                if isTriggering || store.activeCuratorJob != nil {
                                    ProgressView().tint(Color.mtCTAInk)
                                } else {
                                    Image(systemName: "sparkles")
                                }
                                Text(store.activeCuratorJob != nil ? "Running…" : "Run Curator")
                                    .font(.system(.headline, design: .rounded, weight: .semibold))
                            }
                            .foregroundStyle(Color.mtCTAInk)
                            .padding(.horizontal, 28)
                            .frame(height: 48)
                        }
                        .buttonStyle(.glassProminent)
                        .tint(Color.mtCTA)
                        .disabled(isTriggering || store.activeCuratorJob != nil || store.me?.isReadOnly == true)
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
                                        Text(latest.status == "reverted" ? "Reverted pass" : "Latest pass")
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

                                if let summary = latest.summaryMD, !summary.isEmpty {
                                    Text(MarkdownStripper.plainPreview(from: summary))
                                        .font(.subheadline)
                                        .foregroundStyle(Color.mtInk2)
                                        .lineLimit(3)
                                }

                                if let files = latest.filesTouched, !files.isEmpty {
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 8) {
                                            ForEach(files.prefix(6), id: \.self) { file in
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
                                                }
                                                .buttonStyle(.plain)
                                            }
                                        }
                                    }
                                }

                                if canRevert {
                                    HStack {
                                        Spacer()
                                        Button("Revert") {
                                            showRevertConfirm = true
                                        }
                                        .font(.system(.footnote, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtRemove)
                                        .disabled(isReverting)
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
                                            .foregroundStyle(run.status == "reverted" ? Color.mtInk3 : Color.mtInk)
                                            .strikethrough(run.status == "reverted")
                                        Spacer()
                                        Text(run.status == "reverted" ? "Reverted" : "\(run.notesTouched) notes")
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
            .confirmationDialog("Revert the latest Curator pass?", isPresented: $showRevertConfirm, titleVisibility: .visible) {
                Button("Revert pass", role: .destructive) {
                    Task { await revertLatest() }
                }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("This creates a clean git revert commit restoring the previous note state.")
            }
        }
    }

    private var heroIcon: String {
        if store.activeCuratorJob != nil { return "sparkles" }
        if latestRun?.status == "failed" { return "exclamationmark.triangle" }
        return "checkmark"
    }

    private var heroTitle: String {
        if store.activeCuratorJob != nil { return "Tidying up…" }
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
        isTriggering = true
        defer { isTriggering = false }
        do {
            try await store.api.triggerCuratorRun()
            Haptics.success()
            await store.loadCurator()
        } catch {
            store.curatorError = error.localizedDescription
        }
    }

    private func revertLatest() async {
        isReverting = true
        defer { isReverting = false }
        do {
            try await store.api.revertLatestCuratorRun()
            Haptics.success()
            await store.loadCurator()
            await store.loadNotes()
        } catch {
            store.curatorError = error.localizedDescription
        }
    }
}
