import SwiftUI

struct OnboardingView: View {
    let onComplete: () -> Void
    @State private var page = 0
    @Environment(\.colorScheme) private var colorScheme

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.verticalSizeClass) private var verticalSizeClass
    private var compact: Bool { verticalSizeClass == .compact }
    private let slides: [OnboardingSlide] = [
        OnboardingSlide(
            title: "Your notes & AI agents.\nOne shared brain.",
            subtitle: "Claude, Hermes, Codex, and Gemini read and write the same notes you do."
        ),
        OnboardingSlide(
            title: "See what your agents write and remember.",
            subtitle: "Every agent edit is clearly signed. Keep it or revert it with a single tap."
        ),
        OnboardingSlide(
            title: "Private notes stay yours.",
            subtitle: "Keep any note in Private and it stays completely out of every agent's reach."
        ),
    ]

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                MemtwigMarkView(size: 32)
                Spacer()
                Button("Skip") {
                    Haptics.light()
                    onComplete()
                }
                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                .foregroundStyle(Color.mtInk2)
                .buttonStyle(.glass)
            }
            .padding(.horizontal, MTSpace.screen)
            .padding(.top, compact ? 4 : 12)

            TabView(selection: $page) {
                ForEach(Array(slides.enumerated()), id: \.offset) { idx, slide in
                    GeometryReader { proxy in
                        ScrollView {
                            VStack(spacing: compact ? 12 : 22) {
                                if !compact {
                                    let scale = min(1, max(0.52, proxy.size.height / 530), proxy.size.width / 340)
                                    illustration(for: idx)
                                        .dynamicTypeSize(...DynamicTypeSize.large)
                                        .scaleEffect(scale)
                                        .frame(height: 270 * scale)
                                        .padding(.horizontal, 24)
                                        .accessibilityHidden(true)
                                }
                                VStack(spacing: 12) {
                                    Text(slide.title)
                                        .font(.system(.title, design: .rounded, weight: .semibold))
                                        .foregroundStyle(Color.mtInk)
                                        .accessibilityAddTraits(.isHeader)
                                    Text(slide.subtitle)
                                        .font(.body)
                                        .foregroundStyle(Color.mtInk2)
                                        .lineSpacing(3)
                                }
                                .multilineTextAlignment(.center)
                                .fixedSize(horizontal: false, vertical: true)
                                .padding(.horizontal, 28)
                            }
                            .padding(.vertical, 12)
                            .frame(maxWidth: .infinity, minHeight: proxy.size.height)
                        }
                        .scrollBounceBehavior(.basedOnSize)
                    }
                    .tag(idx)
                }
            }
            .tabViewStyle(.page(indexDisplayMode: .never))

            VStack(spacing: compact ? 8 : 22) {
                HStack(spacing: 7) {
                    ForEach(0 ..< slides.count, id: \.self) { idx in
                        Capsule()
                            .fill(idx == page ? Color.mtInk : Color.mtInk.opacity(0.18))
                            .frame(width: idx == page ? 24 : 7, height: 7)
                            .animation(reduceMotion ? nil : .snappy(duration: 0.25), value: page)
                    }
                }

                .accessibilityElement(children: .ignore)
                .accessibilityLabel("Page \(page + 1) of \(slides.count)")
                .accessibilityAdjustableAction { direction in
                    page = min(slides.count - 1, max(0, page + (direction == .increment ? 1 : -1)))
                }

                Button {
                    Haptics.medium()
                    if page < slides.count - 1 {
                        withAnimation(reduceMotion ? nil : .snappy) { page += 1 }
                    } else {
                        onComplete()
                    }
                } label: {
                    Text(page == slides.count - 1 ? "Get started" : "Continue")
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtCTAInk)
                        .frame(maxWidth: .infinity)
                        .frame(minHeight: 48)
                }
                .buttonStyle(.glassProminent)
                .tint(Color.mtCTA)
                .padding(.horizontal, MTSpace.screen)
            }
            .padding(.bottom, compact ? 6 : 20)
        }
        .background(Color.mtCanvas.ignoresSafeArea())
    }

    @ViewBuilder
    private func illustration(for index: Int) -> some View {
        switch index {
        case 0:
            // Shared Brain: Memtwig center with real provider logos orbiting smoothly
            ZStack {
                Circle()
                    .stroke(Color.mtInk.opacity(0.08), lineWidth: 1.5)
                    .frame(width: 210, height: 210)
                Circle()
                    .stroke(Color.mtInk.opacity(0.05), lineWidth: 1.5)
                    .frame(width: 136, height: 136)

                MemtwigMarkView(size: 76)
                    .shadow(color: .black.opacity(colorScheme == .dark ? 0.35 : 0.14), radius: 18, y: 10)

                AuthorAvatar(author: .me(name: "V"), size: 46)
                    .overlay(Circle().stroke(Color.mtCanvas, lineWidth: 3))
                    .offset(x: 0, y: -104)

                AuthorAvatar(author: .agent(.claude), size: 44)
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).stroke(Color.mtCanvas, lineWidth: 3))
                    .offset(x: 96, y: -26)

                AuthorAvatar(author: .agent(.gemini), size: 44)
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).stroke(Color.mtCanvas, lineWidth: 3))
                    .offset(x: -96, y: -26)

                AuthorAvatar(author: .agent(.hermes), size: 44)
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).stroke(Color.mtCanvas, lineWidth: 3))
                    .offset(x: -66, y: 84)

                AuthorAvatar(author: .agent(.codex), size: 44)
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).stroke(Color.mtCanvas, lineWidth: 3))
                    .offset(x: 66, y: 84)
            }

        case 1:
            // Signed Agent Edits card preview
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    Text("Launch plan")
                        .font(.system(.headline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                    Spacer()
                    AvatarStack(authors: [.agent(.claude), .me(name: "V")], size: 24, ringColor: .mtSurface)
                }

                VStack(alignment: .leading, spacing: 6) {
                    RoundedRectangle(cornerRadius: 4)
                        .fill(Color.mtInk.opacity(0.14))
                        .frame(height: 9)
                    RoundedRectangle(cornerRadius: 4)
                        .fill(Color.mtInk.opacity(0.10))
                        .frame(width: 190, height: 9)
                }

                // Signed block by Claude
                VStack(alignment: .leading, spacing: 10) {
                    Text("Added TestFlight checklist and verified iOS 26 build.")
                        .font(.subheadline)
                        .foregroundStyle(Color.mtInk)
                        .fixedSize(horizontal: false, vertical: true)

                    HStack(spacing: 8) {
                        AuthorAvatar(author: .agent(.claude), size: 20)
                        Text("Claude · 2m")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(Author.Agent.claude.inkColor)
                        Spacer()
                        Text("Keep")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(Color.mtSurface)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 4)
                            .background(Color.mtInk, in: Capsule())
                    }
                }
                .padding(14)
                .background(Author.Agent.claude.softColor, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                .overlay(alignment: .leading) {
                    Capsule()
                        .fill(Author.Agent.claude.lineColor)
                        .frame(width: 3.5)
                        .padding(.vertical, 10)
                        .padding(.leading, 4)
                }
            }
            .padding(20)
            .frame(maxWidth: 310)
            .background(Color.mtSurface, in: RoundedRectangle(cornerRadius: MTRadius.card, style: .continuous))
            .mtCardShadow(colorScheme)

        default:
            // Private Vault Lock Shield
            ZStack {
                RoundedRectangle(cornerRadius: 36, style: .continuous)
                    .fill(Color.mtSurface)
                    .frame(width: 184, height: 184)
                    .mtCardShadow(colorScheme)

                VStack(spacing: 14) {
                    ZStack {
                        Circle()
                            .fill(Color.mtAmberSoft)
                            .frame(width: 78, height: 78)
                        Image(systemName: "lock.fill")
                            .font(.system(size: 34, weight: .semibold))
                            .foregroundStyle(Color.mtAmberInk)
                    }

                    Text("Private vault")
                        .font(.system(.subheadline, design: .rounded, weight: .semibold))
                        .foregroundStyle(Color.mtInk)
                }

                // Agents kept gently outside
                AuthorAvatar(author: .agent(.claude), size: 34)
                    .opacity(0.45)
                    .offset(x: -116, y: -42)
                AuthorAvatar(author: .agent(.hermes), size: 34)
                    .opacity(0.45)
                    .offset(x: 116, y: 36)
            }
        }
    }
}

private struct OnboardingSlide {
    let title: String
    let subtitle: String
}
