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
        }
    }
}

struct RootView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Group {
            switch store.authState {
            case .checking:
                VStack(spacing: 16) {
                    MemtwigMarkView(size: 64)
                    ProgressView()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color(.systemGroupedBackground))

            case .signedOut:
                AuthView()

            case .signedIn:
                MainTabView()
            }
        }
        .animation(.snappy, value: store.authState)
    }
}

struct MainTabView: View {
    @Environment(AppStore.self) private var store
    @State private var showingProfile = false

    var body: some View {
        TabView {
            Tab("Note", systemImage: "doc.text") {
                NotesListView(showingProfile: $showingProfile)
            }
            Tab("Episodi", systemImage: "clock.arrow.trianglehead.counterclockwise.rotate.90") {
                EpisodesView(showingProfile: $showingProfile)
            }
            Tab("Curator", systemImage: "sparkles") {
                CuratorView(showingProfile: $showingProfile)
            }
            Tab(role: .search) {
                SearchView()
            }
        }
        .tabBarMinimizeBehavior(.onScrollDown)
        .sheet(isPresented: $showingProfile) {
            ProfileSheetView()
        }
    }
}

/// Native vector rendering of Memtwig's brand mark.
struct MemtwigMarkView: View {
    var size: CGFloat = 56

    var body: some View {
        Canvas { ctx, canvasSize in
            let s = min(canvasSize.width, canvasSize.height) / 64.0
            let bg = Path(roundedRect: CGRect(x: 0, y: 0, width: 64 * s, height: 64 * s), cornerRadius: 14 * s)
            ctx.fill(bg, with: .color(Color(red: 27 / 255, green: 38 / 255, blue: 54 / 255)))

            var leftArch = Path()
            leftArch.move(to: CGPoint(x: 15 * s, y: 44.5 * s))
            leftArch.addLine(to: CGPoint(x: 15 * s, y: 28 * s))
            leftArch.addCurve(
                to: CGPoint(x: 23.5 * s, y: 19.5 * s),
                control1: CGPoint(x: 15 * s, y: 23 * s),
                control2: CGPoint(x: 18.8 * s, y: 19.5 * s)
            )
            leftArch.addCurve(
                to: CGPoint(x: 32 * s, y: 28 * s),
                control1: CGPoint(x: 28.2 * s, y: 19.5 * s),
                control2: CGPoint(x: 32 * s, y: 23 * s)
            )
            leftArch.addLine(to: CGPoint(x: 32 * s, y: 44.5 * s))

            var rightArch = Path()
            rightArch.move(to: CGPoint(x: 32 * s, y: 28 * s))
            rightArch.addCurve(
                to: CGPoint(x: 40.5 * s, y: 19.5 * s),
                control1: CGPoint(x: 32 * s, y: 23 * s),
                control2: CGPoint(x: 35.8 * s, y: 19.5 * s)
            )
            rightArch.addCurve(
                to: CGPoint(x: 49 * s, y: 28 * s),
                control1: CGPoint(x: 45.2 * s, y: 19.5 * s),
                control2: CGPoint(x: 49 * s, y: 23 * s)
            )
            rightArch.addLine(to: CGPoint(x: 49 * s, y: 35 * s))

            let strokeStyle = StrokeStyle(lineWidth: 5.2 * s, lineCap: .round, lineJoin: .round)
            let cream = Color(red: 246 / 255, green: 243 / 255, blue: 236 / 255)
            ctx.stroke(leftArch, with: .color(cream), style: strokeStyle)
            ctx.stroke(rightArch, with: .color(cream), style: strokeStyle)

            let dotRect = CGRect(x: (49 - 4.2) * s, y: (43.8 - 4.2) * s, width: 8.4 * s, height: 8.4 * s)
            ctx.fill(Path(ellipseIn: dotRect), with: .color(Color(red: 232 / 255, green: 169 / 255, blue: 98 / 255)))
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}
