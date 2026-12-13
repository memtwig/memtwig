import SwiftUI

struct AccountSheetView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme

    @State private var copiedMCP = false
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
                            .font(.system(size: 22, weight: .semibold, design: .rounded))
                            .foregroundStyle(Color.mtInk)
                        if let me = store.me {
                            Text("\(me.tenant.plan.capitalized) plan · \(store.notes.count) notes")
                                .font(.subheadline)
                                .foregroundStyle(Color.mtInk2)
                        }
                    }
                    .padding(.top, 12)

                    // Your Agents Roster (with real provider logos)
                    VStack(alignment: .leading, spacing: 10) {
                        Text("Your agents")
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .foregroundStyle(Color.mtInk2)
                            .padding(.horizontal, 6)

                        VStack(spacing: 0) {
                            ForEach(Array(roster.enumerated()), id: \.element.0) { idx, entry in
                                let (agent, desc) = entry
                                let touchedCount = store.notes.filter {
                                    AuthorInference.primaryAgent(in: $0.excerpt) == agent
                                }.count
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
                                let ratio = min(1.0, Double(storage.usedBytes) / Double(storage.maxBytes))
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
                                    Button {
                                        Haptics.light()
                                        UIPasteboard.general.string = mcpURL
                                        withAnimation { copiedMCP = true }
                                        Task {
                                            try? await Task.sleep(for: .seconds(2))
                                            withAnimation { copiedMCP = false }
                                        }
                                    } label: {
                                        Label(copiedMCP ? "Copied" : "Copy MCP URL", systemImage: copiedMCP ? "checkmark" : "doc.on.doc")
                                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                            .foregroundStyle(Color.mtAmberInk)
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
                            .frame(height: 50)
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, MTSpace.cardInset)
                .padding(.bottom, 32)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .navigationTitle("Account")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .confirmationDialog("Sign out of Memtwig?", isPresented: $showLogoutConfirm, titleVisibility: .visible) {
                Button("Sign out", role: .destructive) {
                    Task {
                        await store.signOut()
                        dismiss()
                    }
                }
                Button("Cancel", role: .cancel) {}
            }
        }
        .presentationDetents([.medium, .large])
    }
}
