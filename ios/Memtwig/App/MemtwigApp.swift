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
    @State private var showingVoiceNote = false
    @State private var showingAddEpisode = false
    @State private var pendingCreatedNotePath: String?

    var body: some View {
        TabView(selection: $selectedTab) {
            Tab("Notes", systemImage: "doc.text", value: AppTab.notes) {
                NotesHomeView(
                    showingProfile: $showingProfile,
                    pendingOpenPath: $pendingCreatedNotePath,
                    onNewNote: { showingCapture = true },
                    onVoiceNote: { showingVoiceNote = true }
                )
            }
            Tab("Episodes", systemImage: "clock.arrow.trianglehead.counterclockwise.rotate.90", value: AppTab.episodes) {
                EpisodesScreen(
                    showingProfile: $showingProfile,
                    onAddEpisode: { showingAddEpisode = true }
                )
            }
            Tab("Curator", systemImage: "sparkles", value: AppTab.curator) {
                CuratorScreen(showingProfile: $showingProfile)
            }
            Tab(value: AppTab.search, role: .search) {
                SearchScreen()
            }
        }
        .tabBarMinimizeBehavior(.onScrollDown)
        .sheet(isPresented: $showingProfile) {
            AccountSheetView()
        }
        .sheet(isPresented: $showingCapture) {
            CaptureSheet { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingVoiceNote) {
            VoiceNoteSheet { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingAddEpisode) {
            AddEpisodeSheet(scope: store.episodeScope)
        }
    }
}
