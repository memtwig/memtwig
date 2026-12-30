import FluidAudio
import Foundation
import Observation
import SwiftUI
import UIKit

/// Manages one-time download & local CoreML loading for Memtwig's offline voice engine.
/// The same verified, versioned pack serves dictation and meetings.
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
    private(set) var openingLocalPack = FluidSpeechPack.installed
    private(set) var loadedModels: AsrModels?
    private var loadTask: Task<AsrModels, Error>?
    private var backgroundTaskID: UIBackgroundTaskIdentifier = .invalid

    var isReady: Bool {
        loadedModels != nil
    }

    var isCachedOnDisk: Bool {
        FluidSpeechPack.installed
    }

    private let pendingKey = "memtwig.fluidSpeechPro.pending"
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
        openingLocalPack = cached
        if !cached {
            Haptics.medium()
        }
        beginBackgroundAssertion()
        status = .downloading(
            progress: cached ? 0.65 : 0.03,
            stage: cached ? "Getting voice ready…" : "Preparing offline voice…"
        )

        let task = Task<AsrModels, Error> {
            try await FluidSpeechPack.prepare { [weak self] fraction in
                await MainActor.run {
                    guard let self, self.attempt == id else { return }
                    if self.openingLocalPack, !FluidSpeechPack.installed {
                        self.openingLocalPack = false
                    }
                    self.status = .downloading(
                        progress: max(self.openingLocalPack ? 0.65 : 0.03, fraction * 0.96),
                        stage: fraction >= 0.999 ? "Loading Fluid Speech Pro…" :
                            (self.openingLocalPack ? "Checking voice files…" : "Downloading Fluid Speech Pro…"))
                }
            }
            return try await AsrModels.load(from: FluidSpeechPack.directory, version: .fluidParakeetPro)
        }
        loadTask = task

        do {
            let models = try await task.value
            UserDefaults.standard.removeObject(forKey: pendingKey)
            loadedModels = models
            loadTask = nil
            status = .ready
            endBackgroundAssertion()
            if !cached { Haptics.success() }
            return models
        } catch {
            loadTask = nil
            endBackgroundAssertion()
            openingLocalPack = false
            let failure = error as NSError
            if failure.domain == NSCocoaErrorDomain && failure.code == CocoaError.fileWriteOutOfSpace.rawValue {
                status = .failed("Free up storage, then try again. Downloaded files are kept.")
            } else if let network = error as? URLError, network.code == .notConnectedToInternet {
                status = .failed("You’re offline. Reconnect to resume the download.")
            } else {
                status = .failed("Voice setup paused. Try again to continue from your saved files.")
            }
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

    private var buttonTitle: String {
        if case .failed = manager.status { return "Try again" }
        return manager.isCachedOnDisk ? "Continue" : "Download · 652 MB"
    }

    private var subtitleText: String {
        switch manager.status {
        case .notDownloaded:
            return "One download (652 MB) for notes and meetings. Transcription runs on this device in 25 languages."
        case let .downloading(_, stage):
            return "\(stage)\niOS may pause setup in the background. We’ll resume when you return."
        case .ready:
            return "All set."
        case let .failed(msg):
            return msg
        }
    }

    var body: some View {
        Group {
            if manager.openingLocalPack {
                ProgressView("Opening offline voice…")
                    .controlSize(.regular)
                    .tint(Color.mtInk2)
            } else {
                setupScroll
            }
        }
        .task {
            if manager.openingLocalPack && !manager.isReady && !isBusy {
                _ = try? await manager.ensureLoaded()
            }
        }
    }

    private var setupScroll: some View {
        ScrollView {
            setupContent
                .frame(maxWidth: .infinity)
                .padding(.vertical, 16)
        }
        .defaultScrollAnchor(.center, for: .alignment)
        .scrollBounceBehavior(.basedOnSize)
    }

    private var setupContent: some View {
        VStack(spacing: 18) {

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
                Text("Fluid Speech Pro")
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
                    Text(buttonTitle)
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtSurface)
                        .padding(.horizontal, 30)
                        .frame(height: 50)
                        .background(Color.mtInk, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            Link("FluidVoice · Parakeet TDT v3 · Moondream Ultra · CC BY 4.0",
                 destination: URL(string: "https://huggingface.co/FluidVoice-Labs/fluid-speech-pro-coreml")!)
                .font(.caption2).foregroundStyle(Color.mtInk2)
                .multilineTextAlignment(.center)
        }
        .padding(.horizontal, 28)
    }
}
