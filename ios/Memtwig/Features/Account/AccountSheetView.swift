import SwiftUI

struct AccountSheetView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var copyID: UUID?
    @State private var agentCounts: [Author.Agent: Int] = [:]
    @State private var signingOut = false
    @State private var showLogoutConfirm = false

    private let roster: [(Author.Agent, String)] = [
        (.claude, "Claude Code & Desktop"),
        (.hermes, "Hermes Agent"),
        (.gemini, "Gemini / Antigravity"),
        (.codex, "Codex CLI"),
        (.curator, "Nightly Curator"),
    ]

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 22) {
                    // User Header
                    VStack(spacing: 10) {
                        AuthorAvatar(author: .me(name: store.userName), size: 64)
                        Text(store.userName)
                            .multilineTextAlignment(.center)
                            .font(.system(.title2, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtInk)
                        if let me = store.me {
                            Text("\(me.tenant.plan.capitalized) plan · \(store.notes.count) \(store.notes.count == 1 ? "note" : "notes")")
                                .font(.subheadline)
                                .foregroundStyle(Color.mtInk2)
                        }
                    }
                    .padding(.top, 12)

                    // Your Agents Roster (with real provider logos)
                    VStack(alignment: .leading, spacing: 10) {
                        Text("Agents")
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtInk2)
                            .padding(.horizontal, 6)

                        VStack(spacing: 0) {
                            ForEach(Array(roster.enumerated()), id: \.element.0) { idx, entry in
                                let (agent, desc) = entry
                                let touchedCount = agentCounts[agent, default: 0]
                                HStack(spacing: 12) {
                                    AuthorAvatar(author: .agent(agent), size: 34)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(agent.displayName)
                                            .font(.system(.body, design: .rounded, weight: .semibold))
                                            .foregroundStyle(Color.mtInk)
                                        Text(touchedCount > 0 ? "\(touchedCount) recent \(touchedCount == 1 ? "note" : "notes")" : desc)
                                            .font(.caption)
                                            .foregroundStyle(Color.mtInk2)
                                    }
                                    Spacer()
                                }
                                .padding(.horizontal, 16)
                                .padding(.vertical, 12)
                                .accessibilityElement(children: .combine)

                                if idx < roster.count - 1 {
                                    Divider().padding(.leading, 62)
                                }
                            }
                        }
                        .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                        .mtCardShadow(colorScheme)
                    }

                    // Storage + MCP Connection
                    if let me = store.me {
                        VStack(spacing: 12) {
                            if let storage = me.storage, storage.maxBytes > 0 {
                                let ratio = max(0, min(1, Double(storage.usedBytes) / Double(storage.maxBytes)))
                                VStack(alignment: .leading, spacing: 8) {
                                    HStack {
                                        Text("Vault storage")
                                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                            .foregroundStyle(Color.mtInk)
                                        Spacer()
                                        Text("\(ByteCountFormatter.string(fromByteCount: storage.usedBytes, countStyle: .file)) of \(ByteCountFormatter.string(fromByteCount: storage.maxBytes, countStyle: .file))")
                                            .font(.caption.monospacedDigit())
                                            .foregroundStyle(Color.mtInk2)
                                    }
                                    ProgressView(value: ratio)
                                        .accessibilityLabel("Vault storage")
                                        .tint(Color.mtCTA)
                                }
                                .padding(16)
                                .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                                .mtCardShadow(colorScheme)
                            }

                            if let mcpURL = me.mcpURL, !mcpURL.isEmpty {
                                VStack(alignment: .leading, spacing: 10) {
                                    Text("MCP endpoint")
                                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtInk)
                                    Text(mcpURL)
                                        .font(.caption.monospaced())
                                        .foregroundStyle(Color.mtInk2)
                                        .textSelection(.enabled)
                                        .privacySensitive()
                                    Button {
                                        Haptics.light()
                                        UIPasteboard.general.string = mcpURL
                                        copyID = UUID()
                                        AccessibilityNotification.Announcement("MCP URL copied").post()
                                    } label: {
                                        Label(copyID != nil ? "Copied" : "Copy MCP URL", systemImage: copyID != nil ? "checkmark" : "doc.on.doc")
                                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                            .foregroundStyle(Color.mtAmberInk)
                                            .frame(minHeight: 44)
                                            .contentShape(Rectangle())
                                            .animation(reduceMotion ? nil : .snappy, value: copyID != nil)
                                    }
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(16)
                                .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                                .mtCardShadow(colorScheme)
                            }
                        }
                    }

                    Button(role: .destructive) {
                        showLogoutConfirm = true
                    } label: {
                        Text("Sign out")
                            .font(.system(.headline, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtRemove)
                            .frame(maxWidth: .infinity)
                            .frame(minHeight: 50)
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, MTSpace.cardInset)
                .padding(.bottom, 32)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .task(id: store.notes) {
                let notes = store.notes
                let counts = await Self.countAgents(in: notes)
                if !Task.isCancelled { agentCounts = counts }
            }
            .task(id: copyID) {
                guard let id = copyID else { return }
                do { try await Task.sleep(for: .seconds(2)) } catch { return }
                if copyID == id { copyID = nil }
            }
            .navigationTitle("Account")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .disabled(signingOut)
            .interactiveDismissDisabled(signingOut)
            .confirmationDialog("Sign out of Orbit Atlas?", isPresented: $showLogoutConfirm, titleVisibility: .visible) {
                Button("Sign out", role: .destructive) {
                    guard !signingOut else { return }
                    signingOut = true
                    Task {
                        await store.signOut()
                    }
                }
                Button("Cancel", role: .cancel) {}
            } message: {
                if store.meetingRecorder.isActiveInBackground {
                    Text("Signing out will stop your meeting. Finish and save it first to keep the transcript.")
                } else {
                    Text("You’ll need to sign in again to open this vault.")
                }
            }
        }
        .presentationDetents([.medium, .large])
    }

    @concurrent private static func countAgents(in notes: [NoteSummary]) async -> [Author.Agent: Int] {
        var result: [Author.Agent: Int] = [:]
        for note in notes {
            if Task.isCancelled { break }
            for agent in AuthorInference.allAgents(in: note.excerpt) {
                result[agent, default: 0] += 1
            }
        }
        return result
    }
}
