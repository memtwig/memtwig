import SwiftUI

// MARK: - Author Identity & Provider Logos

enum Author: Hashable, Sendable, Identifiable {
    case me(name: String)
    case agent(Agent)

    enum Agent: String, Hashable, Sendable, CaseIterable {
        case claude
        case hermes
        case codex
        case gemini
        case curator
        case other

        var displayName: String {
            switch self {
            case .claude: return "Claude"
            case .hermes: return "Hermes"
            case .codex: return "Codex"
            case .gemini: return "Gemini"
            case .curator: return "Curator"
            case .other: return "Agent"
            }
        }

        var gradientColors: [Color] {
            switch self {
            case .claude: return [Color(hex: 0xE28C68), Color(hex: 0xC25A38)]
            case .hermes: return [Color(hex: 0x4FAE97), Color(hex: 0x247763)]
            case .codex: return [Color(hex: 0x6C788E), Color(hex: 0x384252)]
            case .gemini: return [Color(hex: 0x7C8FF8), Color(hex: 0x4A5FDB)]
            case .curator: return [Color(hex: 0xECAE66), Color(hex: 0xC9792A)]
            case .other: return [Color(hex: 0x7A8394), Color(hex: 0x4E5666)]
            }
        }

        var lineColor: Color {
            switch self {
            case .claude: return Color(light: 0xD97757, dark: 0xE08A66)
            case .hermes: return Color(light: 0x3E9A85, dark: 0x4FB39B)
            case .codex: return Color(light: 0x5E6A80, dark: 0x8693A8)
            case .gemini: return Color(light: 0x6276EE, dark: 0x7D8FF5)
            case .curator: return Color(light: 0xE0973F, dark: 0xE8A962)
            case .other: return Color.mtInk3
            }
        }

        var softColor: Color {
            switch self {
            case .claude: return Color(light: 0xD97757, dark: 0xE08A66, lightAlpha: 0.08, darkAlpha: 0.11)
            case .hermes: return Color(light: 0x3E9A85, dark: 0x4FB39B, lightAlpha: 0.08, darkAlpha: 0.11)
            case .codex: return Color(light: 0x5E6A80, dark: 0x8693A8, lightAlpha: 0.08, darkAlpha: 0.12)
            case .gemini: return Color(light: 0x6276EE, dark: 0x7D8FF5, lightAlpha: 0.08, darkAlpha: 0.12)
            case .curator: return Color(light: 0xE0973F, dark: 0xE8A962, lightAlpha: 0.09, darkAlpha: 0.11)
            case .other: return Color.mtPill
            }
        }

        var inkColor: Color {
            switch self {
            case .claude: return Color(light: 0xA4492B, dark: 0xF2A88B)
            case .hermes: return Color(light: 0x2B6E5F, dark: 0x86D1BE)
            case .codex: return Color(light: 0x3C4656, dark: 0xC4CBD7)
            case .gemini: return Color(light: 0x3F55C9, dark: 0xAAB7FF)
            case .curator: return Color(light: 0x8F5212, dark: 0xF0BF7E)
            case .other: return Color.mtInk2
            }
        }

        static func match(_ raw: String) -> Agent? {
            let low = raw.lowercased()
            if low.contains("claude") || low.contains("anthropic") { return .claude }
            if low.contains("hermes") || low.contains("nyx") { return .hermes }
            if low.contains("codex") || low.contains("openai") || low.contains("chatgpt") || low.contains("gpt") { return .codex }
            if low.contains("gemini") || low.contains("agy") || low.contains("antigravity") || low.contains("google") { return .gemini }
            if low.contains("curator") { return .curator }
            if low.contains("tess") || low.contains("t3") || low.contains("vise") || low.contains("openbot") || low.contains("agent") || low.contains("mcp") {
                return .other
            }
            return nil
        }
    }

    var id: String {
        switch self {
        case let .me(name): return "me:\(name)"
        case let .agent(a): return "agent:\(a.rawValue)"
        }
    }

    var isPerson: Bool {
        if case .me = self { return true }
        return false
    }

    var displayName: String {
        switch self {
        case .me: return "You"
        case let .agent(a): return a.displayName
        }
    }

    var initial: String {
        switch self {
        case let .me(name):
            return String(name.trimmingCharacters(in: .whitespacesAndNewlines).prefix(1)).uppercased().ifEmpty("Y")
        case let .agent(a):
            return String(a.displayName.prefix(1)).uppercased()
        }
    }

    var lineColor: Color {
        switch self {
        case .me: return .mtInk
        case let .agent(a): return a.lineColor
        }
    }

    var softColor: Color {
        switch self {
        case .me: return .mtPill
        case let .agent(a): return a.softColor
        }
    }

    var inkColor: Color {
        switch self {
        case .me: return .mtInk
        case let .agent(a): return a.inkColor
        }
    }
}

private extension String {
    func ifEmpty(_ fallback: String) -> String { isEmpty ? fallback : self }
}

// MARK: - Provider Vector Logo Marks

struct ProviderLogoGlyph: View {
    let agent: Author.Agent
    let size: CGFloat

    var body: some View {
        switch agent {
        case .claude:
            // Anthropic / Claude starburst rays
            Canvas { ctx, sz in
                let c = CGPoint(x: sz.width / 2, y: sz.height / 2)
                let outer = min(sz.width, sz.height) * 0.45
                let inner = outer * 0.22
                let rays = 10
                for i in 0 ..< rays {
                    let angle = (Double(i) / Double(rays)) * .pi * 2 - .pi / 2
                    var p = Path()
                    p.move(to: CGPoint(x: c.x + cos(angle) * inner, y: c.y + sin(angle) * inner))
                    p.addLine(to: CGPoint(x: c.x + cos(angle) * outer, y: c.y + sin(angle) * outer))
                    ctx.stroke(
                        p,
                        with: .color(.white),
                        style: StrokeStyle(lineWidth: max(1.4, sz.width * 0.115), lineCap: .round)
                    )
                }
            }
            .frame(width: size, height: size)

        case .gemini:
            // Google Gemini 4-point concave sparkle star
            Canvas { ctx, sz in
                let w = sz.width
                let h = sz.height
                let cx = w / 2
                let cy = h / 2
                let r = min(w, h) * 0.46
                var p = Path()
                p.move(to: CGPoint(x: cx, y: cy - r))
                p.addQuadCurve(to: CGPoint(x: cx + r, y: cy), control: CGPoint(x: cx + r * 0.14, y: cy - r * 0.14))
                p.addQuadCurve(to: CGPoint(x: cx, y: cy + r), control: CGPoint(x: cx + r * 0.14, y: cy + r * 0.14))
                p.addQuadCurve(to: CGPoint(x: cx - r, y: cy), control: CGPoint(x: cx - r * 0.14, y: cy + r * 0.14))
                p.addQuadCurve(to: CGPoint(x: cx, y: cy - r), control: CGPoint(x: cx - r * 0.14, y: cy - r * 0.14))
                p.closeSubpath()
                ctx.fill(p, with: .color(.white))
            }
            .frame(width: size, height: size)

        case .codex:
            // OpenAI hexagonal blossom knot
            Canvas { ctx, sz in
                let c = CGPoint(x: sz.width / 2, y: sz.height / 2)
                let r = min(sz.width, sz.height) * 0.25
                let offset = r * 0.85
                let lw = max(1.2, sz.width * 0.09)
                for i in 0 ..< 6 {
                    let a = (Double(i) / 6.0) * .pi * 2
                    let pc = CGPoint(x: c.x + cos(a) * offset, y: c.y + sin(a) * offset)
                    let rect = CGRect(x: pc.x - r, y: pc.y - r, width: r * 2, height: r * 2)
                    ctx.stroke(Path(ellipseIn: rect), with: .color(.white.opacity(0.95)), lineWidth: lw)
                }
            }
            .frame(width: size, height: size)

        case .hermes:
            // Hermes winged feather / swift mark
            Image(systemName: "wind")
                .font(.system(size: size * 0.62, weight: .bold))
                .foregroundStyle(.white)

        case .curator:
            Image(systemName: "sparkles")
                .font(.system(size: size * 0.6, weight: .semibold))
                .foregroundStyle(.white)

        case .other:
            Image(systemName: "cpu")
                .font(.system(size: size * 0.56, weight: .semibold))
                .foregroundStyle(.white)
        }
    }
}

struct AuthorAvatar: View {
    let author: Author
    var size: CGFloat = 24

    var body: some View {
        ZStack {
            switch author {
            case .me:
                Circle()
                    .fill(
                        LinearGradient(
                            colors: [Color(light: 0x34496A, dark: 0x4A6188), Color(light: 0x1B2636, dark: 0x2A3B57)],
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        )
                    )
                Text(author.initial)
                    .font(.system(size: size * 0.48, weight: .semibold, design: .rounded))
                    .foregroundStyle(.white)

            case let .agent(agent):
                RoundedRectangle(cornerRadius: size * 0.32, style: .continuous)
                    .fill(
                        LinearGradient(
                            colors: agent.gradientColors,
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        )
                    )
                ProviderLogoGlyph(agent: agent, size: size * 0.72)
            }
        }
        .frame(width: size, height: size)
        .accessibilityLabel(author.displayName)
    }
}

struct AvatarStack: View {
    let authors: [Author]
    var size: CGFloat = 22
    var maxVisible: Int = 3
    var ringColor: Color = .mtSurface

    var body: some View {
        let visible = Array(authors.prefix(maxVisible))
        HStack(spacing: -(size * 0.28)) {
            ForEach(Array(visible.enumerated()), id: \.element.id) { index, author in
                AuthorAvatar(author: author, size: size)
                    .overlay {
                        if author.isPerson {
                            Circle().stroke(ringColor, lineWidth: 1.8)
                        } else {
                            RoundedRectangle(cornerRadius: size * 0.32, style: .continuous)
                                .stroke(ringColor, lineWidth: 1.8)
                        }
                    }
                    .zIndex(Double(visible.count - index))
            }
        }
    }
}

// MARK: - Brand Mark

struct MemtwigMarkView: View {
    var size: CGFloat = 56

    var body: some View {
        Canvas { ctx, canvasSize in
            let s = min(canvasSize.width, canvasSize.height) / 64.0
            let bg = Path(roundedRect: CGRect(x: 0, y: 0, width: 64 * s, height: 64 * s), cornerRadius: 15 * s)
            ctx.fill(bg, with: .color(Color(hex: 0x1B2636)))

            var leftArch = Path()
            leftArch.move(to: CGPoint(x: 15 * s, y: 44.5 * s))
            leftArch.addLine(to: CGPoint(x: 15 * s, y: 28 * s))
            leftArch.addCurve(
                to: CGPoint(x: 23.5 * s, y: 19.5 * s),
                control1: CGPoint(x: 15 * s, y: 23 * s),
                control2: CGPoint(x: 18.8 * s, y: 19.5 * s)
            )
            leftArch.addCurve(
                to: CGPoint(x: 32 * s, y: 28 * s),
                control1: CGPoint(x: 28.2 * s, y: 19.5 * s),
                control2: CGPoint(x: 32 * s, y: 23 * s)
            )
            leftArch.addLine(to: CGPoint(x: 32 * s, y: 44.5 * s))

            var rightArch = Path()
            rightArch.move(to: CGPoint(x: 32 * s, y: 28 * s))
            rightArch.addCurve(
                to: CGPoint(x: 40.5 * s, y: 19.5 * s),
                control1: CGPoint(x: 32 * s, y: 23 * s),
                control2: CGPoint(x: 35.8 * s, y: 19.5 * s)
            )
            rightArch.addCurve(
                to: CGPoint(x: 49 * s, y: 28 * s),
                control1: CGPoint(x: 45.2 * s, y: 19.5 * s),
                control2: CGPoint(x: 49 * s, y: 23 * s)
            )
            rightArch.addLine(to: CGPoint(x: 49 * s, y: 35 * s))

            let strokeStyle = StrokeStyle(lineWidth: 5.2 * s, lineCap: .round, lineJoin: .round)
            let cream = Color(hex: 0xF6F3EC)
            ctx.stroke(leftArch, with: .color(cream), style: strokeStyle)
            ctx.stroke(rightArch, with: .color(cream), style: strokeStyle)

            let dotRect = CGRect(x: (49 - 4.2) * s, y: (43.8 - 4.2) * s, width: 8.4 * s, height: 8.4 * s)
            ctx.fill(Path(ellipseIn: dotRect), with: .color(Color(hex: 0xE8A962)))
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

// MARK: - Filter Pills

struct FilterPillRow<Option: Hashable & Identifiable>: View {
    let options: [Option]
    @Binding var selection: Option
    let label: (Option) -> String

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(options) { option in
                    let isSelected = option == selection
                    Button {
                        Haptics.light()
                        withAnimation(.snappy(duration: 0.22)) {
                            selection = option
                        }
                    } label: {
                        Text(label(option))
                            .font(.system(.subheadline, design: .rounded, weight: .semibold))
                            .foregroundStyle(isSelected ? Color.mtSurface : Color.mtInk2)
                            .padding(.horizontal, 16)
                            .frame(height: 36)
                            .background(
                                Capsule()
                                    .fill(isSelected ? Color.mtInk : Color.mtPill)
                            )
                    }
                    .buttonStyle(.plain)
                    .frame(minHeight: 44)
                }
            }
            .padding(.horizontal, MTSpace.screen)
        }
    }
}

// MARK: - Reversible Undo Toast

struct UndoToast: Identifiable, Equatable {
    let id = UUID()
    let message: String
    let actionLabel: String
}

struct UndoToastOverlay: View {
    let toast: UndoToast?
    let onUndo: () -> Void

    var body: some View {
        if let toast {
            HStack(spacing: 12) {
                Text(toast.message)
                    .font(.subheadline.weight(.medium))
                    .foregroundStyle(Color.mtSurface)
                Spacer(minLength: 8)
                Button(toast.actionLabel) {
                    Haptics.medium()
                    onUndo()
                }
                .font(.system(.subheadline, design: .rounded, weight: .semibold))
                .foregroundStyle(Color.mtCTA)
            }
            .padding(.horizontal, 18)
            .padding(.vertical, 13)
            .background(Color.mtInk, in: Capsule())
            .shadow(color: .black.opacity(0.18), radius: 16, y: 8)
            .padding(.horizontal, 24)
            .padding(.bottom, 16)
            .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }
}
