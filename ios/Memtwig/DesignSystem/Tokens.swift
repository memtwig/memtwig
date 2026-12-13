import SwiftUI
import UIKit

// MARK: - Adaptive Color Tokens (Memtwig v2 Gen Z Airy)

extension Color {
    init(light: UInt32, dark: UInt32, lightAlpha: CGFloat = 1, darkAlpha: CGFloat = 1) {
        self.init(uiColor: UIColor { traits in
            let hex = traits.userInterfaceStyle == .dark ? dark : light
            let alpha = traits.userInterfaceStyle == .dark ? darkAlpha : lightAlpha
            let r = CGFloat((hex >> 16) & 0xFF) / 255.0
            let g = CGFloat((hex >> 8) & 0xFF) / 255.0
            let b = CGFloat(hex & 0xFF) / 255.0
            return UIColor(red: r, green: g, blue: b, alpha: alpha)
        })
    }

    init(hex: UInt32, alpha: Double = 1.0) {
        let r = Double((hex >> 16) & 0xFF) / 255.0
        let g = Double((hex >> 8) & 0xFF) / 255.0
        let b = Double(hex & 0xFF) / 255.0
        self.init(.sRGB, red: r, green: g, blue: b, opacity: alpha)
    }

    static let mtCanvas = Color(light: 0xF6F3EC, dark: 0x0D1015)
    static let mtPaper = Color(light: 0xFBF9F5, dark: 0x0F1318)
    static let mtSurface = Color(light: 0xFFFFFF, dark: 0x171C24)
    static let mtPill = Color(light: 0x1B2636, dark: 0xF3EFE7, lightAlpha: 0.055, darkAlpha: 0.075)
    static let mtCode = Color(light: 0xF3EFE7, dark: 0x1B212B)

    static let mtInk = Color(light: 0x1B2636, dark: 0xF3EFE7)
    static let mtInk2 = Color(light: 0x5A6270, dark: 0xA3A09A)
    static let mtInk3 = Color(light: 0x646A74, dark: 0x93908A)

    static let mtCTA = Color(hex: 0xE8A962)
    static let mtCTAInk = Color(hex: 0x1B2636)
    static let mtAmberInk = Color(light: 0x8F5212, dark: 0xE8A962)
    static let mtAmberSoft = Color(light: 0xE8A962, dark: 0xE8A962, lightAlpha: 0.22, darkAlpha: 0.16)

    static let mtAdd = Color(light: 0x386347, dark: 0x7EB08E)
    static let mtRemove = Color(light: 0xA8342A, dark: 0xF39A8C)
}

enum MTRadius {
    static let card: CGFloat = 24
    static let popover: CGFloat = 28
    static let agentBlock: CGFloat = 18
    static let code: CGFloat = 14
    static let pill: CGFloat = 999
}

enum MTSpace {
    static let screen: CGFloat = 24
    static let cardInset: CGFloat = 16
    static let cardPadding: CGFloat = 18
    static let cardGap: CGFloat = 10
    static let group: CGFloat = 26
}

extension View {
    func mtRounded(_ style: Font.TextStyle, weight: Font.Weight = .semibold) -> some View {
        font(.system(style, design: .rounded, weight: weight))
    }

    func mtCardShadow(_ colorScheme: ColorScheme) -> some View {
        shadow(
            color: colorScheme == .dark ? .clear : Color(hex: 0x1B2636, alpha: 0.07),
            radius: 14,
            x: 0,
            y: 6
        )
    }
}

@MainActor
enum Haptics {
    static func light() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
    }

    static func medium() {
        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
    }

    static func success() {
        UINotificationFeedbackGenerator().notificationOccurred(.success)
    }
}
