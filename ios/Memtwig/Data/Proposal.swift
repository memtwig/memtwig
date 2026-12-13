import Foundation

struct ProposalInbox: Decodable, Sendable {
    let proposals: [AgentProposal]
}

struct AgentProposal: Identifiable, Decodable, Sendable {
    let id, path, kind, author, reason, created_at: String

    func age(on now: Date = .now) -> String {
        let calendar = Calendar(identifier: .gregorian)
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.calendar = calendar
        formatter.dateFormat = "yyyy-MM-dd"
        guard let date = formatter.date(from: created_at),
              let days = calendar.dateComponents([.day], from: date, to: calendar.startOfDay(for: now)).day
        else { return created_at }
        switch days {
        case 0: return "Today"
        case 1: return "Yesterday"
        case 2...: return "\(days) days ago"
        default: return created_at
        }
    }
}

struct ProposalPreview: Decodable, Sendable {
    let lines: [String]
    let stale: Bool

    enum CodingKeys: CodingKey { case diff, stale }

    init(from decoder: Decoder) throws {
        let data = try decoder.container(keyedBy: CodingKeys.self)
        stale = try data.decode(Bool.self, forKey: .stale)
        let diff = try data.decode(String.self, forKey: .diff)
        // The first two unified diff lines repeat the note path.
        lines = diff.split(whereSeparator: { $0.isNewline }).dropFirst(2).map(String.init)
    }
}

enum ProposalDecision: String, Sendable {
    case approve, reject
}
