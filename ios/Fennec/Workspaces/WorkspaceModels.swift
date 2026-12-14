import Foundation
import os
import SwiftUI

/// The workspace board as the cloud computer reports it (internal/board, read
/// through `fennec-terminal board-call`). Field names follow its JSON.
struct BoardWorker: Codable, Hashable {
    var agent: String
    var model: String = ""
    var on: Bool = true

    init(agent: String, model: String = "", on: Bool = true) {
        self.agent = agent; self.model = model; self.on = on
    }
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        agent = try c.decode(String.self, forKey: .agent)
        model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        on = try c.decodeIfPresent(Bool.self, forKey: .on) ?? false
    }
    var kind: AgentKind? { AgentKind(launcherID: agent) }
}

struct BoardWorkspace: Codable, Hashable, Identifiable {
    var id: String
    var org: String?
    var key: String
    var name: String
    var description: String?
    var repository: String?
    var color: String?
    var workers: [BoardWorker]
    /// FEN-491: "single" sends every thread to `agent`; nil or "multiple"
    /// picks by what is left of each plan.
    var dispatch: String?
    var agent: String?
    /// #896: the agents "multiple" picks among; nil (workspaces from before)
    /// picks among the turned-on workers.
    var agents: [String]?
    var open: Int?
    var needs_you: Int?
    var sync_status: String?
    var synced_at: String?
    var archived: Bool?

    var isArchived: Bool { archived ?? false }

    enum CodingKeys: String, CodingKey {
        case id, org, key, name, description, repository, color, workers, dispatch, agent, agents, open, needs_you, sync_status, synced_at, archived
    }
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        org = try c.decodeIfPresent(String.self, forKey: .org)
        key = try c.decodeIfPresent(String.self, forKey: .key) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? id
        description = try c.decodeIfPresent(String.self, forKey: .description)
        repository = try c.decodeIfPresent(String.self, forKey: .repository)
        color = try c.decodeIfPresent(String.self, forKey: .color)
        workers = try c.decodeIfPresent([BoardWorker].self, forKey: .workers) ?? []
        dispatch = try c.decodeIfPresent(String.self, forKey: .dispatch)
        agent = try c.decodeIfPresent(String.self, forKey: .agent)
        agents = try c.decodeIfPresent([String].self, forKey: .agents)
        open = try c.decodeIfPresent(Int.self, forKey: .open)
        needs_you = try c.decodeIfPresent(Int.self, forKey: .needs_you)
        sync_status = try c.decodeIfPresent(String.self, forKey: .sync_status)
        synced_at = try c.decodeIfPresent(String.self, forKey: .synced_at)
        archived = try c.decodeIfPresent(Bool.self, forKey: .archived)
    }
    init(id: String, key: String, name: String, workers: [BoardWorker]) {
        self.id = id; self.key = key; self.name = name; self.workers = workers
    }

    /// The agent that takes new requests: the first enabled worker.
    var firstAgent: AgentKind? { workers.first(where: \.on)?.kind }

    /// The workspace's turned-on agents, in order, once each.
    var agentsOn: [AgentKind] {
        var out: [AgentKind] = []
        for kind in workers.filter(\.on).compactMap(\.kind) where !out.contains(kind) { out.append(kind) }
        return out
    }

    /// What "multiple" picks among: the chosen agents, else the turned-on ones.
    var pool: [AgentKind] {
        let chosen = (agents ?? []).compactMap { AgentKind(launcherID: $0) }
        return chosen.isEmpty ? agentsOn : chosen
    }

    /// The one agent every thread goes to (FEN-491), nil when it picks by usage.
    var singleAgent: AgentKind? {
        guard dispatch == "single" else { return nil }
        return agent.flatMap { AgentKind(launcherID: $0) } ?? firstAgent
    }
}

struct BoardAttachment: Codable, Hashable, Identifiable {
    var preview: BoardPreviewReference?
    var id: String
    var name: String?
    var media_type: String?
    var size: Int64
    var width: Int?
    var height: Int?
    var thumbnail: String?

    var isImage: Bool { (media_type ?? "").hasPrefix("image/") && (width ?? 0) > 0 }
    var isAudio: Bool {
        (media_type ?? "").hasPrefix("audio/") || ["wav", "mp3", "m4a", "aac", "ogg", "oga", "flac", "aif", "aiff"].contains(URL(fileURLWithPath: name ?? "").pathExtension.lowercased())
    }

    var displayName: String {
        let trimmed = (name ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        switch media_type {
        case "image/png": return "image.png"
        case "image/jpeg": return "image.jpg"
        case "image/webp": return "image.webp"
        default: return isImage ? "image.png" : L10n.text("ios.attachments")
        }
    }

    private static let thumbnailCache: NSCache<NSString, UIImage> = {
        let cache = NSCache<NSString, UIImage>()
        cache.countLimit = 128
        return cache
    }()

    var thumbnailImage: UIImage? {
        guard let thumbnail else { return nil }
        let key = "\(id):\(thumbnail.count)" as NSString
        if let cached = Self.thumbnailCache.object(forKey: key) { return cached }
        guard let comma = thumbnail.firstIndex(of: ","),
              let data = Data(base64Encoded: String(thumbnail[thumbnail.index(after: comma)...])),
              let image = UIImage(data: data) else { return nil }
        Self.thumbnailCache.setObject(image, forKey: key)
        return image
    }
}

struct BoardPreviewReference: Codable, Hashable {
    var session: String
    var ref: String
    var title: String?
}

struct BoardMessage: Codable, Hashable, Identifiable {
    var id: Int
    var author: String?
    var agent: String?
    var body: String
    var displayBody: String { FormResponseText.readable(body) }
    var at: String?
    var attachments: [BoardAttachment]?
    var follow_up: Bool?
    /// Set on Feedback (FEN-222): someone outside the workspace wrote it.
    var external: BoardExternal?
    /// An agent's reply on a traced request (FEN-1028): reported as
    /// client_reply_received / client_reply_displayed like channel replies.
    var trace: Telemetry.Trace?

    var date: Date? { at.flatMap(boardDate) }
    var fromAgent: Bool { !(agent ?? "").isEmpty }
    /// Feedback from outside the workspace, not one of its people or agents.
    var fromOutside: Bool { !fromAgent && external != nil }
}

/// An agent closing its request with a reason (board.Closure, FEN-220).
struct BoardClosure: Codable, Hashable {
    var by: String
    var reason: String
    var at: String?

    var date: Date? { at.flatMap(boardDate) }
}

/// The author of Feedback. The board's `reply_ref` is for channel adapters,
/// so the app doesn't decode it.
struct BoardExternal: Codable, Hashable {
    var name: String
    /// discord, widget, slack or x.
    var channel: String
    var context: Context?

    struct Context: Codable, Hashable {
        var version: String?
        var device: String?
        var os: String?
    }

    var channelLabel: String {
        ["discord": "Discord", "widget": "Widget", "slack": "Slack", "x": "X"][channel] ?? channel
    }

    /// "iPhone 11 · iOS 18.2 · 1.4.1", or empty.
    var details: String {
        [context?.device, context?.os, context?.version].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

struct BoardRun: Codable, Hashable {
    var id: String?
    var session: String?
    var location: String?
    var state: String?
    var agent: String?
    /// FEN-743: what the run's agent started on, when the computer knew.
    var model: String?
}

struct BoardMention: Codable, Hashable {
    var message: Int?
    var author: String?
}

struct BoardRelated: Codable, Hashable, Identifiable {
    var number: Int
    var title: String
    var status: String
    var kind: String
    var incoming: Bool?
    var id: String { "\(kind)-\(incoming == true)-\(number)" }

    /// The desktop's labels (thread_links.rs link_label).
    var label: String {
        switch (kind, incoming == true) {
        case ("duplicate", false): L10n.text("desktop.link_duplicate_of")
        case ("duplicate", true): L10n.text("desktop.link_merged_here")
        case ("mention", false): L10n.text("desktop.link_mentions")
        case ("mention", true): L10n.text("desktop.link_mentioned_in")
        default: L10n.text("desktop.link_related")
        }
    }
}

/// FEN-938: the catalog key for a request's structured `failure_code`, matching
/// Desktop's `board::failure_key`. The board keeps English `failure` text for
/// agents and older clients; the person sees fixed, translated copy keyed by
/// `failure_code`, never the raw error text.
enum BoardFailure {
    static func key(code: String?, failure: String? = nil) -> String {
        switch code ?? "" {
        case "stalled": "desktop.stalled"
        case "stopped": "desktop.failure_stopped"
        case "session_ended": "desktop.failure_session_ended"
        case "could_not_start": "desktop.failure_could_not_start"
        case "unconfirmed": "desktop.failure_unconfirmed"
        case "not_submitted": "desktop.failure_not_submitted"
        case "no_agent": "desktop.failure_no_agent"
        case "images_missing": "desktop.failure_images_missing"
        case "messages_missing": "desktop.failure_messages_missing"
        case "agent_sign_in": "desktop.failure_agent_sign_in"
        default: "desktop.failure_other"
        }
    }

    static func text(code: String?, failure: String? = nil) -> String {
        L10n.text(key(code: code, failure: failure))
    }
}

struct BoardRequestPage: Codable, Hashable {
    var items: [BoardRequest]
    var done_total: Int
    var done_next: Int?
    var has_more_done: Bool?
}

struct BoardRequest: Codable, Hashable, Identifiable {
    var number: Int
    var title: String
    var status: String
    var author: String?
    var created: String?
    var updated: String?
    var running_since: String?
    var failure: String?
    var failure_code: String?
    var agent: String?
    /// The model the thread asked for with its agent (FEN-743); empty is
    /// the agent's own default.
    var model: String?
    var session: String?
    var run_location: String?
    var replies: Int?
    var latest: BoardMessage?
    var messages: [BoardMessage]?
    var runs: [BoardRun]?
    var related: [BoardRelated]?
    /// Set when the agent closed the request itself with a reason (FEN-220).
    var closed: BoardClosure?
    /// FEN-545: for a request that needs you, the one line it is waiting
    /// on (lists only).
    var waiting: String?

    var id: Int { number }
    var status_: RequestStatus { RequestStatus(board: status) }
    var updatedDate: Date { updated.flatMap(boardDate) ?? created.flatMap(boardDate) ?? .distantPast }
    var runningSinceDate: Date { running_since.flatMap(boardDate) ?? created.flatMap(boardDate) ?? .distantPast }
    func runningTime(at now: Date) -> String {
        let minutes = max(0, Int(floor(now.timeIntervalSince1970 / 60) - floor(runningSinceDate.timeIntervalSince1970 / 60)))
        let key: String
        let count: Int
        switch minutes {
        case 0: return L10n.text("desktop.now")
        case 1..<60: key = "desktop.minutes"; count = minutes
        case 60..<1440: key = "desktop.hours"; count = minutes / 60
        default: key = "desktop.days"; count = minutes / 1440
        }
        return L10n.text(key).replacingOccurrences(of: "{n}", with: String(count))
    }
    /// FEN-693: when the thread was filed. A running thread's `updated` moves
    /// with each bit of output, so Running is ordered by this and keeps still.
    var createdDate: Date { created.flatMap(boardDate) ?? updated.flatMap(boardDate) ?? .distantPast }
    var agentKind: AgentKind? { agent.flatMap(AgentKind.init(launcherID:)) }
    /// FEN-743, as Desktop's `Request::running_model`: the model the thread
    /// really runs, its latest run's, else the one it asked for; nil when
    /// neither is known or no agent has it.
    var runningModel: String? {
        guard let agent, !agent.isEmpty else { return nil }
        if let model = runs?.last?.model, !model.isEmpty { return model }
        return model.flatMap { $0.isEmpty ? nil : $0 }
    }
    /// The newest run's sessions first: the one to show live output from.
    var runSessions: [String] {
        var ids = (runs ?? []).reversed().compactMap(\.session).filter { !$0.isEmpty }
        if let session, !session.isEmpty, !ids.contains(session) { ids.insert(session, at: 0) }
        return ids
    }
    /// A new request still on its way has a negative stand-in number (FEN-58).
    func reference(_ key: String) -> String { number < 0 ? "\(key)-…" : "\(key)-\(number)" }
}

enum RequestStatus: String, CaseIterable {
    case working, unknown, you, review, failed, resolved

    /// The board's status word. There is no Queued status any more (FEN-332):
    /// a request is working from the moment it is created, so a legacy
    /// "queued" from an older board reads as working. Anything else unknown
    /// reads as unknown.
    init(board raw: String) {
        self = raw == "queued" ? .working : RequestStatus(rawValue: raw) ?? .unknown
    }

    var label: String {
        switch self {
        case .working: L10n.text("desktop.working")
        case .unknown: L10n.text("desktop.unknown")
        case .you: L10n.text("desktop.needs_you")
        case .review: L10n.text("desktop.review")
        case .failed: L10n.text("desktop.failed")
        case .resolved: L10n.text("desktop.resolved")
        }
    }
    var color: Color {
        switch self {
        case .resolved: Theme.fg3
        case .working, .unknown: Theme.working
        case .you, .review: Theme.accent
        case .failed: Theme.danger
        }
    }
    var needsYou: Bool { self == .you || self == .review || self == .failed }
    var running: Bool { self == .working || self == .unknown }
    var canMarkDone: Bool { needsYou }
}

/// What agents learned working on a workspace (an OKF concept).
private final class BoardDateParser: @unchecked Sendable {
    static let shared = BoardDateParser()

    private struct State {
        let plain: ISO8601DateFormatter
        let fractional: ISO8601DateFormatter
        var cache: [String: Date] = [:]

        init() {
            plain = ISO8601DateFormatter()
            fractional = ISO8601DateFormatter()
            fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        }
    }

    private let lock = OSAllocatedUnfairLock(initialState: State())

    func parse(_ text: String) -> Date? {
        guard !text.isEmpty else { return nil }
        return lock.withLock { state in
            if let cached = state.cache[text] { return cached }
            let parsed: Date?
            if let date = state.plain.date(from: text) {
                parsed = date
            } else if let dot = text.firstIndex(of: "."),
                      let end = text[dot...].firstIndex(where: { $0 == "Z" || $0 == "+" || $0 == "-" }) {
                let digits = text[text.index(after: dot)..<end].prefix(3)
                let trimmed = text[..<dot] + "." + digits.padding(toLength: 3, withPad: "0", startingAt: 0) + text[end...]
                parsed = state.fractional.date(from: String(trimmed))
            } else {
                parsed = nil
            }
            if let parsed {
                if state.cache.count >= 2048 { state.cache.removeAll(keepingCapacity: true) }
                state.cache[text] = parsed
            }
            return parsed
        }
    }
}

/// RFC 3339 with or without fractional seconds (the board writes nanoseconds).
func boardDate(_ text: String) -> Date? {
    BoardDateParser.shared.parse(text)
}
