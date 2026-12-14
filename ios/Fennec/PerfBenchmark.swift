#if DEBUG || PERF_BENCHMARK
import CryptoKit
import Foundation
import FennecCore
import QuartzCore
import SwiftUI

/// Deterministic network profile for iOS performance benchmarks (FEN-649).
/// Models Apple's Network Link Conditioner profiles without mutating host-wide
/// macOS network interfaces on shared CI/worker machines.
struct PerfNetworkProfile: Sendable, Equatable {
    let name: String
    /// Simulated round-trip time in milliseconds.
    let rttMs: Double
    /// Simulated throughput in bytes/second (0 = unlimited).
    let bytesPerSecond: Double
    /// Deterministic symmetric jitter amplitude in milliseconds.
    let jitterMs: Double

    static let normal = PerfNetworkProfile(name: "normal", rttMs: 0, bytesPerSecond: 0, jitterMs: 0)
    /// Matches Apple Network Link Conditioner "3G" (780 kbps down / ~150 ms RTT).
    static let weak3G = PerfNetworkProfile(name: "weak_3g", rttMs: 150, bytesPerSecond: 100_000, jitterMs: 15)

    func simulatedDelayMs(requestBytes: Int, responseBytes: Int, sequence: Int) -> Double {
        guard rttMs > 0 || bytesPerSecond > 0 else { return 0 }
        let transferMs: Double
        if bytesPerSecond > 0 {
            transferMs = (Double(requestBytes + responseBytes) / bytesPerSecond) * 1000.0
        } else {
            transferMs = 0
        }
        // Deterministic sawtooth jitter in [-jitterMs, +jitterMs] so repeated runs stay stable.
        let phase = Double((sequence % 5) - 2) / 2.0
        let jitter = jitterMs * phase
        return max(0, rttMs + transferMs + jitter)
    }
}

/// Real-account-scale in-memory board backend for iOS UI and network benchmarks.
/// Loads either a real-board JSON snapshot (same format as `perf-guard fixture`)
/// or generates a deterministic account-scale dataset (20 workspaces, 300 threads,
/// 500 channel messages, inline form).
@MainActor
final class PerfFixtureBoard {
    let primaryWorkspace: String
    let secondaryWorkspace: String
    let openThreadNumbers: [Int]
    let workspaceCount: Int
    var channelMessageCount: Int {
        ensureChannelMessagesLoaded()
        return channelMessages[primaryWorkspace]?.count ?? 0
    }
    let threadCount: Int
    var formMessageID: Int {
        ensureChannelMessagesLoaded()
        return resolvedFormMessageID
    }
    let sourceKind: String
    var fixtureSHA256: String {
        if let cachedSHA256 { return cachedSHA256 }
        if let rawFileData {
            let digest = SHA256.hash(data: rawFileData).map { String(format: "%02x", $0) }.joined()
            cachedSHA256 = digest
            return digest
        }
        return "synthetic"
    }

    var networkProfile: PerfNetworkProfile = .normal
    var endpointDelaysMs: [String: Double] = [:]
    private(set) var transferSamples: [[String: Any]] = []

    private var responses: [String: Data]
    private var rawResponses: [String: Any]
    private var prefixes: [String: Data]
    private var rawPrefixes: [String: Any]
    private var channelMessages: [String: [[String: Any]]]
    private var channelMessagesLoaded: Bool
    private var rawFileData: Data?
    private var cachedSHA256: String?
    private var resolvedFormMessageID: Int
    private var nextMessageID: Int
    private var nextRequestNumber: Int
    private var callSequence = 0
    private var mobileResponses: [String: Data] = [:]

    var largestThreadNumber: Int {
        openThreadNumbers.max {
            (responseData(for: "/v1/projects/\(primaryWorkspace)/requests/\($0)")?.count ?? 0) <
            (responseData(for: "/v1/projects/\(primaryWorkspace)/requests/\($1)")?.count ?? 0)
        } ?? 1
    }

    func keyboardMessages() -> [ChatMessage] {
        ensureChannelMessagesLoaded()
        let messages = channelMessages[primaryWorkspace] ?? []
        return messages.compactMap { message in
            guard let text = message["text"] as? String ?? message["body"] as? String, !text.isEmpty else { return nil }
            return ChatMessage(kind: (message["agent"] as? Bool == true) ? .agent(text) : .user(text))
        }
    }

    private func responseData(for path: String) -> Data? {
        if let cached = responses[path] { return cached }
        guard let raw = rawResponses[path], JSONSerialization.isValidJSONObject(raw),
              let encoded = try? JSONSerialization.data(withJSONObject: raw) else {
            return nil
        }
        responses[path] = encoded
        return encoded
    }

    private func prefixData(for path: String) -> Data? {
        for (prefix, data) in prefixes where path.hasPrefix(prefix) {
            return data
        }
        for (prefix, raw) in rawPrefixes where path.hasPrefix(prefix) {
            if JSONSerialization.isValidJSONObject(raw),
               let encoded = try? JSONSerialization.data(withJSONObject: raw) {
                prefixes[prefix] = encoded
                return encoded
            }
        }
        return nil
    }

    private func ensureChannelMessagesLoaded() {
        guard !channelMessagesLoaded else { return }
        channelMessagesLoaded = true
        var byWorkspace: [String: [Int: [String: Any]]] = [:]
        var maxMsgID = 1000
        for (key, value) in rawResponses where key.contains("/main/bare/") {
            let parts = key.split(separator: "/")
            guard parts.count >= 3, parts[0] == "v1", parts[1] == "projects" else { continue }
            let proj = String(parts[2])
            guard let dict = value as? [String: Any],
                  let msgs = dict["messages"] as? [[String: Any]] else { continue }
            for msg in msgs {
                if let id = msg["id"] as? Int {
                    byWorkspace[proj, default: [:]][id] = msg
                    if id > maxMsgID { maxMsgID = id }
                }
            }
        }
        for (proj, map) in byWorkspace {
            channelMessages[proj] = map.values.sorted { ($0["id"] as? Int ?? 0) < ($1["id"] as? Int ?? 0) }
        }
        resolvedFormMessageID = maxMsgID + 10
        nextMessageID = maxMsgID + 100
    }

    init(
        primaryWorkspace: String,
        secondaryWorkspace: String,
        openThreadNumbers: [Int],
        workspaceCount: Int,
        threadCount: Int,
        formMessageID: Int,
        sourceKind: String,
        responses: [String: Data],
        rawResponses: [String: Any] = [:],
        prefixes: [String: Data],
        rawPrefixes: [String: Any] = [:],
        channelMessages: [String: [[String: Any]]],
        channelMessagesLoaded: Bool = true,
        rawFileData: Data? = nil,
        nextMessageID: Int,
        nextRequestNumber: Int
    ) {
        self.primaryWorkspace = primaryWorkspace
        self.secondaryWorkspace = secondaryWorkspace
        self.openThreadNumbers = openThreadNumbers
        self.workspaceCount = workspaceCount
        self.threadCount = threadCount
        self.resolvedFormMessageID = formMessageID
        self.sourceKind = sourceKind
        self.responses = responses
        self.rawResponses = rawResponses
        self.prefixes = prefixes
        self.rawPrefixes = rawPrefixes
        self.channelMessages = channelMessages
        self.channelMessagesLoaded = channelMessagesLoaded
        self.rawFileData = rawFileData
        self.nextMessageID = nextMessageID
        self.nextRequestNumber = nextRequestNumber
    }

    func attach(to store: WorkspaceStore) {
        store.boardCaller = { [weak self] method, path, body in
            guard let self else { throw WorkspaceError.demo }
            return try await self.handle(method: method, path: path, body: body)
        }
    }

    func handle(method: String, path: String, body: Any?) async throws -> Data {
        // The fixture is a snapshot of the board's wire replies, which the
        // board keys by its /v1/projects routes; the app asks for /v1/workspaces.
        let path = path.hasPrefix("/v1/workspaces") ? "/v1/projects" + path.dropFirst("/v1/workspaces".count) : path
        callSequence += 1
        let seq = callSequence
        let requestBytes: Int
        if let body, JSONSerialization.isValidJSONObject(body),
           let encoded = try? JSONSerialization.data(withJSONObject: body) {
            requestBytes = encoded.count
        } else {
            requestBytes = 0
        }

        let responseData = try resolve(method: method, path: path, body: body)

        var delayMs = endpointDelaysMs[path] ?? 0
        if delayMs == 0 {
            for (prefix, ms) in endpointDelaysMs where path.hasPrefix(prefix) {
                delayMs = ms
                break
            }
        }
        let wireBytes = Self.modeledWireSize(method: method, data: responseData)
        delayMs += networkProfile.simulatedDelayMs(
            requestBytes: requestBytes,
            responseBytes: wireBytes,
            sequence: seq
        )
        transferSamples.append(["method": method, "path": path, "profile": networkProfile.name,
                                "request_bytes": requestBytes, "decoded_bytes": responseData.count,
                                "response_wire_bytes": wireBytes, "modeled_delay_ms": delayMs])
        if delayMs > 0 {
            try await Task.sleep(for: .milliseconds(delayMs), tolerance: .zero)
        }
        return responseData
    }

    private static func modeledWireSize(method: String, data: Data) -> Int {
        guard method == "GET", !data.isEmpty else { return data.count }
        if let compressed = try? (data as NSData).compressed(using: .zlib) {
            return compressed.length + 18
        }
        return data.count
    }

    private func resolve(method: String, path: String, body: Any?) throws -> Data {
        if method == "GET", path.contains("?"),
           let components = URLComponents(string: "http://board.fennec" + path) {
            let query = Dictionary(uniqueKeysWithValues: (components.queryItems ?? []).map { ($0.name, $0.value ?? "") })
            let mobile = query["view"] == "mobile"
            let paged = query["paged"] == "1"
            if mobile || paged {
                if let cached = mobileResponses[path] { return cached }
                let base = components.path
                let object: Any
                if let rawObj = rawResponses[base] {
                    object = rawObj
                } else if let data = responseData(for: base) {
                    object = try JSONSerialization.jsonObject(with: data)
                } else {
                    throw URLError(.fileDoesNotExist)
                }
                func mobileRow(_ request: [String: Any]) -> [String: Any] {
                    var request = request
                    if let runs = request["runs"] as? [[String: Any]] {
                        request["runs"] = runs.map { run in run.filter { $0.key != "input_uids" && $0.key != "input_after" } }
                    }
                    if let messages = request["messages"] as? [[String: Any]] {
                        request["messages"] = messages.map { message in message.filter { $0.key != "uid" && $0.key != "run_id" } }
                    }
                    return request
                }
                func orderKey(_ req: [String: Any]) -> (Date, Int) {
                    let updated = (req["updated"] as? String).flatMap(boardDate)
                        ?? (req["created"] as? String).flatMap(boardDate)
                        ?? .distantPast
                    let number = req["number"] as? Int ?? 0
                    return (updated, number)
                }
                if paged, let list = object as? [[String: Any]] {
                    let statusFilter = query["status"] ?? ""
                    let resolved = list.filter { ($0["status"] as? String) == "resolved" }
                        .sorted { orderKey($0) > orderKey($1) }
                    var items: [[String: Any]]
                    var doneNext = 0
                    var hasMoreDone = false
                    if statusFilter == "resolved" {
                        let offset = max(0, Int(query["offset"] ?? "0") ?? 0)
                        let limit = min(200, max(1, Int(query["limit"] ?? "30") ?? 30))
                        let start = min(offset, resolved.count)
                        let end = min(start + limit, resolved.count)
                        items = Array(resolved[start..<end])
                        if end < resolved.count {
                            doneNext = end
                            hasMoreDone = true
                        }
                    } else {
                        let doneLimit = min(200, max(0, Int(query["done_limit"] ?? "20") ?? 20))
                        let active = list.filter { ($0["status"] as? String) != "resolved" }
                        let take = min(doneLimit, resolved.count)
                        items = active + Array(resolved.prefix(take))
                        if take < resolved.count {
                            doneNext = take
                            hasMoreDone = true
                        }
                    }
                    if mobile { items = items.map(mobileRow) }
                    var payload: [String: Any] = [
                        "items": items,
                        "done_total": resolved.count,
                    ]
                    if hasMoreDone {
                        payload["done_next"] = doneNext
                        payload["has_more_done"] = true
                    }
                    let encoded = try JSONSerialization.data(withJSONObject: payload)
                    mobileResponses[path] = encoded
                    return encoded
                }
                if mobile, let list = object as? [[String: Any]] {
                    let encoded = try JSONSerialization.data(withJSONObject: list.map(mobileRow))
                    mobileResponses[path] = encoded
                    return encoded
                }
                if mobile, let request = object as? [String: Any] {
                    let encoded = try JSONSerialization.data(withJSONObject: mobileRow(request))
                    mobileResponses[path] = encoded
                    return encoded
                }
                throw URLError(.cannotParseResponse)
            }
        }
        if (path.hasSuffix("/actions") || path.hasSuffix("/actions?receipt=1") || (method == "PATCH" && path.contains("/requests/"))), method == "POST" || method == "PATCH" {
            let base = String(path.split(separator: "?")[0]).replacingOccurrences(of: "/actions", with: "")
            guard let data = responseData(for: base),
                  var request = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                throw URLError(.fileDoesNotExist)
            }
            let payload = body as? [String: Any] ?? [:]
            request["status"] = method == "POST" ? "resolved" : payload["status"]
            request["updated"] = ISO8601DateFormatter().string(from: .now)
            responses[base] = try JSONSerialization.data(withJSONObject: request)
            rawResponses[base] = request
            mobileResponses[base + "?view=mobile"] = nil
            if let workspace = extractWorkspaceID(from: base) {
                let listPrefix = "/v1/projects/\(workspace)/requests?"
                mobileResponses = mobileResponses.filter { !$0.key.hasPrefix(listPrefix) }
            }
            if !path.hasSuffix("?receipt=1") { return responses[base]! }
            let fields: Set<String> = ["number", "title", "status", "author", "created", "updated", "failure", "closed"]
            return try JSONSerialization.data(withJSONObject: request.filter { fields.contains($0.key) })
        }
        if method == "POST" {
            if path == "/v1/time_zone" {
                return Data("{}".utf8)
            }
            if path.hasSuffix("/main/messages") {
                ensureChannelMessagesLoaded()
                let workspace = extractWorkspaceID(from: path) ?? primaryWorkspace
                let payload = body as? [String: Any] ?? [:]
                let text = payload["body"] as? String ?? "perf-bench message"
                let author = payload["author"] as? String ?? "perf-bench"
                nextMessageID += 1
                let msg: [String: Any] = [
                    "id": nextMessageID,
                    "author": author,
                    "body": text,
                    "at": ISO8601DateFormatter().string(from: .now),
                ]
                channelMessages[workspace, default: []].append(msg)
                return try JSONSerialization.data(withJSONObject: msg)
            }
            if path.contains("/main/forms/") {
                let payload = body as? [String: Any] ?? [:]
                let values = payload["values"] as? [String: Any] ?? [:]
                let action = payload["action"] as? String ?? "submit"
                let form: [String: Any] = [
                    "kind": "form",
                    "state": "submitted",
                    "response": [
                        "values": values,
                        "action": action,
                    ],
                ]
                return try JSONSerialization.data(withJSONObject: ["form": form])
            }
            if path.hasSuffix("/requests") {
                let payload = body as? [String: Any] ?? [:]
                nextRequestNumber += 1
                let now = ISO8601DateFormatter().string(from: .now)
                let req: [String: Any] = [
                    "number": nextRequestNumber,
                    "title": payload["title"] as? String ?? "Benchmark request",
                    "status": "working",
                    "author": payload["author"] as? String ?? "perf-bench",
                    "created": now,
                    "updated": now,
                    "messages": [[
                        "id": 1,
                        "author": payload["author"] as? String ?? "perf-bench",
                        "body": payload["body"] as? String ?? "Benchmark request",
                        "at": now,
                    ]],
                ]
                return try JSONSerialization.data(withJSONObject: req)
            }
            if path.hasSuffix("/continue") || path.hasSuffix("/actions") || path.hasSuffix("/links") {
                return Data("{\"ok\":true}".utf8)
            }
            return Data("{\"ok\":true}".utf8)
        }

        if method == "PATCH" {
            return Data("{\"ok\":true}".utf8)
        }

        // Dynamic channel page slicing: supports /last/80, /last/30, /before/<id>/last/80, etc.
        if let pageData = resolveChannelPage(path: path) {
            return pageData
        }

        if let exact = responseData(for: path) {
            return exact
        }
        if let pref = prefixData(for: path) {
            return pref
        }
        throw URLError(.fileDoesNotExist)
    }

    private func resolveChannelPage(path: String) -> Data? {
        guard path.contains("/main/bare/") || path.contains("/main/last/") else { return nil }
        guard let workspace = extractWorkspaceID(from: path) else { return nil }
        ensureChannelMessagesLoaded()
        let all = channelMessages[workspace] ?? []
        guard !all.isEmpty else { return nil }

        var limit = 80
        if let lastRange = path.range(of: "/last/"),
           let parsed = Int(path[lastRange.upperBound...].split(separator: "/").first ?? "") {
            limit = max(1, parsed)
        }

        var beforeID: Int?
        if let beforeRange = path.range(of: "/before/") {
            let rest = path[beforeRange.upperBound...]
            if let parsed = Int(rest.split(separator: "/").first ?? "") {
                beforeID = parsed
            }
        }

        let filtered: [[String: Any]]
        if let beforeID {
            filtered = all.filter { ($0["id"] as? Int ?? 0) < beforeID }
        } else {
            filtered = all
        }
        let slice = Array(filtered.suffix(limit))
        let hasOlder = filtered.count > slice.count
        let payload: [String: Any] = [
            "messages": slice,
            "working": false,
            "older": hasOlder,
        ]
        return try? JSONSerialization.data(withJSONObject: payload)
    }

    private func extractWorkspaceID(from path: String) -> String? {
        let parts = path.split(separator: "/")
        guard parts.count >= 3, parts[0] == "v1", parts[1] == "projects" else { return nil }
        return String(parts[2])
    }

    /// Loads a fixture JSON produced by `perf-guard fixture` or `ios-perf-guard fixture`.
    /// Serializes individual endpoint responses, stitches channel pages, and computes
    /// the SHA-256 digest lazily on first access so cold launch does not pay for
    /// unused fixture data on the main thread.
    static func load(fromFile path: String) -> PerfFixtureBoard? {
        guard let raw = try? Data(contentsOf: URL(fileURLWithPath: path)),
              let root = try? JSONSerialization.jsonObject(with: raw) as? [String: Any],
              let rawResponses = root["responses"] as? [String: Any] else {
            return nil
        }

        let rawPrefixes = root["prefixes"] as? [String: Any] ?? [:]
        let meta = root["perf_guard"] as? [String: Any] ?? [:]
        let primary = meta["project"] as? String ?? "fennec"
        let secondary = meta["other_project"] as? String ?? "errand"
        let openThreads = (meta["threads"] as? [Int]) ?? []
        let workspaceCount = meta["projects"] as? Int ?? 1
        let threadCount: Int
        if let reqs = rawResponses["/v1/projects/\(primary)/requests"] as? [[String: Any]] {
            threadCount = reqs.count
        } else {
            threadCount = openThreads.count
        }

        return PerfFixtureBoard(
            primaryWorkspace: primary,
            secondaryWorkspace: secondary,
            openThreadNumbers: openThreads,
            workspaceCount: workspaceCount,
            threadCount: threadCount,
            formMessageID: 1010,
            sourceKind: "file:\(URL(fileURLWithPath: path).lastPathComponent)",
            responses: [:],
            rawResponses: rawResponses,
            prefixes: [:],
            rawPrefixes: rawPrefixes,
            channelMessages: [:],
            channelMessagesLoaded: false,
            rawFileData: raw,
            nextMessageID: 1100,
            nextRequestNumber: 10_000
        )
    }

    /// Generates a deterministic fixture matching a real heavy Fennec account:
    /// 20 workspaces, 300 threads in the primary workspace, 120 in the secondary,
    /// 500 rich markdown channel messages, routines, and an inline form.
    static func makeRealisticAccountFixture(
        workspaces workspaceCount: Int = 20,
        threads primaryThreads: Int = 300,
        channelMessages messageCount: Int = 500
    ) -> PerfFixtureBoard {
        let primary = "fennec-bench"
        let secondary = "errand-bench"
        let baseDate = Date(timeIntervalSince1970: 1_796_200_000)
        let iso = ISO8601DateFormatter()

        var workspaceList: [[String: Any]] = []
        for i in 0..<workspaceCount {
            let id: String
            let key: String
            let name: String
            if i == 0 {
                id = primary; key = "FEN"; name = "Fennec"
            } else if i == 1 {
                id = secondary; key = "ERR"; name = "Errand"
            } else {
                id = "workspace-\(i)"
                key = "PR\(i)"
                name = "Workspace \(i)"
            }
            workspaceList.append([
                "id": id,
                "key": key,
                "name": name,
                "description": "Benchmark workspace \(name) with realistic workload",
                "repository": "runta-dev/\(id)",
                "needs_you": i == 0 ? 12 : 3,
                "workers": [
                    ["agent": "claude", "on": true],
                    ["agent": "codex", "on": true],
                ],
            ])
        }

        func buildRequests(workspace: String, count: Int) -> ([[String: Any]], [Int: [String: Any]]) {
            var list: [[String: Any]] = []
            var details: [Int: [String: Any]] = [:]
            let statuses = ["you", "review", "working", "resolved", "resolved", "resolved"]
            for i in 1...count {
                let status = statuses[i % statuses.count]
                let updated = iso.string(from: baseDate.addingTimeInterval(Double(i) * 60))
                let created = iso.string(from: baseDate.addingTimeInterval(Double(i - 1) * 60))
                let latestBody = "Completed step \(i) for \(workspace): updated pipeline metrics, verified p95 latency, and synced build artifacts."
                let latest: [String: Any] = [
                    "id": 2,
                    "agent": i % 2 == 0 ? "claude" : "codex",
                    "body": latestBody,
                    "at": updated,
                ]
                var req: [String: Any] = [
                    "number": i,
                    "title": "Benchmark task #\(i): optimize \(workspace) rendering and network throughput",
                    "status": status,
                    "author": "Shiqi Mei",
                    "agent": i % 2 == 0 ? "claude" : "codex",
                    "created": created,
                    "updated": updated,
                    "latest": latest,
                ]
                list.append(req)
                if i > count - 12 {
                    var msgs: [[String: Any]] = []
                    for m in 1...12 {
                        let isUser = m % 2 == 1
                        msgs.append([
                            "id": m,
                            "author": isUser ? "Shiqi Mei" : NSNull(),
                            "agent": isUser ? NSNull() : "claude",
                            "body": """
                            ### Turn \(m) for request #\(i)
                            - Checked **channel pagination** and `WorkspaceStore.refresh()` latency.
                            - Verified `CADisplayLink` frame budget under 16.7 ms for 60 Hz scrolling.
                            - Status summary: `median=12.4ms`, `p95=15.8ms` across 10 iterations.
                            """,
                            "at": iso.string(from: baseDate.addingTimeInterval(Double(i * 60 + m * 15))),
                        ])
                    }
                    req["messages"] = msgs
                    details[i] = req
                }
            }
            return (list, details)
        }

        let (primaryReqList, primaryDetails) = buildRequests(workspace: primary, count: primaryThreads)
        let (secondaryReqList, secondaryDetails) = buildRequests(workspace: secondary, count: 120)

        var channelMsgs: [[String: Any]] = []
        for i in 1...messageCount {
            let isAgent = i % 2 == 0
            var msg: [String: Any] = [
                "id": i,
                "author": isAgent ? "Fennec" : "Shiqi Mei",
                "agent": isAgent,
                "body": isAgent
                    ? "### Update #\(i)\nCompleted verification pass for **FEN-\(100 + i)**.\n\n- Parsed `channel.json` batch with 80 rows\n- Confirmed `p95 < 16.7 ms` on simulator\n- Ready for review."
                    : "Please verify channel scroll performance and network pagination for batch #\(i), including weak 3G link behavior.",
                "at": iso.string(from: baseDate.addingTimeInterval(Double(i) * 30)),
            ]
            if i == messageCount {
                msg["form"] = [
                    "kind": "form",
                    "state": "pending",
                    "fields": [[
                        "id": "priority",
                        "label": "Which performance area should we optimize first?",
                        "kind": "single",
                        "required": true,
                        "options": [
                            ["id": "launch", "label": "Cold & warm launch latency"],
                            ["id": "scroll", "label": "Long channel scrolling frames"],
                            ["id": "network", "label": "Weak-network pagination"],
                        ],
                    ]],
                ]
            }
            channelMsgs.append(msg)
        }

        let routines: [String: Any] = [
            "ingestions": [[
                "name": "ios-perf-watch",
                "title": "iOS Performance Watch",
                "enabled": true,
                "status": "idle",
                "schedule": "0 4 * * *",
            ]],
        ]

        var responses: [String: Data] = [:]
        func put(_ path: String, _ obj: Any) {
            if let data = try? JSONSerialization.data(withJSONObject: obj) {
                responses[path] = data
            }
        }

        put("/v1/projects", workspaceList)
        put("/v1/projects/\(primary)", workspaceList[0])
        put("/v1/projects/\(secondary)", workspaceList[1])
        put("/v1/projects/\(primary)/requests", primaryReqList)
        put("/v1/projects/\(secondary)/requests", secondaryReqList)
        for (n, detail) in primaryDetails {
            put("/v1/projects/\(primary)/requests/\(n)", detail)
        }
        for (n, detail) in secondaryDetails {
            put("/v1/projects/\(secondary)/requests/\(n)", detail)
        }
        put("/v1/projects/\(primary)/ingestions?include_retired=1", routines)
        put("/v1/projects/\(primary)/ingestions?include_retired=1&view=summary", routines)
        put("/v1/projects/\(primary)/ingestions", routines)
        put("/v1/agents", ["agents": ["claude", "codex"]])

        let openNumbers = primaryDetails.keys.sorted(by: >)
        return PerfFixtureBoard(
            primaryWorkspace: primary,
            secondaryWorkspace: secondary,
            openThreadNumbers: openNumbers,
            workspaceCount: workspaceCount,
            threadCount: primaryThreads,
            formMessageID: messageCount,
            sourceKind: "synthetic-account-scale",
            responses: responses,
            prefixes: [
                "/v1/projects/\(primary)/main/thumbnails/": Data("{\"thumbnails\":{}}".utf8),
            ],
            channelMessages: [primary: channelMsgs],
            nextMessageID: messageCount + 100,
            nextRequestNumber: primaryThreads + 100
        )
    }
}

/// CADisplayLink-based frame interval tracker for scroll jank / hitch measurement.
@MainActor
final class PerfFrameTracker {
    struct Summary: Codable {
        let frameCount: Int
        let medianMs: Double
        let p95Ms: Double
        let worstMs: Double
        let hitchCount: Int
        let hitchRatioPct: Double
    }

    private var link: CADisplayLink?
    private var lastTimestamp: CFTimeInterval?
    private var intervalsMs: [Double] = []
    private let hitchThresholdMs: Double

    init(hitchThresholdMs: Double = 16.7) {
        self.hitchThresholdMs = hitchThresholdMs
    }

    func start() {
        stop()
        intervalsMs.removeAll(keepingCapacity: true)
        lastTimestamp = nil
        let proxy = DisplayLinkProxy { [weak self] link in
            self?.tick(link)
        }
        let dl = CADisplayLink(target: proxy, selector: #selector(DisplayLinkProxy.step(_:)))
        dl.add(to: .main, forMode: .common)
        self.link = dl
        self.proxy = proxy
    }

    private var proxy: DisplayLinkProxy?

    func stop() -> Summary {
        link?.invalidate()
        link = nil
        proxy = nil
        return summarize()
    }

    private func tick(_ link: CADisplayLink) {
        let now = link.timestamp
        if let prev = lastTimestamp {
            let dt = (now - prev) * 1000.0
            if dt > 0 && dt < 1000 {
                intervalsMs.append(dt)
            }
        }
        lastTimestamp = now
    }

    private func summarize() -> Summary {
        guard !intervalsMs.isEmpty else {
            return Summary(frameCount: 0, medianMs: 0, p95Ms: 0, worstMs: 0, hitchCount: 0, hitchRatioPct: 0)
        }
        let sorted = intervalsMs.sorted()
        let count = sorted.count
        let med = sorted[count / 2]
        let p95Index = min(count - 1, Int(ceil(Double(count) * 0.95)) - 1)
        let p95 = sorted[max(0, p95Index)]
        let worst = sorted[count - 1]
        let hitches = sorted.filter { $0 > hitchThresholdMs }.count
        let ratio = (Double(hitches) / Double(count)) * 100.0
        return Summary(
            frameCount: count,
            medianMs: med,
            p95Ms: p95,
            worstMs: worst,
            hitchCount: hitches,
            hitchRatioPct: ratio
        )
    }

    private final class DisplayLinkProxy: NSObject {
        let handler: @MainActor (CADisplayLink) -> Void
        init(_ handler: @escaping @MainActor (CADisplayLink) -> Void) {
            self.handler = handler
        }
        @objc func step(_ link: CADisplayLink) {
            MainActor.assumeIsolated { handler(link) }
        }
    }
}

/// Launch-argument configuration used by FennecUITests launch/foreground benchmarks.
enum PerfLaunchConfig {
    static var cachedLaunch: Bool { UserDefaults.standard.bool(forKey: "PerfCachedLaunch") }
    static var prepareCache: Bool { UserDefaults.standard.bool(forKey: "PerfPrepareCache") }
    static var keyboardEnabled: Bool {
        enabled && UserDefaults.standard.bool(forKey: "PerfKeyboardInput")
    }
    static var fixturePath: String? {
        UserDefaults.standard.string(forKey: "PerfFixturePath")
    }
    static var startSignedOut: Bool {
        UserDefaults.standard.bool(forKey: "PerfStartSignedOut")
    }
    static var enabled: Bool {
        fixturePath != nil || UserDefaults.standard.bool(forKey: "PerfRealisticScale")
    }

    @MainActor
    static func makeBoard() -> PerfFixtureBoard {
        if let path = fixturePath, !path.isEmpty, let loaded = PerfFixtureBoard.load(fromFile: path) {
            return loaded
        }
        return PerfFixtureBoard.makeRealisticAccountFixture()
    }
}

@MainActor
enum PerfKeyboardFixture {
    static let sessionID = "perf-keyboard-input"
    private static var sends = 0

    static func install(board: PerfFixtureBoard, store: SessionStore) {
        for key in UserDefaults.standard.dictionaryRepresentation().keys where key.hasPrefix("chatDraft.") && key.hasSuffix(".\(sessionID)") {
            UserDefaults.standard.removeObject(forKey: key)
        }
        let messages = board.keyboardMessages()
        store.sessions = [Session(id: sessionID, title: "Keyboard benchmark", agent: .codex,
                                  model: "Fixture", workspace: board.primaryWorkspace, location: .cloud,
                                  state: .idle, updatedAt: .now, messages: messages,
                                  address: "perf-fixture", transcriptLoaded: true)]
        let provenance: [String: Any] = ["fixture_sha256": board.fixtureSHA256, "source_kind": board.sourceKind,
                                        "projects": board.workspaceCount, "channel_messages": board.channelMessageCount,
                                        "rendered_messages": messages.count, "project": board.primaryWorkspace,
                                        "workload": "Real channel message bodies projected into ChatMessage; production ChatView/composer/pending bubble, fixture transport"]
        if let data = try? JSONSerialization.data(withJSONObject: provenance) {
            try? data.write(to: URL(fileURLWithPath: "/tmp/fennec-ios-perf/input-fixture.json"), options: .atomic)
        }
    }

    static func send(_ text: String, store: SessionStore) {
        guard let session = store.session(sessionID), store.pendingSends[sessionID] == nil else { return }
        let message = ChatMessage(kind: .user(text), time: .now)
        sends += 1
        let acknowledgementDelay = sends == 1 ? 10_000 : 1_000
        store.pendingSends[sessionID] = SessionStore.PendingSend(message: message, session: session)
        Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(acknowledgementDelay), tolerance: .zero)
            store.update(sessionID) { $0.messages.append(message) }
            store.pendingSends[sessionID] = nil
        }
    }
}

/// Which build the launch benchmarks measured (FEN-1093). Budgets are judged
/// on the release build (`-configuration Release` with `PERF_BENCHMARK`); a
/// Debug build pays for `ENABLE_DEBUG_DYLIB` and unoptimized code before the
/// app's first line runs, so its numbers are only diagnostics.
enum PerfBuild {
    #if DEBUG
    static let name = "debug"
    #else
    static let name = "release"
    #endif

    /// Wall-clock time `FennecApp.init` started, to split process start →
    /// app code (dyld, the Go runtime, static initializers) from the rest.
    nonisolated(unsafe) static var appInit: Double?
    nonisolated(unsafe) static var cacheLoadMs: Double?
    nonisolated(unsafe) static var cacheContents: [String: Int]?

    static func markAppInit() {
        guard PerfLaunchConfig.enabled, appInit == nil else { return }
        appInit = Date().timeIntervalSince1970
    }
}

@MainActor
final class PerfHomeReadyProbe: NSObject {
    static let shared = PerfHomeReadyProbe()
    private var link: CADisplayLink?
    private var frames = 0
    private var recorded = false

    func start() {
        guard PerfLaunchConfig.enabled, !recorded, link == nil else { return }
        let displayLink = CADisplayLink(target: self, selector: #selector(frame))
        link = displayLink
        CATransaction.flush()
        displayLink.add(to: .main, forMode: .common)
    }

    @objc private func frame() {
        frames += 1
        guard frames >= 2 else { return }
        link?.invalidate()
        link = nil
        recorded = true
        var info = kinfo_proc()
        var size = MemoryLayout<kinfo_proc>.stride
        var query: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, getpid()]
        guard sysctl(&query, UInt32(query.count), &info, &size, nil, 0) == 0 else { return }
        let started = Double(info.kp_proc.p_starttime.tv_sec) + Double(info.kp_proc.p_starttime.tv_usec) / 1_000_000
        let ready = Date().timeIntervalSince1970
        var report: [String: Any] = ["pid": getpid(), "process_start": started, "home_ready": ready,
                                     "duration_ms": (ready - started) * 1000, "build": PerfBuild.name]
        if let appInit = PerfBuild.appInit { report["app_init"] = appInit }
        if let cacheLoadMs = PerfBuild.cacheLoadMs { report["load_cache_ms"] = cacheLoadMs }
        if let cacheContents = PerfBuild.cacheContents { report["cache_contents"] = cacheContents }
        report["cached_launch"] = PerfLaunchConfig.cachedLaunch
        if let data = try? JSONSerialization.data(withJSONObject: report) {
            try? data.write(to: URL(fileURLWithPath: "/tmp/fennec-ios-perf/home-ready.json"), options: .atomic)
        }
    }
}

/// Records the second display-link tick after the app returns from background
/// to an active, rendered home screen (FEN-679). Mirrors `PerfHomeReadyProbe`
/// so warm-start measurements exclude XCTest's ~1 s `waitForExistence`
/// first-poll delay while keeping the exact `app.activate()` start boundary.
@MainActor
final class PerfWarmReadyProbe: NSObject {
    static let shared = PerfWarmReadyProbe()
    private var armed = false
    private var link: CADisplayLink?
    private var frames = 0

    func didEnterBackground() {
        guard PerfLaunchConfig.enabled else { return }
        link?.invalidate()
        link = nil
        frames = 0
        armed = true
    }

    func didBecomeActive(homeReady: Bool) {
        guard PerfLaunchConfig.enabled, armed, homeReady, link == nil else { return }
        frames = 0
        let displayLink = CADisplayLink(target: self, selector: #selector(frame))
        link = displayLink
        CATransaction.flush()
        displayLink.add(to: .main, forMode: .common)
    }

    @objc private func frame() {
        frames += 1
        guard frames >= 2 else { return }
        link?.invalidate()
        link = nil
        armed = false
        let ready = Date().timeIntervalSince1970
        let report: [String: Any] = ["pid": getpid(), "warm_ready": ready, "build": PerfBuild.name]
        if let data = try? JSONSerialization.data(withJSONObject: report) {
            try? data.write(to: URL(fileURLWithPath: "/tmp/fennec-ios-perf/warm-ready.json"), options: .atomic)
        }
    }
}

/// Post-login first screen measured inside the app (FEN-1093), like the cold
/// and warm start probes (FEN-655, FEN-679): from the benchmark sign-in
/// button's action to the second display-link tick after the loaded home.
/// XCTest's `tap()` idle wait and `waitForExistence` polling, about 2 s of
/// the old stopwatch, fall outside it.
@MainActor
final class PerfLoginReadyProbe: NSObject {
    static let shared = PerfLoginReadyProbe()
    private var loginAction: Double?
    private var link: CADisplayLink?
    private var frames = 0

    /// Called first thing in the sign-in action.
    func signInTapped() {
        guard PerfLaunchConfig.enabled, PerfLaunchConfig.startSignedOut else { return }
        loginAction = Date().timeIntervalSince1970
    }

    /// Called when the home has its workspaces and the selected workspace's threads.
    func homeReady() {
        guard loginAction != nil, link == nil else { return }
        frames = 0
        let displayLink = CADisplayLink(target: self, selector: #selector(frame))
        link = displayLink
        CATransaction.flush()
        displayLink.add(to: .main, forMode: .common)
    }

    @objc private func frame() {
        frames += 1
        guard frames >= 2, let action = loginAction else { return }
        link?.invalidate()
        link = nil
        loginAction = nil
        let ready = Date().timeIntervalSince1970
        let report: [String: Any] = ["pid": getpid(), "login_action": action, "login_ready": ready, "build": PerfBuild.name]
        if let data = try? JSONSerialization.data(withJSONObject: report) {
            try? data.write(to: URL(fileURLWithPath: "/tmp/fennec-ios-perf/login-ready.json"), options: .atomic)
        }
    }
}
#endif
