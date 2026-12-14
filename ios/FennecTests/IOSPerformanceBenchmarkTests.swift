import QuartzCore
import SwiftUI
import UIKit
import XCTest
@testable import Fennec

/// Comprehensive iOS UI and network performance benchmark suite (FEN-649).
/// Runs inside Fennec.app on the iOS Simulator with real UIWindow/UIHostingController
/// rendering, CADisplayLink frame tracking, and realistic account-scale fixtures.
///
/// Outputs a machine-readable JSON report to FENNEC_IOS_PERF_OUT
/// (default: /tmp/fennec-ios-perf/unit-bench.json) for `ios-perf-guard judge`.
@MainActor
final class IOSPerformanceBenchmarkTests: XCTestCase {
    private static let defaultFixturePath = "/tmp/fennec-ios-perf/fixture.json"
    private static let defaultOutputPath = "/tmp/fennec-ios-perf/unit-bench.json"

    private var window: UIWindow?

    override func tearDown() {
        window?.isHidden = true
        window?.rootViewController = nil
        window = nil
        super.tearDown()
    }

    func testFullIOSBenchmarkSuite() async throws {
        let board = loadBoard()
        var metrics: [String: [Double]] = [:]

        // ------------------------------------------------------------------
        // Category A: UI Operations (SwiftUI + CoreAnimation frame commit)
        // ------------------------------------------------------------------
        metrics["ios.open_channel_cold_ms"] = try await measureOpenChannel(board: board, warmCache: false, iterations: 7)
        metrics["ios.open_channel_warm_ms"] = try await measureOpenChannel(board: board, warmCache: true, iterations: 7)
        metrics["ios.switch_project_ms"] = try await measureSwitchWorkspace(board: board, iterations: 7)

        let sendResult = try await measureSendMessage(board: board, iterations: 7)
        metrics["ios.send_to_screen_ms"] = sendResult.toScreenMs
        metrics["ios.send_to_server_ack_ms"] = sendResult.toServerAckMs

        metrics["ios.open_thread_ms"] = try await measureOpenThread(board: board, iterations: 7)

        let scrollResult = try await measureLongChannelScroll(board: board)
        metrics["ios.scroll_p95_frame_ms"] = [scrollResult.p95Ms]
        metrics["ios.scroll_worst_frame_ms"] = [scrollResult.worstMs]
        metrics["ios.scroll_hitch_ratio_pct"] = [scrollResult.hitchRatioPct]

        // open_roadmap_ms removed with Roadmap feature (FEN-1378).
        metrics["ios.open_settings_ms"] = try await measureOpenSettings(board: board, iterations: 7)
        metrics["ios.form_submit_ms"] = try await measureFormSubmit(board: board, iterations: 7)
        metrics["ios.foreground_refresh_ms"] = try await measureForegroundRefresh(board: board, iterations: 7)

        // ------------------------------------------------------------------
        // Category B: Network Operations (Normal + Weak 3G Network Conditioner)
        // ------------------------------------------------------------------
        let normalNet = try await measureNetworkSuite(board: board, profile: .normal, iterations: 11)
        for (k, v) in normalNet { metrics[k] = v }

        let weakNet = try await measureNetworkSuite(board: board, profile: .weak3G, iterations: 5)
        for (k, v) in weakNet { metrics[k] = v }

        try writeReport(board: board, metrics: metrics)

        // Sanity-check every expected metric produced samples.
        for (name, values) in metrics {
            XCTAssertFalse(values.isEmpty, "metric \(name) produced no samples")
        }
    }

    // MARK: - Fixture & Host Window Helpers

    private func loadBoard() -> PerfFixtureBoard {
        let env = ProcessInfo.processInfo.environment
        let path = env["FENNEC_IOS_PERF_FIXTURE"] ?? Self.defaultFixturePath
        if FileManager.default.fileExists(atPath: path), let loaded = PerfFixtureBoard.load(fromFile: path) {
            return loaded
        }
        return PerfFixtureBoard.makeRealisticAccountFixture()
    }

    private func makeStore(board: PerfFixtureBoard) -> WorkspaceStore {
        let store = WorkspaceStore(core: nil)
        board.attach(to: store)
        store.selectedID = board.primaryWorkspace
        return store
    }

    private func mount<V: View>(_ view: V) -> UIHostingController<V> {
        let controller = UIHostingController(rootView: view)
        let win: UIWindow
        if let existing = self.window {
            win = existing
        } else {
            let frame = UIScreen.main.bounds.isEmpty ? CGRect(x: 0, y: 0, width: 393, height: 852) : UIScreen.main.bounds
            win = UIWindow(frame: frame)
            self.window = win
        }
        win.rootViewController = controller
        win.makeKeyAndVisible()
        controller.view.frame = win.bounds
        controller.view.setNeedsLayout()
        controller.view.layoutIfNeeded()
        return controller
    }

    /// Waits for one full CoreAnimation transaction flush and CADisplayLink frame commit.
    private func waitNextFrame() async {
        CATransaction.flush()
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            let waiter = NextFrameWaiter {
                continuation.resume()
            }
            waiter.start()
        }
    }

    private final class NextFrameWaiter: NSObject {
        private var link: CADisplayLink?
        private var onFrame: (() -> Void)?
        private var retainSelf: NextFrameWaiter?

        init(_ onFrame: @escaping () -> Void) {
            self.onFrame = onFrame
        }

        func start() {
            retainSelf = self
            let dl = CADisplayLink(target: self, selector: #selector(fired))
            dl.add(to: .main, forMode: .common)
            link = dl
        }

        @objc private func fired() {
            link?.invalidate()
            link = nil
            let cb = onFrame
            onFrame = nil
            retainSelf = nil
            cb?()
        }
    }

    // MARK: - UI Benchmarks

    private func measureOpenChannel(board: PerfFixtureBoard, warmCache: Bool, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = warmCache ? [:] : ["/v1/projects/\(board.primaryWorkspace)/main/bare": 35]
        defer { board.endpointDelaysMs = [:] }

        let store = makeStore(board: board)
        await store.refresh()

        var samples: [Double] = []
        // Warmup 1 iteration
        for i in 0..<(iterations + 1) {
            let start = CACurrentMediaTime()
            let view = RoutineChannelView(workspaceID: board.primaryWorkspace, draft: "")
                .environment(store)
            let controller = mount(view)
            // Drive the exact same initial channel page fetch RoutineChannelView performs.
            let page = try await store.routineChannel(board.primaryWorkspace)
            XCTAssertFalse((page.messages ?? []).isEmpty)
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    private func measureSwitchWorkspace(board: PerfFixtureBoard, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        let sessions = SessionStore.demo()
        let auth = RuntaAuth(environment: .production)
        await store.refresh()
        try await store.loadRequests(board.secondaryWorkspace)

        let controller = mount(
            WorkspacesView()
                .environment(store)
                .environment(sessions)
                .environment(auth)
        )
        await waitNextFrame()

        var samples: [Double] = []
        let targets = [board.secondaryWorkspace, board.primaryWorkspace]
        for i in 0..<(iterations + 1) {
            let nextWorkspace = targets[i % 2]
            let start = CACurrentMediaTime()
            store.selectedID = nextWorkspace
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    private func measureSendMessage(board: PerfFixtureBoard, iterations: Int) async throws -> (toScreenMs: [Double], toServerAckMs: [Double]) {
        board.networkProfile = .normal
        let store = makeStore(board: board)
        let sessions = SessionStore.demo()
        await store.refresh()
        let threadNum = board.openThreadNumbers.first ?? 1
        await store.loadThread(board.primaryWorkspace, threadNum)

        // Hold server ack for 40 ms so optimistic UI update (send_to_screen) and
        // server ack (send_to_server_ack) are cleanly separated.
        board.endpointDelaysMs = ["/v1/projects/\(board.primaryWorkspace)/requests/\(threadNum)/continue": 40]
        defer { board.endpointDelaysMs = [:] }

        let controller = mount(
            NavigationStack {
                RequestThreadView(workspaceID: board.primaryWorkspace, number: threadNum, path: .constant([]))
            }
            .environment(store)
            .environment(sessions)
        )
        await waitNextFrame()

        var toScreen: [Double] = []
        var toAck: [Double] = []

        for i in 0..<(iterations + 1) {
            let text = "Perf benchmark reply #\(i)"
            let start = CACurrentMediaTime()
            let replyTask = Task { @MainActor in
                await store.reply(board.primaryWorkspace, threadNum, text: text)
            }
            // Yield so WorkspaceStore.reply appends the optimistic local message immediately.
            await Task.yield()
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let screenMs = (CACurrentMediaTime() - start) * 1000.0

            let ok = await replyTask.value
            XCTAssertTrue(ok)
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let ackMs = (CACurrentMediaTime() - start) * 1000.0

            if i > 0 {
                toScreen.append(screenMs)
                toAck.append(ackMs)
            }
        }
        return (toScreen, toAck)
    }

    private func measureOpenThread(board: PerfFixtureBoard, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        let sessions = SessionStore.demo()
        await store.refresh()

        let threadNumbers = board.openThreadNumbers.isEmpty ? [1] : board.openThreadNumbers
        var samples: [Double] = []

        for i in 0..<(iterations + 1) {
            let num = threadNumbers[i % threadNumbers.count]
            store.threads.removeValue(forKey: "\(board.primaryWorkspace)/\(num)")
            let start = CACurrentMediaTime()
            let controller = mount(
                NavigationStack {
                    RequestThreadView(workspaceID: board.primaryWorkspace, number: num, path: .constant([]))
                }
                .environment(store)
                .environment(sessions)
            )
            await store.loadThread(board.primaryWorkspace, num)
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    private func measureLongChannelScroll(board: PerfFixtureBoard) async throws -> PerfFrameTracker.Summary {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        await store.refresh()

        // Load two pages (up to 160 rich markdown messages) into a long scrollable channel list.
        let firstPage = try await store.routineChannel(board.primaryWorkspace)
        var allMessages = firstPage.messages ?? []
        if let oldestID = allMessages.map(\.id).min(), firstPage.older == true {
            let secondPage = try await store.routineChannel(board.primaryWorkspace, before: oldestID)
            allMessages = (secondPage.messages ?? []) + allMessages
        }
        XCTAssertFalse(allMessages.isEmpty)

        let scrollHost = ScrollBenchmarkChannelView(workspaceID: board.primaryWorkspace, messages: allMessages)
            .environment(store)
        let controller = mount(scrollHost)
        await waitNextFrame()
        await waitNextFrame()

        let scrollView = findScrollView(in: controller.view)
        let tracker = PerfFrameTracker(hitchThresholdMs: 16.7)
        tracker.start()

        if let scrollView {
            let maxOffset = max(0, scrollView.contentSize.height - scrollView.bounds.height)
            let steps = 60
            for step in 0..<steps {
                let frac = CGFloat(step) / CGFloat(max(1, steps - 1))
                let y = maxOffset * (1.0 - frac)
                scrollView.setContentOffset(CGPoint(x: 0, y: y), animated: false)
                scrollView.layoutIfNeeded()
                await waitNextFrame()
            }
        } else {
            // Fallback: still record 60 frames if SwiftUI did not expose UIScrollView directly.
            for _ in 0..<60 {
                await waitNextFrame()
            }
        }

        return tracker.stop()
    }

    private func findScrollView(in view: UIView) -> UIScrollView? {
        if let sv = view as? UIScrollView { return sv }
        for sub in view.subviews {
            if let found = findScrollView(in: sub) { return found }
        }
        return nil
    }

    private func measureOpenSettings(board: PerfFixtureBoard, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        let sessions = SessionStore.demo()
        await store.refresh()

        var samples: [Double] = []
        for i in 0..<(iterations + 1) {
            let start = CACurrentMediaTime()
            let controller = mount(
                NavigationStack {
                    WorkspaceSettingsView(workspaceID: board.primaryWorkspace, path: .constant([]))
                }
                .environment(store)
                .environment(sessions)
            )
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    private func measureFormSubmit(board: PerfFixtureBoard, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        await store.refresh()

        let form = MessageForm(
            kind: "form",
            state: "pending",
            fields: [
                FormField(
                    id: "priority",
                    label: "Which performance area should we optimize first?",
                    kind: "single",
                    required: true,
                    options: [
                        FormOption(id: "launch", label: "Cold & warm launch latency"),
                        FormOption(id: "scroll", label: "Long channel scrolling frames"),
                        FormOption(id: "network", label: "Weak-network pagination"),
                    ]
                ),
            ]
        )

        var samples: [Double] = []
        for i in 0..<(iterations + 1) {
            let start = CACurrentMediaTime()
            let settled = try await store.submitForm(
                board.primaryWorkspace,
                message: board.formMessageID,
                form: form,
                values: ["priority": FormValue(picks: ["scroll"])],
                secrets: [:],
                action: "submit"
            )
            XCTAssertEqual(settled.state, "submitted")
            let controller = mount(
                MessageFormView(
                    workspaceID: board.primaryWorkspace,
                    messageID: board.formMessageID,
                    form: settled,
                    refresh: {}
                )
                .environment(store)
            )
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    private func measureForegroundRefresh(board: PerfFixtureBoard, iterations: Int) async throws -> [Double] {
        board.networkProfile = .normal
        board.endpointDelaysMs = [:]
        let store = makeStore(board: board)
        let sessions = SessionStore.demo()
        let auth = RuntaAuth(environment: .production)
        await store.refresh()

        let controller = mount(
            WorkspacesView()
                .environment(store)
                .environment(sessions)
                .environment(auth)
        )
        await waitNextFrame()

        var samples: [Double] = []
        for i in 0..<(iterations + 1) {
            let start = CACurrentMediaTime()
            await store.refresh()
            controller.view.setNeedsLayout()
            controller.view.layoutIfNeeded()
            await waitNextFrame()
            let elapsedMs = (CACurrentMediaTime() - start) * 1000.0
            if i > 0 { samples.append(elapsedMs) }
        }
        return samples
    }

    // MARK: - Network Benchmarks (Normal & Weak 3G)

    private func measureNetworkSuite(board: PerfFixtureBoard, profile: PerfNetworkProfile, iterations: Int) async throws -> [String: [Double]] {
        board.networkProfile = profile
        board.endpointDelaysMs = [:]
        defer { board.networkProfile = .normal }

        let prefix = profile == .normal ? "ios.net_" : "ios.net_weak_"
        let store = makeStore(board: board)
        await store.refresh()

        let threadNum = board.largestThreadNumber
        var out: [String: [Double]] = [:]

        // 1. Workspace list (+ active workspace refresh)
        out[prefix + "project_list_ms"] = try await timeAsync(iterations: iterations) {
            let data = try await board.handle(method: "GET", path: "/v1/projects", body: nil)
            let decoded = try JSONDecoder().decode([BoardWorkspace].self, from: data)
            XCTAssertFalse(decoded.isEmpty)
        }

        // 2. Channel history pagination (first page + older page)
        var oldestID: Int?
        let firstPageKey = profile == .normal ? "ios.net_channel_first_page_ms" : "ios.net_weak_channel_page_ms"
        out[firstPageKey] = try await timeAsync(iterations: iterations) {
            let page = try await store.routineChannel(board.primaryWorkspace)
            oldestID = page.messages?.map(\.id).min()
            XCTAssertFalse((page.messages ?? []).isEmpty)
        }

        if profile == .normal, let before = oldestID {
            out["ios.net_channel_older_page_ms"] = try await timeAsync(iterations: iterations) {
                let page = try await store.routineChannel(board.primaryWorkspace, before: before)
                XCTAssertFalse((page.messages ?? []).isEmpty)
            }
        }

        // 3. Thread list & detail
        out[prefix + "thread_list_ms"] = try await timeAsync(iterations: iterations) {
            try await store.loadRequests(board.primaryWorkspace)
            XCTAssertFalse(store.list(board.primaryWorkspace).isEmpty)
        }

        out[prefix + "thread_detail_ms"] = try await timeAsync(iterations: iterations) {
            await store.loadThread(board.primaryWorkspace, threadNum)
            XCTAssertNotNil(store.thread(board.primaryWorkspace, threadNum))
        }

        // 4. Send message
        out[prefix + "send_message_ms"] = try await timeAsync(iterations: iterations) {
            try await store.sendRoutineMessage(board.primaryWorkspace, text: "Network benchmark message")
        }

        // 5. Status change (markDone / reopen)
        var toggle = false
        out[prefix + "status_change_ms"] = try await timeAsync(iterations: iterations) {
            toggle.toggle()
            if toggle {
                await store.markDone(board.primaryWorkspace, threadNum)
            } else {
                await store.reopen(board.primaryWorkspace, threadNum)
            }
        }

        return out
    }

    private func timeAsync(iterations: Int, _ body: () async throws -> Void) async throws -> [Double] {
        // 1 warmup iteration
        try await body()
        var samples: [Double] = []
        samples.reserveCapacity(iterations)
        for _ in 0..<iterations {
            let start = CACurrentMediaTime()
            try await body()
            samples.append((CACurrentMediaTime() - start) * 1000.0)
        }
        return samples
    }

    // MARK: - Report Serialization

    private func writeReport(board: PerfFixtureBoard, metrics: [String: [Double]]) throws {
        let env = ProcessInfo.processInfo.environment
        let outPath = env["FENNEC_IOS_PERF_OUT"] ?? Self.defaultOutputPath
        let outURL = URL(fileURLWithPath: outPath)
        try FileManager.default.createDirectory(at: outURL.deletingLastPathComponent(), withIntermediateDirectories: true)

        var encodedMetrics: [String: Any] = [:]
        for (name, values) in metrics {
            let sorted = values.sorted()
            let med = sorted[sorted.count / 2]
            let p95Idx = min(sorted.count - 1, max(0, Int(ceil(Double(sorted.count) * 0.95)) - 1))
            encodedMetrics[name] = [
                "values": values,
                "median": med,
                "p95": sorted[p95Idx],
                "worst": sorted.last ?? 0,
                "count": values.count,
            ]
        }

        let report: [String: Any] = [
            "kind": "ios_unit",
            "at": ISO8601DateFormatter().string(from: .now),
            "provenance": [
                "platform": "ios-simulator",
                "device_model": UIDevice.current.model,
                "device_name": UIDevice.current.name,
                "os_version": UIDevice.current.systemVersion,
                "fixture_source": board.sourceKind,
                "fixture_sha256": board.fixtureSHA256,
                "thread_numbers": board.openThreadNumbers,
                "network_thread_number": board.largestThreadNumber,
                "projects": board.workspaceCount,
                "threads": board.threadCount,
                "channel_messages": board.channelMessageCount,
                "weak_network_profile": "3G (150ms RTT, 100KB/s, +/-15ms jitter)",
                "measurement_boundary": "in-process UIHostingController + CADisplayLink frame commit and WorkspaceStore decode/transport",
            ],
            "metrics": encodedMetrics,
            "transfers": board.transferSamples,
        ]

        let data = try JSONSerialization.data(withJSONObject: report, options: [.prettyPrinted, .sortedKeys])
        try data.write(to: outURL, options: .atomic)
    }
}

/// Long-channel scroll host using the same LazyVStack + MarkdownText row structure
/// as RoutineChannelView so scroll frame intervals reflect real channel rendering.
private struct ScrollBenchmarkChannelView: View {
    let workspaceID: String
    let messages: [RoutineMessage]
    @Environment(WorkspaceStore.self) private var workspaceStore

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 20) {
                ForEach(messages) { message in
                    VStack(alignment: .leading, spacing: 8) {
                        if let quote = message.quote {
                            Text(channelPlainText(quote.body ?? "")).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                        }
                        Text(message.agent == true ? "Fennec" : workspaceStore.shownAuthor(message.author))
                            .font(.caption).foregroundStyle(.secondary)
                        MarkdownText(text: message.body ?? "")
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding()
        }
    }
}
