import SwiftUI

struct ProfileSheetView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    @State private var copiedMCP = false
    @State private var showLogoutConfirm = false

    var body: some View {
        NavigationStack {
            List {
                if let me = store.me {
                    Section("Account") {
                        LabeledContent("Email", value: me.user.email)
                        LabeledContent("Vault", value: me.tenant.slug)
                        LabeledContent("Piano", value: "\(me.tenant.plan) (\(me.tenant.status))")
                    }

                    if let storage = me.storage, storage.maxBytes > 0 {
                        Section("Spazio vault") {
                            let ratio = min(1.0, Double(storage.usedBytes) / Double(storage.maxBytes))
                            VStack(alignment: .leading, spacing: 8) {
                                ProgressView(value: ratio)
                                HStack {
                                    Text(ByteCountFormatter.string(fromByteCount: storage.usedBytes, countStyle: .file))
                                    Spacer()
                                    Text(ByteCountFormatter.string(fromByteCount: storage.maxBytes, countStyle: .file))
                                }
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(.secondary)
                            }
                            .padding(.vertical, 4)
                        }
                    }

                    if let mcpURL = me.mcpURL, !mcpURL.isEmpty {
                        Section("Connessione MCP") {
                            Text(mcpURL)
                                .font(.footnote.monospaced())
                                .textSelection(.enabled)
                            Button {
                                UIPasteboard.general.string = mcpURL
                                copiedMCP = true
                            } label: {
                                Label(copiedMCP ? "Copiato" : "Copia URL MCP", systemImage: copiedMCP ? "checkmark" : "doc.on.doc")
                            }
                        }
                    }
                }

                Section("Server") {
                    LabeledContent("Endpoint", value: store.baseURL)
                }

                Section {
                    Button(role: .destructive) {
                        showLogoutConfirm = true
                    } label: {
                        Label("Esci dall'account", systemImage: "rectangle.portrait.and.arrow.right")
                    }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle("Account")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Fine") { dismiss() }
                }
            }
            .confirmationDialog("Vuoi uscire da Memtwig?", isPresented: $showLogoutConfirm, titleVisibility: .visible) {
                Button("Esci", role: .destructive) {
                    Task {
                        await store.signOut()
                        dismiss()
                    }
                }
                Button("Annulla", role: .cancel) {}
            }
        }
    }
}
