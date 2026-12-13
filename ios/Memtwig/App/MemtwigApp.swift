import SwiftUI

@main
struct MemtwigApp: App {
    @State private var store = AppStore()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(store)
                .task {
                    await store.bootstrap()
                }
                .onOpenURL { url in
                    Task { await store.handleIncomingURL(url) }
                }
        }
    }
}

struct RootView: View {
    @Environment(AppStore.self) private var store
    @AppStorage("didOnboard") private var didOnboard = false

    var body: some View {
        ZStack(alignment: .bottom) {
            Group {
                switch store.authState {
                case .checking:
                    VStack(spacing: 18) {
                        MemtwigMarkView(size: 64)
                        ProgressView()
                            .tint(.mtInk2)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color.mtCanvas.ignoresSafeArea())

                case .signedOut:
                    if didOnboard {
                        AuthView(onShowOnboarding: { didOnboard = false })
                    } else {
                        OnboardingView(onComplete: { didOnboard = true })
                    }

                case .signedIn:
                    MainTabView()
                }
            }

            UndoToastOverlay(toast: store.undoToast) {
                store.triggerUndo()
            }
        }
        .animation(.snappy(duration: 0.25), value: store.authState)
        .animation(.snappy(duration: 0.25), value: store.undoToast)
    }
}

enum AppTab: Hashable {
    case notes
    case episodes
    case curator
    case search
}

struct MainTabView: View {
    @Environment(AppStore.self) private var store
    @State private var selectedTab: AppTab = .notes
    @State private var showingProfile = false
    @State private var showingCapture = false
    @State private var showingAddEpisode = false
    @State private var pendingCreatedNotePath: String?

    var body: some View {
        TabView(selection: $selectedTab) {
            Tab("Notes", systemImage: "doc.text", value: AppTab.notes) {
                NotesHomeView(
                    showingProfile: $showingProfile,
                    pendingOpenPath: $pendingCreatedNotePath
                )
            }
            Tab("Episodes", systemImage: "clock.arrow.trianglehead.counterclockwise.rotate.90", value: AppTab.episodes) {
                EpisodesScreen(showingProfile: $showingProfile)
            }
            Tab("Curator", systemImage: "sparkles", value: AppTab.curator) {
                CuratorScreen(showingProfile: $showingProfile)
            }
            Tab(value: AppTab.search, role: .search) {
                SearchScreen()
            }
        }
        .tabBarMinimizeBehavior(.onScrollDown)
        .tabViewBottomAccessory {
            bottomAccessory
        }
        .sheet(isPresented: $showingProfile) {
            AccountSheetView()
        }
        .sheet(isPresented: $showingCapture) {
            CaptureSheet { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingAddEpisode) {
            AddEpisodeSheet(scope: store.episodeScope)
        }
    }

    @ViewBuilder
    private var bottomAccessory: some View {
        switch selectedTab {
        case .notes, .search:
            Button {
                Haptics.light()
                showingCapture = true
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: "plus")
                        .font(.system(size: 15, weight: .bold, design: .rounded))
                        .foregroundStyle(Color.mtAmberInk)
                    Text("New note")
                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                    Spacer()
                }
                .padding(.horizontal, 16)
                .frame(maxWidth: .infinity, minHeight: 40)
            }
            .buttonStyle(.plain)

        case .episodes:
            Button {
                Haptics.light()
                showingAddEpisode = true
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: "plus")
                        .font(.system(size: 15, weight: .bold, design: .rounded))
                        .foregroundStyle(Color.mtAmberInk)
                    Text("Log an episode")
                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                    Spacer()
                    Text("Today")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(Color.mtInk3)
                }
                .padding(.horizontal, 16)
                .frame(maxWidth: .infinity, minHeight: 40)
            }
            .buttonStyle(.plain)

        case .curator:
            if let job = store.activeCuratorJob {
                HStack(spacing: 10) {
                    ProgressView()
                        .controlSize(.small)
                    Text(job.status == "running" ? "Curator is tidying your vault…" : "Curator queued…")
                        .font(.system(.subheadline, design: .rounded, weight: .medium))
                        .foregroundStyle(Color.mtInk)
                    Spacer()
                }
                .padding(.horizontal, 16)
                .frame(maxWidth: .infinity, minHeight: 40)
            } else {
                Button {
                    Haptics.light()
                    showingCapture = true
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "plus")
                            .font(.system(size: 15, weight: .bold, design: .rounded))
                            .foregroundStyle(Color.mtAmberInk)
                        Text("New note")
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtInk)
                        Spacer()
                    }
                    .padding(.horizontal, 16)
                    .frame(maxWidth: .infinity, minHeight: 40)
                }
                .buttonStyle(.plain)
            }
        }
    }
}
