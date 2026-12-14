import CryptoKit
import FennecCore
import Foundation
import Observation
import SwiftUI
import UIKit

/// Workspaces on the iPhone (THI-124): the same board the desktop shows, read
/// and changed through `fennec-terminal board-call` on the cloud computer
/// (mobile/board.go). Only used while Show Workspaces is on in Account.
@MainActor
@Observable
final class WorkspaceStore {
    /// Nil in demo mode.
    let core: FennecmobileSessions?
    var workspaces: [BoardWorkspace] = []
    var requests: [String: [BoardRequest]] = [:]
    /// Total resolved count reported by the server when requests are paginated (FEN-853).
    var doneTotal: [String: Int] = [:]
    /// Offset for the next page of resolved threads (FEN-853).
    var doneNext: [String: Int] = [:]
    /// Whether older resolved threads remain on the server (FEN-853).
    var hasMoreDone: [String: Bool] = [:]
    /// Workspaces currently loading an older page of resolved threads (FEN-853).
    var loadingMoreDone: Set<String> = []
    /// Full threads (messages, links), by "workspace/number".
    var threads: [String: BoardRequest] = [:]
    /// Threads whose first reads have failed for `LoadFailure.after` (FEN-398,
    /// FEN-764): their page says so instead of showing its skeleton until a
    /// read succeeds. Shorter failures keep the skeleton.
    var threadLoadFailed: Set<String> = []
    @ObservationIgnored private var threadFailingSince: [String: Date] = [:]
    @ObservationIgnored var boardCaller: ((String, String, Any?) async throws -> Data)?
    var loaded = false
    /// The last read failed; the list shows what it had (38, 38b).
    var unavailable = false
    var lastSync: Date?
    /// What the last change failed with, shown as an alert.
    var actionError: String?
    @ObservationIgnored private let defaults = UserDefaults.standard
    /// Images added in the demo, kept on the phone by ID.
    @ObservationIgnored fileprivate var demoImages: [String: Data] = [:]
    /// Who requests and replies were from before the account's name was
    /// known: the name most of this board's requests carry.
    var me = ""
    /// FEN-631: the signed-in account's name. New writes are signed with it,
    /// and the person's own messages show it, whichever device sent them.
    var accountName: String?

    var selectedID: String? {
        didSet {
            if selectedID != oldValue {
                Telemetry.shared.finish(workspaceSwitchSpan, error: CancellationError())
                workspaceSwitchSpan = Telemetry.shared.begin(.workspaceSwitch)
                if let selectedID, workspace(selectedID) != nil, requests[selectedID] != nil {
                    Telemetry.shared.finish(workspaceSwitchSpan)
                    workspaceSwitchSpan = nil
                }
            }
            if let selectedID { defaults.set(selectedID, forKey: "workspaces.selected") }
            sendFollow()
        }
    }

    private var workspaceSwitchSpan: Telemetry.Span?

    init(core: FennecmobileSessions?) {
        self.core = core
        selectedID = defaults.string(forKey: "workspaces.selected")
        Telemetry.shared.syncCloud = { [weak self] in await self?.syncTelemetry() }
    }

    @ObservationIgnored private var telemetryPreferences: Data?
    @ObservationIgnored private var telemetrySynced = Date.distantPast
    @ObservationIgnored private var telemetrySync: Task<Void, Never>?
    private func syncTelemetry() async {
        guard hasBackend, telemetrySync == nil else { return }
        let preferences = Telemetry.shared.cloudPreferences
        guard let data = try? JSONSerialization.data(withJSONObject: preferences, options: .sortedKeys),
              data != telemetryPreferences || Date().timeIntervalSince(telemetrySynced) > 60 else { return }
        telemetrySync = Task {
            defer { telemetrySync = nil }
            do {
                _ = try await performCall("POST", "/v1/telemetry/preferences", preferences)
                telemetryPreferences = data
                telemetrySynced = Date()
                if let current = try? JSONSerialization.data(withJSONObject: Telemetry.shared.cloudPreferences, options: .sortedKeys), current != data {
                    Task { await syncTelemetry() }
                }
            } catch { }
        }
    }

    var selected: BoardWorkspace? {
        workspaces.first { $0.id == selectedID } ?? workspaces.first
    }
    enum HomeState { case loading, failed, empty, ready }
    var homeState: HomeState {
        if !workspaces.isEmpty { return .ready }
        if unavailable { return .failed }
        return loaded ? .empty : .loading
    }
    func workspace(_ id: String) -> BoardWorkspace? { workspaces.first { $0.id == id } }
    private func applyWorkspaces(_ list: [BoardWorkspace]) {
        let previous = selected?.id
        workspaces = list.filter { !$0.isArchived }
        if selected?.id != previous { sendFollow() }
    }
    func list(_ workspace: String) -> [BoardRequest] { requests[workspace] ?? [] }
    static let initialDoneLimit = 20
    static let moreDonePageSize = 30
    func doneCount(_ workspace: String) -> Int {
        max(doneTotal[workspace] ?? 0, list(workspace).filter { $0.status_ == .resolved }.count)
    }
    func hasMoreDoneRequests(_ workspace: String) -> Bool {
        hasMoreDone[workspace] == true
    }
    func thread(_ workspace: String, _ number: Int) -> BoardRequest? {
        let number = boardNumber(workspace, number)
        return threads["\(workspace)/\(number)"] ?? list(workspace).first { $0.number == number }
    }
    /// Requests that need you across all workspaces: the Workspaces tab badge.
    var needsYouCount: Int {
        workspaces.reduce(0) { total, p in
            total + (requests[p.id].map { $0.filter { $0.status_.needsYou }.count } ?? p.needs_you ?? 0)
        }
    }

    // MARK: Reading

    /// True when the store has either a live Go core or an injected board caller.
    private var hasBackend: Bool { core != nil || boardCaller != nil }

    /// FEN-830: where this phone's notifications go (PushNotifications).
    func registerPushDevice(device: String, handle: String, name: String) async throws {
        _ = try await call("POST", "/v1/push/devices", ["device": device, "handle": handle, "name": name])
    }

    /// FEN-849: stop this phone's notifications from this board (sign-out).
    func removePushDevice(device: String) async throws {
        let path = device.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed.subtracting(CharacterSet(charactersIn: "/"))) ?? device
        _ = try await call("DELETE", "/v1/push/devices/\(path)")
    }

    private func call(_ method: String, _ path: String, _ body: Any? = nil) async throws -> Data {
        Task { await syncTelemetry() }
        let sending = method == "POST" && (path.hasSuffix("/messages") || path.hasSuffix("/continue") || path.hasSuffix("/requests"))
        let span = sending ? Telemetry.shared.begin(.messageSend) : nil
        var extra: [String: Any] = sending ? ["message_kind": path.contains("/main/") ? "channel" : path.hasSuffix("/requests") ? "request" : "followup"] : [:]
        do {
            let value = try await performCall(method, path, body)
            if sending, let result = try? JSONSerialization.jsonObject(with: value) as? [String: Any],
               let raw = result["trace"], let data = try? JSONSerialization.data(withJSONObject: raw),
               let trace = try? JSONDecoder().decode(Telemetry.Trace.self, from: data) {
                Telemetry.shared.sent(trace)
                extra.merge(trace.fields) { _, new in new }
            }
            Telemetry.shared.finish(span, extra: extra)
            return value
        } catch {
            Telemetry.shared.finish(span, error: error, extra: extra)
            throw error
        }
    }

    private func performCall(_ method: String, _ path: String, _ body: Any?) async throws -> Data {
        if let boardCaller { return try await boardCaller(method, path, body) }
        guard let core else { throw WorkspaceError.demo }
        var text = ""
        if let body { text = String(decoding: try JSONSerialization.data(withJSONObject: body), as: UTF8.self) }
        let result = try await Task.detached { try goCall { core.board(method, path: path, body: text, error: $0) } }.value
        return Data(result.utf8)
    }

    private func get<T: Decodable>(_ path: String, as type: T.Type) async throws -> T {
        let operation: Telemetry.Operation?
        if path == "/v1/workspaces" { operation = .workspacesLoad }
        else if path.contains("/requests?") { operation = .threadsLoad }
        else if path.contains("/main/bare") || path.contains("/requests/") { operation = .messagesLoad }
        else { operation = nil }
        let bounded = operation == .messagesLoad || operation == .threadsLoad
        var attempt = 1
        while true {
            try Task.checkCancellation()
            let span = operation.flatMap { Telemetry.shared.begin($0) }
            do {
                let data: Data
                if bounded {
                    data = try await withDeadline(Self.readDeadline) { try await self.call("GET", path) }
                } else {
                    data = try await call("GET", path)
                }
                let value = try JSONDecoder().decode(T.self, from: data)
                Telemetry.shared.finish(span, extra: ["attempts": attempt])
                return value
            } catch {
                Telemetry.shared.finish(span, error: error, extra: ["attempts": attempt])
                guard bounded, attempt < Self.workspaceListAttempts, !(error is CancellationError), !Task.isCancelled else { throw error }
                attempt += 1
                try await Task.sleep(for: .seconds(2))
            }
        }
    }

    /// FEN-650: the models Fennec replies on, in the order set in Settings
    /// (one setting for every workspace, kept on the cloud computer).
    func modelOrder() async throws -> ModelOrderList {
        if core == nil && boardCaller == nil { return ModelOrderList.demo }
        return try await get("/v1/model_order", as: ModelOrderList.self)
    }

    func saveModelOrder(_ providers: [String]) async throws -> ModelOrderList {
        if core == nil && boardCaller == nil { return ModelOrderList.demo.ordered(providers) }
        return try JSONDecoder().decode(ModelOrderList.self, from: try await call("POST", "/v1/model_order", ["providers": providers]))
    }

    func wakeups(_ workspace: String, before: String? = nil, limit: Int = 30) async throws -> WakeupsFeed {
        if !hasBackend {
            return WakeupsFeed(days: 7, total: 0, maxHour: 0, tzOffset: 0, heatmap: [], events: [], nextBefore: nil, hasMore: false)
        }
        let tz = TimeZone.current.secondsFromGMT() / 60
        var path = "/v1/workspaces/\(workspace)/wakeups?tz_offset=\(tz)&limit=\(limit)"
        if let before, !before.isEmpty {
            path += "&before=\(before)&heatmap=0"
        }
        return try await get(path, as: WakeupsFeed.self)
    }

    func subscriptionUsage(waitStamp: String? = nil) async throws -> SubscriptionUsage {
        if !hasBackend {
            return SubscriptionUsage.demo()
        }
        let path: String
        if let stamp = waitStamp, !stamp.isEmpty {
            let encoded = stamp.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? stamp
            path = "/v1/usage/wait/\(encoded)"
        } else {
            path = "/v1/usage"
        }
        return try await get(path, as: SubscriptionUsage.self)
    }

    func resetSubscriptionUsage(account: String, credit: String) async throws -> UsageResetResult {
        if !hasBackend {
            return UsageResetResult(code: "reset", usage: SubscriptionUsage.demo())
        }
        let data = try await call("POST", "/v1/usage/reset", [
            "provider": "codex",
            "account": account,
            "credit": credit,
            "confirmed": true,
        ])
        return try JSONDecoder().decode(UsageResetResult.self, from: data)
    }

    func routineChannel(_ workspace: String, before: Int? = nil) async throws -> RoutineChannel {
        if !hasBackend { return RoutineChannel(messages: [], working: false) }
        let page = before.map { "/before/\($0)/last/80" } ?? "/last/80"
        let channel = try await get("/v1/workspaces/\(workspace)/main/bare\(page)", as: RoutineChannel.self)
        for message in channel.messages ?? [] { Telemetry.shared.reply("client_reply_received", traces: message.traces ?? []) }
        return channel
    }

    func sendRoutineMessage(_ workspace: String, text: String, quote: Int? = nil) async throws {
        var payload: [String: Any] = ["author": author, "body": text]
        if let quote {
            payload["quote"] = quote
        }
        let identity = "\(cache?.lastPathComponent ?? "demo")\u{0}\(author)\u{0}\(workspace)"
        let name = SHA256.hash(data: Data(identity.utf8)).map { String(format: "%02x", $0) }.joined()
        let directory = URL.applicationSupportDirectory.appending(path: "Fennec/PendingMessages", directoryHint: .isDirectory)
        let pending = directory.appending(path: "\(name).json")
        if let data = try? Data(contentsOf: pending),
           let saved = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
           saved["body"] as? String == text,
           saved["quote"] as? Int == payload["quote"] as? Int,
           let key = saved["client_message_id"] as? String, !key.isEmpty {
            payload = saved
        } else {
            payload["client_message_id"] = UUID().uuidString
        }
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try JSONSerialization.data(withJSONObject: payload).write(to: pending, options: .atomic)
        _ = try await call("POST", "/v1/workspaces/\(workspace)/main/messages", payload)
        if let data = try? Data(contentsOf: pending),
           let saved = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
           saved["client_message_id"] as? String == payload["client_message_id"] as? String {
            try? FileManager.default.removeItem(at: pending)
        }
    }

    func channelThumbnails(_ workspace: String, message: Int) async throws -> [String: String] {
        struct Response: Decodable { var thumbnails: [String: String] }
        return try await get("/v1/workspaces/\(workspace)/main/thumbnails/\(message)", as: Response.self).thumbnails
    }

    func decideRoutine(_ workspace: String, message: Int, decision: String) async throws {
        _ = try await call("POST", "/v1/workspaces/\(workspace)/main/forms/\(message)", ["author": author, "action": decision == "reject" ? "decline" : decision])
    }

    func submitForm(_ workspace: String, message: Int, form: MessageForm, values: [String: FormValue], secrets: [String: String], action: String) async throws -> MessageForm {
        let encoded = try JSONEncoder().encode(values)
        let fields = try JSONSerialization.jsonObject(with: encoded)
        var payload: [String: Any] = ["author": author, "values": fields, "secrets": secrets, "action": action]
        if secrets.values.contains(where: { !$0.isEmpty }) {
            let formJSON = String(decoding: try JSONEncoder().encode(form), as: UTF8.self)
            let submissionJSON = String(decoding: try JSONSerialization.data(withJSONObject: payload), as: UTF8.self)
            var error: NSError?
            let sealed = FennecmobileSealFormSubmission(workspace, message, formJSON, submissionJSON, &error)
            if let error { throw error }
            guard let result = try JSONSerialization.jsonObject(with: Data(sealed.utf8)) as? [String: Any] else { throw URLError(.cannotParseResponse) }
            payload = result
        }
        struct Response: Decodable { var form: MessageForm }
        return try JSONDecoder().decode(Response.self, from: try await call("POST", "/v1/workspaces/\(workspace)/main/forms/\(message)", payload)).form
    }

    /// One refresh of the open workspace: the workspace list and its requests, read at
    /// the same time (FEN-60). A refresh asked for while one is running
    /// waits for that one instead of starting a second.
    func refresh() async {
        guard hasBackend else { return }
        let target = selected?.id ?? selectedID
        if let running = refreshing, refreshingFor == target {
            await running.value
            return
        }
        let requestsOnly = target != refreshingFor && target.flatMap { workspace($0) } != nil
        let task = Task { await readBoard(workspace: target, requestsOnly: requestsOnly) }
        refreshing = task
        refreshingFor = target
        await task.value
        if refreshing == task { refreshing = nil }
    }

    @ObservationIgnored private var refreshing: Task<Void, Never>?
    @ObservationIgnored private var refreshingFor: String?
    @ObservationIgnored private var reportingTimeZone = false

    private struct RequestPageResult {
        var items: [BoardRequest]
        var doneTotal: Int?
        var doneNext: Int
        var hasMoreDone: Bool
    }

    private func decodeRequestPage(_ data: Data) throws -> RequestPageResult {
        let decoder = JSONDecoder()
        if let page = try? decoder.decode(BoardRequestPage.self, from: data) {
            return RequestPageResult(
                items: page.items,
                doneTotal: page.done_total,
                doneNext: page.done_next ?? 0,
                hasMoreDone: page.has_more_done ?? false
            )
        }
        // Compatibility with older servers that ignore paged=1 and return a JSON array.
        let items = try decoder.decode([BoardRequest].self, from: data)
        return RequestPageResult(items: items, doneTotal: nil, doneNext: 0, hasMoreDone: false)
    }

    private func readRequests(_ workspace: String?) async throws -> RequestPageResult? {
        guard let workspace else { return nil }
        let data = try await call("GET", "/v1/workspaces/\(workspace)/requests?view=mobile&paged=1&done_limit=\(Self.initialDoneLimit)")
        return try decodeRequestPage(data)
    }

    private func readBoard(workspace guess: String?, requestsOnly: Bool) async {
        let switchStarted = workspaceSwitchSpan?.started
        let selection = selectedID
        do {
            // The open workspace is known from the last read (or the saved
            // choice), so its requests needn't wait for the workspace list.
            if requestsOnly {
                if let guess { try await loadRequests(guess) }
            } else {
                async let workspaceList = loadWorkspaceList()
                async let early = withDeadline(Self.readDeadline) { try await self.readRequests(guess) }
                let (workspacesRead, page) = try await (workspaceList, early)
                applyWorkspaces(workspacesRead)
                loaded = true
                if let guess, let page { applyRequestPage(guess, page) }
                if let id = selected?.id, id != guess, selectedID == selection {
                    try await loadRequests(id)
                }
            }
            guard selectedID == selection else { return }
            unavailable = false
            lastSync = .now
            saveCache()
            if selected?.id == guess, workspaceSwitchSpan?.started == switchStarted {
                Telemetry.shared.finish(workspaceSwitchSpan)
                workspaceSwitchSpan = nil
            }
            Task { await reportTimeZone() }
        } catch {
            guard selectedID == selection else { return }
            if workspaceSwitchSpan?.started == switchStarted {
                Telemetry.shared.finish(workspaceSwitchSpan, error: error)
                workspaceSwitchSpan = nil
            }
            unavailable = true
        }
        loaded = true
    }

    /// FEN-1028: how long one read of the workspace list (or the open workspace's
    /// requests) may take. 0.1.126 waited 161 s and 792 s on a stalled native
    /// call before failing, and every refresh queued behind it.
    static let readDeadline: Duration = .seconds(20)
    /// Tries of the workspace list before the page shows its load failure.
    static let workspaceListAttempts = 2

    /// The workspace list, each try bounded by `readDeadline`; a failed try is
    /// retried once by itself. Each try is one workspaces_load event, so a
    /// timeout is reported as one rather than as the late failure.
    private func loadWorkspaceList() async throws -> [BoardWorkspace] {
        var attempt = 1
        while true {
            let span = Telemetry.shared.begin(.workspacesLoad)
            do {
                let list = try await withDeadline(Self.readDeadline) {
                    try JSONDecoder().decode([BoardWorkspace].self, from: try await self.call("GET", "/v1/workspaces"))
                }
                Telemetry.shared.finish(span, extra: ["attempts": attempt])
                return list
            } catch {
                Telemetry.shared.finish(span, error: error, extra: ["attempts": attempt])
                guard attempt < Self.workspaceListAttempts, !(error is CancellationError) else { throw error }
                attempt += 1
                try await Task.sleep(for: .seconds(2))
            }
        }
    }

    /// Runs `operation` but stops waiting after `limit` with a timeout error.
    /// A native call cannot be stopped; its late answer is dropped.
    private func withDeadline<T>(_ limit: Duration, _ operation: @escaping @MainActor () async throws -> T) async throws -> T {
        let race = DeadlineRace<T>()
        return try await withCheckedThrowingContinuation { continuation in
            race.continuation = continuation
            race.work = Task { @MainActor in
                do { race.finish(.success(try await operation())) } catch { race.finish(.failure(error)) }
            }
            race.timer = Task { @MainActor in
                try? await Task.sleep(for: limit)
                if !Task.isCancelled { race.finish(.failure(URLError(.timedOut))) }
            }
        }
    }

    /// Tells the board the phone's time zone, so the agent on the cloud
    /// computer writes times in the person's own (FEN-469). Sent only when it
    /// differs from what this phone sent last: a Mac at home and the phone
    /// abroad don't take turns overwriting each other's.
    private func reportTimeZone() async {
        let zone = TimeZone.autoupdatingCurrent.identifier
        let key = "workspaces.timeZone"
        guard !reportingTimeZone, !zone.isEmpty, defaults.string(forKey: key) != zone else { return }
        reportingTimeZone = true
        defer { reportingTimeZone = false }
        if (try? await call("POST", "/v1/time_zone", ["time_zone": zone])) != nil {
            defaults.set(zone, forKey: key)
        }
    }

    func loadRequests(_ workspace: String) async throws {
        let data = try await withDeadline(Self.readDeadline) {
            try await self.call("GET", "/v1/workspaces/\(workspace)/requests?view=mobile&paged=1&done_limit=\(Self.initialDoneLimit)")
        }
        applyRequestPage(workspace, try decodeRequestPage(data))
    }

    private func applyRequestPage(_ workspace: String, _ page: RequestPageResult) {
        let freshNumbers = Set(page.items.map(\.number))
        var merged = page.items
        if let doneTotalValue = page.doneTotal {
            // Preserve older resolved rows already paginated into memory so a
            // refresh does not collapse DoneView back to the first page.
            if let existing = boardRows[workspace] {
                let olderDone = existing.filter { $0.status_ == .resolved && !freshNumbers.contains($0.number) }
                merged.append(contentsOf: olderDone)
            }
            let loadedDoneCount = merged.filter { $0.status_ == .resolved }.count
            doneTotal[workspace] = max(doneTotalValue, loadedDoneCount)
            let more = page.hasMoreDone && loadedDoneCount < doneTotalValue
            doneNext[workspace] = more ? max(page.doneNext, loadedDoneCount) : 0
            hasMoreDone[workspace] = more
        } else {
            doneTotal[workspace] = merged.filter { $0.status_ == .resolved }.count
            doneNext[workspace] = 0
            hasMoreDone[workspace] = false
        }
        applyRequests(workspace, merged)
    }

    /// Loads the next page of older resolved threads for `workspace` (FEN-853).
    func loadMoreDone(_ workspace: String) async {
        guard hasBackend, !loadingMoreDone.contains(workspace), hasMoreDone[workspace] == true else { return }
        let loadedDone = (boardRows[workspace] ?? list(workspace)).filter { $0.status_ == .resolved }.count
        let offset = max(doneNext[workspace] ?? 0, loadedDone)
        loadingMoreDone.insert(workspace)
        defer { loadingMoreDone.remove(workspace) }
        do {
            let data = try await call("GET", "/v1/workspaces/\(workspace)/requests?view=mobile&paged=1&status=resolved&offset=\(offset)&limit=\(Self.moreDonePageSize)")
            let page = try decodeRequestPage(data)
            var existing = boardRows[workspace] ?? list(workspace)
            var byNumber = Dictionary(existing.enumerated().map { ($0.element.number, $0.offset) }, uniquingKeysWith: { first, _ in first })
            for item in page.items {
                if let index = byNumber[item.number] {
                    existing[index] = item
                } else {
                    byNumber[item.number] = existing.count
                    existing.append(item)
                }
            }
            let newLoadedDone = existing.filter { $0.status_ == .resolved }.count
            if let doneTotalValue = page.doneTotal {
                doneTotal[workspace] = max(doneTotalValue, newLoadedDone)
                let more = page.hasMoreDone && !page.items.isEmpty && newLoadedDone < doneTotalValue
                doneNext[workspace] = more ? page.doneNext : 0
                hasMoreDone[workspace] = more
            } else {
                doneTotal[workspace] = newLoadedDone
                doneNext[workspace] = 0
                hasMoreDone[workspace] = false
            }
            applyRequests(workspace, existing)
            saveCache()
        } catch {
            // Keep existing rows; scrolling again retries.
        }
    }

    private func applyRequests(_ workspace: String, _ read: [BoardRequest]) {
        boardRows[workspace] = read
        var list = read
        for i in list.indices where pendingStatus.contains("\(workspace)/\(list[i].number)") {
            if let local = requests[workspace]?.first(where: { $0.number == list[i].number }) { list[i].status = local.status }
        }
        for i in list.indices {
            guard let pending = pendingReplies["\(workspace)/\(list[i].number)"]?.filter({ !$0.sent }), !pending.isEmpty else { continue }
            list[i].status = "working"
            list[i].failure = nil
            list[i].failure_code = nil
            if let last = pending.last?.message { list[i].latest = last }
        }
        // New requests still on their way, or posted after this list was
        // read, stay in it until the board lists them (FEN-58).
        for (key, local) in localRequests.sorted(by: { $0.key < $1.key }) where key == "\(workspace)/\(local.number)" {
            if list.contains(where: { $0.number == local.number }) { localRequests[key] = nil } else { list.append(local) }
        }
        requests[workspace] = list
        if me.isEmpty { me = Self.person(in: list) }
    }

    // MARK: Pushed changes (FEN-60)

    /// The board pushes changes over one `fennec-terminal board-watch`
    /// stream while the Workspaces tab is open and the app is in front; polling
    /// is only a fallback then (an older cloud computer, a dropped link).
    @ObservationIgnored private var watch: FennecmobileBoardWatch?
    @ObservationIgnored private var watchStarting = false
    @ObservationIgnored private var watchWanted = false
    @ObservationIgnored private var watchRetry: Task<Void, Never>?
    /// The board's own rows of the open workspace, before the phone's pending
    /// changes are laid over them: what a pushed change applies to.
    @ObservationIgnored private var boardRows: [String: [BoardRequest]] = [:]
    /// The thread on screen, followed by the stream.
    @ObservationIgnored private var followedThread = 0
    /// When the stream last said anything (it pings every 20 s); nil until
    /// its first event, so a stream that fails at once never counts as live.
    @ObservationIgnored private(set) var lastPush: Date?
    @ObservationIgnored private var watchOpened = Date.distantPast
    /// The current stream's receiver; events from an older one are dropped.
    @ObservationIgnored private var sink: BoardSink?
    /// True while changes arrive by push; the views then poll rarely.
    var live: Bool { !workspaces.isEmpty && loaded && !unavailable && watch != nil && lastPush.map { Date.now.timeIntervalSince($0) < 45 } == true }
    /// A stream is opening and hasn't said anything yet. Its first events
    /// are the workspaces and the whole list, so reading them as well would
    /// fetch the list twice over the same slow link (FEN-248).
    var watchPending: Bool {
        watchStarting || (watch != nil && (lastPush == nil || selected.map({ requests[$0.id] == nil }) == true))
    }

    /// Opens the stream if it isn't open. Safe to call often.
    func startWatching() {
        // Not from the background (a refresh iOS woke the app for, the
        // home list's loop finishing a sleep): the stream is for the screen.
        guard let core, UIApplication.shared.applicationState != .background else { return }
        watchWanted = true
        if let watch, Date.now.timeIntervalSince(lastPush ?? watchOpened) > 45 {
            // Nothing, not even a ping: the link died under it (sleep, network change).
            self.watch = nil
            Task.detached { watch.close() }
        }
        guard watch == nil, !watchStarting else { return }
        watchStarting = true
        let sink = BoardSink(store: self)
        self.sink = sink
        lastPush = nil
        watchOpened = .now
        Task {
            let opened = await Task.detached { try? core.watchBoard(sink) }.value
            watchStarting = false
            guard let opened else { retryWatching(after: 10); return }
            guard watchWanted, self.sink === sink else { Task.detached { opened.close() }; return }
            watch = opened
            sendFollow()
        }
    }

    /// Closes the stream (the app went to the background).
    func stopWatching() {
        AttachmentAudio.shared.stop()
        watchWanted = false
        watchRetry?.cancel()
        if let watch { Task.detached { watch.close() } }
        watch = nil
        sink = nil
        lastPush = nil
    }

    /// The thread on screen, or 0 when none: pushed too while it is open.
    func follow(thread number: Int, in workspace: String) {
        guard workspace == selected?.id || workspace == selectedID else { return }
        let number = max(number > 0 ? boardNumber(workspace, number) : 0, 0)
        guard number != followedThread else { return }
        followedThread = number
        sendFollow()
    }

    /// Whether the stream is pushing this thread (else its page polls it).
    func pushes(thread number: Int, in workspace: String) -> Bool {
        live && followedThread > 0 && followedThread == boardNumber(workspace, number) && workspace == (selected?.id ?? selectedID)
    }

    func unfollow(thread number: Int, in workspace: String) {
        if followedThread > 0, followedThread == boardNumber(workspace, number) { follow(thread: 0, in: workspace) }
    }

    private func sendFollow() {
        guard let watch, let workspace = selected?.id ?? selectedID else { return }
        let thread = followedThread
        Task.detached { try? watch.follow(workspace, thread: thread) }
    }

    private func retryWatching(after seconds: Double) {
        watchRetry?.cancel()
        watchRetry = Task { [weak self] in
            try? await Task.sleep(for: .seconds(seconds))
            guard !Task.isCancelled, let self, self.watchWanted else { return }
            self.startWatching()
        }
    }

    fileprivate func watchClosed(_ message: String, from sink: BoardSink) {
        guard sink === self.sink else { return }
        self.sink = nil
        watch = nil
        lastPush = nil
        // An older cloud computer has no board-watch: it fails at once.
        // Poll meanwhile and look again now and then.
        if watchWanted { retryWatching(after: message.isEmpty ? 2 : 30) }
    }

    fileprivate func pushed(_ text: String, from sink: BoardSink) {
        guard sink === self.sink else { return }
        let data = Data(text.utf8)
        let decoder = JSONDecoder()
        guard let kind = try? decoder.decode(PushKind.self, from: data) else { return }
        switch kind.type {
        case "workspaces", "projects":
            guard let event = try? decoder.decode(WorkspacesPush.self, from: data) else { return }
            applyWorkspaces(event.workspaces)
            markSynced()
        case "requests":
            guard let event = try? decoder.decode(RequestsPush.self, from: data) else { return }
            let rows: [BoardRequest]
            if event.reset == true, let all = event.requests {
                rows = all
            } else if let order = event.order, let changed = event.changed, let base = boardRows[event.workspace] {
                var byNumber = Dictionary(base.map { ($0.number, $0) }, uniquingKeysWith: { $1 })
                for row in changed { byNumber[row.number] = row }
                rows = order.compactMap { byNumber[$0] }
            } else { return }
            doneTotal[event.workspace] = rows.filter { $0.status_ == .resolved }.count
            doneNext[event.workspace] = 0
            hasMoreDone[event.workspace] = false
            withAnimation(.smooth(duration: 0.25)) { applyRequests(event.workspace, rows) }
            markSynced()
        case "thread":
            guard let event = try? decoder.decode(ThreadPush.self, from: data), let thread = event.thread else { return }
            applyThread(event.workspace, event.number, thread)
        default: break // ping
        }
        lastPush = .now
    }

    private func markSynced() {
        if selected.map({ requests[$0.id] != nil }) ?? true { unavailable = false }
        lastSync = .now
        loaded = true
        saveCache()
    }

    // MARK: Last list on disk (FEN-60)

    /// Where the last list read is kept, so the Workspaces tab opens on it at
    /// once (like the session list) while the fresh one is read.
    @ObservationIgnored var cache: URL?

    @ObservationIgnored private var saved: Cached?

    struct Cached: Codable, Equatable {
        var workspaces: [BoardWorkspace]
        var workspace: String
        var requests: [BoardRequest]
        var doneTotal: Int?
        var doneNext: Int?
        var hasMoreDone: Bool?

        private enum CodingKeys: String, CodingKey { case workspaces, workspace, requests, doneTotal, doneNext, hasMoreDone }
        /// The names a version before FEN-1272 saved the list under.
        private enum LegacyKeys: String, CodingKey { case projects, project }

        init(workspaces: [BoardWorkspace], workspace: String, requests: [BoardRequest], doneTotal: Int?, doneNext: Int?, hasMoreDone: Bool?) {
            self.workspaces = workspaces
            self.workspace = workspace
            self.requests = requests
            self.doneTotal = doneTotal
            self.doneNext = doneNext
            self.hasMoreDone = hasMoreDone
        }

        init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            let legacy = try decoder.container(keyedBy: LegacyKeys.self)
            workspaces = try c.decodeIfPresent([BoardWorkspace].self, forKey: .workspaces) ?? legacy.decode([BoardWorkspace].self, forKey: .projects)
            workspace = try c.decodeIfPresent(String.self, forKey: .workspace) ?? legacy.decode(String.self, forKey: .project)
            requests = try c.decode([BoardRequest].self, forKey: .requests)
            doneTotal = try c.decodeIfPresent(Int.self, forKey: .doneTotal)
            doneNext = try c.decodeIfPresent(Int.self, forKey: .doneNext)
            hasMoreDone = try c.decodeIfPresent(Bool.self, forKey: .hasMoreDone)
        }
    }

    static func cacheURL(_ environment: RuntaEnvironment) -> URL {
        URL.cachesDirectory.appending(path: "workspaces-\(environment.rawValue).json")
    }

    /// The cached list belongs to the account that signed out.
    static func clearCache(_ environment: RuntaEnvironment) {
        try? FileManager.default.removeItem(at: cacheURL(environment))
    }

    fileprivate func loadCache() {
        #if DEBUG || PERF_BENCHMARK
        let cacheStart = CACurrentMediaTime()
        #endif
        guard let cache, let data = try? Data(contentsOf: cache),
              let saved = try? JSONDecoder().decode(Cached.self, from: data), !saved.workspaces.isEmpty else { return }
        #if DEBUG || PERF_BENCHMARK
        if PerfLaunchConfig.cachedLaunch {
            PerfBuild.cacheLoadMs = (CACurrentMediaTime() - cacheStart) * 1000
            PerfBuild.cacheContents = ["workspaces": saved.workspaces.count, "requests": saved.requests.count, "bytes": data.count]
        }
        #endif
        workspaces = saved.workspaces.filter { !$0.isArchived }
        requests[saved.workspace] = saved.requests
        if let savedDoneTotal = saved.doneTotal { doneTotal[saved.workspace] = savedDoneTotal }
        if let savedDoneNext = saved.doneNext { doneNext[saved.workspace] = savedDoneNext }
        if let savedHasMore = saved.hasMoreDone { hasMoreDone[saved.workspace] = savedHasMore }
        self.saved = saved
        loaded = true
    }

    #if DEBUG || PERF_BENCHMARK
    func preparePerfCache() throws {
        guard let id = selected?.id, let rows = requests[id], !workspaces.isEmpty else {
            throw CocoaError(.fileWriteUnknown)
        }
        let snapshot = Cached(workspaces: workspaces, workspace: id, requests: rows.filter { $0.number > 0 },
                              doneTotal: doneTotal[id], doneNext: doneNext[id], hasMoreDone: hasMoreDone[id])
        let data = try JSONEncoder().encode(snapshot)
        try data.write(to: Self.cacheURL(RuntaEnvironment.saved), options: .atomic)
        let contents = ["workspaces": snapshot.workspaces.count, "requests": snapshot.requests.count, "bytes": data.count]
        try JSONSerialization.data(withJSONObject: contents).write(
            to: URL(fileURLWithPath: "/tmp/fennec-ios-perf/cache-prepared"), options: .atomic)
    }

    static func cachedPerformanceStore() -> WorkspaceStore {
        let store = WorkspaceStore(core: nil)
        store.cache = cacheURL(RuntaEnvironment.saved)
        store.loadCache()
        store.selectedID = store.saved?.workspace
        return store
    }
    #endif

    private func saveCache() {
        guard let cache, let id = selected?.id, let rows = requests[id] else { return }
        // Only what the board said: no stand-ins for requests still being sent.
        let current = Cached(
            workspaces: workspaces,
            workspace: id,
            requests: rows.filter { $0.number > 0 },
            doneTotal: doneTotal[id],
            doneNext: doneNext[id],
            hasMoreDone: hasMoreDone[id]
        )
        guard current != saved else { return }
        saved = current
        Task.detached(priority: .utility) {
            guard let data = try? JSONEncoder().encode(current) else { return }
            try? data.write(to: cache, options: .atomic)
        }
    }

    @ObservationIgnored private var threadLoads: [String: Task<BoardRequest, Error>] = [:]

    func loadThread(_ workspace: String, _ number: Int) async {
        let number = boardNumber(workspace, number)
        guard hasBackend, number > 0 else { return }
        let key = "\(workspace)/\(number)"
        let pending = threadLoads[key]
        let task = pending ?? Task { try await self.get("/v1/workspaces/\(workspace)/requests/\(number)?view=mobile", as: BoardRequest.self) }
        if pending == nil { threadLoads[key] = task }
        defer { if pending == nil { threadLoads[key] = nil } }
        if let request = try? await task.value {
            Telemetry.shared.reply("client_reply_received", traces: (request.messages ?? []).compactMap(\.trace))
            threadFailingSince[key] = nil
            threadLoadFailed.remove(key)
            applyThread(workspace, number, request)
        } else if threads[key] == nil {
            let since = threadFailingSince[key] ?? .now
            threadFailingSince[key] = since
            if Date.now.timeIntervalSince(since) >= LoadFailure.after, !threadLoadFailed.contains(key) {
                threadLoadFailed.insert(key)
            }
        }
    }

    private func applyThread(_ workspace: String, _ number: Int, _ read: BoardRequest) {
        var request = read
        if pendingStatus.contains("\(workspace)/\(number)"), let local = thread(workspace, number) { request.status = local.status }
        mergePendingReplies(workspace, number, into: &request)
        guard threads["\(workspace)/\(number)"] != request else { return }
        threads["\(workspace)/\(number)"] = request
        if var list = requests[workspace], let i = list.firstIndex(where: { $0.number == number }) {
            list[i].status = request.status
            list[i].title = request.title
            requests[workspace] = list
        }
    }

    static func person(in list: [BoardRequest]) -> String {
        var counts: [String: Int] = [:]
        for r in list { if let a = r.author, !a.isEmpty { counts[a, default: 0] += 1 } }
        return counts.max { $0.value < $1.value }?.key ?? ""
    }

    // MARK: Changing

    /// Runs a change, then reloads what it touched. False if it failed.
    @discardableResult
    private func change(_ workspace: String, number: Int? = nil, _ work: () async throws -> Void) async -> Bool {
        if !hasBackend { return true }
        do {
            try await work()
            try? await loadRequests(workspace)
            if let number { await loadThread(workspace, number) }
            return true
        } catch {
            actionError = error.localizedDescription
            return false
        }
    }

    // MARK: New requests (FEN-58)

    /// New requests shown before the board has them, by "workspace/number":
    /// stand-ins with a negative number while the POST is on its way, then
    /// the board's request until a list read includes it.
    private var localRequests: [String: BoardRequest] = [:]
    /// The board's number for each stand-in it accepted: "workspace/-1" → 58.
    /// A thread opened on a stand-in keeps working after the POST answers.
    private var postedNumbers: [String: Int] = [:]
    @ObservationIgnored private var nextLocalNumber = -1
    /// A new request the board refused: the New request sheet opens again
    /// with it, so the text isn't lost.
    var unsent: UnsentRequest?

    /// The board's number for `number`, which may be a stand-in.
    func boardNumber(_ workspace: String, _ number: Int) -> Int {
        number < 0 ? postedNumbers["\(workspace)/\(number)"] ?? number : number
    }

    /// Waits for a stand-in to reach the board; nil if it was refused.
    private func onBoard(_ workspace: String, _ number: Int) async -> Int? {
        guard number < 0 else { return number }
        let key = "\(workspace)/\(number)"
        while localRequests[key] != nil { try? await Task.sleep(for: .milliseconds(100)) }
        return postedNumbers[key]
    }

    /// Sends a new request without waiting for the board, like Mark done
    /// (FEN-22): it shows as Running in the list and its thread at once,
    /// with a success tap, and the board's number takes over when the POST
    /// answers. Returns the number to open its thread with. A refused
    /// request is removed again and comes back in `unsent`.
    /// `agent` is the agent picked in the + menu; the board runs the request
    /// with it (FEN-110).
    func send(_ workspace: String, text: String, images: [BoardAttachment], agent: AgentKind? = nil) -> Int {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let first = trimmed.split(separator: "\n", omittingEmptySubsequences: true).first.map(String.init) ?? ""
        let title = first.isEmpty ? L10n.text("desktop.image_request") : String(first.prefix(200))
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        if !hasBackend { return demoPost(workspace, title: title, text: trimmed, agent: agent).number }

        let number = nextLocalNumber
        nextLocalNumber -= 1
        let key = "\(workspace)/\(number)"
        let at = ISO8601DateFormatter().string(from: .now)
        var local = BoardRequest(number: number, title: title, status: "working", author: author, created: at, updated: at)
        local.agent = agent?.launcherID
        local.messages = [BoardMessage(id: 1, author: author, body: trimmed, at: at, attachments: images.isEmpty ? nil : images)]
        local.latest = local.messages?.first
        localRequests[key] = local
        withAnimation(.smooth(duration: 0.3)) { requests[workspace, default: []].append(local) }

        var body: [String: Any] = ["title": title, "body": trimmed, "author": author, "attachments": attachmentsJSON(images)]
        if let agent { body["agent"] = agent.launcherID }
        Task {
            do {
                let request = try JSONDecoder().decode(BoardRequest.self, from: try await call("POST", "/v1/workspaces/\(workspace)/requests", body))
                postedNumbers[key] = request.number
                localRequests[key] = nil
                localRequests["\(workspace)/\(request.number)"] = request
                withAnimation(.smooth(duration: 0.3)) {
                    var rows = self.list(workspace).filter { $0.number != number }
                    if !rows.contains(where: { $0.number == request.number }) { rows.append(request) }
                    requests[workspace] = rows
                }
                try? await loadRequests(workspace)
            } catch {
                localRequests[key] = nil
                withAnimation(.smooth(duration: 0.3)) { requests[workspace]?.removeAll { $0.number == number } }
                UINotificationFeedbackGenerator().notificationOccurred(.error)
                unsent = UnsentRequest(workspace: workspace, number: number, text: text, images: images, agent: agent, error: error.localizedDescription)
            }
        }
        return number
    }

    // MARK: Replies (FEN-58)

    /// A reply on its way to the board, shown in the thread at once.
    struct PendingReply {
        var message: BoardMessage
        /// The board's message count that means it has this reply.
        var arrivedAt: Int
        var sent = false
    }
    /// By "workspace/number", oldest first.
    private var pendingReplies: [String: [PendingReply]] = [:]
    @ObservationIgnored private var nextLocalMessage = -1

    /// Puts replies the board doesn't list yet at the end of `request`, and
    /// forgets the ones it has. Unsent ones keep the thread Running.
    private func mergePendingReplies(_ workspace: String, _ number: Int, into request: inout BoardRequest) {
        let key = "\(workspace)/\(number)"
        guard var pending = pendingReplies[key] else { return }
        let count = request.messages?.count ?? 0
        pending.removeAll { $0.sent && count >= $0.arrivedAt }
        pendingReplies[key] = pending.isEmpty ? nil : pending
        let waiting = pending.filter { !$0.sent || count < $0.arrivedAt }
        if !waiting.isEmpty {
            request.messages = (request.messages ?? []) + waiting.map(\.message)
            request.latest = waiting.last?.message
        }
        if pending.contains(where: { !$0.sent }) {
            request.status = "working"
            request.running_since = waiting.last?.message.at ?? request.running_since
            request.failure = nil
            request.failure_code = nil
        }
    }

    /// A reply; it sends the request back to work at once (the desktop's
    /// continue_request; there is no Queued status, FEN-332). An empty reply
    /// is Retry.
    ///
    /// Like Mark done (FEN-22), it doesn't wait for the board (FEN-58): the
    /// message shows in the thread at once and the request turns Running.
    /// Replies to one thread reach the board in order. A failed one is
    /// taken out again, with an error tap; the thread puts its text back.
    func reply(_ workspace: String, _ number: Int, text: String, images: [BoardAttachment] = []) async -> Bool {
        if !hasBackend { demoReply(workspace, number, text: text, images: images); return true }
        // A new request still being posted gets its board number first.
        guard let shown = await onBoard(workspace, boardNumber(workspace, number)) else { return false }
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let key = "\(workspace)/\(shown)"
        let previous = thread(workspace, shown)
        let id = nextLocalMessage
        nextLocalMessage -= 1
        let at = ISO8601DateFormatter().string(from: .now)
        let message = BoardMessage(id: id, author: author, body: body, at: at, attachments: images.isEmpty ? nil : images)
        let hasMessage = !body.isEmpty || !images.isEmpty
        let serverCount = (previous?.messages ?? []).filter { $0.id >= 0 }.count
        let ahead = pendingReplies[key]?.count ?? 0
        if hasMessage {
            pendingReplies[key, default: []].append(PendingReply(message: message, arrivedAt: serverCount + ahead + 1))
        }
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        withAnimation(.smooth(duration: 0.3)) {
            demoUpdate(workspace, shown) { r in
                if hasMessage {
                    r.messages = (r.messages ?? []) + [message]
                    r.latest = message
                }
                r.status = "working"
                r.running_since = at
                r.failure = nil
                r.failure_code = nil
            }
        }

        // Earlier replies to this thread go first.
        while let list = pendingReplies[key], let first = list.firstIndex(where: { !$0.sent }), list[first].message.id != id, hasMessage {
            try? await Task.sleep(for: .milliseconds(100))
        }
        let ok = await change(workspace) {
                _ = try await call("POST", "/v1/workspaces/\(workspace)/requests/\(shown)/continue",
                                   ["body": body, "author": author, "attachments": attachmentsJSON(images)])
                if let i = pendingReplies[key]?.firstIndex(where: { $0.message.id == id }) { pendingReplies[key]?[i].sent = true }
        }
        if ok {
            await loadThread(workspace, shown)
            return true
        }
        pendingReplies[key]?.removeAll { $0.message.id == id }
        if pendingReplies[key]?.isEmpty == true { pendingReplies[key] = nil }
        withAnimation(.smooth(duration: 0.3)) {
            demoUpdate(workspace, shown) { r in
                r.messages?.removeAll { $0.id == id }
                if pendingReplies[key]?.contains(where: { !$0.sent }) != true, let previous {
                    r.status = previous.status
                    r.failure = previous.failure
                    r.failure_code = previous.failure_code
                }
                r.latest = r.messages?.last
            }
        }
        UINotificationFeedbackGenerator().notificationOccurred(.error)
        return false
    }

    /// Mark done (FEN-22): the row and thread show Resolved at once, with a
    /// success tap; a failed change puts the old status back.
    func markDone(_ workspace: String, _ number: Int) async {
        await setStatus(workspace, number, "resolved")
    }

    /// Reopen: back to Needs you, as on the desktop.
    func reopen(_ workspace: String, _ number: Int) async {
        await setStatus(workspace, number, "you")
    }

    /// Requests whose status change is on its way to the board, by
    /// "workspace/number". Refreshes keep the local status meanwhile, and
    /// repeated taps do nothing.
    private(set) var pendingStatus: Set<String> = []

    /// The request just marked done, "workspace/number": its thread shows a
    /// Marked done banner with Undo for a few seconds.
    var justResolved: String?

    private func setStatus(_ workspace: String, _ number: Int, _ status: String) async {
        guard let number = await onBoard(workspace, number) else { return }
        let key = "\(workspace)/\(number)"
        // A change already showing (a second tap) does nothing; another
        // one (Undo) waits for the change in flight.
        guard thread(workspace, number)?.status != status else { return }
        while pendingStatus.contains(key) { try? await Task.sleep(for: .milliseconds(100)) }
        guard let previous = thread(workspace, number)?.status, previous != status else { return }
        let wasResolved = previous == "resolved"
        let willResolve = status == "resolved"
        if wasResolved != willResolve, let currentDone = doneTotal[workspace] {
            doneTotal[workspace] = max(0, currentDone + (willResolve ? 1 : -1))
        }
        withAnimation(.smooth(duration: 0.3)) { demoUpdate(workspace, number) { $0.status = status } }
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        justResolved = status == "resolved" ? key : nil
        if justResolved != nil {
            Task { try? await Task.sleep(for: .seconds(4)); if justResolved == key { justResolved = nil } }
        }
        if !hasBackend { return }
        pendingStatus.insert(key)
        do {
            let data: Data
            if status == "resolved" {
                data = try await call("POST", "/v1/workspaces/\(workspace)/requests/\(number)/actions?receipt=1", ["action": "done", "author": author])
            } else {
                data = try await call("PATCH", "/v1/workspaces/\(workspace)/requests/\(number)?receipt=1", ["status": status])
            }
            let receipt = try JSONDecoder().decode(BoardRequest.self, from: data)
            guard receipt.number == number else { throw URLError(.badServerResponse) }
            pendingStatus.remove(key)
            demoUpdate(workspace, number) {
                $0.status = receipt.status
                $0.updated = receipt.updated
                $0.running_since = receipt.running_since
                $0.failure = receipt.failure
                $0.failure_code = receipt.failure_code
                $0.closed = receipt.closed
            }
            saveCache()
        } catch {
            pendingStatus.remove(key)
            actionError = error.localizedDescription
            if justResolved == key { justResolved = nil }
            if wasResolved != willResolve, let currentDone = doneTotal[workspace] {
                doneTotal[workspace] = max(0, currentDone + (wasResolved ? 1 : -1))
            }
            withAnimation(.smooth(duration: 0.3)) { demoUpdate(workspace, number) { $0.status = previous } }
            UINotificationFeedbackGenerator().notificationOccurred(.error)
        }
    }

    /// Links `number` to `to` as "related" or "duplicate"; "" removes the link.
    func link(_ workspace: String, _ number: Int, to: Int, kind: String) async {
        if !hasBackend { demoLink(workspace, number, to: to, kind: kind); return }
        guard let number = await onBoard(workspace, number) else { return }
        await change(workspace, number: number) {
            _ = try await call("POST", "/v1/workspaces/\(workspace)/requests/\(number)/links", ["number": to, "kind": kind, "author": author])
        }
    }

    func update(_ workspace: String, _ change: [String: Any]) async -> Bool {
        if !hasBackend { return true }
        do {
            let updated = try JSONDecoder().decode(BoardWorkspace.self, from: try await call("PATCH", "/v1/workspaces/\(workspace)", change))
            if let i = workspaces.firstIndex(where: { $0.id == workspace }) { workspaces[i] = updated }
            return true
        } catch {
            actionError = error.localizedDescription
            return false
        }
    }

    func setWorkers(_ workspace: String, _ workers: [BoardWorker]) async {
        let previous = self.workspace(workspace)?.workers
        if let i = workspaces.firstIndex(where: { $0.id == workspace }) { workspaces[i].workers = workers }
        let body = workers.map { ["agent": $0.agent, "model": $0.model, "on": $0.on] as [String: Any] }
        if !(await update(workspace, ["workers": body])), let previous, let i = workspaces.firstIndex(where: { $0.id == workspace }) {
            workspaces[i].workers = previous
        }
    }

    /// FEN-622: the agents ready on the cloud computer (`GET /v1/agents`, the
    /// same source Desktop and the starter workspace use, FEN-603). Empty when
    /// the list cannot be read; new workspaces then fall back to Claude Code.
    func readyAgents() async -> [String] {
        struct Response: Decodable {
            struct Item: Decodable { var agent: String }
            var agents: [Item]?
        }
        guard let response = try? await get("/v1/agents", as: Response.self) else { return [] }
        return (response.agents ?? []).map(\.agent)
    }

    /// FEN-622: a new workspace uses every agent ready on the cloud computer as
    /// its Multiple-agents set and workers, matching Desktop (FEN-603). When
    /// none are known, fall back to Claude Code alone (no `agents` field).
    static func newWorkspaceBody(name: String, key: String, repository: String, org: String, readyAgents: [String]) -> [String: Any] {
        var body: [String: Any] = [
            "name": name,
            "org": org,
            "description": "",
            "repository": repository,
            "color": "#f38d25",
        ]
        if !key.isEmpty { body["key"] = key }
        var picked: [String] = []
        for agent in readyAgents where !agent.isEmpty && !picked.contains(agent) {
            picked.append(agent)
        }
        if picked.isEmpty {
            body["workers"] = [["agent": "claude", "model": "", "on": true]]
        } else {
            body["workers"] = picked.map { ["agent": $0, "model": "", "on": true] as [String: Any] }
            body["agents"] = picked
        }
        return body
    }

    func create(name: String, key: String, repository: String, org: String) async -> BoardWorkspace? {
        if core == nil && boardCaller == nil { return nil }
        let ready = await readyAgents()
        let body = Self.newWorkspaceBody(name: name, key: key, repository: repository, org: org, readyAgents: ready)
        do {
            let workspace = try JSONDecoder().decode(BoardWorkspace.self, from: try await call("POST", "/v1/workspaces", body))
            workspaces.append(workspace)
            selectedID = workspace.id
            try? await loadRequests(workspace.id)
            return workspace
        } catch {
            actionError = L10n.text("desktop.check_repository")
            return nil
        }
    }

    // MARK: Images

    func upload(_ data: Data) async throws -> BoardAttachment {
        guard let core else { return try demoUpload(data) }
        let json = try await Task.detached { try goCall { core.uploadImage(data, error: $0) } }.value
        return try JSONDecoder().decode(BoardAttachment.self, from: Data(json.utf8))
    }

    func imageData(_ attachment: BoardAttachment) async throws -> Data {
        guard let core else {
            guard let data = demoImages[attachment.id] else { throw WorkspaceError.demo }
            return data
        }
        let url = try await cachedAttachment(attachment)
        return try await Task.detached { try Data(contentsOf: url) }.value
    }

    func cachedAttachment(_ attachment: BoardAttachment) async throws -> URL {
        let root = URL.cachesDirectory.appending(path: "Fennec/Attachments", directoryHint: .isDirectory)
        guard let core else {
            guard let data = demoImages[attachment.id] else { throw WorkspaceError.demo }
            try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
            let url = root.appending(path: attachment.id + "." + URL(fileURLWithPath: attachment.name ?? "file.bin").pathExtension)
            try data.write(to: url, options: .atomic)
            return url
        }
        let path = try await Task.detached {
            try goCall { core.cachedAttachment(attachment.id, name: attachment.name ?? "file.bin", size: attachment.size, root: root.path, error: $0) }
        }.value
        return URL(fileURLWithPath: path)
    }

    var author: String { accountName ?? (me.isEmpty ? "me" : me) }

    /// FEN-631: the name shown for a person's message on this board. The
    /// board belongs to one account, so a message from neither an agent nor
    /// someone outside the workspace is that account's own and shows its name;
    /// older records keep the Mac login name they were written with, and it
    /// is shown only when no account name is known.
    static func shownAuthor(_ author: String?, account: String?) -> String {
        let author = author ?? ""
        guard let account = account?.trimmingCharacters(in: .whitespacesAndNewlines), !account.isEmpty,
              !["system", "agenda", "owner"].contains(author) else { return author }
        return account
    }

    func shownAuthor(_ author: String?) -> String { Self.shownAuthor(author, account: accountName) }

    private func attachmentsJSON(_ images: [BoardAttachment]) -> [[String: Any]] {
        images.compactMap { image in
            (try? JSONEncoder().encode(image)).flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] }
        }
    }
}

/// A new request the board refused (FEN-58), for the New request sheet.
struct UnsentRequest: Equatable {
    var workspace: String
    var number: Int
    var text: String
    var images: [BoardAttachment]
    var agent: AgentKind?
    var error: String
}

/// The first of an operation's answer and its deadline (WorkspaceStore.withDeadline).
@MainActor
private final class DeadlineRace<T> {
    var continuation: CheckedContinuation<T, Error>?
    var work: Task<Void, Never>?
    var timer: Task<Void, Never>?

    func finish(_ result: Result<T, Error>) {
        guard let continuation else { return }
        self.continuation = nil
        timer?.cancel()
        continuation.resume(with: result)
    }
}

enum WorkspaceError: LocalizedError {
    case demo
    var errorDescription: String? { L10n.text("ios.workspace_demo_only") }
}

// MARK: Demo (App Review demo and -PreviewSignedIn)

extension WorkspaceStore {
    /// The workspace store for a session store: live with its connection, or
    /// example workspaces in demo mode.
    static func matching(_ sessions: SessionStore, environment: RuntaEnvironment) -> WorkspaceStore {
        guard let core = sessions.core else { return demo() }
        let store = WorkspaceStore(core: core)
        store.cache = cacheURL(environment)
        store.loadCache()
        return store
    }

    static func demo() -> WorkspaceStore {
        let store = WorkspaceStore(core: nil)
        store.workspaces = [
            BoardWorkspace(id: "fennec", key: "THI", name: "Fennec",
                         workers: [BoardWorker(agent: "claude"), BoardWorker(agent: "codex")]),
            BoardWorkspace(id: "errand", key: "ERR", name: "Errand", workers: [BoardWorker(agent: "codex")]),
        ]
        store.selectedID = store.selectedID.flatMap { id in store.workspaces.contains { $0.id == id } ? id : nil } ?? "fennec"
        func request(_ n: Int, _ title: String, _ status: String, agent: String? = nil, minutes: Double, latest: String) -> BoardRequest {
            let at = ISO8601DateFormatter().string(from: .now.addingTimeInterval(-minutes * 60))
            var r = BoardRequest(number: n, title: title, status: status, author: "you", created: at, updated: at)
            r.agent = agent
            r.latest = BoardMessage(id: 1, author: agent == nil ? "you" : nil, agent: agent, body: latest, at: at)
            r.messages = [BoardMessage(id: 1, author: "you", body: title, at: at)]
            if let agent, status != "working" {
                r.messages?.append(BoardMessage(id: 2, agent: agent, body: latest, at: at))
            }
            return r
        }
        store.requests["fennec"] = [
            { () -> BoardRequest in
              var r = request(117, "Recognize linked requests", "review", agent: "claude", minutes: 12, latest: "References now show by title.")
              r.runs = [BoardRun(id: "r117", model: "claude-opus-5-5")]  // FEN-757: the model it ran on
              return r }(),
            { () -> BoardRequest in
              var r = request(121, "Reopen the last workspace and keep drafts", "working", agent: "claude", minutes: 16, latest: "Reopening the last workspace on launch…")
              r.session = "s3"  // the sample session that is working: its live card
              return r }(),
            request(119, "Show times in the local time zone", "working", agent: "claude", minutes: 18, latest: "Running go test ./internal/board…"),
            { () -> BoardRequest in
              var r = request(125, "Menu bar session count", "working", agent: "kimi", minutes: 20, latest: "Reading Panel.swift…")
              r.model = "magpie/kimi-code/k3.1-pro"  // asked for, not started yet
              return r }(),
            request(115, "Open session in a modal", "resolved", agent: "claude", minutes: 600, latest: "Session opens in a modal over the thread."),
        ]
        store.requests["errand"] = []
        store.me = "you"
        store.loaded = true
        store.lastSync = .now
#if DEBUG
        if let state = UserDefaults.standard.string(forKey: "PreviewWorkspacesState") {
            store.workspaces = []
            store.requests = [:]
            store.loaded = state != "loading"
            store.unavailable = state == "failed"
        }
        if let raw = UserDefaults.standard.string(forKey: "PreviewReadyAgents") {
            let readyList = raw == "failed" ? nil : raw.split(separator: ",").map(String.init).filter { !$0.isEmpty }
            store.boardCaller = { method, path, body in
                if method == "GET", path == "/v1/agents" {
                    guard let readyList else { throw URLError(.timedOut) }
                    return try JSONSerialization.data(withJSONObject: ["agents": readyList.map { ["agent": $0] }])
                }
                if method == "POST", path == "/v1/workspaces", let dict = body as? [String: Any] {
                    let name = dict["name"] as? String ?? "New Workspace"
                    let key = dict["key"] as? String ?? "NEW"
                    let id = name.lowercased().filter { $0.isLetter || $0.isNumber }
                    var workspace: [String: Any] = [
                        "id": id.isEmpty ? "workspace" : id,
                        "key": key,
                        "name": name,
                        "workers": dict["workers"] ?? [],
                    ]
                    if let agents = dict["agents"] { workspace["agents"] = agents }
                    return try JSONSerialization.data(withJSONObject: workspace)
                }
                if method == "GET", path.hasSuffix("/requests") {
                    return Data("[]".utf8)
                }
                throw WorkspaceError.demo
            }
        }
#endif
        return store
    }

    fileprivate func demoPost(_ workspace: String, title: String, text: String, agent: AgentKind? = nil) -> BoardRequest {
        let n = (list(workspace).map(\.number).max() ?? 0) + 1
        let at = ISO8601DateFormatter().string(from: .now)
        var r = BoardRequest(number: n, title: title, status: "working", author: author, created: at, updated: at)
        r.agent = agent?.launcherID
        r.messages = [BoardMessage(id: 1, author: author, body: text, at: at)]
        requests[workspace, default: []].append(r)
        return r
    }

    /// Changes a request in the list and in its open thread, on the phone
    /// only: the demo, and optimistic updates (FEN-22).
    fileprivate func demoUpdate(_ workspace: String, _ number: Int, _ change: (inout BoardRequest) -> Void) {
        let at = ISO8601DateFormatter().string(from: .now)
        if var thread = threads["\(workspace)/\(number)"] {
            change(&thread)
            thread.updated = at
            threads["\(workspace)/\(number)"] = thread
        }
        if var list = requests[workspace], let i = list.firstIndex(where: { $0.number == number }) {
            change(&list[i])
            list[i].updated = at
            requests[workspace] = list
        }
    }

    /// A reply in the demo goes straight back to work, as on the board; then
    /// the agent answers, like the sample sessions do.
    fileprivate func demoReply(_ workspace: String, _ number: Int, text: String, images: [BoardAttachment]) {
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let agent = self.workspace(workspace)?.workers.first(where: \.on)?.agent ?? "claude"
        func append(_ message: (Int) -> BoardMessage) {
            demoUpdate(workspace, number) { r in
                var messages = r.messages ?? []
                messages.append(message((messages.map(\.id).max() ?? 0) + 1))
                r.messages = messages
                r.latest = messages.last
            }
        }
        let at = { ISO8601DateFormatter().string(from: .now) }
        if !body.isEmpty || !images.isEmpty {
            append { BoardMessage(id: $0, author: author, body: body, at: at(), attachments: images.isEmpty ? nil : images) }
        }
        demoUpdate(workspace, number) { $0.status = "working"; $0.running_since = at(); $0.failure = nil; $0.failure_code = nil; $0.agent = agent }
        Task { [weak self] in
            try? await Task.sleep(for: .seconds(4.5))
            guard let self, self.thread(workspace, number)?.status == "working" else { return }
            append { BoardMessage(id: $0, agent: agent, body: "Done. I made the change you asked for and ran the tests; they pass. Ready for your review.", at: at()) }
            self.demoUpdate(workspace, number) { $0.status = "review" }
        }
    }

    fileprivate func demoLink(_ workspace: String, _ number: Int, to other: Int, kind: String) {
        guard let from = thread(workspace, number), let target = thread(workspace, other) else { return }
        demoUpdate(workspace, number) { r in
            r.related = (r.related ?? []).filter { $0.number != other || $0.incoming == true }
            if !kind.isEmpty { r.related?.append(BoardRelated(number: other, title: target.title, status: target.status, kind: kind)) }
        }
        demoUpdate(workspace, other) { r in
            r.related = (r.related ?? []).filter { $0.number != number || $0.incoming != true }
            if !kind.isEmpty { r.related?.append(BoardRelated(number: number, title: from.title, status: from.status, kind: kind, incoming: true)) }
        }
    }

    /// An image added in the demo stays on the phone; its thumbnail is made
    /// here, as board.NewAttachment does before an upload.
    fileprivate func demoUpload(_ data: Data) throws -> BoardAttachment {
        guard let image = UIImage(data: data) else { throw WorkspaceError.demo }
        let id = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
        let side: CGFloat = 160
        let scale = side / max(image.size.width, image.size.height, 1)
        let size = CGSize(width: image.size.width * min(scale, 1), height: image.size.height * min(scale, 1))
        let thumb = UIGraphicsImageRenderer(size: size).jpegData(withCompressionQuality: 0.7) { _ in
            image.draw(in: CGRect(origin: .zero, size: size))
        }
        demoImages[id] = data
        return BoardAttachment(id: id, name: "image", media_type: Self.isPNG(data) ? "image/png" : "image/jpeg",
                               size: Int64(data.count), width: Int(image.size.width), height: Int(image.size.height),
                               thumbnail: "data:image/jpeg;base64," + thumb.base64EncodedString())
    }

    private static func isPNG(_ data: Data) -> Bool { data.starts(with: [0x89, 0x50, 0x4E, 0x47]) }
}

// MARK: Pushed events (FEN-60; internal/board/watch.go)

private struct PushKind: Decodable { var type: String }
/// board-watch still names the workspace "project" (and the list "projects"):
/// a wire contract older cloud computers and clients share (FEN-1133). Each
/// event reads the workspace name first and the old one otherwise.
private enum PushKeys: String, CodingKey {
    case workspaces, projects, workspace, project, reset, requests, order, changed, number, thread

    static func workspace(_ c: KeyedDecodingContainer<PushKeys>) throws -> String {
        try c.decodeIfPresent(String.self, forKey: .workspace) ?? c.decode(String.self, forKey: .project)
    }
}
private struct WorkspacesPush: Decodable {
    var workspaces: [BoardWorkspace]

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: PushKeys.self)
        workspaces = try c.decodeIfPresent([BoardWorkspace].self, forKey: .workspaces) ?? c.decode([BoardWorkspace].self, forKey: .projects)
    }
}
private struct RequestsPush: Decodable {
    var workspace: String
    var reset: Bool?
    var requests: [BoardRequest]?
    var order: [Int]?
    var changed: [BoardRequest]?

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: PushKeys.self)
        workspace = try PushKeys.workspace(c)
        reset = try c.decodeIfPresent(Bool.self, forKey: .reset)
        requests = try c.decodeIfPresent([BoardRequest].self, forKey: .requests)
        order = try c.decodeIfPresent([Int].self, forKey: .order)
        changed = try c.decodeIfPresent([BoardRequest].self, forKey: .changed)
    }
}
private struct ThreadPush: Decodable {
    var workspace: String
    var number: Int
    var thread: BoardRequest?

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: PushKeys.self)
        workspace = try PushKeys.workspace(c)
        number = try c.decode(Int.self, forKey: .number)
        thread = try c.decodeIfPresent(BoardRequest.self, forKey: .thread)
    }
}

/// Receives the stream on Go's goroutines and hops to the main actor.
private final class BoardSink: NSObject, FennecmobileBoardEventsProtocol, @unchecked Sendable {
    weak var store: WorkspaceStore?
    init(store: WorkspaceStore) { self.store = store }

    func event(_ json: String?) {
        guard let json else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.store?.pushed(json, from: self)
        }
    }

    func closed(_ message: String?) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.store?.watchClosed(message ?? "", from: self)
        }
    }
}
