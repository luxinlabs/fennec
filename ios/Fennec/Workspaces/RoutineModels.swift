import Foundation

struct RoutineFeed: Decodable {
    var ingestions: [RoutineStatus]?
    var faces: [String: RoutineFace]?

    func isRetired(_ routine: RoutineStatus) -> Bool {
        faces?[routine.name]?.state == "retired" || routine.health == "retired"
    }

    func routines(builtins: Bool) -> [RoutineStatus] {
        (ingestions ?? []).filter { ($0.builtin ?? (faces?[$0.name] == nil)) == builtins }
    }

    func activeRoutines(builtins: Bool) -> [RoutineStatus] {
        routines(builtins: builtins).filter { builtins || !isRetired($0) }
    }

    func archivedRoutines() -> [RoutineStatus] {
        routines(builtins: false).filter { isRetired($0) }
    }
}

struct RoutineFace: Decodable {
    var what: String?
    var icon: String?
    var state: String?
    var script: String?
}

struct RoutineStatus: Decodable, Identifiable {
    var name: String
    var builtin: Bool?
    var title: String?
    var health: String?
    var reason: String?
    var cadence: Double?
    var running: String?
    var next: String?
    var logs: [String]?
    var output: String?
    var runs: [RoutineRun]?
    var id: String { name }

    private static let builtinKeys = [
        "board-patrol": "board_patrol",
        "demand-review": "demand_review",
        "work-progress": "work_progress",
        "work_progress": "work_progress",
        // Legacy persisted routine id migrated to work_progress.
        "agenda": "work_progress",
    ]

    static func builtinTitle(for name: String?, language: String? = nil) -> String? {
        guard let name, let key = builtinKeys[name] else { return nil }
        return L10n.text("desktop.ingestion_title_\(key)", language: language)
    }

    var displayTitle: String { displayTitle(language: nil) }

    func displayTitle(language: String?) -> String {
        if let localized = Self.builtinTitle(for: name, language: language) { return localized }
        return title?.isEmpty == false ? title! : name
    }

    func purpose(_ face: RoutineFace?, language: String? = nil) -> String {
        if let key = Self.builtinKeys[name] {
            return L10n.text("desktop.ingestion_about_\(key)", language: language, values: ["every": RoutineTime.span((cadence ?? 0) / 1_000_000_000)])
        }
        if let what = face?.what, !what.isEmpty { return what }
        return displayTitle(language: language)
    }

    func summary(_ face: RoutineFace?, language: String? = nil) -> String {
        if let key = Self.builtinKeys[name] {
            return L10n.text("desktop.ingestion_line_\(key)", language: language)
        }
        if let what = face?.what, !what.isEmpty { return what }
        return displayTitle(language: language)
    }

    func icon(_ face: RoutineFace?) -> String? {
        if let icon = face?.icon, !icon.isEmpty { return icon }
        let resources = [
            "board-patrol": "routine-recovery",
            "work-progress": "routine-progress",
            "work_progress": "routine-progress",
            "agenda": "routine-progress",
            "demand-review": "routine-progress",
        ]
        let resource = resources[name] ?? "watcher-default"
        return RoutineIcons.sources[resource]
    }

    func schedule(_ face: RoutineFace?) -> String {
        if face?.state == "retired" { return L10n.text("desktop.ingestion_stopped") }
        let schedules = ["work-progress": "work_progress", "work_progress": "work_progress", "agenda": "work_progress"]
        if let key = schedules[name] { return L10n.text("desktop.routine_schedule_\(key)") }
        let seconds = (cadence ?? 0) / 1_000_000_000
        var text = seconds > 0
            ? L10n.text("desktop.routine_every", values: ["every": RoutineTime.span(seconds)])
            : L10n.text(RoutineTime.date(running) == nil ? "desktop.routine_condition" : "desktop.routine_continuous")
        if let next = RoutineTime.date(next), next.timeIntervalSinceNow >= 60 {
            text += "\n" + L10n.text("desktop.routine_next", values: ["when": RoutineTime.span(next.timeIntervalSinceNow)])
        }
        return text
    }
}

struct RoutineDetail: Decodable {
    var face: RoutineFace? = nil
    var status: RoutineStatus
    var events: [RoutineEvent]?
    var more: Bool?

    var results: [RoutineResult] {
        let sorted = (events ?? []).sorted { (RoutineTime.date($0.at) ?? .distantPast, $0.id) < (RoutineTime.date($1.at) ?? .distantPast, $1.id) }
        var deduped: [RoutineEvent] = []
        var lastReview: (Date, Int?)?
        for event in sorted {
            if event.kind == "review", let date = RoutineTime.date(event.at) {
                if let prev = lastReview, prev.1 == event.count, date.timeIntervalSince(prev.0) <= 60 {
                    continue
                }
                lastReview = (date, event.count)
            }
            deduped.append(event)
        }
        let findingDates = deduped.filter { $0.kind == "finding" }.compactMap { RoutineTime.date($0.at) }
        let eventRows = deduped.map { event in
            RoutineResult(id: "event-\(event.id)", at: event.at, text: event.displayText, detail: event.detail == event.displayText ? nil : event.detail)
        }
        let runs = (status.runs ?? []).enumerated().compactMap { index, run -> RoutineResult? in
            if status.name != "board-patrol", run.ok == true, let date = RoutineTime.date(run.at),
               findingDates.contains(where: { abs($0.timeIntervalSince(date)) <= 10 }) {
                return nil
            }
            return RoutineResult(id: "run-\(run.at ?? String(index))", at: run.at, text: L10n.text(run.ok == true ? "desktop.routine_checked" : "desktop.routine_check_failed"), detail: nil)
        }
        return (eventRows + runs).sorted { (RoutineTime.date($0.at) ?? .distantPast) > (RoutineTime.date($1.at) ?? .distantPast) }
    }
}

struct RoutineResult: Identifiable {
    var id: String
    var at: String?
    var text: String
    var detail: String?
}

struct RoutineEvent: Decodable, Identifiable {
    var id: Int
    var at: String?
    var text: String?
    var detail: String?
    var kind: String?
    var ref: String?
    var code: String?
    var verb: String?
    var health: String?
    var from: String?
    var minutes: Int?
    var count: Int?
    var other: String?

    var displayText: String {
        let values = ["ref": ref ?? "", "n": String(minutes ?? 0), "count": String(count ?? 0), "other": other ?? ""]
        let findingKeys = ["stuck": "stuck", "gone": "gone", "permission": "permission", "looping": "looping", "conflict": "conflict"]
        let finding = findingKeys[code ?? ""].map { L10n.text("desktop.ingestion_f_\($0)", values: values) }
        if kind == "finding", let finding { return finding }
        if kind == "review", code == "review_list" {
            return L10n.text("desktop.ingestion_review_list", values: ["n": String(count ?? 0)])
        }
        if kind == "health", let health {
            let states = ["ok", "down", "degraded", "suspicious", "starting"]
            let label = { (state: String) in states.contains(state) ? L10n.text("desktop.ingestion_\(state)") : state }
            if let from, !from.isEmpty, from != health {
                return L10n.text("desktop.ingestion_health_change", values: ["from": label(from), "to": label(health)])
            }
            return L10n.text("desktop.ingestion_health_to", values: ["to": label(health)])
        }
        if kind == "action", let verb, ["create", "stop", "follow_up", "retry", "done", "reopen", "answer", "note", "restart", "probe"].contains(verb) {
            let action = L10n.text("desktop.ingestion_v_\(verb)", values: ["text": detail ?? "", "result": detail ?? ""])
            if let finding, !["restart", "probe"].contains(verb) {
                return L10n.text("desktop.ingestion_finding_did", values: ["finding": finding, "did": action])
            }
            return action
        }
        return text ?? detail ?? L10n.text("desktop.ingestion_event_unknown")
    }
}

struct RoutineRun: Decodable {
    var at: String?
    var ok: Bool?
    var error: String?
}

struct RoutineChannel: Decodable {
    var messages: [RoutineMessage]?
    var working: Bool?
    var older: Bool?
    /// FEN-1139: IDs of hidden/superseded messages omitted from `messages`
    /// that clients should drop from their local copy on merge.
    var removed: [Int]?

    private enum CodingKeys: String, CodingKey { case messages, working, older, removed }

    init(messages: [RoutineMessage]?, working: Bool?, older: Bool? = nil, removed: [Int]? = nil) {
        self.messages = messages.map(RoutineChannel.visibleMessages)
        self.working = working
        self.older = older
        self.removed = removed
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        messages = try values.decodeIfPresent([RoutineMessage].self, forKey: .messages).map(RoutineChannel.visibleMessages)
        working = try values.decodeIfPresent(Bool.self, forKey: .working)
        older = try values.decodeIfPresent(Bool.self, forKey: .older)
        removed = try values.decodeIfPresent([Int].self, forKey: .removed)
    }

    /// FEN-548: filter hidden system events (agenda updates, routine-opened
    /// thread events), deduplicate by id, and within each contiguous run of
    /// thread-event rows keep only each thread's newest occurrence.
    static func visibleMessages(_ messages: [RoutineMessage]) -> [RoutineMessage] {
        var seenIDs = Set<Int>()
        var filtered: [RoutineMessage] = []
        filtered.reserveCapacity(messages.count)
        for message in messages {
            if message.isAgendaUpdate || message.isRoutineThreadEvent { continue }
            if message.id != 0, !seenIDs.insert(message.id).inserted { continue }
            filtered.append(message)
        }
        var keep = Array(repeating: false, count: filtered.count)
        var seenInRun = Set<Int>()
        for i in stride(from: filtered.count - 1, through: 0, by: -1) {
            let message = filtered[i]
            if message.system == true, let number = message.event?.number, number > 0 {
                if !seenInRun.insert(number).inserted { continue }
            } else {
                seenInRun.removeAll(keepingCapacity: true)
            }
            keep[i] = true
        }
        return zip(filtered, keep).compactMap { $1 ? $0 : nil }
    }

    /// FEN-921: only the latest live agent non-system screen message stays live
    /// in a channel; any earlier still-active message is treated as ended so
    /// Desktop and iOS stay consistent.
    static func liveComputerMessageID(in messages: [RoutineMessage]) -> Int? {
        messages.last(where: { $0.agent == true && $0.system != true && $0.computer?.state == "active" })?.id
    }
}

struct RoutineReviewItem: Decodable, Equatable {
    var number: Int
    var end: Int
    var reopen: Bool?
}

struct ReopenSummaryRow: Identifiable, Equatable {
    var number: Int
    var reference: String
    var summary: String
    var id: Int { number }
}

struct ReopenSummaryLayout: Equatable {
    var lead: String
    var rows: [ReopenSummaryRow]
    var tail: String
}

struct ChannelComputer: Decodable {
    var id: String?
    var state: String?
}

struct RoutineMessage: Decodable, Identifiable {
    var traces: [Telemetry.Trace]?
    var id: Int
    var body: String?
    var author: String?
    var agent: Bool?
    var notify: Bool?
    var notifyRev: Int?
    var editedAt: String?
    var system: Bool?
    var at: String?
    var reviews: [Int]?
    var reviewItems: [RoutineReviewItem]?
    var proposal: RoutineProposal?
    var form: MessageForm?
    var attachments: [BoardAttachment]?
    var event: RoutineThreadEvent?
    var quote: ChannelQuote?
    /// A screen shown in the message (FEN-559); iOS has no live frame, only
    /// the status it leaves once it ended (FEN-769).
    var computer: ChannelComputer?

    private enum CodingKeys: String, CodingKey {
        case id, body, author, agent, notify, system, at, reviews, proposal, form, attachments, event, quote, computer, traces
        case notifyRev = "notify_rev"
        case editedAt = "edited_at"
        case reviewItems = "review_items"
    }

    /// FEN-769 (#2949): what an ended screen says at the message's bottom
    /// right, like Desktop: "Screen sharing ended" when the agent finished it,
    /// "Browser closed" otherwise (FEN-645). Never a bare "✓ Done".
    var screenEndedLabel: String? {
        screenEndedLabel(liveMessageID: id)
    }

    /// FEN-921: treats an earlier `active` screen superseded by a newer one as
    /// ended, matching Desktop's single-live-screen rule.
    func screenEndedLabel(liveMessageID: Int?) -> String? {
        guard agent == true, let state = computer?.state else { return nil }
        if state == "active" {
            return liveMessageID == id ? nil : L10n.text("desktop.computer_ended")
        }
        return L10n.text(state == "done" ? "desktop.computer_ended" : "desktop.computer_closed")
    }

    /// FEN-698: splits a daily self-accepted reopen summary message into its
    /// optional intro paragraph, compact single-line rows, and trailing text.
    func reopenSummaryLayout(workspaceKey: String) -> ReopenSummaryLayout? {
        guard agent == true, let items = reviewItems, !items.isEmpty, items.allSatisfy({ $0.reopen == true }),
              let body, !body.isEmpty else { return nil }
        let utf8 = body.utf8
        let totalBytes = utf8.count
        var from = 0
        var lead = ""
        var rows: [ReopenSummaryRow] = []
        for item in items {
            guard item.end > from, item.end <= totalBytes,
                  let startIndex = utf8.index(utf8.startIndex, offsetBy: from, limitedBy: utf8.endIndex),
                  let endIndex = utf8.index(utf8.startIndex, offsetBy: item.end, limitedBy: utf8.endIndex),
                  let slice = String(utf8[startIndex..<endIndex]) else { continue }
            var raw = slice.trimmingCharacters(in: .whitespacesAndNewlines)
            if rows.isEmpty, let range = raw.range(of: "\n\n", options: .backwards) {
                lead = String(raw[..<range.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
                raw = String(raw[range.upperBound...]).trimmingCharacters(in: .whitespacesAndNewlines)
            }
            let (reference, summary) = Self.compactReopenLine(raw, workspaceKey: workspaceKey, number: item.number)
            rows.append(ReopenSummaryRow(number: item.number, reference: reference, summary: summary))
            from = item.end
        }
        guard !rows.isEmpty else { return nil }
        let tail: String
        if from < totalBytes, let tailIndex = utf8.index(utf8.startIndex, offsetBy: from, limitedBy: utf8.endIndex) {
            tail = (String(utf8[tailIndex...]) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        } else {
            tail = ""
        }
        return ReopenSummaryLayout(lead: lead, rows: rows, tail: tail)
    }

    static func compactReopenLine(_ raw: String, workspaceKey: String, number: Int) -> (String, String) {
        let reference = workspaceKey.isEmpty ? "#\(number)" : "\(workspaceKey)-\(number)"
        var single = raw
            .split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
            .joined(separator: " ")
        for bullet in ["- ", "* ", "• "] where single.hasPrefix(bullet) {
            single = String(single.dropFirst(bullet.count)).trimmingCharacters(in: .whitespaces)
            break
        }
        let cleaned = stripInlineMarkdown(single)
        let summary = stripLeadingReference(cleaned, reference: reference)
        return (reference, summary)
    }

    private static func stripInlineMarkdown(_ input: String) -> String {
        var out = ""
        var i = input.startIndex
        while i < input.endIndex {
            if input[i] == "[",
               let closeBracket = input[input.index(after: i)...].firstIndex(of: "]") {
                let afterBracket = input.index(after: closeBracket)
                if afterBracket < input.endIndex, input[afterBracket] == "(",
                   let closeParen = input[input.index(after: afterBracket)...].firstIndex(of: ")") {
                    out += stripInlineMarkdown(String(input[input.index(after: i)..<closeBracket]))
                    i = input.index(after: closeParen)
                    continue
                }
            }
            if input[i...].hasPrefix("**") || input[i...].hasPrefix("__") {
                i = input.index(i, offsetBy: 2)
                continue
            }
            if input[i] == "`" {
                i = input.index(after: i)
                continue
            }
            out.append(input[i])
            i = input.index(after: i)
        }
        return out.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private static func stripLeadingReference(_ text: String, reference: String) -> String {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count >= reference.count else { return trimmed }
        let prefixEnd = trimmed.index(trimmed.startIndex, offsetBy: reference.count)
        guard String(trimmed[..<prefixEnd]).lowercased() == reference.lowercased() else { return trimmed }
        let rest = trimmed[prefixEnd...]
        if let first = rest.first, first.isLetter || first.isNumber || first == "-" {
            return trimmed
        }
        let separators = CharacterSet.whitespacesAndNewlines.union(CharacterSet(charactersIn: ":：·—–-|•"))
        return String(rest).trimmingCharacters(in: separators)
    }

    var isAgendaUpdate: Bool {
        if proposal?.action == "agenda" { return true }
        guard system == true else { return false }
        if author == "agenda" { return true }
        guard author == "system", body == "Agenda updated", let event else { return false }
        return (event.number ?? 0) == 0 && (event.ref ?? "").isEmpty &&
            (event.status ?? "").isEmpty && (event.title ?? "").isEmpty &&
            ["", "agenda_updated"].contains(event.state ?? "")
    }

    var isRoutineThreadEvent: Bool {
        system == true && !(event?.trigger ?? "").isEmpty
    }
}

struct ChannelQuote: Decodable {
    var id: Int
    var body: String?
}

struct RoutineThreadEvent: Decodable {
    var number: Int?
    var ref: String?
    var status: String?
    var title: String?
    var state: String?
    var trigger: String?
}

struct RoutineProposal: Decodable {
    var action: String?
    var state: String?
    var watcher: RoutineReference?
    var decision: RoutineDecision?
    var isRoutine: Bool { ["create", "update", "retire"].contains(action ?? "") }
    /// FEN-545: a decision about a thread: Approve sends the prepared answer.
    var isDecision: Bool { action == "decision" }
    /// FEN-571: a decision asking the person to perform a manual action ("I did it" / "Not now").
    var isActionDecision: Bool { isDecision && decision?.isAction == true }
}

struct RoutineDecision: Decodable {
    var number: Int?
    var ref: String?
    var kind: String?
    var isAction: Bool { kind == "action" }
}

struct RoutineReference: Decodable {
    var name: String?
    var title: String?
    var displayTitle: String { displayTitle(language: nil) }
    func displayTitle(language: String?) -> String {
        if let localized = RoutineStatus.builtinTitle(for: name, language: language) { return localized }
        return title?.isEmpty == false ? title! : (name ?? "")
    }
}

enum RoutineTime {
    static func date(_ value: String?) -> Date? {
        guard let value, !value.hasPrefix("0001-") else { return nil }
        return boardDate(value)
    }

    static func relative(_ value: String?) -> String {
        guard let date = date(value) else { return "" }
        let formatter = RelativeDateTimeFormatter()
        formatter.locale = Locale(identifier: L10n.language)
        formatter.unitsStyle = .short
        return formatter.localizedString(for: date, relativeTo: Date())
    }

    static func span(_ seconds: Double) -> String {
        let formatter = DateComponentsFormatter()
        var calendar = Calendar.current
        calendar.locale = Locale(identifier: L10n.language)
        formatter.calendar = calendar
        formatter.allowedUnits = seconds >= 86400 ? [.day, .hour] : seconds >= 3600 ? [.hour, .minute] : [.minute, .second]
        formatter.maximumUnitCount = 1
        formatter.unitsStyle = .short
        return formatter.string(from: max(0, seconds)) ?? ""
    }
}

enum RoutineDemo {
    static var feed: RoutineFeed {
        let now = Date()
        let formatter = ISO8601DateFormatter()
        let routine = RoutineStatus(name: "board-patrol", builtin: true, health: "ok", cadence: 300_000_000_000,
            next: formatter.string(from: now.addingTimeInterval(180)),
            runs: [RoutineRun(at: formatter.string(from: now.addingTimeInterval(-120)), ok: true)])
        let workspace = RoutineStatus(name: "ci", builtin: false, title: "Keep CI healthy", health: "ok")
        let bot = RoutineStatus(name: "chat-bot", builtin: false, title: "Server messages", health: "ok")
        let personal = RoutineStatus(name: "chat-personal", builtin: false, title: "Personal messages", health: "ok")
        return RoutineFeed(ingestions: [workspace, routine, bot, personal], faces: ["ci": RoutineFace(what: "Check failing builds"), bot.name: RoutineFace(what: "Server messages"), personal.name: RoutineFace(what: "Personal messages")])
    }
}

private enum RoutineIcons {
    static let sources = Dictionary(uniqueKeysWithValues: ["routine-progress", "routine-recovery", "routine-upkeep", "watcher-default"].compactMap { name -> (String, String)? in
        guard let url = Bundle.main.url(forResource: name, withExtension: "svg"), let source = try? String(contentsOf: url, encoding: .utf8) else { return nil }
        return (name, source)
    })
}
