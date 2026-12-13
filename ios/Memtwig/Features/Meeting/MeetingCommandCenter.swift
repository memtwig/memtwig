import Foundation
import CoreFoundation

/// Darwin notifications carry no payload. Only an intent for the current
/// meeting can enqueue work. A notification alone cannot start recording.
@MainActor
final class MeetingCommandCenter {
    static let shared = MeetingCommandCenter()
    private let name = "com.memtwig.app.meeting.command" as CFString
    private var pending: [() -> Void] = []

    private init() {
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), nil,
            { _, _, _, _, _ in
                Task { @MainActor in MeetingCommandCenter.shared.drain() }
            }, name, nil, .deliverImmediately)
    }

    func submit(_ action: @escaping @MainActor () async -> Void) async {
        await withCheckedContinuation { continuation in
            pending.append {
                Task { @MainActor in
                    await action()
                    continuation.resume()
                }
            }
            CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(),
                                                 CFNotificationName(rawValue: name), nil, nil, true)
            // Darwin can coalesce or defer notifications during suspension.
            Task { @MainActor in
                try? await Task.sleep(for: .milliseconds(150))
                drain()
            }
        }
    }

    private func drain() {
        let actions = pending
        pending.removeAll()
        for action in actions { action() }
    }
}
