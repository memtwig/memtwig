import FluidAudio
import Foundation
import Observation
import SwiftUI
import UIKit

/// Manages one-time download & local CoreML loading for Memtwig's offline voice engine.
/// iOS grants limited background time. FluidAudio manages .partial files and
/// ETag/Range requests, so restart the same download after suspension or relaunch.
@MainActor
@Observable
final class ParakeetModelManager {
    static let shared = ParakeetModelManager()

    enum Status: Equatable {
        case notDownloaded
        case downloading(progress: Double, stage: String)
        case ready
        case failed(String)
    }

    private(set) var status: Status = .notDownloaded
    private(set) var loadedModels: AsrModels?
    private var loadTask: Task<AsrModels, Error>?
    private var backgroundTaskID: UIBackgroundTaskIdentifier = .invalid

    var isReady: Bool {
        loadedModels != nil
    }

    var isCachedOnDisk: Bool {
        let dir = AsrModels.defaultCacheDirectory(for: .v3)
        return AsrModels.modelsExist(at: dir, version: .v3)
    }

    private let pendingKey = "memtwig.parakeet.v3.pending"
    private var attempt: UUID?
    private init() {}

    func resumePending() {
        guard UserDefaults.standard.bool(forKey: pendingKey), loadTask == nil else { return }
        Task {
            do { _ = try await ensureLoaded() }
            catch { /* ensureLoaded publishes the failure and keeps the retry flag. */ }
        }
    }

    @discardableResult
    func ensureLoaded() async throws -> AsrModels {
        if let loadedModels {
            status = .ready
            return loadedModels
        }
        if let existing = loadTask {
            return try await existing.value
        }

        let id = UUID()
        attempt = id
        UserDefaults.standard.set(true, forKey: pendingKey)
        defer { attempt = nil }
        let cached = isCachedOnDisk
        if !cached {
            Haptics.medium()
        }
        beginBackgroundAssertion()
        status = .downloading(
            progress: cached ? 0.65 : 0.03,
            stage: cached ? "Getting voice ready…" : "Preparing offline voice…"
        )

        let task = Task<AsrModels, Error> {
            let models = try await AsrModels.downloadAndLoad(version: .v3) { [weak self] progress in
                let fraction = max(0.02, min(0.99, progress.fractionCompleted))
                let stage: String = fraction < 0.55
                    ? "Downloading offline voice…"
                    : "Finishing setup…"
                Task { @MainActor [weak self] in
                    guard self?.attempt == id else { return }
                    self?.status = .downloading(progress: fraction, stage: stage)
                }
            }
            guard isCachedOnDisk else { throw CocoaError(.fileReadCorruptFile) }
            return models
        }
        loadTask = task

        do {
            let models = try await task.value
            UserDefaults.standard.removeObject(forKey: pendingKey)
            loadedModels = models
            loadTask = nil
            status = .ready
            endBackgroundAssertion()
            Haptics.success()
            return models
        } catch {
            loadTask = nil
            endBackgroundAssertion()
            status = .failed("Voice setup paused. We’ll retry when you return. Tap to retry now.")
            throw error
        }
    }

    private func beginBackgroundAssertion() {
        guard backgroundTaskID == .invalid else { return }
        backgroundTaskID = UIApplication.shared.beginBackgroundTask(withName: "MemtwigVoiceDownload") { [weak self] in
            Task { @MainActor [weak self] in
                self?.endBackgroundAssertion()
            }
        }
    }

    private func endBackgroundAssertion() {
        guard backgroundTaskID != .invalid else { return }
        UIApplication.shared.endBackgroundTask(backgroundTaskID)
        backgroundTaskID = .invalid
    }
}

/// Warm, human-first Memtwig setup card for offline voice (zero technical jargon,
/// layered acoustic illustration, single progress ring, haptic cues on start & finish).
struct ParakeetDownloadCard: View {
    let manager: ParakeetModelManager

    @Environment(\.colorScheme) private var colorScheme

    private var progressValue: Double {
        if case let .downloading(p, _) = manager.status { return p }
        if case .ready = manager.status { return 1.0 }
        return 0
    }

    private var isBusy: Bool {
        if case .downloading = manager.status { return true }
        return false
    }

    private var subtitleText: String {
        switch manager.status {
        case .notDownloaded:
            return "A one-time setup so your voice notes stay fast, accurate, and 100% private on this iPhone."
        case let .downloading(_, stage):
            return "\(stage)\niOS may pause setup in the background. We’ll resume when you return."
        case .ready:
            return "All set."
        case let .failed(msg):
            return msg
        }
    }

    var body: some View {
        VStack(spacing: 26) {
            Spacer()

            ZStack {
                Circle()
                    .fill(
                        RadialGradient(
                            colors: [
                                Color.mtAmberInk.opacity(colorScheme == .dark ? 0.24 : 0.16),
                                Color.mtAmberInk.opacity(0.0),
                            ],
                            center: .center,
                            startRadius: 20,
                            endRadius: 82
                        )
                    )
                    .frame(width: 164, height: 164)

                Circle()
                    .stroke(Color.mtInk.opacity(0.06), lineWidth: 1)
                    .frame(width: 132, height: 132)

                Circle()
                    .stroke(Color.mtInk.opacity(0.08), lineWidth: 6)
                    .frame(width: 108, height: 108)

                if isBusy {
                    Circle()
                        .trim(from: 0, to: CGFloat(progressValue))
                        .stroke(
                            Color.mtAmberInk,
                            style: StrokeStyle(lineWidth: 6, lineCap: .round)
                        )
                        .frame(width: 108, height: 108)
                        .rotationEffect(.degrees(-90))
                        .animation(.easeOut(duration: 0.25), value: progressValue)
                }

                Circle()
                    .fill(Color.mtSurface)
                    .frame(width: 88, height: 88)
                    .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.08), radius: 14, y: 6)

                VStack(spacing: 4) {
                    Image(systemName: isBusy ? "waveform" : "mic.fill")
                        .font(.system(size: isBusy ? 22 : 28, weight: .semibold))
                        .foregroundStyle(Color.mtAmberInk)
                        .symbolEffect(.variableColor.iterative, isActive: isBusy)

                    if isBusy {
                        Text("\(Int((progressValue * 100).rounded()))%")
                            .font(.system(.caption, design: .rounded, weight: .bold))
                            .monospacedDigit()
                            .foregroundStyle(Color.mtInk)
                    }
                }
            }

            VStack(spacing: 8) {
                Text("Private Voice")
                    .font(.system(.title2, design: .rounded, weight: .bold))
                    .foregroundStyle(Color.mtInk)

                Text(subtitleText)
                    .font(.system(.subheadline, design: .rounded))
                    .foregroundStyle(Color.mtInk2)
                    .multilineTextAlignment(.center)
                    .lineSpacing(3)
                    .frame(maxWidth: 290)
            }

            if !isBusy {
                Button {
                    Task {
                        _ = try? await manager.ensureLoaded()
                    }
                } label: {
                    Text(manager.isCachedOnDisk ? "Continue" : "Set Up Voice")
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtSurface)
                        .padding(.horizontal, 30)
                        .frame(height: 50)
                        .background(Color.mtInk, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            Spacer()
        }
        .padding(.horizontal, 28)
        .task {
            if manager.isCachedOnDisk && !manager.isReady {
                _ = try? await manager.ensureLoaded()
            }
        }
    }
}
