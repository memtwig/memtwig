import SwiftUI

struct AuthView: View {
    @Environment(AppStore.self) private var store

    @State private var email = ""
    @State private var inviteCode = ""
    @State private var magicTokenInput = ""
    @State private var step: Step = .enterEmail
    @State private var isBusy = false
    @State private var errorMessage: String?

    @State private var showAdvanced = false
    @State private var serverURLInput = MemtwigAPI.defaultBaseURL
    @State private var bearerTokenInput = ""

    enum Step {
        case enterEmail
        case verifyToken
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    VStack(spacing: 12) {
                        MemtwigMarkView(size: 72)
                        Text("Memtwig")
                            .font(.largeTitle.bold())
                        Text("La tua memoria condivisa, sempre in tasca.")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 16)
                    .listRowBackground(Color.clear)
                }

                if step == .enterEmail {
                    Section {
                        TextField("Email", text: $email)
                            .textContentType(.emailAddress)
                            .keyboardType(.emailAddress)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()

                        if store.authConfig?.signupMode == "invite_only" {
                            TextField("Codice invito (solo nuovi account)", text: $inviteCode)
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                        }
                    } footer: {
                        Text("Ti invieremo un magic link via email. Poi incolla il link o il token qui sotto per collegare il dispositivo.")
                    }

                    Section {
                        Button {
                            Task { await sendMagicLink() }
                        } label: {
                            HStack {
                                Spacer()
                                if isBusy {
                                    ProgressView()
                                } else {
                                    Text("Invia magic link")
                                        .fontWeight(.semibold)
                                }
                                Spacer()
                            }
                        }
                        .alignmentGuide(.listRowSeparatorLeading) { _ in 0 }
                        .disabled(isBusy || email.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                        Button("Ho già un link o un token") {
                            errorMessage = nil
                            step = .verifyToken
                        }
                        .frame(maxWidth: .infinity)
                        .alignmentGuide(.listRowSeparatorLeading) { _ in 0 }
                    }
                } else {
                    Section {
                        TextField("Incolla il magic link o il token", text: $magicTokenInput, axis: .vertical)
                            .lineLimit(2 ... 4)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    } header: {
                        Text("Conferma accesso")
                    } footer: {
                        Text("Apri l'email da Memtwig, copia il link del pulsante di accesso e incollalo qui.")
                    }

                    Section {
                        Button {
                            Task { await verifyMagicLink() }
                        } label: {
                            HStack {
                                Spacer()
                                if isBusy {
                                    ProgressView()
                                } else {
                                    Text("Accedi")
                                        .fontWeight(.semibold)
                                }
                                Spacer()
                            }
                        }
                        .alignmentGuide(.listRowSeparatorLeading) { _ in 0 }
                        .disabled(isBusy || magicTokenInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                        Button("Torna all'email") {
                            errorMessage = nil
                            step = .enterEmail
                        }
                        .frame(maxWidth: .infinity)
                        .alignmentGuide(.listRowSeparatorLeading) { _ in 0 }
                    }
                }

                if let errorMessage {
                    Section {
                        Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                            .foregroundStyle(.red)
                            .font(.subheadline)
                    }
                }

                Section {
                    DisclosureGroup("Opzioni server e token", isExpanded: $showAdvanced) {
                        TextField("URL server", text: $serverURLInput)
                            .keyboardType(.URL)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()

                        Button("Applica URL server") {
                            Task { await store.updateBaseURL(serverURLInput) }
                        }

                        SecureField("Token OAuth Bearer (opzionale)", text: $bearerTokenInput)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()

                        Button("Accedi con token Bearer") {
                            Task { await signInWithBearer() }
                        }
                        .disabled(isBusy || bearerTokenInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                }
            }
            .navigationBarTitleDisplayMode(.inline)
            .onAppear {
                serverURLInput = store.baseURL
            }
        }
    }

    private func sendMagicLink() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await store.api.requestMagicLink(email: email, inviteCode: inviteCode.isEmpty ? nil : inviteCode)
            step = .verifyToken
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
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func signInWithBearer() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            await store.updateBaseURL(serverURLInput)
            await store.api.setBearerToken(bearerTokenInput)
            try await store.completeLogin()
        } catch {
            await store.api.clearCredentials()
            errorMessage = error.localizedDescription
        }
    }
}
