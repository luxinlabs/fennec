import AppKit
import Foundation
import QuartzCore
import WebKit

/// Opt-in background benchmark for the Menubar popup panel (FEN-648).
/// Activated only when `FENNEC_MENUBAR_BENCH` points to an output JSON path.
/// Never steals focus, never creates a status item, and never touches the
/// running daemon or user settings.
final class MenubarBenchDelegate: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKScriptMessageHandler {
    private let outputPath: String
    private let sampleCount: Int
    private let sourceCommit: String
    private let popup = PopupPanel(
        contentRect: NSRect(x: 100, y: 100, width: 440, height: 470),
        styleMask: [.borderless, .nonactivatingPanel],
        backing: .buffered,
        defer: false
    )
    private var web: PanelWebView!
    private var coldStartAt: CFTimeInterval = 0
    private var coldMs: Double = 0
    private var openSamples: [Double] = []
    private var watchdog: Timer?
    private var acceptanceSteps: [[String: String]] = []
    private var terminalCompanion: Companion?

    init(outputPath: String, sampleCount: Int, sourceCommit: String) {
        self.outputPath = outputPath
        self.sampleCount = max(1, sampleCount)
        self.sourceCommit = sourceCommit
        super.init()
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        guard ProcessInfo.processInfo.environment["FENNEC_TEST_MODE"] == "1",
              let context = ProcessInfo.processInfo.environment["FENNEC_MENUBAR_NATIVE_CONTEXT"], !context.isEmpty,
              let text = message.body as? String, let data = text.data(using: .utf8),
              let value = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let type = value["type"] as? String, type.hasPrefix("terminal-") else { return }
        if terminalCompanion == nil { terminalCompanion = Companion() }
        terminalCompanion?.benchmarkTerminal(value, web: web, context: context)
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        watchdog = Timer.scheduledTimer(withTimeInterval: 45, repeats: false) { [weak self] _ in
            self?.finish(failure: "menubar benchmark timed out after 45 s")
        }
        popup.isRestorable = false
        popup.animationBehavior = .none
        popup.isOpaque = false
        popup.backgroundColor = .clear
        popup.hasShadow = false
        popup.level = .normal
        popup.isReleasedWhenClosed = false
        popup.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]

        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        configuration.userContentController.add(self, name: "fennec")
        web = PanelWebView(frame: NSRect(x: 0, y: 0, width: 440, height: 470), configuration: configuration)
        web.navigationDelegate = self
        let controller = NSViewController()
        controller.view = web
        web.wantsLayer = true
        web.layer?.cornerRadius = 14
        web.layer?.masksToBounds = true
        popup.contentViewController = controller

        guard let folder = Bundle.main.resourceURL?.appendingPathComponent("UI") else {
            finish(failure: "missing UI resource folder in bundle")
            return
        }
        coldStartAt = CACurrentMediaTime()
        web.loadFileURL(folder.appendingPathComponent("index.html"), allowingReadAccessTo: folder)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if ProcessInfo.processInfo.environment["FENNEC_TEST_MODE"] == "1",
           let scenario = ProcessInfo.processInfo.environment["FENNEC_MENUBAR_SCENARIO"] {
            do {
                let data = try Data(contentsOf: URL(fileURLWithPath: scenario))
                acceptanceSteps = try JSONDecoder().decode([[String: String]].self, from: data)
                popup.orderBack(nil)
                runAcceptanceStep()
            } catch { finish(failure: "Invalid acceptance scenario: \(error)") }
            return
        }
        // Inject a realistic signed-in state and flush layout so cold-open
        // reflects the full interactive panel rather than an empty shell.
        let initJS = """
        window.renderAppVersion?.('Fennec bench');
        window.renderState?.({
          authorized: true,
          stage: 'ready',
          account: { name: 'Bench User', email: 'bench@example.com' },
          settings: { language: 'en', theme: 'dark', fennec_desktop: true },
          agents: [
            { id: 'claude', name: 'Claude Code', installed: true, ready: true, logged_in: true },
            { id: 'codex', name: 'Codex', installed: true, ready: true, logged_in: true },
            { id: 'agy', name: 'Antigravity', installed: true, ready: true, logged_in: true }
          ],
          runtimes: [{ id: 'rt-bench', name: 'Cloud Computer', status: 'running', region: 'us-central1' }]
        });
        document.body.offsetHeight;
        'ready';
        """
        popup.orderBack(nil)
        popup.displayIfNeeded()
        web.evaluateJavaScript(initJS) { [weak self] _, error in
            guard let self else { return }
            if let error {
                self.finish(failure: "cold init js failed: \(error.localizedDescription)")
                return
            }
            self.coldMs = (CACurrentMediaTime() - self.coldStartAt) * 1000.0
            self.runNextOpenSample()
        }
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        finish(failure: "webview navigation failed: \(error.localizedDescription)")
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        finish(failure: "webview provisional navigation failed: \(error.localizedDescription)")
    }

    private func runAcceptanceStep() {
        guard !acceptanceSteps.isEmpty else { finish(failure: nil); return }
        let step = acceptanceSteps.removeFirst()
        let theme = ProcessInfo.processInfo.environment["FENNEC_ACCEPTANCE_THEME"] == "light" ? "light" : "dark"
        web.evaluateJavaScript("window.acceptanceTheme = '\(theme)';\n" + (step["script"] ?? "")) { [weak self] _, error in
            guard let self else { return }
            if let error { self.finish(failure: "Acceptance assertion failed: \(error)"); return }
            let wait = min(30_000, max(200, Int(step["wait_ms"] ?? "") ?? 200))
            DispatchQueue.main.asyncAfter(deadline: .now() + Double(wait) / 1000) { [weak self] in
                guard let self else { return }
                guard let name = step["screenshot"], !name.isEmpty else { self.runAcceptanceStep(); return }
                guard URL(fileURLWithPath: name).lastPathComponent == name, name.hasSuffix(".png") else {
                    self.finish(failure: "Invalid screenshot name"); return
                }
                self.web.takeSnapshot(with: nil) { [weak self] image, error in
                    guard let self else { return }
                    guard error == nil, let tiff = image?.tiffRepresentation,
                          let bitmap = NSBitmapImageRep(data: tiff), let png = bitmap.representation(using: .png, properties: [:]) else {
                        self.finish(failure: "Could not capture acceptance window"); return
                    }
                    do {
                        let folder = URL(fileURLWithPath: self.outputPath).deletingLastPathComponent()
                        try png.write(to: folder.appendingPathComponent(name), options: .atomic)
                        self.runAcceptanceStep()
                    } catch { self.finish(failure: "Could not save screenshot: \(error)") }
                }
            }
        }
    }

    private func runNextOpenSample() {
        if openSamples.count >= sampleCount {
            finish(failure: nil)
            return
        }
        popup.orderOut(nil)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.06) { [weak self] in
            guard let self else { return }
            let started = CACurrentMediaTime()
            let origin = NSPoint(x: 100 + (self.openSamples.count % 3) * 4, y: 100)
            self.popup.setFrame(NSRect(origin: origin, size: self.popup.frame.size), display: false, animate: false)
            self.popup.orderBack(nil)
            self.popup.displayIfNeeded()
            let js = "window.requestFoxMotion?.(); window.renderRefreshing?.(false); document.body.offsetHeight; 'interactive';"
            self.web.evaluateJavaScript(js) { [weak self] _, error in
                guard let self else { return }
                if let error {
                    self.finish(failure: "open sample js failed: \(error.localizedDescription)")
                    return
                }
                let elapsed = (CACurrentMediaTime() - started) * 1000.0
                self.openSamples.append(elapsed)
                self.runNextOpenSample()
            }
        }
    }

    private static func percentile(_ sorted: [Double], _ p: Double) -> Double {
        guard !sorted.isEmpty else { return 0 }
        let idx = min(sorted.count - 1, max(0, Int(ceil(Double(sorted.count) * p)) - 1))
        return sorted[idx]
    }

    private static func median(_ sorted: [Double]) -> Double {
        guard !sorted.isEmpty else { return 0 }
        return (sorted[(sorted.count - 1) / 2] + sorted[sorted.count / 2]) / 2.0
    }

    private static func metricSummary(_ values: [Double]) -> [String: Any] {
        let sorted = values.sorted()
        return [
            "n": sorted.count,
            "median": median(sorted),
            "p95": percentile(sorted, 0.95),
            "worst": sorted.last ?? 0,
            "values": sorted
        ]
    }

    private func finish(failure: String?) {
        watchdog?.invalidate()
        watchdog = nil
        popup.orderOut(nil)

        let iso = ISO8601DateFormatter()
        iso.formatOptions = [.withInternetDateTime]
        var metrics: [String: Any] = [:]
        if coldMs > 0 {
            metrics["menubar.popup_cold_ms"] = Self.metricSummary([coldMs])
        }
        if !openSamples.isEmpty {
            metrics["menubar.popup_open_ms"] = Self.metricSummary(openSamples)
        }
        var report: [String: Any] = [
            "kind": "menubar",
            "source": sourceCommit,
            "host": Host.current().localizedName ?? ProcessInfo.processInfo.hostName,
            "at": iso.string(from: Date()),
            "metrics": metrics,
            "boundary": "background non-activating NSPanel + WKWebView: cold is loadFileURL to initial state render & layout flush; open is orderBack + displayIfNeeded + JS interactive layout flush"
        ]
        if let failure {
            report["failure"] = failure
        }
        if let data = try? JSONSerialization.data(withJSONObject: report, options: [.prettyPrinted, .sortedKeys]) {
            var out = data
            out.append(0x0A)
            try? out.write(to: URL(fileURLWithPath: outputPath), options: .atomic)
        }
        NSApp.terminate(nil)
    }
}
