import SwiftUI

struct AuthView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openURL) private var openURL

    let onShowOnboarding: () -> Void

    @State private var email = ""
    @State private var inviteCode = ""
    @State private var magicTokenInput = ""
    @State private var step: Step = .enterEmail
    @State private var isBusy = false
    @State private var errorMessage: String?
    @State private var showingSelfHosted = false

    enum Step {
        case enterEmail
        case checkInbox
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 26) {
                    VStack(spacing: 14) {
                        MemtwigMarkView(size: 64)
                            .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.12), radius: 14, y: 6)

                        Text(step == .enterEmail ? "Sign in to Memtwig" : "Check your inbox")
                            .font(.system(size: 30, weight: .semibold, design: .rounded))
                            .foregroundStyle(Color.mtInk)
                            .multilineTextAlignment(.center)

                        Text(step == .enterEmail
                             ? "We'll email you a sign-in link instead of a password."
                             : "We sent a link to \(email.isEmpty ? "your email" : email).")
                            .font(.subheadline)
                            .foregroundStyle(Color.mtInk2)
                            .multilineTextAlignment(.center)
                    }
                    .padding(.top, 28)
                    .padding(.horizontal, MTSpace.screen)

                    if step == .enterEmail {
                        VStack(spacing: 12) {
                            VStack(spacing: 0) {
                                TextField("you@example.com", text: $email)
                                    .textContentType(.username)
                                    .keyboardType(.emailAddress)
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                    .padding(.horizontal, 18)
                                    .frame(height: 54)

                                if store.authConfig?.signupMode == "invite_only" {
                                    Divider().padding(.leading, 18)
                                    TextField("Invite code (new accounts)", text: $inviteCode)
                                        .textInputAutocapitalization(.never)
                                        .autocorrectionDisabled()
                                        .padding(.horizontal, 18)
                                        .frame(height: 54)
                                }
                            }
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                            .mtCardShadow(colorScheme)

                            Button {
                                Haptics.medium()
                                Task { await sendMagicLink() }
                            } label: {
                                HStack {
                                    if isBusy {
                                        ProgressView().tint(Color.mtCTAInk)
                                    } else {
                                        Text("Email me a sign-in link")
                                            .font(.system(.headline, design: .rounded, weight: .semibold))
                                    }
                                }
                                .foregroundStyle(Color.mtCTAInk)
                                .frame(maxWidth: .infinity)
                                .frame(height: 52)
                            }
                            .buttonStyle(.glassProminent)
                            .tint(Color.mtCTA)
                            .disabled(isBusy || email.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                            Button {
                                errorMessage = nil
                                withAnimation(.snappy) { step = .checkInbox }
                            } label: {
                                Text("I already have a link or token")
                                    .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(Color.mtInk2)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 46)
                            }
                            .buttonStyle(.glass)
                        }
                        .padding(.horizontal, MTSpace.cardInset)
                    } else {
                        VStack(spacing: 12) {
                            Button {
                                if let mailURL = URL(string: "message://") {
                                    openURL(mailURL)
                                }
                            } label: {
                                Label("Open Mail", systemImage: "envelope.open")
                                    .font(.system(.headline, design: .rounded, weight: .semibold))
                                    .foregroundStyle(Color.mtCTAInk)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 52)
                            }
                            .buttonStyle(.glassProminent)
                            .tint(Color.mtCTA)

                            VStack(alignment: .leading, spacing: 8) {
                                Text("Paste your sign-in link or token")
                                    .font(.caption.weight(.medium))
                                    .foregroundStyle(Color.mtInk2)
                                TextField("https://app.memtwig.com/...", text: $magicTokenInput, axis: .vertical)
                                    .lineLimit(2 ... 4)
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                            }
                            .padding(18)
                            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
                            .mtCardShadow(colorScheme)

                            Button {
                                Haptics.medium()
                                Task { await verifyMagicLink() }
                            } label: {
                                HStack {
                                    if isBusy {
                                        ProgressView()
                                    } else {
                                        Text("Continue")
                                            .font(.system(.headline, design: .rounded, weight: .semibold))
                                    }
                                }
                                .foregroundStyle(Color.mtInk)
                                .frame(maxWidth: .infinity)
                                .frame(height: 48)
                            }
                            .buttonStyle(.glass)
                            .disabled(isBusy || magicTokenInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                            Button("Use a different email") {
                                errorMessage = nil
                                withAnimation(.snappy) { step = .enterEmail }
                            }
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(Color.mtInk2)
                            .padding(.top, 4)
                        }
                        .padding(.horizontal, MTSpace.cardInset)
                    }

                    if let errorMessage {
                        Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                            .font(.subheadline)
                            .foregroundStyle(Color.mtRemove)
                            .padding(.horizontal, MTSpace.screen)
                            .multilineTextAlignment(.center)
                    }

                    Button {
                        showingSelfHosted = true
                    } label: {
                        Text("Self-hosting? Connect a server")
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(Color.mtInk3)
                    }
                    .padding(.top, 12)
                }
                .padding(.bottom, 32)
            }
            .background(Color.mtCanvas.ignoresSafeArea())
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        onShowOnboarding()
                    } label: {
                        Image(systemName: "chevron.left")
                            .foregroundStyle(Color.mtInk2)
                    }
                    .accessibilityLabel("Back to onboarding")
                }
            }
            .sheet(isPresented: $showingSelfHosted) {
                SelfHostedSheet()
            }
        }
    }

    private func sendMagicLink() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await store.api.requestMagicLink(email: email, inviteCode: inviteCode.isEmpty ? nil : inviteCode)
            withAnimation(.snappy) { step = .checkInbox }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func verifyMagicLink() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await store.api.verifyMagicLink(tokenOrURL: magicTokenInput)
            try await store.completeLogin()
            Haptics.success()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

private struct SelfHostedSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    @State private var serverURL = ""
    @State private var bearerToken = ""
    @State private var isBusy = false
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            Form {
                Section("Server") {
                    TextField("https://app.memtwig.com", text: $serverURL)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
                Section("Optional OAuth Bearer token") {
                    SecureField("Bearer token", text: $bearerToken)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
                if let errorMessage {
                    Section {
                        Text(errorMessage).foregroundStyle(Color.mtRemove)
                    }
                }
            }
            .navigationTitle("Connect a server")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        Task { await apply() }
                    }
                    .fontWeight(.semibold)
                    .disabled(isBusy)
                }
            }
            .onAppear { serverURL = store.baseURL }
        }
        .presentationDetents([.medium])
    }

    private func apply() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        await store.updateBaseURL(serverURL)
        let tok = bearerToken.trimmingCharacters(in: .whitespacesAndNewlines)
        if !tok.isEmpty {
            await store.api.setBearerToken(tok)
            do {
                try await store.completeLogin()
                dismiss()
            } catch {
                await store.api.clearCredentials()
                errorMessage = error.localizedDescription
            }
        } else {
            dismiss()
        }
    }
}
