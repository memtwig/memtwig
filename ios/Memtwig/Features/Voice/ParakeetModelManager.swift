import FluidAudio
import Foundation
import Observation
import SwiftUI

/// Manages one-time download & Neural Engine loading of NVIDIA Parakeet TDT 0.6B v3
/// (multilingual EN/IT + 23 languages, 100% offline on-device via FluidAudio CoreML).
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

    var isReady: Bool {
        loadedModels != nil
    }

    var isCachedOnDisk: Bool {
        let dir = AsrModels.defaultCacheDirectory(for: .v3)
        return AsrModels.modelsExist(at: dir, version: .v3)
    }

    private init() {
        if isCachedOnDisk {
            status = .downloading(progress: 0.92, stage: "Ready on device")
        }
    }

    /// Ensures Parakeet v3 is downloaded & loaded in memory, publishing smooth progress updates.
    @discardableResult
    func ensureLoaded() async throws -> AsrModels {
        if let loadedModels {
            status = .ready
            return loadedModels
        }
        if let existing = loadTask {
            return try await existing.value
        }

        let cached = isCachedOnDisk
        status = .downloading(
            progress: cached ? 0.65 : 0.03,
            stage: cached ? "Warming up Neural Engine…" : "Connecting to model hub…"
        )

        let task = Task<AsrModels, Error> {
            let models = try await AsrModels.downloadAndLoad(version: .v3) { [weak self] progress in
                let fraction = max(0.02, min(0.99, progress.fractionCompleted))
                let stage: String = fraction < 0.55
                    ? "Downloading Parakeet v3…"
                    : "Optimizing for Neural Engine…"
                Task { @MainActor [weak self] in
                    self?.status = .downloading(progress: fraction, stage: stage)
                }
            }
            return models
        }
        loadTask = task

        do {
            let models = try await task.value
            loadedModels = models
            loadTask = nil
            status = .ready
            Haptics.success()
            return models
        } catch {
            loadTask = nil
            let msg = error.localizedDescription
            status = .failed(msg)
            throw error
        }
    }
}

/// Airy Gen Z Memtwig card for the one-time Parakeet v3 on-device model download.
struct ParakeetDownloadCard: View {
    let manager: ParakeetModelManager
    let onReady: () -> Void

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

    private var stageText: String {
        switch manager.status {
        case .notDownloaded:
            return "Download once (~480 MB) for fast, private transcription in English & Italian — completely offline."
        case let .downloading(_, stage):
            return stage
        case .ready:
            return "Ready on Neural Engine."
        case let .failed(msg):
            return msg
        }
    }

    var body: some View {
        VStack(spacing: 24) {
            Spacer()

            ZStack {
                Circle()
                    .stroke(Color.mtInk.opacity(0.08), lineWidth: 6)
                    .frame(width: 96, height: 96)

                if isBusy {
                    Circle()
                        .trim(from: 0, to: CGFloat(progressValue))
                        .stroke(
                            Color.mtAmberInk,
                            style: StrokeStyle(lineWidth: 6, lineCap: .round)
                        )
                        .frame(width: 96, height: 96)
                        .rotationEffect(.degrees(-90))
                        .animation(.easeOut(duration: 0.25), value: progressValue)

                    Text("\(Int((progressValue * 100).rounded()))%")
                        .font(.system(.title3, design: .rounded, weight: .bold))
                        .monospacedDigit()
                        .foregroundStyle(Color.mtInk)
                } else {
                    Circle()
                        .fill(Color.mtAmberInk.opacity(colorScheme == .dark ? 0.16 : 0.14))
                        .frame(width: 82, height: 82)

                    Image(systemName: "waveform.and.mic")
                        .font(.system(size: 30, weight: .semibold))
                        .foregroundStyle(Color.mtAmberInk)
                }
            }

            VStack(spacing: 8) {
                HStack(spacing: 6) {
                    Text("Parakeet v3")
                        .font(.system(.title2, design: .rounded, weight: .bold))
                        .foregroundStyle(Color.mtInk)

                    Text("ON-DEVICE")
                        .font(.system(size: 10, weight: .bold, design: .rounded))
                        .tracking(0.6)
                        .foregroundStyle(Color.mtAmberInk)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(Color.mtAmberInk.opacity(0.14), in: Capsule())
                }

                Text(stageText)
                    .font(.system(.subheadline, design: .rounded))
                    .foregroundStyle(Color.mtInk2)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 300)
                    .animation(.easeInOut(duration: 0.2), value: stageText)
            }

            if isBusy {
                VStack(spacing: 8) {
                    ProgressView(value: progressValue)
                        .tint(Color.mtAmberInk)
                        .frame(maxWidth: 240)
                    Text("Runs locally on Apple Neural Engine")
                        .font(.system(.caption, design: .rounded))
                        .foregroundStyle(Color.mtInk3)
                }
            } else {
                Button {
                    Haptics.medium()
                    Task {
                        if (try? await manager.ensureLoaded()) != nil {
                            onReady()
                        }
                    }
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: manager.isCachedOnDisk ? "bolt.fill" : "arrow.down.circle.fill")
                            .font(.system(size: 15, weight: .semibold))
                        Text(manager.isCachedOnDisk ? "Load Parakeet" : "Download Model")
                            .font(.system(.headline, design: .rounded, weight: .semibold))
                    }
                    .foregroundStyle(Color.mtSurface)
                    .padding(.horizontal, 26)
                    .frame(height: 50)
                    .background(Color.mtInk, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            Spacer()
        }
        .padding(.horizontal, 28)
        .task {
            // Auto-warm seamlessly if the model is already cached on disk
            if manager.isCachedOnDisk && !manager.isReady {
                if (try? await manager.ensureLoaded()) != nil {
                    onReady()
                }
            }
        }
    }
}
