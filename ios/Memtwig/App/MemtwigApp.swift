import SwiftUI

@main
struct MemtwigApp: App {
    @State private var store = AppStore()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(store)
                .task {
                    await store.bootstrap()
                }
                .onChange(of: phase) { _, value in
                    if value == .active { Task { await store.reconnect() } }
                }
                .onOpenURL { url in
                    if url.scheme == "memtwig", url.host == "meeting" {
                        CaptureRouter.shared.pending = .meeting
                        return
                    }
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
                        .id(store.scope)
                }
            }

            VStack {
                ForEach(store.undoToasts) { toast in
                    UndoToastOverlay(toast: toast) { store.triggerUndo(toast.id) }
                }
            }
        }
        .animation(.snappy(duration: 0.25), value: store.authState)
        .animation(.snappy(duration: 0.25), value: store.undoToasts)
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
    @State private var meetingRecorder = MeetingRecorder()

    @State private var selectedTab: AppTab = .notes
    @State private var showingProfile = false
    @State private var showingCapture = false
    @State private var showingVoiceNote = false
    @State private var showingMeeting = false
    @State private var showingAddEpisode = false
    @State private var pendingCreatedNotePath: String?

    var body: some View {
        TabView(selection: $selectedTab) {
            Tab("Notes", systemImage: "doc.text", value: AppTab.notes) {
                NotesHomeView(
                    showingProfile: $showingProfile,
                    pendingOpenPath: $pendingCreatedNotePath,
                    meetingRecorder: meetingRecorder,
                    onNewNote: { showingCapture = true },
                    onVoiceNote: { showingVoiceNote = true },
                    onStartMeeting: { showingMeeting = true }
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
        .sheet(isPresented: $showingMeeting) {
            MeetingSheet(recorder: meetingRecorder) { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingAddEpisode) {
            AddEpisodeSheet(scope: store.episodeScope)
        }
        .onAppear {
            let recovered = meetingRecorder.restore(scope: store.scope)
            if CaptureRouter.shared.pending != nil { openCapture() }
            else if recovered { showingMeeting = true }
        }
        .onDisappear { meetingRecorder.suspend() }
        .onChange(of: CaptureRouter.shared.pending) { _, _ in openCapture() }
    }

    private func openCapture() {
        guard let destination = CaptureRouter.shared.pending else { return }
        CaptureRouter.shared.pending = nil
        selectedTab = .notes
        switch destination {
        case .note: showingCapture = true
        case .voice:
            if meetingRecorder.isActiveInBackground { showingMeeting = true }
            else { showingVoiceNote = true }
        case .meeting: showingMeeting = true
        }
    }
}
