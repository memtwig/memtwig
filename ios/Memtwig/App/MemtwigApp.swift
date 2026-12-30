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
                    if url.scheme == "memtwig", url.host == "capture",
                       let destination = CaptureDestination(rawValue: url.lastPathComponent) {
                        CaptureRouter.shared.pending = destination
                        return
                    }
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
    @Environment(\.scenePhase) private var phase
    @State private var recorderScope: String?
    private var meetingRecorder: MeetingRecorder { store.meetingRecorder }

    @State private var selectedTab: AppTab = .notes
    @State private var showingProfile = false
    @State private var showingCapture = false
    @State private var captureFolder = "inbox"
    @State private var privateVoice = false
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
                    onNewNote: openNote,
                    onVoiceNote: openVoice,
                    onStartMeeting: openMeeting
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
        .sheet(isPresented: $showingProfile, onDismiss: openCapture) {
            AccountSheetView()
        }
        .sheet(isPresented: $showingCapture, onDismiss: openCapture) {
            CaptureSheet(initialFolder: captureFolder) { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingVoiceNote, onDismiss: openCapture) {
            VoiceNoteSheet(initiallyPrivate: privateVoice) { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingMeeting, onDismiss: openCapture) {
            MeetingSheet(recorder: meetingRecorder) { createdPath in
                selectedTab = .notes
                pendingCreatedNotePath = createdPath
            }
        }
        .sheet(isPresented: $showingAddEpisode, onDismiss: openCapture) {
            AddEpisodeSheet(scope: store.episodeScope)
        }
        .onAppear {
            recorderScope = store.scope
            let recovered = meetingRecorder.restore(scope: store.scope)
            if CaptureRouter.shared.pending != nil { openCapture() }
            else if recovered { showingMeeting = true }
        }
        .onChange(of: phase) { _, phase in
            if phase == .background { meetingRecorder.saveRecovery() }
            if phase == .active { openCapture() }
        }
        .onDisappear {
            if recorderScope == store.scope { meetingRecorder.saveRecovery() }
        }
        .onChange(of: CaptureRouter.shared.pending) { _, _ in openCapture() }
    }

    private func openCapture() {
        guard store.authState == .signedIn, recorderScope == store.scope,
              let destination = CaptureRouter.shared.pending else { return }
        // Never stack two capture sheets or let dictation take over a meeting.
        if (destination == .meeting && showingMeeting) || (destination == .voice && showingVoiceNote)
            || (destination == .note && showingCapture) {
            CaptureRouter.shared.pending = nil
            return
        }
        guard !showingCapture, !showingVoiceNote, !showingMeeting,
              !showingProfile, !showingAddEpisode else { return }
        CaptureRouter.shared.pending = nil
        selectedTab = .notes
        switch destination {
        case .note: openNote("inbox")
        case .voice: openVoice(false)
        case .meeting: openMeeting(false)
        }
    }

    private func openNote(_ folder: String) {
        captureFolder = folder
        showingCapture = true
    }

    private func openVoice(_ isPrivate: Bool) {
        if meetingRecorder.isActiveInBackground { showingMeeting = true }
        else {
            privateVoice = isPrivate
            showingVoiceNote = true
        }
    }

    private func openMeeting(_ isPrivate: Bool) {
        // Never relabel a running meeting or one awaiting review.
        if meetingRecorder.phase == .idle, !meetingRecorder.busy {
            meetingRecorder.isPrivate = isPrivate
        }
        showingMeeting = true
    }
}
