import SwiftUI

struct AuthView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openURL) private var openURL

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState private var focused: Field?
    private enum Field { case email, invite, token }

    let onShowOnboarding: () -> Void

    @State private var email = ""
    @State private var inviteCode = ""
    @State private var magicTokenInput = ""
    @State private var sentEmail: String?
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
            ScrollViewReader { reader in
                ScrollView {
                    VStack(spacing: 26) {
                        VStack(spacing: 14) {
                            MemtwigMarkView(size: 64)
                                .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.12), radius: 14, y: 6)

                            Text(step == .enterEmail ? "Sign in to Orbit Atlas" : sentEmail == nil ? "Use a sign-in link" : "Check your inbox")
                                .font(.system(.title, design: .rounded, weight: .semibold))
                                .accessibilityAddTraits(.isHeader)
                                .foregroundStyle(Color.mtInk)
                                .multilineTextAlignment(.center)

                            Text(step == .enterEmail
                                 ? "We'll email you a sign-in link instead of a password."
                                 : sentEmail.map { "We sent a link to \($0)." } ?? "Paste the link or token from your email below.")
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
                                        .focused($focused, equals: .email)
                                        .accessibilityLabel("Email address")
                                        .submitLabel(store.authConfig?.signupMode == "invite_only" ? .next : .send)
                                        .onSubmit {
                                            if store.authConfig?.signupMode == "invite_only" { focused = .invite }
                                            else { Task { await sendMagicLink() } }
                                        }
                                        .textContentType(.username)
                                        .keyboardType(.emailAddress)
                                        .textInputAutocapitalization(.never)
                                        .autocorrectionDisabled()
                                        .padding(.horizontal, 18)
                                        .frame(minHeight: 54)

                                    if store.authConfig?.signupMode == "invite_only" {
                                        Divider().padding(.leading, 18)
                                        TextField("Invite code (new accounts)", text: $inviteCode)
                                            .focused($focused, equals: .invite)
                                            .submitLabel(.send)
                                            .onSubmit { Task { await sendMagicLink() } }
                                            .textInputAutocapitalization(.never)
                                            .autocorrectionDisabled()
                                            .padding(.horizontal, 18)
                                            .frame(minHeight: 54)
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
                                    .frame(minHeight: 52)
                                }
                                .buttonStyle(.glassProminent)
                                .tint(Color.mtCTA)
                                .disabled(isBusy || email.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                                Button {
                                    errorMessage = nil
                                    sentEmail = nil
                                    withAnimation(reduceMotion ? nil : .snappy) { step = .checkInbox }
                                    focused = .token
                                } label: {
                                    Text("I already have a link or token")
                                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtInk2)
                                        .frame(maxWidth: .infinity)
                                        .frame(minHeight: 46)
                                }
                                .buttonStyle(.glass)
                            }
                            .padding(.horizontal, MTSpace.cardInset)
                        } else {
                            VStack(spacing: 12) {
                                Button {
                                    if let mailURL = URL(string: "message://") {
                                        openURL(mailURL) { accepted in
                                            if !accepted {
                                                errorMessage = "Open your email app and paste the sign-in link here."
                                                focused = .token
                                            }
                                        }
                                    }
                                } label: {
                                    Label("Open Mail", systemImage: "envelope.open")
                                        .font(.system(.headline, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtCTAInk)
                                        .frame(maxWidth: .infinity)
                                        .frame(minHeight: 52)
                                }
                                .buttonStyle(.glassProminent)
                                .tint(Color.mtCTA)

                                VStack(alignment: .leading, spacing: 8) {
                                    Text("Paste your sign-in link or token")
                                        .font(.caption.weight(.medium))
                                        .foregroundStyle(Color.mtInk2)
                                    TextField("https://app.memtwig.com/...", text: $magicTokenInput, axis: .vertical)
                                        .focused($focused, equals: .token)
                                        .accessibilityLabel("Sign-in link or token")
                                        .privacySensitive()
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
                                    .frame(minHeight: 48)
                                }
                                .buttonStyle(.glass)
                                .disabled(isBusy || magicTokenInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                                Button("Use a different email") {
                                    errorMessage = nil
                                    magicTokenInput = ""
                                    withAnimation(reduceMotion ? nil : .snappy) { step = .enterEmail }
                                    focused = .email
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
                                .id("auth-error")
                        }

                        Button {
                            showingSelfHosted = true
                        } label: {
                            Text("Self-hosting? Connect a server")
                                .font(.footnote.weight(.medium))
                                .foregroundStyle(Color.mtInk3)
                        }
                        .frame(minHeight: 44)
                    }
                    .padding(.bottom, 32)
                }
                .scrollDismissesKeyboard(.interactively)
                .onChange(of: errorMessage) { _, message in
                    guard let message else { return }
                    reader.scrollTo("auth-error", anchor: .center)
                    AccessibilityNotification.Announcement(message).post()
                }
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
                    .disabled(isBusy)
                }
            }
            .disabled(isBusy)
            .onChange(of: store.baseURL) {
                magicTokenInput = ""
                inviteCode = ""
                sentEmail = nil
                errorMessage = nil
                step = .enterEmail
            }
            .sheet(isPresented: $showingSelfHosted) {
                SelfHostedSheet()
            }
        }
    }

    private func sendMagicLink() async {
        let address = email.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !isBusy, !address.isEmpty else { return }
        focused = nil
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await store.api.requestMagicLink(email: address, inviteCode: inviteCode.isEmpty ? nil : inviteCode)
            guard !Task.isCancelled, store.authState == .signedOut else { return }
            sentEmail = address
            withAnimation(reduceMotion ? nil : .snappy) { step = .checkInbox }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func verifyMagicLink() async {
        guard !isBusy, !magicTokenInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        focused = nil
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
            .disabled(isBusy)
            .navigationTitle("Connect a server")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }.disabled(isBusy)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(isBusy ? "Connecting…" : "Save") {
                        Task { await apply() }
                    }
                    .fontWeight(.semibold)
                    .disabled(isBusy)
                }
            }
            .onAppear { serverURL = store.baseURL }
        }
        .presentationDetents([.medium, .large])
        .interactiveDismissDisabled(isBusy)
    }

    private func apply() async {
        guard !isBusy else { return }
        let address = serverURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let components = URLComponents(string: address),
              ["http", "https"].contains(components.scheme?.lowercased() ?? ""),
              components.host?.isEmpty == false,
              components.user == nil, components.password == nil,
              components.fragment == nil, components.query == nil, components.url != nil else {
            errorMessage = "Enter a full server address, such as https://app.memtwig.com."
            return
        }
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        await store.updateBaseURL(address)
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
