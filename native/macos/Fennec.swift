import AppKit
import Darwin
import CoreImage
import Foundation
import WebKit
import ServiceManagement
import UniformTypeIdentifiers
import UserNotifications

/// Public addresses the app links to, kept in one place for reuse.
enum FennecLinks {
    /// Fennec for iPhone on the App Store. No country segment: Apple redirects
    /// to the user's storefront. The website keeps the same address in
    /// website/components/SiteChrome.tsx.
    static let iOSAppStore = URL(string: "https://apps.apple.com/app/fennec-by-runta/id6836194568")!
}

final class PopupPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override func cancelOperation(_ sender: Any?) { orderOut(nil) }
}

final class PanelWebView: WKWebView {
    // The panel is non-activating, so it is often visible while another app
    // is frontmost (Sign in opens the browser). Without this the first click
    // only made the panel key and the button under it did nothing (FEN-1062).
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func willOpenMenu(_ menu: NSMenu, with event: NSEvent) {
        super.willOpenMenu(menu, with: event)
        if event.modifierFlags.contains(.control) {
            menu.removeAllItems()
            return
        }
        menu.items.removeAll { item in
            let id = item.identifier?.rawValue ?? ""
            return id.contains("Reload") || id.contains("Back") || id.contains("Forward") || id.contains("OpenLink") || id.contains("Download")
        }
    }
}

final class PermissionScroller: NSScroller {
    override class var isCompatibleWithOverlayScrollers: Bool { true }

    override func drawKnobSlot(in slotRect: NSRect, highlight flag: Bool) {}

    override func drawKnob() {
        let knob = rect(for: .knob)
        guard !knob.isEmpty else { return }
        let thumb = NSRect(x: bounds.maxX - 6, y: knob.minY, width: 4, height: knob.height)
        NSColor.secondaryLabelColor.withAlphaComponent(0.35).setFill()
        NSBezierPath(roundedRect: thumb, xRadius: 2, yRadius: 2).fill()
    }
}

// Local benchmark timestamps never leave this Mac. Opt in before UI launch by
// creating ~/.config/fennec/benchmark-onboarding; no credentials are logged.
private enum OnboardingBenchmark {
    static let root = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".config/fennec")
    static let enabled = FileManager.default.fileExists(atPath: root.appendingPathComponent("benchmark-onboarding").path)
    static let queue = DispatchQueue(label: "com.runta.fennec.onboarding-benchmark")
    static func record(_ phase: String, attempt: String, at: Double = Date().timeIntervalSince1970 * 1000) {
        guard enabled else { return }
        let received = Date().timeIntervalSince1970 * 1000
        queue.async {
            let path = root.appendingPathComponent("logs/onboarding-benchmark.jsonl")
            try? FileManager.default.createDirectory(at: path.deletingLastPathComponent(), withIntermediateDirectories: true)
            if !FileManager.default.fileExists(atPath: path.path) { FileManager.default.createFile(atPath: path.path, contents: nil) }
            guard let handle = try? FileHandle(forWritingTo: path) else { return }
            defer { try? handle.close() }
            guard var data = try? JSONSerialization.data(withJSONObject: ["phase":phase,"attempt":attempt,"at_ms":at,"received_ms":received]) else { return }
            data.append(10); try? handle.seekToEnd(); try? handle.write(contentsOf: data)
        }
    }
}

final class Companion: NSObject, NSApplicationDelegate, WKScriptMessageHandler, WKNavigationDelegate, UNUserNotificationCenterDelegate {
    private let control = ControlClient()
    private var hangWatch: HangWatch?
    private var stateTimer: Timer?
    // FEN-275: while the popup is hidden the timer polls state every 2 s, not
    // every 0.5 s; explicit refreshes still poll at once.
    private var lastTimerStatePoll = Date.distantPast
    private var onboardingAttempt = ""
    private var stateLoading = false
    private var restartPending = false
	private var controlReady = false
	private var installationPending = true
	private var installedApplicationPath = Bundle.main.bundlePath
	private var controlStarting = false
	private var sessionServiceReady = false
	private var viewRevision = 0
	// Your Year with Agents desktop open: one run at a time, polled via wrapped.status.
	private var wrappedOpening = false
	private var wrappedReopening = false
	private var wrappedPoll: Timer?
	private var wrappedStartedAt = Date.distantPast
	private var wrappedLastBeat = Date.distantPast
	private var wrappedStage = ""
	private let wrappedStallNormal: TimeInterval = 60
	private let wrappedStallAsk: TimeInterval = 180
	private let wrappedSafetyCap: TimeInterval = 15 * 60
    private var lastState: Data?
    private var accountEpoch = -1
    private var openedLoginURL: String?
    private var item: NSStatusItem!
    private let permissionPopover = NSPopover()
    private var nativeLanguage = L10n.panelLanguage(Locale.preferredLanguages.first ?? "en-US")
    private let licenseViewer = LicenseViewer()
    private var shownApprovalID: String?
    private var approvals: [[String:String]] = []
    private static let defaultPopupWidth: CGFloat = 440
    private static let defaultPopupHeight: CGFloat = 470
    private static let minPopupHeight: CGFloat = 200
    private lazy var popup = PopupPanel(contentRect: NSRect(x: 0, y: 0, width: Self.defaultPopupWidth, height: Self.defaultPopupHeight), styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: true)
    private var outsideMonitor: Any?
    private var popupPresentationID: UUID?
    private var billingNotificationOpenUntil: Date?
    private var pageLoaded = false
    private var localMonitor: Any?
    private var web: WKWebView!
    // The desktop window (projects, requests, session tabs); see DesktopWindow.swift.
    private lazy var desktop: DesktopWindow = {
        let window = DesktopWindow(control: control) { [unowned self] in
            URL(fileURLWithPath: self.installedApplicationPath).appendingPathComponent("Contents/MacOS/fen")
        }
        window.openPanel = { [weak self] in self?.showPopupInForeground() }
        window.refreshSessions = { [weak self] in self?.loadRuntimes() }
        return window
    }()
    // Fennec Desktop (the desktop window) opens only when the bundle carries it
    // (FENNEC_BUILD_DESKTOP=1, every release) and Settings › Fennec Desktop is on.
    // It is off by default (FEN-320); off, nothing starts it and no menu offers it.
    private var fennecDesktopLaunchPending = true
    private var fennecDesktopEnabled = false
    private var fennecDesktopAvailable: Bool {
        FileManager.default.isExecutableFile(atPath: Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/fennec-desktop").path)
    }
    private var fennecDesktopOn: Bool { fennecDesktopAvailable && fennecDesktopEnabled }
    private var authorized = false
    // A paired self-hosted cloud computer is the principal: no Runta profile or
    // billing, and the account menu unpairs it.
    private var selfHosted = false
    private var selfHostedMachine = ""
    // The page learns the sign-in state once after every load, signed in or not,
    // so it never guesses from its own default.
    private var authorizationRendered = false
    private var isOnline = true
    private var profileLoaded = false
    private var iosUsageLoading = false
    private var hasUsedIOS = false
    private var lastIOSUsagePoll = Date.distantPast
    private var activeDashboardURL = "https://dashboard.runta.com"
    private var updateState: [String:Any] = [:]
    private var preparationState: [String:String] = [:]
    private var takeoverAgents = Set<String>()
    private var loadingRuntimes = false
    private var lastSessionsPoll = Date.distantPast
    private var loadingBilling = false
    private var lastBillingPoll = Date.distantPast
    private var planCheckoutURL: URL?
    private var planRequestID = ""
    private var planTimer: Timer?
    private var planStarted: Date?
    private var planDeadline: Date?
    private var purchasingPlan = ""
    private var planPolling = false
    private var planSavedCard = false
    private var updatingPaymentCard = false
    private var planRecoveryEpoch = -1
    private var loadingProviders = false
    private var lastProvidersPoll = Date.distantPast
    private var loadingMetrics = false
    private var lastMetricsPoll = Date.distantPast
    private let hostMetrics = HostMetrics()
    private var lastHostPoll = Date.distantPast
    // Tailscale on the cloud computer (FEN-104).
    private var tailnetLoading = false
    private var lastTailnetPoll = Date.distantPast
    private var tailnetLoginUntil: Date?
    private var tailnetAuthURL: URL?
    private var openedTailnetURL = ""
    private var discoveringAgents = false
    private var visibleRefreshTab = "sessions"
    private var fenbaseEnabled = false
    private var activeServiceContext: String? = nil
    // FEN-1380: the daemon keeps the selected service for every client. A
    // choice made here is on its way there until these clear.
    private var pendingServiceContext: String? = nil
    private var serviceChosenAt = Date.distantPast
    private var fenbaseDataGeneration = 0
    private var fenbaseInstallPollScheduled = false
    private var activeAuditFilter = "all"
    private var rendererRecoveryTimes: [Date] = []
    private var lastLoginMessage = ""
    private var lastLoginBusy = false
    private var pendingInteractiveLogin = false
    /// Opened by the person (Finder, Dock, the installer), not at login.
    private var launchedByUser = true
    private var signInOffered = false
    private var desktopAwaitingSignIn = false
    private var desktopLaunchInBackground = false
    private var launchedInBackground: Bool { CommandLine.arguments.contains("--background") }
    private var lastSessionsData: Data?
    private var terminalTransport: TerminalPTY?
    private var terminalGeneration: String?
    private var terminalOutputWindow: TerminalOutputWindow?
    private var sessionReadRevision = 0
    private var launchRequests: [String:String] = [:]
    private let orange = NSColor(srgbRed: 243/255, green: 141/255, blue: 37/255, alpha: 1)
    private var restingFoxIcon: NSImage?
    private var foxAnimationTimer: Timer?
    private var foxMotionStarted: Double = 0
    // Magpie's decaying wing/bird rhythm; shared with SVG, no whole-body scaling.
    // The fox's twitch (time, left ear, right ear, eye openness, body rotation
    // in degrees) and its length: UI/fox-motion.json, the one definition the
    // panel's title fox (sent to panel.js) and Fennec Terminal's channel
    // waiting fox use too. Unreadable, the fox simply rests.
    private lazy var foxMotion: (frames: [[Double]], duration: Double) = {
        guard let url = Bundle.main.resourceURL?.appendingPathComponent("UI/fox-motion.json"),
              let data = try? Data(contentsOf: url),
              let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let frames = json["frames"] as? [[Double]], frames.count >= 2,
              let duration = json["duration_ms"] as? Double, duration > 0
        else { return ([[0,0,0,1,0],[1,0,0,1,0]], 900) }
        return (frames, duration)
    }()
    private var foxMotionFrames: [[Double]] { foxMotion.frames }

    func applicationDidFinishLaunching(_ notification: Notification) {
        UNUserNotificationCenter.current().delegate = self
        NSApp.setActivationPolicy(.accessory)
        let launch = NSAppleEventManager.shared().currentAppleEvent
        let atLogin = launch?.eventID == AEEventID(kAEOpenApplication)
            && launch?.paramDescriptor(forKeyword: AEKeyword(keyAEPropData))?.enumCodeValue == OSType(keyAELaunchedAsLogInItem)
        launchedByUser = !atLogin && !CommandLine.arguments.contains("--background")
        installEditingCommands()
        hangWatch = HangWatch { [weak self] ms in
            self?.control.call("telemetry.record", ["client": "menubar", "event": "ui_hang", "fields": ["surface": "panel", "duration_ms": ms]], timeout: 5) { _ in }
        }
        hangWatch?.start()
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        let icon = foxIcon()
        restingFoxIcon = icon
        item.button?.image = icon
        item.button?.toolTip = "Fennec"
        item.button?.target = self
        item.button?.action = #selector(statusItemClicked)
        item.button?.sendAction(on: [.leftMouseUp, .rightMouseUp])
        buildPopup()
        // FEN-609: Desktop asks the menu bar app to open on Agents (or directly
        // on an agent's model picker when object names an agent id).
        DistributedNotificationCenter.default().addObserver(forName: NSNotification.Name("com.runta.fennec.open-panel"), object: nil, queue: .main) { [weak self] note in
            guard let self, !self.installationPending else { return }
            let agent = (note.object as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            self.refreshAgents()
            if agent == "billing-plans" { self.openPlansFromNotification() }
            else { self.showPopupInForeground(); self.render("openAgentsTab", [agent]) }
        }
	    prepareApplicationInstallation { [weak self] application in
	        guard let self,let application else{return}
	        self.control.useInstalledApplication(application)
	        self.installedApplicationPath=application
	        self.installationPending=false
	        self.connectControl()
	        self.stateTimer = Timer.scheduledTimer(withTimeInterval:0.5,repeats:true){[weak self] _ in guard let self else{return};if self.controlReady{if self.popup.isVisible || Date().timeIntervalSince(self.lastTimerStatePoll) >= 2.0 {self.lastTimerStatePoll = Date();self.pollState()}}else{self.connectControl()}}
	        // With Fennec Desktop on (and in the bundle), Fennec opens to its window once
	        // the saved settings are read (see the preferences in pollState).
	    }
	}

	private func connectControl() {
	    guard !controlReady,!controlStarting else{return}
	    controlStarting=true
        control.start { [weak self] success in
            guard let self else { return }
	        self.controlStarting=false
	        self.controlReady=success
	        guard success else{return}
            self.renderLoginItem()
	        self.importPreferences()
            self.refreshAgents()
            self.pollState()
        }
    }

    private func openGetStartedTerminal(agent: String, command: String, attempt: String = "") {
        // Launch Services honors the user's .command terminal association.
        // Opening a document never types into an existing terminal window.
        let script = FileManager.default.temporaryDirectory.appendingPathComponent("Fennec-" + UUID().uuidString + ".command")
        let quote: (String) -> String = { "'" + $0.replacingOccurrences(of: "'", with: "'\"'\"'") + "'" }
        let shell = getpwuid(getuid()).map { String(cString: $0.pointee.pw_shell) } ?? "/bin/zsh"
        // The terminal's own shell prints "Last login" and echoes this file's
        // temporary path (twice with a prompt) before the script runs, and puts
        // the path in the window title. Clear the screen and scrollback and set
        // a plain title first, so the window starts with the agent (FEN-1269).
        let clear = "[ -t 1 ] && printf '\\033[H\\033[2J\\033[3J\\033]0;%s\\007' Fennec\n"
        // FEN-1316: the click's attempt ID (a validated random UUID) reaches the
        // agent command through its environment, never the visible command line.
        let mark = attempt.isEmpty ? "" : "export FENNEC_LAUNCH_ATTEMPT=" + quote(attempt) + "\n"
        let contents = "#!/bin/sh\nrm -f -- \"$0\"\n" + clear + "cd \"$HOME\" || exit 1\n" + mark + "exec " + quote(shell) + " -lic " + quote(command) + "\n"
        let finish: (String) -> Void = { [weak self] status in
            DispatchQueue.main.async { self?.render("renderGetStartedTerminal", [["agent": agent, "status": status, "attempt": attempt]]) }
        }
        do {
            try Data(contents.utf8).write(to: script, options: .atomic)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: script.path)
            guard let app = NSWorkspace.shared.urlForApplication(toOpen: script) ?? NSWorkspace.shared.urlForApplication(withBundleIdentifier: "com.apple.Terminal") else {
                try? FileManager.default.removeItem(at: script)
                finish("failed")
                return
            }
            let configuration = NSWorkspace.OpenConfiguration()
            configuration.activates = true
            NSWorkspace.shared.open([script], withApplicationAt: app, configuration: configuration) { _, error in
                if let error = error as NSError? {
                    try? FileManager.default.removeItem(at: script)
                    finish(error.code == -1743 || (error.domain == NSCocoaErrorDomain && error.code == NSFileReadNoPermissionError) ? "denied" : "failed")
                } else { finish("opened") }
            }
        } catch {
            try? FileManager.default.removeItem(at: script)
            finish("failed")
        }
    }

    private func installEditingCommands() {
        // Accessory apps still need the standard responder-chain commands:
        // without an Edit menu, Command-V never reaches WKWebView's paste:.
        let menu = NSMenu()
        let appItem = NSMenuItem()
        appItem.submenu = NSMenu(title: "Fennec")
        menu.addItem(appItem)
        let editItem = NSMenuItem(title: "Edit", action: nil, keyEquivalent: "")
        let edit = NSMenu(title: "Edit")
        for (title, action, key) in [
            ("Undo", "undo:", "z"),
            ("Cut", "cut:", "x"),
            ("Copy", "copy:", "c"),
            ("Paste", "paste:", "v"),
            ("Select All", "selectAll:", "a")
        ] {
            let command = NSMenuItem(title: title, action: NSSelectorFromString(action), keyEquivalent: key)
            command.keyEquivalentModifierMask = .command
            edit.addItem(command)
        }
        editItem.submenu = edit
        menu.addItem(editItem)
        // The desktop window closes and minimizes with the usual shortcuts.
        let windowItem = NSMenuItem(title: "Window", action: nil, keyEquivalent: "")
        let window = NSMenu(title: "Window")
        window.addItem(NSMenuItem(title: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m"))
        window.addItem(NSMenuItem(title: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w"))
        windowItem.submenu = window
        menu.addItem(windowItem)
        NSApp.mainMenu = menu
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
	    if installationPending{return false}
        if let until = billingNotificationOpenUntil, Date() < until {
            showPopupInForeground()
            return false
        }
        // Opening Fennec again (Dock, Finder, Spotlight) shows its window when
        // Fennec Desktop is on, otherwise the menu bar panel.
        if fennecDesktopOn && authorized { openDesktop() } else { showPopupInForeground() }
        return false
    }

    func applicationDidBecomeActive(_ notification: Notification) {
        if authorized { loadPlan(); resumePlanPolling() }
    }

    func application(_ application: NSApplication, open urls: [URL]) {
        for url in urls {
            guard url.scheme == "fennec", url.host == "billing", url.user == nil,
                  ["/checkout/success", "/checkout/cancel"].contains(url.path),
                  let requestID = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "request_id" })?.value,
                  !planRequestID.isEmpty, requestID == planRequestID, planStarted != nil else { continue }
            if url.path == "/checkout/cancel" {
                showPopupInForeground()
                render("renderPlanPurchase", [["state": "cancelled", "plan": purchasingPlan]])
                resetPlanPurchase()
                loadPlan()
            } else {
                planSavedCard = true
                render("renderPlanPurchase", [["state": "waiting", "plan": purchasingPlan, "pending": true]])
                resumePlanPolling()
            }
        }
    }

    @objc private func toggle() {
        if popup.isVisible || popupPresentationID != nil { popupPresentationID = nil; popup.orderOut(nil); return }
        pollState()
        if authorized { loadPlan(); resumePlanPolling() }
        refreshAgents()
        if authorized, isOnline { loadRuntimes(); loadMetrics() }
        let request = UUID()
        popupPresentationID = request
        presentPopup(request, remaining: 40)
    }

    private func showPopupInForeground() {
        pollState()
        if popup.isVisible {
            popup.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
            return
        }
        let request = UUID()
        popupPresentationID = request
        presentPopup(request, remaining: 40)
    }

    @objc private func openDesktop() {
        launchDesktop(background: false)
    }

    private func launchDesktop(background: Bool) {
        if !background {
            popupPresentationID = nil
            popup.orderOut(nil)
        }
        desktop.show(background: background)
    }

    @objc private func statusItemClicked() {
	    if installationPending{NSApp.activate(ignoringOtherApps:true);return}
        if NSApp.currentEvent?.type == .rightMouseUp || NSApp.currentEvent?.modifierFlags.contains(.control) == true {
            animateFoxIcon()
            popupPresentationID = nil
            popup.orderOut(nil)
            let menu = NSMenu()
            let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "0.2.0"
            let label = NSMenuItem(title: "Fennec \(version)", action: nil, keyEquivalent: "")
            label.isEnabled = false
            menu.addItem(label)
            if updateState["state"] as? String == "ready", let latest = updateState["latest"] as? String, !latest.isEmpty {
                let updateTitle = L10n.text("ui.restart_to_update", language: nativeLanguage) + " (\(latest))"
                let updateItem = NSMenuItem(title: updateTitle, action: #selector(installReadyUpdateFromMenu), keyEquivalent: "")
                updateItem.target = self
                menu.addItem(updateItem)
            }
            menu.addItem(.separator())
            if fennecDesktopOn {
                let open = NSMenuItem(title: L10n.text("ui.open_fennec_window", language: nativeLanguage), action: #selector(openDesktop), keyEquivalent: "")
                open.target = self
                menu.addItem(open)
                menu.addItem(.separator())
            }
            for (title, action) in [("Restart", #selector(restartApp)), ("Exit", #selector(quitApp))] {
                let entry = NSMenuItem(title: title, action: action, keyEquivalent: "")
                entry.target = self
                menu.addItem(entry)
            }
            if let button = item.button {
                // Give the menu its own appearance context without recoloring the template icon.
                let anchor = NSView(frame: button.bounds)
                anchor.appearance = NSApp.effectiveAppearance
                button.addSubview(anchor)
                defer { anchor.removeFromSuperview() }
                menu.popUp(positioning: nil, at: NSPoint(x: 0, y: anchor.bounds.height + 4), in: anchor)
            }
        } else {
            if popup.isVisible { animateFoxIcon() }
            toggle()
        }
    }

    private func foxIcon(left: Double = 0, right: Double = 0, eye: Double = 1, body: Double = 0) -> NSImage {
        let icon = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { _ in
            let transform = NSAffineTransform()
            transform.translateX(by: 9, yBy: 13.5)
            transform.rotate(byDegrees: body)
            transform.translateX(by: -9, yBy: -13.5)
            transform.concat()
            NSColor.black.setFill()
            let path = NSBezierPath()
            path.move(to: NSPoint(x: 1.5, y: 10.8))
            path.line(to: NSPoint(x: 1.5 + 1.2 * left, y: 2.2 + 1.4 * left))
            path.curve(to: NSPoint(x: 2.5 + 1.2 * left, y: 1.7 + 1.4 * left), controlPoint1: NSPoint(x: 1.5 + 1.2 * left, y: 1.3 + 1.4 * left), controlPoint2: NSPoint(x: 2 + 1.2 * left, y: 1.3 + 1.4 * left))
            path.line(to: NSPoint(x: 9, y: 5.8))
            path.line(to: NSPoint(x: 15.5 - 1.2 * right, y: 1.7 + 1.4 * right))
            path.curve(to: NSPoint(x: 16.5 - 1.2 * right, y: 2.2 + 1.4 * right), controlPoint1: NSPoint(x: 16 - 1.2 * right, y: 1.3 + 1.4 * right), controlPoint2: NSPoint(x: 16.5 - 1.2 * right, y: 1.3 + 1.4 * right))
            path.line(to: NSPoint(x: 16.5, y: 10.8))
            path.line(to: NSPoint(x: 9.6, y: 16.1))
            path.curve(to: NSPoint(x: 8.4, y: 16.1), controlPoint1: NSPoint(x: 9.2, y: 16.5), controlPoint2: NSPoint(x: 8.8, y: 16.5))
            path.close()
            for points in [
                [NSPoint(x: 2.25 + 1.2 * left, y: 3.1 + 1.4 * left), NSPoint(x: 4.65, y: 8), NSPoint(x: 2.25, y: 9.7)],
                [NSPoint(x: 15.75 - 1.2 * right, y: 3.1 + 1.4 * right), NSPoint(x: 13.35, y: 8), NSPoint(x: 15.75, y: 9.7)]
            ] {
                let cutout = NSBezierPath()
                cutout.move(to: points[0])
                cutout.line(to: points[1])
                cutout.line(to: points[2])
                cutout.close()
                path.append(cutout)
            }
            for rect in [NSRect(x: 5.3, y: 10.85 - 0.95 * eye, width: 1.9, height: 1.9 * eye),
                         NSRect(x: 10.8, y: 10.85 - 0.95 * eye, width: 1.9, height: 1.9 * eye),
                         NSRect(x: 8, y: 13.1, width: 2, height: 2)] {
                path.append(NSBezierPath(ovalIn: rect))
            }
            path.windingRule = .evenOdd
            path.fill()
            return true
        }
        icon.isTemplate = true
        return icon
    }

    private func animateFoxIcon() {
        foxAnimationTimer?.invalidate()
        guard let icon = restingFoxIcon else { return }
        item.button?.image = icon
        guard !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion else { return }
        foxMotionStarted = Date().timeIntervalSince1970 * 1000 + 40
        let started = foxMotionStarted
        let timer = Timer(timeInterval: 1.0 / 60.0, repeats: true) { [weak self] timer in
            guard let self else { timer.invalidate(); return }
            let progress = max(0, (Date().timeIntervalSince1970 * 1000 - started) / self.foxMotion.duration)
            if progress >= 1 || NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
                timer.invalidate(); self.item.button?.image = icon; self.foxAnimationTimer = nil; return
            }
            let upper = self.foxMotionFrames.firstIndex(where: { $0[0] >= progress }) ?? (self.foxMotionFrames.count - 1)
            let b = self.foxMotionFrames[max(1,upper)], a = self.foxMotionFrames[max(1,upper)-1]
            let t = max(0,min(1,(progress-a[0])/(b[0]-a[0])))
            var low = 0.0, high = 1.0
            for _ in 0..<16 {
                let u = (low+high)/2, v = 1-u
                let x = 0.9*v*v*u + 0.9*v*u*u + u*u*u
                if x < t { low = u } else { high = u }
            }
            let u = (low+high)/2
            let ease = t == 0 ? 0 : t == 1 ? 1 : 3*(1-u)*u*u + u*u*u
            let values = (1...4).map { a[$0]+(b[$0]-a[$0])*ease }
            self.item.button?.image = self.foxIcon(left: values[0], right: values[1], eye: values[2], body: values[3])
        }
        foxAnimationTimer = timer
        RunLoop.main.add(timer, forMode: .common)
    }

    private func installReadyUpdate() {
        mutate("update.install") { [weak self] success, value in
            if success, let value { self?.render("renderUpdateState", [value]) }
            else { self?.render("renderUpdateInstallFailed") }
        }
    }

    @objc private func installReadyUpdateFromMenu() {
        installReadyUpdate()
    }

    @objc private func restartApp() {
        guard !restartPending, !installationPending else { return }
        restartPending = true
        let task = Process()
        task.executableURL = URL(fileURLWithPath: installedApplicationPath).appendingPathComponent("Contents/MacOS/fen")
        task.arguments = ["app-restart", String(ProcessInfo.processInfo.processIdentifier)]
        task.standardOutput = FileHandle.nullDevice
        task.standardError = FileHandle.nullDevice
        task.terminationHandler = { [weak self] process in
            DispatchQueue.main.async {
                guard let self else { return }
                if process.terminationStatus == 0 { NSApp.terminate(nil) }
                else { self.restartFailed() }
            }
        }
        do { try task.run() }
        catch { restartFailed() }
    }

    private func restartFailed() {
        restartPending = false
        let alert = NSAlert()
        alert.messageText = L10n.text("ui.restart_failed", language: nativeLanguage)
        alert.runModal()
    }

    private func configureDefaultLoginItem() {
        control.call("login-item.initialize") { [weak self] result in
            if case .success(let value) = result { self?.render("renderLoginItem",[value]) }
        }
    }
    private func renderLoginItem(_ error: Bool = false) {
	    guard controlReady else{return}
        control.call("login-item.status") { [weak self] result in
            if case .success(let value) = result {
                var payload = value as? [String:Any] ?? [:]
                if error { payload["error"] = true }
                self?.render("renderLoginItem",[payload])
            }
        }
    }
    private func setLoginItem(_ enabled: Bool) {
        mutate(enabled ? "login-item.on" : "login-item.off") { [weak self] success,value in
            if success, let value { self?.render("renderLoginItem",[value]) }
            else { self?.renderLoginItem(true) }
        }
    }

    private func presentPopup(_ request: UUID, remaining: Int) {
        guard popupPresentationID == request else { return }
        guard pageLoaded else { return }
        if let button = item.button, let anchorWindow = button.window,
           anchorWindow.isVisible, let screen = anchorWindow.screen {
            let anchor = anchorWindow.convertToScreen(button.convert(button.bounds, to: nil))
            if let origin = PopupPlacement.origin(anchor: anchor, screen: screen.frame, visible: screen.visibleFrame, size: popup.frame.size, menuBarHeight: NSStatusBar.system.thickness) {
                popup.setFrame(NSRect(origin: origin, size: popup.frame.size), display: false, animate: false)
                popupPresentationID = nil
                popup.makeKeyAndOrderFront(nil)
                render("preloadProviderManagement")
                if authorized, !selfHosted, isOnline, profileLoaded { loadProfile() }
                web.evaluateJavaScript("window.requestFoxMotion?.()", completionHandler:nil)
                NSApp.activate(ignoringOtherApps: true)
                return
            }
        }
        guard remaining > 0 else { popupPresentationID = nil; return }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) { [weak self] in
            self?.presentPopup(request, remaining: remaining - 1)
        }
    }

    private func dismissPopupIfOutside(_ event: NSEvent) {
        guard popup.isVisible || popupPresentationID != nil else { return }
        if event.window === popup { return }
        let point = event.window.map { $0.convertPoint(toScreen: event.locationInWindow) } ?? NSEvent.mouseLocation
        // WebKit/accessibility events may arrive without the expected NSWindow.
        // Only a screen-space click outside both surfaces dismisses the panel.
        if popup.frame.contains(point) { return }
        if let button = item.button, let window = button.window {
            let frame = window.convertToScreen(button.convert(button.bounds, to: nil))
            if frame.contains(point) { return }
        }
        popupPresentationID = nil
        popup.orderOut(nil)
    }

    private func buildPopup() {
        popup.isRestorable = false
        // The system window animation (scale from 98% with a slight spring on open,
        // shrink and fade on close), the same one WeChat 4 uses on macOS 26.
        popup.animationBehavior = .documentWindow
        popup.isOpaque = false
        popup.backgroundColor = .clear
        popup.hasShadow = true
        popup.level = .popUpMenu
        popup.isReleasedWhenClosed = false
        popup.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        outsideMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] event in
            self?.dismissPopupIfOutside(event)
        }
        localMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] event in
            if let self = self, event.window !== self.popup, event.window !== self.item.button?.window {
                self.dismissPopupIfOutside(event)
            }
            return event
        }
        let configuration = WKWebViewConfiguration()
        configuration.preferences.tabFocusesLinks = true
        configuration.userContentController.add(self, name: "fennec")
        let preferredLanguage = L10n.shownLanguage("system")
        configuration.userContentController.addUserScript(WKUserScript(source: "window.FennecSystemLanguage = '\(preferredLanguage)';", injectionTime: .atDocumentStart, forMainFrameOnly: true))
        web = PanelWebView(frame: NSRect(x: 0, y: 0, width: Self.defaultPopupWidth, height: Self.defaultPopupHeight), configuration: configuration)
        web.autoresizingMask = [.width, .height]
        web.navigationDelegate = self
        let controller = NSViewController()
        controller.view = web
        web.wantsLayer = true
        web.layer?.cornerRadius = 14
        web.layer?.masksToBounds = true
        popup.contentViewController = controller
        let folder = Bundle.main.resourceURL!.appendingPathComponent("UI")
        web.loadFileURL(folder.appendingPathComponent("index.html"), allowingReadAccessTo: folder)
    }

    private func setPopupHeight(_ requested: CGFloat) {
        let target = min(Self.defaultPopupHeight, max(Self.minPopupHeight, ceil(requested)))
        guard abs(popup.frame.height - target) >= 1 else { return }
        let size = NSSize(width: Self.defaultPopupWidth, height: target)
        var origin = NSPoint(x: popup.frame.origin.x, y: popup.frame.maxY - target)
        if let button = item.button, let anchorWindow = button.window,
           anchorWindow.isVisible, let screen = anchorWindow.screen {
            let anchor = anchorWindow.convertToScreen(button.convert(button.bounds, to: nil))
            if let placed = PopupPlacement.origin(anchor: anchor, screen: screen.frame, visible: screen.visibleFrame, size: size, menuBarHeight: NSStatusBar.system.thickness) {
                origin = placed
            }
        }
        popup.setFrame(NSRect(origin: origin, size: size), display: popup.isVisible, animate: false)
        if popup.isVisible { popup.invalidateShadow() }
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        pageLoaded = false
        setPopupHeight(Self.defaultPopupHeight)
        if popup.isVisible { popupPresentationID = UUID(); popup.orderOut(nil) }
        closeTerminal()
        sessionReadRevision += 1
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        closeTerminal()
        sessionReadRevision += 1
        let now = Date()
        rendererRecoveryTimes.removeAll { now.timeIntervalSince($0) > 60 }
        // Avoid a restart loop if a renderer repeatedly crashes. Only the
        // local view is reloaded; Herdr retains the remote terminal lifetime.
        guard rendererRecoveryTimes.count < 2 else {
            NSLog("Fennec renderer recovery limit reached")
            return
        }
        rendererRecoveryTimes.append(now)
        webView.reload()
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        decisionHandler(navigationAction.request.url?.isFileURL == true ? .allow : .cancel)
    }

    private func renderLogin(_ message: String, _ busy: Bool, _ cancellable: Bool = false, _ errorCode: String = "") {
        lastLoginMessage = message
        lastLoginBusy = busy
        let data = try! JSONSerialization.data(withJSONObject: [message, busy, cancellable, errorCode])
        let json = String(data: data, encoding: .utf8)!
        web.evaluateJavaScript("window.renderLogin(...\(json))", completionHandler: nil)
    }

    private func renderRefreshActivity() {
        let busy = visibleRefreshTab == "sessions" ? loadingRuntimes : visibleRefreshTab == "account" ? loadingBilling : discoveringAgents
        web.evaluateJavaScript("window.renderRefreshing(\(busy ? "true" : "false"))", completionHandler: nil)
    }

    private func closeTerminal() {
        terminalGeneration = nil
        terminalOutputWindow?.close(); terminalOutputWindow = nil
        terminalTransport?.close()
        terminalTransport = nil
    }

    // The existing background benchmark can exercise the real transport without
    // launching a second companion, status item, or foreground window.
    func benchmarkTerminal(_ message: [String:Any], web: PanelWebView, context: String) {
        guard ProcessInfo.processInfo.environment["FENNEC_TEST_MODE"] == "1",
              ProcessInfo.processInfo.environment["FENNEC_MENUBAR_BENCH"] != nil else { return }
        self.web = web
        activeServiceContext = context
        handleTerminal(message)
    }

    private func handleTerminal(_ message: [String:Any]) {
        guard let type = message["type"] as? String, let generation = message["generation"] as? String else { return }
        if type == "terminal-error" {
            let allowed = ["Error", "TypeError", "ReferenceError", "RangeError", "SyntaxError"]
            let kind = message["kind"] as? String ?? "Error"
            guard message["stage"] as? String == "renderer-init", allowed.contains(kind) else { return }
            NSLog("Fennec terminal renderer-init failed (%@)", kind)
            return
        }
        if type == "terminal-open" {
            guard UUID(uuidString: generation) != nil else { return }
            // A Fenbase session opens the same terminal on `fen fenbase attach`,
            // which needs neither the Runta sign-in nor a cloud computer.
            let fenbaseContext = activeServiceContext
            let runtimeID = fenbaseContext == nil ? (authorized ? preparationState["runtime_id"] ?? "" : "") : "fenbase"
            guard message["address"] is String, let sessionID = message["session_id"] as? String,
                  fenbaseContext == nil || sessionID.range(of: "^(?:[a-z]{3,12}-[a-z]{3,12}|[a-f0-9]{32})$", options: .regularExpression) != nil,
                  let cols = message["cols"] as? Int, let rows = message["rows"] as? Int,
                  !runtimeID.isEmpty, (1...500).contains(cols), (1...300).contains(rows) else {
                let payload = try! JSONSerialization.data(withJSONObject: [generation,true] as [Any])
                web.evaluateJavaScript("window.endSessionTerminal(...\(String(data:payload,encoding:.utf8)!))", completionHandler:nil)
                return
            }
            closeTerminal()
            let transport = TerminalPTY()
            let outputWindow = TerminalOutputWindow()
            terminalOutputWindow = outputWindow
            terminalTransport = transport; terminalGeneration = generation
            let executable = URL(fileURLWithPath:installedApplicationPath).appendingPathComponent("Contents/MacOS/fen")
            do {
                let attach = fenbaseContext.map { ["fen","fenbase","attach","--context",$0,sessionID] } ?? ["fen","attach",sessionID]
                try transport.start(executable: executable, arguments: attach, cols: UInt16(cols), rows: UInt16(rows), output: { [weak self] bytes in
                    for offset in stride(from: 0, to: bytes.count, by: 16384) {
                        let chunk = bytes.subdata(in: offset..<min(offset + 16384, bytes.count))
                        guard outputWindow.reserve(chunk.count) else { return }
                        DispatchQueue.main.async {
                            guard let self = self, self.terminalGeneration == generation else { return }
                            let payload = try! JSONSerialization.data(withJSONObject: [generation,chunk.base64EncodedString()])
                            self.web.evaluateJavaScript("window.writeSessionTerminal(...\(String(data:payload,encoding:.utf8)!))") { _, error in
                                if error != nil { outputWindow.close() }
                            }
                        }
                    }
                }, exited: { [weak self] status in
                    DispatchQueue.main.async {
                        guard let self = self, self.terminalGeneration == generation else { return }
                        let payload = try! JSONSerialization.data(withJSONObject: [generation, status != 0] as [Any])
                        self.web.evaluateJavaScript("window.endSessionTerminal(...\(String(data:payload,encoding:.utf8)!))", completionHandler:nil)
                    }
                })
            } catch {
                let payload = try! JSONSerialization.data(withJSONObject: [generation,true] as [Any])
                web.evaluateJavaScript("window.endSessionTerminal(...\(String(data:payload,encoding:.utf8)!))", completionHandler:nil)
                closeTerminal()
            }
            return
        }
        guard terminalGeneration == generation else { return }
        if type == "terminal-link",let text=message["url"] as? String,text.utf8.count<=8192,
           let url=URL(string:text),url.scheme=="https",url.user==nil,url.password==nil {NSWorkspace.shared.open(url);return}
        if type == "terminal-credit", let count = message["bytes"] as? Int {
            terminalOutputWindow?.acknowledge(count)
        }
        if type == "terminal-close" { closeTerminal() }
        if type == "terminal-input", let text = message["data"] as? String, text.utf8.count <= 65536 {
            try? terminalTransport?.write(Data(text.utf8))
        }
        if type == "terminal-resize", let cols = message["cols"] as? Int, let rows = message["rows"] as? Int,
           (1...500).contains(cols), (1...300).contains(rows) {
            try? terminalTransport?.resize(cols: UInt16(cols), rows: UInt16(rows))
        }
    }

    private func copyCloudAttachCommand(_ address: String, _ sessionID: String) {
        if activeServiceContext != nil {
            guard sessionID.range(of: "^(?:[a-z]{3,12}-[a-z]{3,12}|[a-f0-9]{32}|[a-f0-9-]{36})$", options: .regularExpression) != nil else { return }
            let context = (activeServiceContext ?? "").replacingOccurrences(of: "'", with: "'\\''")
            let command = "fen fenbase attach --context '\(context)' \(sessionID)"
            NSPasteboard.general.clearContents()
            let copied = NSPasteboard.general.setString(command, forType: .string)
            if let data = try? JSONSerialization.data(withJSONObject: [sessionID, copied] as [Any]),
               let arguments = String(data: data, encoding: .utf8) {
                web.evaluateJavaScript("window.renderAttachCopyResult(...\(arguments))", completionHandler: nil)
            }
            return
        }
        guard authorized, let runtimeID = preparationState["runtime_id"],
              runtimeID.range(of: "^[a-f0-9-]{36}$", options: .regularExpression) != nil,
              address.range(of: "^t[0-9a-z]+$", options: .regularExpression) != nil,
              sessionID.range(of: "^(?:[a-z]{3,12}-[a-z]{3,12}|[a-f0-9]{32})$", options: .regularExpression) != nil else { return }
        let command = "fen attach \(sessionID)"
        NSPasteboard.general.clearContents()
        let copied = NSPasteboard.general.setString(command, forType: .string)
        if let data = try? JSONSerialization.data(withJSONObject: [sessionID, copied] as [Any]),
           let arguments = String(data: data, encoding: .utf8) {
            web.evaluateJavaScript("window.renderAttachCopyResult(...\(arguments))", completionHandler: nil)
        }
    }

    private func renderLaunchStatus(_ agent: String, _ message: String) {
        let data = try! JSONSerialization.data(withJSONObject: [agent,message])
        web.evaluateJavaScript("window.renderLaunchStatus(...\(String(data: data, encoding: .utf8)!))", completionHandler: nil)
    }

    private func permissionText(_ key: String) -> String {
        L10n.text(key, language: nativeLanguage)
    }

    private func renderApprovals() {
        guard let request = approvals.first, let id = request["id"] else {
            permissionPopover.performClose(nil)
            shownApprovalID = nil
            return
        }
        guard shownApprovalID != id else { return }
        shownApprovalID = id
        permissionPopover.behavior = .applicationDefined
        permissionPopover.animates = true
        let contentWidth: CGFloat = 420
        let inset: CGFloat = 12
        let innerWidth = contentWidth - inset * 2
        let controller = NSViewController()
        controller.view = NSView(frame: NSRect(x: 0, y: 0, width: contentWidth, height: 1))
        let stack = NSStackView()
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 8
        stack.translatesAutoresizingMaskIntoConstraints = false
        controller.view.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: controller.view.leadingAnchor, constant: inset),
            stack.widthAnchor.constraint(equalToConstant: innerWidth),
            stack.topAnchor.constraint(equalTo: controller.view.topAnchor, constant: inset)
        ])
        let title = NSTextField(labelWithString: permissionText(request["kind"] == "hook" ? "permission.hookTitle" : "permission.title"))
        title.font = .systemFont(ofSize: 14, weight: .semibold)
        stack.addArrangedSubview(title)
        // Codex shows the agent's escalation justification as the question.
        if let reason = request["reason"], !reason.isEmpty, request["kind"] != "hook" {
            let reasonLabel = NSTextField(wrappingLabelWithString: reason)
            reasonLabel.font = .systemFont(ofSize: 12)
            reasonLabel.preferredMaxLayoutWidth = innerWidth
            stack.addArrangedSubview(reasonLabel)
            reasonLabel.widthAnchor.constraint(equalToConstant: innerWidth).isActive = true
        }
        let scroll = NSScrollView()
        scroll.verticalScroller = PermissionScroller()
        scroll.scrollerStyle = .overlay
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.borderType = .bezelBorder
        let command = NSTextView(frame: NSRect(x: 0, y: 0, width: innerWidth, height: 32))
        command.isEditable = false
        command.font = .monospacedSystemFont(ofSize: 12, weight: .regular)
        command.string = request["command"] ?? ""
        command.textContainerInset = NSSize(width: 4, height: 5)
        command.isHorizontallyResizable = false
        command.isVerticallyResizable = true
        command.textContainer?.containerSize = NSSize(width: innerWidth - 8, height: .greatestFiniteMagnitude)
        command.textContainer?.widthTracksTextView = true
        command.layoutManager?.ensureLayout(for: command.textContainer!)
        let textHeight = command.layoutManager?.usedRect(for: command.textContainer!).height ?? 16
        let commandHeight = min(100, max(32, ceil(textHeight) + 12))
        scroll.documentView = command
        stack.addArrangedSubview(scroll)
        scroll.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        scroll.heightAnchor.constraint(equalToConstant: commandHeight).isActive = true
        let note = NSTextField(wrappingLabelWithString: permissionText(request["kind"] == "hook" ? "permission.hookNote" : "permission.note"))
        note.font = .systemFont(ofSize: 11)
        note.textColor = .secondaryLabelColor
        note.preferredMaxLayoutWidth = innerWidth
        stack.addArrangedSubview(note)
        note.widthAnchor.constraint(equalToConstant: innerWidth).isActive = true
        let always = NSButton(title: permissionText("permission.always"), target: self, action: #selector(alwaysAllowCommand))
        let deny = NSButton(title: permissionText("permission.deny"), target: self, action: #selector(denyCommand))
        let allow = NSButton(title: permissionText("permission.allow"), target: self, action: #selector(allowCommand))
        for button in [always,deny,allow] { button.bezelStyle = .rounded }
        let spacer = NSView()
        spacer.setContentHuggingPriority(.defaultLow, for: .horizontal)
        let buttons = NSStackView(views: [always,spacer,deny,allow])
        buttons.spacing = 8
        stack.addArrangedSubview(buttons)
        buttons.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        controller.view.layoutSubtreeIfNeeded()
        let contentSize = NSSize(width: contentWidth, height: ceil(stack.fittingSize.height) + inset * 2)
        controller.view.setFrameSize(contentSize)
        permissionPopover.contentViewController = controller
        permissionPopover.contentSize = contentSize
        popup.orderOut(nil)
        if let button = item.button {
            permissionPopover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    @objc private func alwaysAllowCommand() { decideCommand(allow: true, remember: true) }

    @objc private func denyCommand() { decideCommand(allow: false, remember: false) }

    @objc private func allowCommand() { decideCommand(allow: true, remember: false) }

    @objc private func quitApp() { NSApp.terminate(nil) }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    private var pairingApprovalURL: URL?
    static func isRuntaDashboardURL(_ url: URL) -> Bool {
        // The daemon already checked the host against the account's dashboard (custom environments included).
        url.scheme == "https" && url.user == nil && url.host != nil
    }
    /// QR code for a pairing link, drawn with Core Image as a PNG data URI.
    static func qrCodeDataURI(_ text: String) -> String? {
        guard let filter = CIFilter(name: "CIQRCodeGenerator") else { return nil }
        filter.setValue(Data(text.utf8), forKey: "inputMessage")
        filter.setValue("M", forKey: "inputCorrectionLevel")
        guard let image = filter.outputImage?.transformed(by: CGAffineTransform(scaleX: 10, y: 10)),
              let cgImage = CIContext().createCGImage(image, from: image.extent) else { return nil }
        let bitmap = NSBitmapImageRep(cgImage: cgImage)
        guard let png = bitmap.representation(using: .png, properties: [:]) else { return nil }
        return "data:image/png;base64," + png.base64EncodedString()
    }
    /// Settings → Export logs (THI-145). The daemon zips the last seven days
    /// of logs; when the daemon itself is down the log folder is zipped here.
    private func exportLogs() {
        control.call("logs.export") { [weak self] result in
            DispatchQueue.main.async {
                guard let self else { return }
                let exports = NSHomeDirectory() + "/.config/fennec/exports/"
                if case .success(let value) = result, let reply = value as? [String:Any], let path = reply["path"] as? String, path.hasPrefix(exports), !path.contains("/../") {
                    let source = URL(fileURLWithPath: path)
                    self.saveLogExport(source, name: (reply["name"] as? String) ?? source.lastPathComponent)
                } else {
                    self.exportLogFolderDirectly()
                }
            }
        }
    }
    private func exportLogFolderDirectly() {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "yyyyMMdd-HHmmss"
        let name = "fennec-logs-" + formatter.string(from: Date()) + ".zip"
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        let archive = folder.appendingPathComponent(name)
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            var zipped = false
            do {
                try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
                let process = Process()
                process.executableURL = URL(fileURLWithPath: "/usr/bin/ditto")
                process.arguments = ["-c", "-k", "--keepParent", NSHomeDirectory() + "/.config/fennec/logs", archive.path]
                try process.run()
                process.waitUntilExit()
                zipped = process.terminationStatus == 0
            } catch {}
            DispatchQueue.main.async {
                guard let self else { return }
                if zipped { self.saveLogExport(archive, name: name) } else { self.render("renderLogExportResult", ["failed"]) }
            }
        }
    }
    private func saveLogExport(_ source: URL, name: String) {
        // The popup sits above normal windows and closes on outside clicks,
        // so it steps aside for the save panel.
        popupPresentationID = nil
        popup.orderOut(nil)
        let panel = NSSavePanel()
        panel.nameFieldStringValue = name
        panel.allowedContentTypes = [.zip]
        panel.canCreateDirectories = true
        panel.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        NSApp.activate(ignoringOtherApps: true)
        guard panel.runModal() == .OK, let destination = panel.url else {
            try? FileManager.default.removeItem(at: source)
            render("renderLogExportResult", ["cancelled"])
            return
        }
        do {
            if FileManager.default.fileExists(atPath: destination.path) { try FileManager.default.removeItem(at: destination) }
            try FileManager.default.moveItem(at: source, to: destination)
            NSWorkspace.shared.activateFileViewerSelecting([destination])
            render("renderLogExportResult", ["saved"])
        } catch {
            NSLog("Fennec log export failed: %@", error.localizedDescription)
            render("renderLogExportResult", ["failed"])
        }
    }
    // Settings › Cloud computer export and import (THI-188). The daemon runs
    // the job (cloud.archive.*); archive.js polls it and this side owns the
    // file panels, like the log export above.
    private var archiveImportPath: String?
    private static let archiveType = UTType(filenameExtension: "fenarchive", conformingTo: .data) ?? .data
    private func archiveAction(_ action: String) {
        switch action {
        case "archive-status":
            control.call("cloud.archive.status") { [weak self] result in
                if case .success(let value) = result { self?.render("renderArchiveStatus", [value]) }
                else { self?.render("renderArchiveStatus", [NSNull()]) }
            }
        case "archive-plan":
            control.call("cloud.archive.plan") { [weak self] result in
                if case .success(let value) = result { self?.render("renderArchivePlan", [value]) }
                else { self?.render("renderArchivePlan", [NSNull()]) }
            }
        case "archive-export:sessions", "archive-export:projects":
            startArchiveJob("cloud.archive.export", ["sessions": action.hasSuffix(":sessions")])
        case "archive-import":
            guard let path = archiveImportPath else { render("renderArchiveStartFailed", ["", ""]); return }
            startArchiveJob("cloud.archive.import", ["path": path])
        case "archive-cancel":
            control.call("cloud.archive.cancel") { [weak self] result in
                if case .success(let value) = result { self?.render("renderArchiveStatus", [value]) }
            }
        case "archive-choose": chooseArchive()
        case "archive-save":
            control.call("cloud.archive.status") { [weak self] result in
                guard let self else { return }
                let exports = NSHomeDirectory() + "/.config/fennec/exports/"
                if case .success(let value) = result, let job = value as? [String:Any], job["kind"] as? String == "export", job["state"] as? String == "done",
                   let path = job["path"] as? String, path.hasPrefix(exports), !path.contains("/../"), FileManager.default.fileExists(atPath: path) {
                    self.saveArchive(URL(fileURLWithPath: path), name: (job["name"] as? String) ?? URL(fileURLWithPath: path).lastPathComponent)
                } else {
                    self.render("renderArchiveSaved", ["failed"])
                }
            }
        default: break
        }
    }
    private func startArchiveJob(_ method: String, _ params: [String:Any]) {
        control.call(method, params) { [weak self] result in
            switch result {
            case .success(let value): self?.render("renderArchiveStatus", [value])
            case .failure(let error):
                let error = error as NSError
                self?.render("renderArchiveStartFailed", [(error.userInfo["FennecCode"] as? String) ?? "", error.localizedDescription])
            }
        }
    }
    private func chooseArchive() {
        // The popup closes on outside clicks, so it steps aside for the panel
        // and comes back with the preview.
        popupPresentationID = nil
        popup.orderOut(nil)
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [Self.archiveType]
        panel.allowsMultipleSelection = false
        panel.canChooseDirectories = false
        panel.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        NSApp.activate(ignoringOtherApps: true)
        let chosen = panel.runModal() == .OK ? panel.url : nil
        showPopupInForeground()
        guard let url = chosen else { render("renderArchiveInspect", ["dismissed"]); return }
        render("renderArchiveInspect", ["reading"])
        control.call("cloud.archive.inspect", ["path": url.path]) { [weak self] result in
            guard let self else { return }
            if case .success(let value) = result, let manifest = value as? [String:Any] {
                self.archiveImportPath = url.path
                self.render("renderArchiveInspect", ["ok", url.lastPathComponent, manifest])
            } else {
                self.render("renderArchiveInspect", ["invalid"])
            }
        }
    }
    private func saveArchive(_ source: URL, name: String) {
        popupPresentationID = nil
        popup.orderOut(nil)
        let panel = NSSavePanel()
        panel.nameFieldStringValue = name
        panel.allowedContentTypes = [Self.archiveType]
        panel.canCreateDirectories = true
        panel.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        NSApp.activate(ignoringOtherApps: true)
        guard panel.runModal() == .OK, let destination = panel.url else {
            // The export stays in ~/.config/fennec/exports (the newest two are kept).
            render("renderArchiveSaved", ["cancelled"])
            return
        }
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            var saved = false
            do {
                if FileManager.default.fileExists(atPath: destination.path) { try FileManager.default.removeItem(at: destination) }
                try FileManager.default.moveItem(at: source, to: destination)
                saved = true
            } catch {
                NSLog("Fennec archive save failed: %@", error.localizedDescription)
            }
            DispatchQueue.main.async {
                if saved { NSWorkspace.shared.activateFileViewerSelecting([destination]) }
                self?.render("renderArchiveSaved", [saved ? "saved" : "failed"])
            }
        }
    }
    private func render(_ function: String, _ arguments: [Any] = []) {
        guard let data = try? JSONSerialization.data(withJSONObject: arguments) else { return }
        web.evaluateJavaScript("window.\(function)(...\(String(decoding: data, as: UTF8.self)))", completionHandler: nil)
    }
    private func pollState() {
        if authorized && !selfHosted && Date().timeIntervalSince(lastBillingPoll) >= 30 { loadBilling() }
        guard controlReady,!stateLoading else { return }
        if popup.isVisible { loadIOSUsage() }
        if activeServiceContext != nil {
            if popup.isVisible, visibleRefreshTab == "computers", Date().timeIntervalSince(lastMetricsPoll) >= 1 { loadMetrics() }
            if popup.isVisible, visibleRefreshTab == "computers", Date().timeIntervalSince(lastHostPoll) >= 1 { loadHostMetrics() }
            let signingIn = tailnetLoginUntil.map { Date() < $0 } ?? false
            if (popup.isVisible && ["computers", "tailscale"].contains(visibleRefreshTab)) || signingIn {
                if Date().timeIntervalSince(lastTailnetPoll) >= (signingIn ? 2 : 5) { loadTailnet(probe: visibleRefreshTab == "computers") }
            }
            if popup.isVisible, visibleRefreshTab == "providers", Date().timeIntervalSince(lastProvidersPoll) >= 120 { loadProviders() }
            if popup.isVisible, (visibleRefreshTab == "sessions" || lastSessionsData == nil), Date().timeIntervalSince(lastSessionsPoll) >= 2.0 { loadRuntimes() }
        } else {
            if popup.isVisible, authorized, Date().timeIntervalSince(lastProvidersPoll) >= 120 { loadProviders() }
            if popup.isVisible, authorized, (visibleRefreshTab == "sessions" || lastSessionsData == nil), Date().timeIntervalSince(lastSessionsPoll) >= 2.0 { loadRuntimes() }
            if popup.isVisible, authorized, visibleRefreshTab == "computers", Date().timeIntervalSince(lastMetricsPoll) >= 1.0 {
                loadMetrics()
            }
            if popup.isVisible, visibleRefreshTab == "computers", Date().timeIntervalSince(lastHostPoll) >= 1.0 { loadHostMetrics() }
            let tailnetSigningIn = tailnetLoginUntil.map { Date() < $0 } ?? false
            let tailnetShown = popup.isVisible && (visibleRefreshTab == "computers" || visibleRefreshTab == "tailscale")
            if authorized, tailnetShown || tailnetSigningIn, Date().timeIntervalSince(lastTailnetPoll) >= (tailnetSigningIn ? 2.0 : 5.0) {
                loadTailnet(probe: popup.isVisible && visibleRefreshTab == "computers")
            }
        }
        stateLoading = true
        if !onboardingAttempt.isEmpty { OnboardingBenchmark.record("poll_start", attempt: onboardingAttempt) }
	    let revision = viewRevision
        control.call("state.get") { [weak self] result in
            guard let self else { return }
            self.stateLoading = false
            if !self.onboardingAttempt.isEmpty { OnboardingBenchmark.record("poll_reply", attempt: self.onboardingAttempt) }
	        guard revision == self.viewRevision else {self.pollState();return}
            if case .failure = result { self.controlReady = false; return }
            guard case .success(let value) = result, let state = value as? [String:Any],
                  let data = try? JSONSerialization.data(withJSONObject: state, options: [.sortedKeys]) else { return }
            guard data != self.lastState else { return }
            self.lastState = data
            self.applyState(state)
            if !self.onboardingAttempt.isEmpty { OnboardingBenchmark.record("state_dispatched", attempt: self.onboardingAttempt) }
        }
    }
    private func applyState(_ state: [String:Any]) {
        if OnboardingBenchmark.enabled { render("enableOnboardingBenchmark", [true]) }
	    if let preferences=state["settings"] as? [String:Any] {
	        if let dash=preferences["dashboard_url"] as? String, !dash.isEmpty { activeDashboardURL = dash }
	        let nextFenbase = preferences["fenbase"] as? Bool == true
	        if nextFenbase != fenbaseEnabled {
	            fenbaseEnabled = nextFenbase
	            if !fenbaseEnabled {
	                if activeServiceContext != nil {
	                    switchService(context: nil)
	                } else {
	                    render("renderServiceState", [["enabled": false, "mode": "fennec"]])
	                }
	            } else {
	                render("renderServiceState", [["enabled": true, "mode": "fennec"]])
	                loadFenbaseContexts()
	            }
	        }
	        // FEN-1380: follow the service selected in Desktop, by fen or
	        // before a restart. A choice just made here is not undone by a
	        // state read that started before it; the next read decides.
	        if fenbaseEnabled {
	            let service = preferences["fenbase_service"] as? String ?? ""
	            if service != (activeServiceContext ?? "") {
	                if pendingServiceContext != nil || Date().timeIntervalSince(serviceChosenAt) < 3 {
	                    lastState = nil
	                } else {
	                    switchService(context: service, adopt: true)
	                }
	            }
	        }
	        if preferences["initialized"] as? Bool != true {
	            render("renderMagpiePreference",[preferences["magpie"] as? Bool ?? false])
	            render("renderDeveloperPreferences",[preferences])
	            render("renderSandboxPreferences",[preferences])
	        }
	    }
	    if let preferences=state["settings"] as? [String:Any],preferences["initialized"] as? Bool == true {
	        // The switch's saved value decides whether the window runs: turning it
	        // off closes a running window, turning it on opens one.
	        let desktopWanted = preferences["fennec_desktop"] as? Bool == true
	        if desktopWanted != fennecDesktopEnabled {
	            fennecDesktopEnabled = desktopWanted
	            if !fennecDesktopOn { desktop.close(); desktopAwaitingSignIn = false; desktopLaunchInBackground = false } else if !fennecDesktopLaunchPending { desktopLaunchInBackground = false; if authorized { openDesktop() } else { desktopAwaitingSignIn = true } }
	        }
	        if fennecDesktopLaunchPending {
	            fennecDesktopLaunchPending = false
	            if fennecDesktopOn { if authorized { launchDesktop(background: launchedInBackground) } else { desktopAwaitingSignIn = true; desktopLaunchInBackground = launchedInBackground } }
	        }
	        render("renderFennecDesktopAvailable", [fennecDesktopAvailable])
	        render("renderPreferences",[preferences])
	        if let setting=preferences["language"] as? String, case let language=L10n.shownLanguage(setting), language != nativeLanguage {nativeLanguage=language;shownApprovalID=nil}
	    }
        if visibleRefreshTab == "notifications" {
            loadAuditLog()
        }
        let account = state["account"] as? [String:Any] ?? [:]
        let epoch = account["epoch"] as? Int ?? 0
        let epochChanged = epoch != accountEpoch
        if epochChanged { resetPlanPurchase(); render("resetPlans"); render("renderCreditNotice", [["billing_notice": ""]]) }
        if epochChanged {
            iosUsageLoading = false
            hasUsedIOS = false
            lastIOSUsagePoll = .distantPast
            render("renderIOSDownload")
        }
        if epoch != accountEpoch { accountEpoch = epoch; lastSessionsData = nil; render("resetSessionList"); profileLoaded = false; openedLoginURL = nil; launchRequests.removeAll(); closeTerminal(); render("resetAgentLogin");render("resetNativeAccountViews") }
        let online = state["online"] as? Bool ?? true
        let reconnected = online && !isOnline
        isOnline = online
        let accountStatus = account["status"] as? String
        let isSelfHosted = accountStatus == "paired"
        let isAuthorized = accountStatus == "authorized" || isSelfHosted
        // While credentials are still being restored the sign-in state is unknown;
        // showing sign-in then would flash it on every launch.
        let authorizationKnown = account["status"] as? String != "restoring"
        if authorizationKnown, isAuthorized != authorized || isSelfHosted != selfHosted || !authorizationRendered {
            let wasAuthorized = authorized && authorizationRendered
            authorizationRendered = true
            authorized = isAuthorized
            // FEN-581: signed out, the Fennec Desktop window showed an empty
            // sidebar stuck on loading under the Mac's user name, and after
            // Sign out it kept the account's projects, avatar and name. It
            // runs only while signed in: closed on sign-out, opened with the
            // sign-in.
            if wasAuthorized && !authorized && fennecDesktopOn { desktop.close(); desktopAwaitingSignIn = true; desktopLaunchInBackground = false }
            if authorized && desktopAwaitingSignIn {
                let inBackground = desktopLaunchInBackground
                desktopAwaitingSignIn = false
                desktopLaunchInBackground = false
                if fennecDesktopOn { launchDesktop(background: inBackground) }
            }
            selfHosted = isSelfHosted
            if !selfHosted { selfHostedMachine = "" }
            if !authorized { profileLoaded = false; lastSessionsData = nil }
            if authorized { render("renderAuthorized", [selfHosted]) } else { render("renderSignedOut") }
            // FEN-581: a new user who opens Fennec saw nothing but an icon in
            // the menu bar. Opened by hand and signed out, the panel with
            // Sign in shows once; a launch at login stays in the menu bar.
            if !authorized && launchedByUser && !signInOffered { signInOffered = true; showPopupInForeground() }
            // The pairing is local, so a self-hosted computer's details load offline too.
            if authorized, online || selfHosted { loadProfile() }
            if authorized, online { loadMetrics() }
            if authorized, pendingInteractiveLogin {
                pendingInteractiveLogin = false
                showPopupInForeground()
            }
        } else if authorized, online, (reconnected || epochChanged), !profileLoaded {
            loadProfile()
            if epochChanged && visibleRefreshTab == "account" { loadBilling() }
        }
        if !authorized {
            let pending = account["status"] as? String == "authorizing"
            if pending { pendingInteractiveLogin = true }
            let code = account["user_code"] as? String ?? ""
            let waitingMessage = "[[i18n:desktop.runta_admission_waiting_title]]\n\n[[i18n:desktop.runta_admission_waiting_body]]"
            let blockedMessage = "[[i18n:desktop.runta_admission_blocked_title]]\n\n[[i18n:desktop.runta_admission_blocked_body]]"
            let loginErrors = ["authorization_expired":"[[i18n:ui.code_expired_sign_in_again]]", "session_expired":"[[i18n:ui.session_expired_sign_in_again]]", "access_denied":"[[i18n:ui.authorization_cancelled]]", "network_unavailable":"[[i18n:ui.cant_reach_runta_check_connection]]", "access_approval_required":waitingMessage, "approved_access_required":waitingMessage, "account_access_blocked":blockedMessage]
            let errorCode = account["error"] as? String
            if !pending { pendingInteractiveLogin = false }
            let message = pending ? (code.isEmpty ? "[[i18n:ui.connecting_to_runta]]" : "[[i18n:ui.confirm_this_code_in_your_browser]]" + code) : (errorCode.map { loginErrors[$0] ?? "[[i18n:ui.could_not_sign_in_try_again]]" } ?? "")
            renderLogin(message, pending || account["status"] as? String == "restoring", pending, pending ? "" : (errorCode ?? ""))
            let expectedHost = URL(string: activeDashboardURL)?.host ?? "dashboard.runta.com"
            if pending, let link = account["verification_url"] as? String, link != openedLoginURL,
               let url = URL(string: link), url.scheme == "https", url.host == expectedHost {
                openedLoginURL = link; NSWorkspace.shared.open(url)
            }
        }
        let runtime = state["runtime"] as? [String:Any] ?? [:]
        let events = runtime["events"] as? [String:[String:String]] ?? [:]
        preparationState = runtime["preparation"] as? [String:String] ?? events["runtime_progress"] ?? [:]
        if let id = runtime["runtime_id"] as? String { preparationState["runtime_id"] = id }
        if runtime["preparation"] == nil, runtime["stage"] as? String == "failed" {
            preparationState["stage"] = "failed"
            // Keep the specific reason the UI can act on (out of credits: add
            // credits); anything else is the generic preparation failure.
            if preparationState["status"] != "billing_restricted" && preparationState["status"] != "fennec_update_required" { preparationState["status"] = "runtime_preparation_failed" }
            if runtime["retrying"] as? Bool == true {
                preparationState["stage"] = "setup_retrying"
            }
        }
        if runtime["stage"] as? String == "offline" || runtime["offline"] as? Bool == true || (!online && authorized && runtime["stage"] as? String != "disabled") {
            preparationState["stage"] = "offline"
            preparationState["status"] = "network_offline"
        }
        if online, preparationState["stage"] == "unreachable" || runtime["stage"] as? String == "unreachable" {
            preparationState["stage"] = "unreachable"
            if preparationState["status"] != "billing_restricted" {
                preparationState["status"] = selfHosted ? "server_unreachable" : "cloud_unreachable"
            }
        }
	    if runtime["stage"] as? String == "disabled" { preparationState=["stage":"disabled"] }
        if let text = events["model_catalog"]?["models"], let data = text.data(using: .utf8), let models = try? JSONSerialization.jsonObject(with: data) {
            if let catText = events["model_catalog"]?["catalog"], let catData = catText.data(using: .utf8), let catalog = try? JSONSerialization.jsonObject(with: catData) {
                render("renderModelCatalog", [models, catalog])
            } else {
                render("renderModelCatalog", [models])
            }
        } else if let error = events["model_catalog"]?["error"], !error.isEmpty {
            render("renderModelCatalogError", [error])
        }
        for (kind,field,function) in [("route_results","results","renderRouteResults"),("provider_catalog","candidates","renderProviderCatalog")] {
            if let text = events[kind]?[field], let data = text.data(using: .utf8), let value = try? JSONSerialization.jsonObject(with: data) { render(function,[value]) }
        }
        if (state["services"] as? [String:Any])?["prepared_before"] as? Bool == true { preparationState["prepared_before"] = "true" }
        let services = state["services"] as? [String:Any] ?? [:]
        preparationState["session_service_ready"] = services["broker_ready"] as? Bool == true ? "true" : "false"
        render("renderPreparation", [preparationState])
        let selected = Set(services["selected"] as? [String] ?? [])
        takeoverAgents = selected
        let ready = services["broker_ready"] as? Bool == true
        let sessionServiceBecameReady = ready && !sessionServiceReady
	    sessionServiceReady=ready
        if sessionServiceBecameReady, authorized { loadRuntimes() }
        if reconnected, authorized, ready { loadRuntimes() }
        if reconnected, authorized, visibleRefreshTab == "account" { loadBilling() }
        if reconnected, authorized, visibleRefreshTab == "computers" { loadMetrics() }
        render("renderTakeover", [["agents":Array(takeoverAgents).sorted(),"activeAgents":ready ? services["active"] as? [String] ?? [] : [],"changing":false,"selectionKnown":services["selection_known"] as? Bool ?? false]])
        for (agent,coverage) in services["coverage"] as? [String:String] ?? [:] { render("renderEntryCoverage", [["agent":agent,"coverage":coverage]]) }
        if let upd = state["update"] as? [String:Any] {
            updateState = upd
            render("renderUpdateState", [upd])
        }
        approvals = (services["approvals"] as? [[String:Any]] ?? []).map { row in row.reduce(into: [String:String]()) { result, pair in if let value = pair.value as? String { result[pair.key] = value } } }
        renderApprovals()
    }
    private func loadProfile() {
        if selfHosted { loadSelfHosted(); return }
        let epoch = accountEpoch
        control.call("account.profile") { [weak self] result in
            guard let self, self.accountEpoch == epoch, case .success(let value) = result, let profile = value as? [String:Any] else { return }
            self.profileLoaded = true
            let name = profile["display_name"] as? String ?? profile["email"] as? String
            self.render("renderProfile", [name ?? "", name == nil])
        }
    }
    private func loadIOSUsage() {
        guard authorized, !selfHosted, isOnline, !hasUsedIOS, !iosUsageLoading,
              Date().timeIntervalSince(lastIOSUsagePoll) >= 5 else { return }
        let epoch = accountEpoch
        iosUsageLoading = true
        lastIOSUsagePoll = .now
        control.call("board.call", ["method": "GET", "path": "/v1/client_usage/ios"], timeout: 5) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            self.iosUsageLoading = false
            guard case .success(let value) = result, let usage = value as? [String: Any],
                  let used = usage["used"] as? Bool else { return }
            self.hasUsedIOS = used
            self.render("renderIOSDownload", [used])
        }
    }
    @objc private func refreshAgents() {
        guard controlReady,!discoveringAgents else { return }
        discoveringAgents = true; renderRefreshActivity()
        render("renderAgentDiscovery", ["loading"])
        serviceCall("agents.list") { [weak self] result in
            guard let self else { return }; self.discoveringAgents = false; self.renderRefreshActivity()
            switch result {
            case .success(let agents):
                self.render("renderAgents", [agents])
                if self.activeServiceContext != nil {
                    self.loadFenbaseGateway()
                    if let rows = agents as? [[String:Any]], rows.contains(where: { ($0["installing"] as? Bool) == true }) {
                        self.pollFenbaseInstall(generation: self.fenbaseDataGeneration)
                    }
                }
                self.render("renderAgentDiscovery", ["loaded"])
            case .failure:
                self.render("renderAgentDiscovery", ["failed"])
            }
        }
    }
    private func loadRuntimes() {
        if activeServiceContext != nil {
            guard fenbaseEnabled, !loadingRuntimes else { return }
            loadingRuntimes = true
            lastSessionsPoll = Date()
            render("renderSessionListLoading", [true])
            let generation = fenbaseDataGeneration
            control.call("sessions.list", ["backend": "fenbase"]) { [weak self] result in
                guard let self else { return }
                guard self.fenbaseDataGeneration == generation, self.activeServiceContext != nil else { return }
                self.loadingRuntimes = false
                switch result {
                case .success(let value):
                    guard let listing = value as? [String:Any] else { return }
                    let rows = listing["terminals"] as? [[String:Any]] ?? []
                    self.render("renderSessionListLoading", [false])
                    let data = try? JSONSerialization.data(withJSONObject: rows, options: [.sortedKeys])
                    guard data != self.lastSessionsData else { return }
                    self.lastSessionsData = data
                    self.render("renderSessionSnapshot", [rows])
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? "unavailable"
                    if code == "fenbase_disabled" {
                        self.fenbaseEnabled = false
                        self.switchService(context: nil)
                        return
                    }
                    self.lastSessionsData = nil
                    self.render("renderFenbaseSessionsError", [code.isEmpty ? "unavailable" : code])
                }
            }
            return
        }
        guard authorized,sessionServiceReady,!loadingRuntimes else { return }
        loadingRuntimes = true
        lastSessionsPoll = Date()
        render("renderSessionListLoading", [true])
        let epoch = accountEpoch
        let generation = fenbaseDataGeneration
        // A cache snapshot schedules a coalesced background refresh without waiting
        // for cloud I/O. The next independent poll receives the confirmed list.
        control.call("sessions.list") { [weak self] result in
            guard let self else { return }
            defer { self.loadingRuntimes = false }
            guard self.accountEpoch == epoch, self.fenbaseDataGeneration == generation else { return }
            guard case .success(let value) = result, let listing = value as? [String:Any] else { return }
            guard listing["loaded"] as? Bool != false, let rows = listing["terminals"] as? [[String:Any]] else { return }
            self.render("renderSessionListLoading", [false])
            self.render("renderGatewayState", [listing["gateway"] ?? ["status":"unknown"]])
            let data = try? JSONSerialization.data(withJSONObject: rows, options: [.sortedKeys])
            guard data != self.lastSessionsData else { return }
            self.lastSessionsData = data
            self.render("renderSessionSnapshot", [rows])
        }
    }
    private func loadProviders() {
        if activeServiceContext != nil {
            guard !loadingProviders else { return }
            loadingProviders = true
            lastProvidersPoll = Date()
            render("renderProvidersLoading")
            render("preloadProviderManagement")
            serviceCall("providers.usage") { [weak self] result in
                guard let self else { return }
                self.loadingProviders = false
                switch result {
                case .success(let value): self.render("renderProviders", [value])
                case .failure: self.render("renderProviders", [["error": true]])
                }
            }
            return
        }
        guard !loadingProviders else { return }
        guard authorized, isOnline else {
            render("renderProviders", [["error": true]])
            return
        }
        loadingProviders = true
        lastProvidersPoll = Date()
        render("renderProvidersLoading")
        let epoch = accountEpoch
        let generation = fenbaseDataGeneration
        control.call("board.call", ["method": "GET", "path": "/v1/usage"], timeout: 20) { [weak self] result in
            guard let self else { return }
            self.loadingProviders = false
            guard self.accountEpoch == epoch, self.fenbaseDataGeneration == generation else { return }
            switch result {
            case .success(let value): self.render("renderProviders", [value])
            case .failure: self.render("renderProviders", [["error": true]])
            }
        }
    }

    private func loadBilling() {
        guard authorized, !loadingBilling else { return }
        if selfHosted { loadSelfHosted(); return }
        guard isOnline else {
            render("renderBilling", [["offline": true]])
            return
        }
        lastBillingPoll = Date()
        loadingBilling = true; renderRefreshActivity()
        let epoch = accountEpoch
        control.call("account.billing") { [weak self] result in
            guard let self else { return }; self.loadingBilling = false; self.renderRefreshActivity()
            guard self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value):
                self.render("renderBilling", [value])
                if let billing = value as? [String:Any] { self.notifyBilling(billing) }
            case .failure:
                if self.isOnline { self.render("renderBilling", [["error":"[[i18n:ui.unable_to_load_account_usage]]"]]) }
                else { self.render("renderBilling", [["offline": true]]) }
            }
        }
    }
    private func resetPlanPurchase() {
        planTimer?.invalidate(); planTimer = nil; planStarted = nil; planDeadline = nil
        purchasingPlan = ""; planPolling = false; planSavedCard = false
        updatingPaymentCard = false
        planCheckoutURL = nil; planRequestID = ""
    }
    private func planNotification(_ body: String, id: String, remember: Bool = false) {
        let center = UNUserNotificationCenter.current()
        center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
            guard granted else { return }
            center.getNotificationSettings { settings in
                guard settings.alertSetting == .enabled else { return }
                let content = UNMutableNotificationContent()
                content.title = "Fennec"; content.body = body; content.sound = FennecNotificationSound.notificationSound()
                content.userInfo = ["fennec_action": "billing-plans"]
                center.add(UNNotificationRequest(identifier: id, content: content, trigger: nil)) { error in
                    if remember && error == nil { UserDefaults.standard.set(true, forKey: id) }
                }
            }
        }
    }
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification, withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .list, .sound])
    }
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse, withCompletionHandler completionHandler: @escaping () -> Void) {
        if response.notification.request.content.userInfo["fennec_action"] as? String == "billing-plans" {
            DispatchQueue.main.async { [weak self] in self?.openPlansFromNotification() }
        }
        completionHandler()
    }
    private func openPlansFromNotification() {
        billingNotificationOpenUntil = Date().addingTimeInterval(3)
        showPopupInForeground()
        render("openPlans")
    }
    private func notifyBilling(_ billing: [String:Any]) {
        guard let stage = billing["billing_notice"] as? String, ["low", "critical", "exhausted"].contains(stage),
              let identity = billing["billing_identity"] as? String else { return }
        let key = "billing-notified.\(identity).\(stage)"
        guard !UserDefaults.standard.bool(forKey: key) else { return }
        let amount = String(format: "$%.2f", Double((billing["balance"] as? NSNumber)?.int64Value ?? 0) / 100)
        let body = L10n.text(stage == "exhausted" ? "ui.credit_exhausted" : "ui.credit_low", language: nativeLanguage).replacingOccurrences(of: "{amount}", with: amount)
        planNotification(body, id: key, remember: true)
    }
    private func loadPlan() {
        guard authorized, !selfHosted else { return }
        let epoch = accountEpoch
        control.call("account.plan") { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            if case .success(let value) = result {
                self.render("renderPlan", [value])
                if self.planStarted == nil, self.planRecoveryEpoch != epoch,
                   self.preparationState["status"] == "billing_restricted",
                   let response = value as? [String:Any], let billing = response["billing"] as? [String:Any],
                   let plan = billing["plan"] as? String, ["starter", "pro"].contains(plan),
                   !["exhausted", "manual", "payment_failed", "plan_exhausted"].contains(billing["billing_notice"] as? String ?? "") {
                    self.planRecoveryEpoch = epoch
                    self.render("renderPlanPurchase", [["state": "success", "plan": plan, "billing": billing]])
                    self.recoverCloudComputer()
                }
            }
            else { self.render("renderPlan", [["error": true]]) }
        }
    }
    private func openPlanPayment() {
        guard let url = planCheckoutURL else { return }
        popupPresentationID = nil
        popup.orderOut(nil)
        NSWorkspace.shared.open(url)
        resumePlanPolling()
    }
    private func purchasePlan(_ request: [String:Any]) {
        let updatingCard = request["update_card"] as? Bool == true
        guard authorized, !selfHosted,
              let plan = request["plan"] as? String, (updatingCard && plan.isEmpty) || ["starter", "pro"].contains(plan) else { return }
        if planStarted != nil {
            if let url = planCheckoutURL, !planSavedCard {
                if purchasingPlan == plan && updatingPaymentCard == updatingCard {
                    render("renderPlanPurchase", [["state": "waiting", "plan": plan, "pending": true, "checkout_url": url.absoluteString]])
                    openPlanPayment()
                    return
                }
                resetPlanPurchase()
            } else {
                render("renderPlanPurchase", [["state": "waiting", "plan": purchasingPlan, "pending": true]])
                return
            }
        }
        purchasingPlan = plan; planStarted = Date(); planSavedCard = false
        updatingPaymentCard = updatingCard
        let epoch = accountEpoch
        planRequestID = UUID().uuidString
        var parameters = request; parameters["request_id"] = planRequestID
        planDeadline = Date().addingTimeInterval(600)
        control.call("account.plan.purchase", parameters, timeout: 30) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            guard case .success(let value) = result, let response = value as? [String:Any] else {
                self.planDeadline = Date().addingTimeInterval(600)
                self.render("renderPlanPurchase", [["state": "unknown", "plan": plan, "pending": true]])
                self.startPlanPolling(); return
            }
            if response["reauth_required"] as? Bool == true {
                self.resetPlanPurchase(); self.render("renderPlan", [response]); return
            }
            var presentation = response
            let responseState = response["state"] as? String ?? ""
            let terminal = ["declined", "failed", "verification", "quote_expired"].contains(responseState)
            presentation["pending"] = !terminal
            self.render("renderPlanPurchase", [presentation])
            if terminal {
                self.resetPlanPurchase()
                if responseState == "quote_expired" { self.loadPlan() }
                return
            }
            if let address = response["checkout_url"] as? String, let url = URL(string: address),
               url.scheme == "https", url.host == "checkout.stripe.com", url.user == nil {
                self.planCheckoutURL = url
                self.openPlanPayment()
            }
            self.startPlanPolling()
        }
    }
    private func startPlanPolling() {
        planTimer?.invalidate()
        planTimer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in self?.pollPlanPurchase() }
        pollPlanPurchase()
    }
    private func resumePlanPolling() {
        guard planStarted != nil else { return }
        if planTimer == nil {
            planDeadline = Date().addingTimeInterval(600)
            startPlanPolling()
        } else { pollPlanPurchase() }
    }
    private func pollPlanPurchase() {
        guard let started = planStarted, !planPolling else { return }
        if let deadline = planDeadline, Date() >= deadline {
            planTimer?.invalidate(); planTimer = nil
            render("renderPlanPurchase", [["state": "unconfirmed", "plan": purchasingPlan]])
            return
        }
        planPolling = true
        let epoch = accountEpoch
        control.call("account.plan") { [weak self] result in
            guard let self, self.accountEpoch == epoch, self.planStarted == started else { return }
            self.planPolling = false
            guard case .success(let value) = result, let response = value as? [String:Any],
                  let billing = response["billing"] as? [String:Any] else { return }
            self.render("renderBilling", [billing])
            if self.updatingPaymentCard {
                if self.planSavedCard, let card = response["default_card"] as? [String:Any] {
                    self.resetPlanPurchase()
                    self.render("renderPlanPurchase", [["state": "card_updated", "billing": billing, "card": card]])
                }
                return
            }
            if let attempt = billing["plan_last_change"] as? [String:Any], attempt["plan"] as? String == self.purchasingPlan,
               let stamp = attempt["updated_at"] as? String, let updated = self.planTimestamp(stamp), updated >= started.addingTimeInterval(-1),
               attempt["status"] as? String == "failed" {
                let needsCard = attempt["reason"] as? String == "payment_method_required"
                self.render("renderPlanPurchase", [["state": needsCard ? "payment_method_required" : "failed", "plan": self.purchasingPlan, "billing": billing, "card": response["default_card"] ?? [:]]])
                if !self.popup.isVisible { self.planNotification(L10n.text(needsCard ? "ui.plans_card_required" : "ui.plans_failed", language: self.nativeLanguage).replacingOccurrences(of: "{plan}", with: self.purchasingPlan.capitalized), id: "plan-result") }
                self.resetPlanPurchase(); return
            }
            if billing["plan"] as? String == self.purchasingPlan,
               billing["plan_cancel_at_period_end"] as? Bool != true,
               (billing["plan_next"] as? String ?? "").isEmpty {
                let plan = self.purchasingPlan
                let state: [String:Any] = ["state": "success", "plan": plan, "billing": billing, "card": response["default_card"] ?? [:]]
                self.resetPlanPurchase()
                self.render("renderPlanPurchase", [state])
                if !self.popup.isVisible {
                    self.planNotification(L10n.text("ui.plans_success", language: self.nativeLanguage).replacingOccurrences(of: "{plan}", with: plan.capitalized), id: "plan-active")
                }
                self.showPopupInForeground()
                self.planRecoveryEpoch = epoch
                self.recoverCloudComputer(); return
            }
            if billing["plan_next"] as? String == self.purchasingPlan {
                self.render("renderPlanPurchase", [["state": "scheduled", "plan": self.purchasingPlan, "billing": billing]])
                self.resetPlanPurchase(); return
            }
            if let deadline = self.planDeadline, Date() > deadline.addingTimeInterval(-540),
               self.planSavedCard || response["default_card"] as? [String:Any] != nil {
                self.render("renderPlanPurchase", [["state": "slow", "plan": self.purchasingPlan]])
            }
        }
    }
    private func planTimestamp(_ value: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.date(from: value) ?? ISO8601DateFormatter().date(from: value)
    }
    private func recoverCloudComputer() {
        let epoch = accountEpoch
        control.call("cloud.status") { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            if case .success(let value) = result, let status = value as? [String:Any], status["can_create"] as? Bool == true,
               let runtime = status["runtime_id"] as? String, let request = status["request_id"] as? String, !runtime.isEmpty, !request.isEmpty {
                self.mutate("cloud.create", ["confirm_runtime": runtime, "request_id": request])
            } else { self.mutate("runtime.retry") }
        }
    }
    private func loadSelfHosted() {
        let epoch = accountEpoch
        control.call("byoc.status") { [weak self] result in
            guard let self, self.accountEpoch == epoch, self.selfHosted else { return }
            guard case .success(let value) = result, let status = value as? [String:Any] else {
                self.render("renderSelfHosted", [["paired": false]])
                return
            }
            self.profileLoaded = true
            self.selfHostedMachine = status["machine_id"] as? String ?? ""
            self.render("renderSelfHosted", [status])
        }
    }
    private func loadMetrics() {
        guard (authorized || activeServiceContext != nil), !loadingMetrics else { return }
        // Offline the daemon isn't asked; without this the card kept its last
        // numbers (or "Checking…") with no word that the Mac is offline.
        guard isOnline else { render("renderRuntimeMetrics", [["ready": false, "status": "offline"]]); return }
        loadingMetrics = true
        lastMetricsPoll = Date()
        let epoch = accountEpoch
        serviceCall("runtime.metrics") { [weak self] result in
            guard let self else { return }
            self.loadingMetrics = false
            guard self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value): self.render("renderRuntimeMetrics", [value])
            case .failure:
                if self.fenbaseEnabled, self.activeServiceContext != nil {
                    self.render("renderRuntimeMetrics", [["ready": false, "status": "unavailable"]])
                }
            }
        }
    }
    private func loadHostMetrics() {
        lastHostPoll = Date()
        render("renderHostMetrics", [hostMetrics.sample()])
    }
    // Settings › Tailscale and the Computers tailnet card read this; with
    // probe, the cloud computer also refreshes added computers' metrics.
    private func loadTailnet(probe: Bool = false) {
        guard (authorized || activeServiceContext != nil), !tailnetLoading else { return }
        lastTailnetPoll = Date()
        // Offline the cloud computer isn't asked; without this the worker
        // computers kept saying "Online" with frozen numbers (FEN-705).
        guard isOnline else { render("renderTailnet", [["error": "offline"]]); return }
        tailnetLoading = true
        let epoch = accountEpoch
        serviceCall("tailnet.status", ["probe": probe]) { [weak self] result in
            guard let self else { return }
            self.tailnetLoading = false
            guard self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value): self.applyTailnet(value)
            case .failure(let error): self.render("renderTailnet", [["error": self.tailnetErrorCode(error)]])
            }
        }
    }
    private func tailnetErrorCode(_ error: Error) -> String {
        let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
        return code.isEmpty ? "not_ready" : code
    }
    // Opens the Tailscale login page once per URL while a sign-in started
    // from the panel is pending, and stops polling when it ends.
    private func applyTailnet(_ value: Any) {
        guard let status = value as? [String:Any] else { return }
        let state = status["state"] as? String ?? ""
        let error = status["error"] as? String ?? ""
        if let link = status["auth_url"] as? String, let url = URL(string: link), url.scheme == "https", url.user == nil, url.password == nil, let host = url.host, host == "login.tailscale.com" || host.hasSuffix(".tailscale.com") {
            tailnetAuthURL = url
            if let until = tailnetLoginUntil, Date() < until, link != openedTailnetURL { openedTailnetURL = link; NSWorkspace.shared.open(url) }
        }
        if state == "running" || state == "failed" || error == "network_blocked" || (tailnetLoginUntil.map { Date() >= $0 } ?? false) { tailnetLoginUntil = nil }
        render("renderTailnet", [status])
    }
    private func startTailnetLogin() {
        let epoch = accountEpoch
        tailnetLoginUntil = Date().addingTimeInterval(600)
        openedTailnetURL = ""
        serviceCall("tailnet.login") { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value): self.applyTailnet(value)
            case .failure(let error):
                self.tailnetLoginUntil = nil
                self.render("renderTailnet", [["error": self.tailnetErrorCode(error)]])
            }
        }
    }
    private func tailnetCall(_ method: String, _ params: [String:Any] = [:], render function: String? = nil) {
        let epoch = accountEpoch
        // Adding signs in over SSH (and may first authorize the key with a
        // password), which can take longer than the default 30 s.
        serviceCall(method, params, timeout: method == "tailnet.add" ? 65 : 30) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value):
                if let function { self.render(function, [value]) } else { self.applyTailnet(value) }
            case .failure(let error):
                self.render(function ?? "renderTailnet", [["error": self.tailnetErrorCode(error)]])
            }
        }
    }
    private func openBrowserSession(_ params: [String:Any], done: ((Bool) -> Void)? = nil) {
        let epoch=accountEpoch
        control.call("sessions.browser",params) { [weak self] result in
            guard let self,self.accountEpoch==epoch else{return}
            guard case .success(let value)=result,let reply=value as? [String:Any],let text=reply["url"] as? String,
                  let url=URL(string:text),url.scheme=="http",url.host=="127.0.0.1" else {done?(false);return}
            let opened = NSWorkspace.shared.open(url)
            done?(opened)
        }
    }
    private func mutate(_ method: String, _ params: [String:Any] = [:], timeout seconds: Int = 30, done: ((Bool,Any?) -> Void)? = nil) {
	    guard controlReady else{done?(false,nil);return}
	    viewRevision += 1
        let epoch = accountEpoch
        control.call(method, params, timeout: seconds) { [weak self] result in
            guard let self else { return }
            guard self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value): done?(true,value)
            case .failure(let error):
                done?(false,nil)
                NSLog("Fennec control operation %@ failed: %@",method,error.localizedDescription)
                // Each operation owns its contextual feedback; background reads
                // must not produce a generic failure toast.
            }
            self.lastState = nil; self.pollState()
        }
    }
    private func decideCommand(allow: Bool, remember: Bool) {
        guard let id = shownApprovalID else { return }
        mutate("approvals.decide",["id":id,"allow":allow,"never_ask":remember])
    }
    private func openAgentsWrapped(_ params: [String:Any]) {
        // Idempotent: a second click while a run is live joins the poll.
        if wrappedOpening {
            render("renderWrappedProgress", [["state":"running","stage":wrappedStage,"stage_label":wrappedStageLabel(wrappedStage)]])
            return
        }
        guard controlReady else {
            render("renderWrappedFault", ["not_connected", "The background service is not connected yet. Try again in a moment."])
            return
        }
        wrappedOpening = true
        wrappedStartedAt = Date()
        wrappedLastBeat = Date()
        wrappedStage = "detect"
        render("renderWrappedProgress", [["state":"running","stage":"detect","stage_label":wrappedStageLabel("detect")]])
        let epoch = accountEpoch
        control.call("wrapped.open", params, timeout: 30) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value):
                self.applyWrappedStatus(value)
                self.startWrappedStatusPoll()
            case .failure(let error):
                self.finishWrappedOpen()
                let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
                let mapped = code == "method_not_found" || code == "version_mismatch" ? "service_out_of_date" : (code.isEmpty ? "internal" : code)
                NSLog("Fennec wrapped.open failed: %@ %@", mapped, error.localizedDescription)
                self.render("renderWrappedFault", [mapped, error.localizedDescription])
            }
        }
    }
    // Open again: wrapped.reopen opens the last page through the same opener as
    // wrapped.open, with no new run. One at a time; errors go back to the dialog.
    private func reopenAgentsWrapped() {
        if wrappedReopening { return }
        guard controlReady else {
            render("renderWrappedReopen", [["ok":false,"code":"not_connected","message":"The background service is not connected yet. Try again in a moment."]])
            return
        }
        wrappedReopening = true
        let epoch = accountEpoch
        control.call("wrapped.reopen", [:], timeout: 30) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            self.wrappedReopening = false
            switch result {
            case .success(let value):
                self.activateWrappedBrowser(((value as? [String:Any])?["path"]) as? String)
                self.render("renderWrappedReopen", [["ok":true]])
            case .failure(let error):
                let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
                let mapped = code == "method_not_found" || code == "version_mismatch" ? "service_out_of_date" : (code.isEmpty ? "internal" : code)
                NSLog("Fennec wrapped.reopen failed: %@ %@", mapped, error.localizedDescription)
                self.render("renderWrappedReopen", [["ok":false,"code":mapped,"message":error.localizedDescription]])
            }
        }
    }
    // Every time the dialog opens (and on Regenerate) the service is asked
    // anew for the askable agents and the last generated page; nothing is
    // cached here. A failure answers { ok: false } and the dialog keeps what
    // it knew.
    private func refreshAgentsWrapped() {
        guard controlReady else {
            render("renderWrappedRefresh", [["ok":false]])
            return
        }
        let epoch = accountEpoch
        control.call("wrapped.refresh", [:], timeout: 10) { [weak self] result in
            guard let self, self.accountEpoch == epoch else { return }
            switch result {
            case .success(let value):
                self.render("renderWrappedRefresh", [value])
            case .failure(let error):
                NSLog("Fennec wrapped.refresh failed: %@", error.localizedDescription)
                self.render("renderWrappedRefresh", [["ok":false]])
            }
        }
    }
    // Not now after Regenerate: the service forgets the ready record (the page
    // file stays), so the next entry click starts a fresh generate.
    private func clearAgentsWrapped() {
        guard controlReady else { return }
        control.call("wrapped.clear", [:], timeout: 10) { result in
            if case .failure(let error) = result { NSLog("Fennec wrapped.clear failed: %@", error.localizedDescription) }
        }
    }
    // The page is opened by the control service (so open errors reach the
    // dialog); the app then brings the default browser for that page to the
    // front, because a new tab in a background browser is easy to miss.
    private func activateWrappedBrowser(_ path: String?) {
        guard let path = path, !path.isEmpty else { return }
        guard let browser = NSWorkspace.shared.urlForApplication(toOpen: URL(fileURLWithPath: path)) else { return }
        let configuration = NSWorkspace.OpenConfiguration()
        configuration.activates = true
        configuration.addsToRecentItems = false
        NSWorkspace.shared.openApplication(at: browser, configuration: configuration, completionHandler: nil)
    }
    private func startWrappedStatusPoll() {
        wrappedPoll?.invalidate()
        wrappedPoll = Timer.scheduledTimer(withTimeInterval: 0.5, repeats: true) { [weak self] _ in
            self?.pollWrappedStatus()
        }
    }
    private func pollWrappedStatus() {
        guard wrappedOpening, controlReady else { return }
        if Date().timeIntervalSince(wrappedStartedAt) >= wrappedSafetyCap {
            finishWrappedOpen()
            render("renderWrappedFault", ["safety_cap", "Timed out after 15 minutes while \(wrappedStageLabel(wrappedStage).trimmingCharacters(in: CharacterSet(charactersIn: "…")))"])
            return
        }
        let stall = wrappedStage == "ask" ? wrappedStallAsk : wrappedStallNormal
        if Date().timeIntervalSince(wrappedLastBeat) >= stall {
            finishWrappedOpen()
            render("renderWrappedFault", ["timeout", "Timed out while \(wrappedStageLabel(wrappedStage).trimmingCharacters(in: CharacterSet(charactersIn: "…")))"])
            return
        }
        let epoch = accountEpoch
        control.call("wrapped.status", timeout: 10) { [weak self] result in
            guard let self, self.accountEpoch == epoch, self.wrappedOpening else { return }
            switch result {
            case .success(let value):
                self.applyWrappedStatus(value)
            case .failure(let error):
                NSLog("Fennec wrapped.status failed: %@", error.localizedDescription)
            }
        }
    }
    private func applyWrappedStatus(_ value: Any) {
        guard let status = value as? [String:Any] else { return }
        if let stage = status["stage"] as? String, !stage.isEmpty {
            wrappedStage = stage
        }
        wrappedLastBeat = Date()
        if let beat = status["beat_at"] as? String, let parsed = ISO8601DateFormatter().date(from: beat) {
            wrappedLastBeat = parsed
        }
        render("renderWrappedProgress", [status])
        let state = status["state"] as? String ?? ""
        if state == "done" || state == "error" {
            finishWrappedOpen()
        }
        if state == "done" {
            activateWrappedBrowser((status["result"] as? [String:Any])?["path"] as? String)
        }
    }
    private func finishWrappedOpen() {
        wrappedOpening = false
        wrappedPoll?.invalidate()
        wrappedPoll = nil
    }
    private func wrappedStageLabel(_ stage: String) -> String {
        switch stage {
        case "detect": return "Looking for your agents…"
        case "collect": return "Reading your agent history…"
        case "ask": return "Asking your agents for notes…"
        case "render": return "Drawing your cards…"
        case "open": return "Opening your Year with Agents…"
        default: return "Generating your Year with Agents…"
        }
    }
    private func revealWrappedLaunchLog() {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let path = home.appendingPathComponent(".config/fennec/logs/wrapped-launch.log")
        if !FileManager.default.fileExists(atPath: path.path) {
            FileManager.default.createFile(atPath: path.path, contents: nil)
        }
        NSWorkspace.shared.activateFileViewerSelecting([path])
    }
    // Developer-only bridge. Recheck the shared gate before every Fenbase RPC;
    // never log the connection string or return raw server errors to JavaScript.
    private func developerFenbase(_ request: [String:Any]) {
        guard let id = request["id"] as? String,
              let method = request["method"] as? String,
              ["fenbase.status", "fenbase.connect", "fenbase.use", "fenbase.logout"].contains(method) else { return }
        let params = request["params"] as? [String:Any] ?? [:]
        control.call("settings.get") { [weak self] result in
            guard let self else { return }
            guard case .success(let value) = result, let prefs = value as? [String:Any] else {
                self.render("renderDeveloperFenbase", [id, NSNull(), "unavailable"])
                return
            }
            guard prefs["fenbase"] as? Bool == true else {
                self.render("renderDeveloperFenbase", [id, NSNull(), "fenbase_disabled"])
                return
            }
            self.control.call(method, params) { [weak self] result in
                guard let self else { return }
                switch result {
                case .success(let value):
                    self.render("renderDeveloperFenbase", [id, value, ""])
                    self.syncFenbaseContexts(value)
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? "unavailable"
                    if code == "fenbase_disabled" {
                        self.fenbaseEnabled = false
                        self.switchService(context: nil)
                    }
                    self.render("renderDeveloperFenbase", [id, NSNull(), code.isEmpty ? "unavailable" : code])
                }
            }
        }
    }
    private func loadFenbaseContexts() {
        guard fenbaseEnabled else { return }
        control.call("fenbase.status") { [weak self] result in
            guard let self, self.fenbaseEnabled else { return }
            switch result {
            case .success(let value): self.syncFenbaseContexts(value)
            case .failure(let error):
                let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
                if code == "fenbase_disabled" {
                    self.fenbaseEnabled = false
                    self.switchService(context: nil)
                }
            }
        }
    }
    private func syncFenbaseContexts(_ value: Any) {
        guard let snapshot = value as? [String:Any] else { return }
        render("renderFenbaseContexts", [snapshot])
        if let active = activeServiceContext {
            let contexts = snapshot["contexts"] as? [[String:Any]] ?? []
            let stillExists = contexts.contains { ($0["name"] as? String) == active }
            if !stillExists {
                switchService(context: nil)
            }
        }
    }
    // chosen: the person picked it here, so the daemon is told and every
    // other entry (Desktop, terminal commands, fen) starts sessions there.
    // adopt: the daemon already has it; only this panel follows.
    private func switchService(context: String?, chosen: Bool = false, adopt: Bool = false) {
        let target = context?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if chosen { serviceChosenAt = Date() }
        fenbaseDataGeneration += 1
        sessionReadRevision += 1
        fenbaseInstallPollScheduled = false
        let switchGeneration = fenbaseDataGeneration
        loadingMetrics = false; tailnetLoading = false; loadingProviders = false; discoveringAgents = false
        loadingRuntimes = false
        tailnetLoginUntil = nil; tailnetAuthURL = nil; openedTailnetURL = ""
        if target.isEmpty {
            pendingServiceContext = nil
            if chosen, fenbaseEnabled {
                control.call("fenbase.select", ["name": ""]) { [weak self] _ in self?.lastState = nil }
            }
            activeServiceContext = nil
            lastSessionsData = nil
            lastState = nil
            loadingRuntimes = false
            render("renderServiceState", [["enabled": fenbaseEnabled, "mode": "fennec"]])
            render("resetSessionList")
            pollState()
            loadRuntimes()
            if visibleRefreshTab == "computers" {
                loadMetrics()
                loadHostMetrics()
                loadTailnet(probe: true)
            } else if visibleRefreshTab == "agents" {
                refreshAgents()
            } else if visibleRefreshTab == "providers" {
                loadProviders()
            }
            return
        }
        guard fenbaseEnabled else {
            switchService(context: nil)
            return
        }
        pendingServiceContext = target
        let useParams: [String:Any] = adopt ? [:] : ["name": target]
        control.call(adopt ? "fenbase.status" : "fenbase.use", useParams) { [weak self] result in
            guard let self else { return }
            if self.pendingServiceContext == target { self.pendingServiceContext = nil }
            guard self.fenbaseDataGeneration == switchGeneration else { return }
            guard self.fenbaseEnabled else {
                self.switchService(context: nil)
                return
            }
            switch result {
            case .success(let value):
                self.fenbaseDataGeneration += 1
                self.loadingMetrics = false; self.tailnetLoading = false; self.loadingProviders = false; self.discoveringAgents = false
                self.activeServiceContext = target
                self.lastSessionsData = nil
                self.loadingRuntimes = false
                self.syncFenbaseContexts(value)
                self.render("renderServiceState", [["enabled": true, "mode": "fenbase", "context": target, "snapshot": value]])
                self.loadFenbaseAll()
            case .failure(let error):
                let code = (error as NSError).userInfo["FennecCode"] as? String ?? "unavailable"
                if code == "fenbase_disabled" {
                    self.fenbaseEnabled = false
                    self.switchService(context: nil)
                    return
                }
                self.render("renderServiceSwitchError", [code.isEmpty ? "unavailable" : code])
            }
        }
    }
    private func loadFenbaseAll() {
        guard fenbaseEnabled, activeServiceContext != nil else { return }
        loadRuntimes()
        loadFenbaseAgents()
        loadFenbaseProviders()
        loadFenbaseMachines()
    }
    // Shared Menubar operations are scoped to the selected service. A reply
    // from a previous context must never repaint the new context.
    private func serviceCall(_ method: String, _ params: [String:Any] = [:], timeout: Int = 30, completion: @escaping (Result<Any, Error>) -> Void) {
        let generation = fenbaseDataGeneration
        let receive: (Result<Any, Error>) -> Void = { [weak self] result in
            guard let self, self.fenbaseDataGeneration == generation else { return }
            completion(result)
        }
        if activeServiceContext != nil {
            guard fenbaseEnabled else { return }
            control.call("fenbase.call", ["op": method, "params": params], timeout: timeout, completion: receive)
        } else {
            control.call(method, params, timeout: timeout, completion: receive)
        }
    }
    private func pollFenbaseInstall(generation: Int) {
        guard !fenbaseInstallPollScheduled else { return }
        fenbaseInstallPollScheduled = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) { [weak self] in
            guard let self, self.fenbaseDataGeneration == generation, self.activeServiceContext != nil else { return }
            self.fenbaseInstallPollScheduled = false
            self.refreshAgents()
        }
    }
    private func loadFenbaseGateway() {
        guard fenbaseEnabled, activeServiceContext != nil else { return }
        serviceCall("magpie.gateway") { [weak self] result in
            guard let self, self.activeServiceContext != nil else { return }
            switch result {
            case .success(let value):
                guard let panel = value as? [String:Any] else { return }
                if let models = panel["models"] {
                    if let catalog = panel["catalog"] {
                        self.render("renderModelCatalog", [models, catalog])
                    } else {
                        self.render("renderModelCatalog", [models])
                    }
                }
                if let routes = panel["routes"] {
                    self.render("renderRouteResults", [routes])
                }
            case .failure(let error):
                let message = error.localizedDescription.trimmingCharacters(in: .whitespacesAndNewlines)
                self.render("renderModelCatalogError", [message.isEmpty ? "unavailable" : message])
            }
        }
    }
    private func loadFenbaseAgents() { refreshAgents(); loadFenbaseGateway() }
    private func loadFenbaseProviders() { loadProviders() }
    private func loadFenbaseMachines() { loadMetrics(); loadHostMetrics(); loadTailnet(probe: true) }
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.frameInfo.isMainFrame, message.frameInfo.request.url?.isFileURL == true, let action = message.body as? String else { return }
        if action.hasPrefix("plan-purchase:"), let data = String(action.dropFirst(14)).data(using: .utf8),
           let request = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] { purchasePlan(request); return }
        if action.hasPrefix("billing-dismiss:") {
            control.call("account.billing.dismiss", ["stage": String(action.dropFirst(16))]) { [weak self] _ in self?.loadBilling() }
            return
        }
        if action.hasPrefix("{") {
            if let data = action.data(using:.utf8),let value = (try? JSONSerialization.jsonObject(with:data)) as? [String:Any] { handleTerminal(value) }
            return
        }
        if action.hasPrefix("developer-fenbase:"), let data = String(action.dropFirst("developer-fenbase:".count)).data(using: .utf8),
           let request = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] { developerFenbase(request); return }
        if action.hasPrefix("service-switch:"), let data = String(action.dropFirst("service-switch:".count)).data(using: .utf8),
           let request = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] { switchService(context: request["context"] as? String, chosen: true); return }
        if action == "service-fenbase-status" { loadFenbaseContexts(); return }
        if action == "service-fenbase-refresh" { loadFenbaseAll(); return }
        if action.hasPrefix("archive-") { archiveAction(action); return }
        if action.hasPrefix("native-language:") {nativeLanguage=String(action.dropFirst(16));return}
        if action.hasPrefix("open-license:") { licenseViewer.open(String(action.dropFirst(13)), language: nativeLanguage); return }
        if action.hasPrefix("language:") { let language = String(action.dropFirst(9)); if ["system","zh-CN","zh-TW","en-US","en-GB","ja","ko"].contains(language) { nativeLanguage = L10n.shownLanguage(language); shownApprovalID = nil; renderApprovals();mutate("settings.set",["language":language]) }; return }
	    if action.hasPrefix("settings:"),let data=String(action.dropFirst(9)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any] {mutate("settings.set",params);return}
        if action.hasPrefix("provider-request:"), let data = String(action.dropFirst(17)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any], let id = params["id"] as? String {
            let epoch = accountEpoch
            guard (authorized || activeServiceContext != nil), isOnline else { render("providerResponse", [id, ["error": true]]); return }
            serviceCall("magpie.providers", params, timeout: 65) { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                switch result {
                case .success(let value): self.render("providerResponse", [id, value])
                case .failure(let error):
                    let message = error.localizedDescription.trimmingCharacters(in: .whitespacesAndNewlines)
                    let payload: [String: Any] = message.isEmpty ? ["error": true] : ["error": message]
                    self.render("providerResponse", [id, payload])
                }
            }
            return
        }
        if action.hasPrefix("agent-install:"), activeServiceContext != nil {
            let id = String(action.dropFirst("agent-install:".count))
            serviceCall("agents.install", ["agent": id]) { [weak self] result in
                guard let self else { return }
                if case .failure(let error) = result { self.render("showError", [error.localizedDescription]) }
                self.refreshAgents()
            }
            return
        }
        if action.hasPrefix("local-provider-imports:"), let data = String(action.dropFirst(23)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            let epoch = accountEpoch
            guard authorized || activeServiceContext != nil else { render("localProviderImportsResponse", [["error": true]]); return }
            serviceCall("providers.local_imports", params, timeout: 60) { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                switch result {
                case .success(let value): self.render("localProviderImportsResponse", [value])
                case .failure(let error):
                    let message = error.localizedDescription.trimmingCharacters(in: .whitespacesAndNewlines)
                    let payload: [String: Any] = message.isEmpty ? ["error": true] : ["error": message]
                    self.render("localProviderImportsResponse", [payload])
                }
            }
            return
        }
        if action.hasPrefix("provider-open:"), let url = URL(string: String(action.dropFirst(14))), url.scheme == "https", url.host != nil {
            NSWorkspace.shared.open(url)
            return
        }
        // Your Year with Agents: panel consent posts wrapped-open; the in-app story
        // page posts wrapped-ask. Open stays in-dialog until wrapped.status is done.
        if action.hasPrefix("wrapped-open:"),let data=String(action.dropFirst(13)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any] {openAgentsWrapped(params);return}
        if action.hasPrefix("wrapped-ask:"),let data=String(action.dropFirst(12)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any] {mutate("wrapped.ask",params,timeout:Int(wrappedSafetyCap));return}
        if action == "wrapped-reopen:" {reopenAgentsWrapped();return}
        if action == "wrapped-refresh:" {refreshAgentsWrapped();return}
        if action == "wrapped-clear:" {clearAgentsWrapped();return}
        if action == "wrapped-show-log:" || action.hasPrefix("wrapped-show-log:") {revealWrappedLaunchLog();return}
        if action.hasPrefix("tailnet-add:"), let data = String(action.dropFirst(12)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            tailnetCall("tailnet.add", params, render: "renderTailnetAdded")
            return
        }
        // Tailscale's admin pages only: the policy file and SSH check approvals (FEN-123).
        if action.hasPrefix("tailnet-open-url:") {
            if let url = URL(string: String(action.dropFirst(17))), url.scheme == "https", url.host == "login.tailscale.com", url.user == nil { NSWorkspace.shared.open(url) }
            return
        }
        if action.hasPrefix("tailnet-primary:"), let data = String(action.dropFirst(16)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            tailnetCall("tailnet.primary", params)
            return
        }
        if action.hasPrefix("tailnet-this-mac:"), let data = String(action.dropFirst(17)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            tailnetCall("tailnet.this_mac", params)
            return
        }
        if action.hasPrefix("tailnet-remove:"), let data = String(action.dropFirst(15)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            tailnetCall("tailnet.remove", params)
            return
        }
        if action.hasPrefix("audit-list:"),let data=String(action.dropFirst(11)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any] {
            if let filter = params["filter"] as? String, !filter.isEmpty { activeAuditFilter = filter }
            control.call("audit.list",params) { [weak self] result in
                if case .success(let value) = result { self?.render("renderAuditLog",[value]) }
            }
            return
        }
        // Get started card: whether the user's terminal reaches Fennec for the
        // selected agents, and Fix, which reinstalls the terminal integration.
        if action == "terminal-coverage" || action == "terminal-coverage-force" || action == "terminal-fix" {
            let epoch = accountEpoch
            let method = action == "terminal-fix" ? "terminal.fix" : "terminal.coverage"
            control.call(method, ["force": action != "terminal-coverage"]) { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                if case .success(let value) = result { self.render("renderTerminalCoverage", [value]) }
                else { self.render("renderTerminalCoverage", [["error": true] as [String:Any]]) }
            }
            return
        }
        if action.hasPrefix("get-started-terminal:") {
            // FEN-1316: "<agent>" or "<agent>:<attempt>", the click's random ID.
            let parts = action.dropFirst("get-started-terminal:".count).split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false).map(String.init)
            let agent = parts.first ?? ""
            let attempt = parts.count > 1 && parts[1].range(of: "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$", options: .regularExpression) != nil ? parts[1] : ""
            let commands = ["codex":"codex", "claude":"claude", "agy":"agy", "pi":"pi", "kimi":"kimi", "cursor":"cursor-agent", "opencode":"opencode", "grok":"grok", "zcode":"zcode"]
            guard let command = commands[agent] else { return }
            openGetStartedTerminal(agent: agent, command: command, attempt: attempt)
            return
        }
        if action.hasPrefix("copy-text:") {
            let text = String(action.dropFirst(10))
            guard !text.isEmpty, text.utf8.count <= 2048, !text.contains("\u{0}") else { return }
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
            return
        }
        if action == "pair-device" {
            let epoch = accountEpoch
            control.call("account.pair_device") { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                switch result {
                case .success(let value):
                    guard let pairing = value as? [String:Any], let url = pairing["url"] as? String, let qr = Self.qrCodeDataURI(url),
                          let approve = (pairing["approve_url"] as? String).flatMap(URL.init(string:)), Self.isRuntaDashboardURL(approve) else {
                        self.render("renderPairing",[["error":"[[i18n:ui.pairing_failed]]"]]); return
                    }
                    self.pairingApprovalURL = approve
                    self.render("renderPairing",[["qr":qr,"expires_at":pairing["expires_at"] as? String ?? ""]])
                    // The dashboard, normally already signed in, approves the iPhone: the
                    // person confirms the code there and clicks Authorize.
                    NSWorkspace.shared.open(approve)
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
                    self.render("renderPairing",[["error":code == "pairing_rate_limited" ? "[[i18n:ui.pairing_rate_limited]]" : "[[i18n:ui.pairing_failed]]"]])
                }
            }
            return
        }
        // Use your own server: the panel polls byoc.status while a deployment or
        // pairing it started with byoc.start runs. Pairing changes the account
        // epoch, so these replies are not fenced by it.
        if action == "byoc-status" || action == "byoc-key" {
            control.call(action == "byoc-status" ? "byoc.status" : "byoc.key") { [weak self] result in
                guard let self else { return }
                if case .success(let value) = result { self.render(action == "byoc-status" ? "renderBYOCStatus" : "renderBYOCKey", [value]) }
            }
            return
        }
        if action.hasPrefix("byoc-start:"), let data = String(action.dropFirst(11)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            control.call("byoc.start", params) { [weak self] result in
                guard let self else { return }
                switch result {
                case .success(let value): self.render("renderBYOCStatus", [value])
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? ""
                    self.render("renderBYOCStartFailed", [code])
                }
            }
            return
        }
        if action == "open-ios-app-store" { NSWorkspace.shared.open(FennecLinks.iOSAppStore); return }
        if action == "open-pairing-approval" {
            if let url = pairingApprovalURL { NSWorkspace.shared.open(url) }
            return
        }
        if action == "audit-clear" {
            mutate("audit.clear") { [weak self] success,value in
                if success,let value { self?.render("renderAuditLog",[value]) }
            }
            return
        }
        if action.hasPrefix("audit-allow:"),let data=String(action.dropFirst(12)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any] {
            control.call("audit.allow",params) { [weak self] result in
                // On failure reload, which drops the optimistic "Allowed" state.
                if case .success(let value) = result { self?.render("renderAuditLog",[value]) } else { self?.loadAuditLog() }
            }
            return
        }
        if action.hasPrefix("update-open-url:"),let data=String(action.dropFirst(16)).data(using:.utf8),let params=(try? JSONSerialization.jsonObject(with:data)) as? [String:Any],let text=params["url"] as? String,let url=URL(string:text),url.scheme=="https",(url.host=="github.com" || url.host=="runfennec.com" || url.host=="runta.com" || url.host?.hasSuffix(".runta.com")==true || url.host=="runta.xyz" || url.host?.hasSuffix(".runta.xyz")==true || url.host=="discord.com") {NSWorkspace.shared.open(url);return}
        if action.hasPrefix("panel-height:"), let raw = Double(action.dropFirst(13)), raw.isFinite {
            setPopupHeight(CGFloat(raw))
            return
        }
        if action.hasPrefix("visible-tab:") {
            visibleRefreshTab = String(action.dropFirst(12))
            if activeServiceContext != nil {
                if visibleRefreshTab == "sessions" { loadRuntimes() }
                else if visibleRefreshTab == "agents" { loadFenbaseAgents() }
                else if visibleRefreshTab == "providers" { loadFenbaseProviders() }
                else if visibleRefreshTab == "computers" { loadFenbaseMachines() }
                else if visibleRefreshTab == "notifications" { loadAuditLog() }
                pollState(); renderRefreshActivity(); return
            }
            if visibleRefreshTab == "notifications" { loadAuditLog() }; if visibleRefreshTab == "sessions" { loadRuntimes() }; if visibleRefreshTab == "computers" { loadMetrics(); loadHostMetrics(); loadTailnet(probe: true) }; pollState(); renderRefreshActivity(); return
        }
        if action.hasPrefix("refresh:") {
            visibleRefreshTab = String(action.dropFirst(8))
            if activeServiceContext != nil {
                if visibleRefreshTab == "sessions" { loadRuntimes() }
                else if visibleRefreshTab == "agents" { loadFenbaseAgents() }
                else if visibleRefreshTab == "providers" { loadFenbaseProviders() }
                else if visibleRefreshTab == "computers" { loadFenbaseMachines() }
                else if visibleRefreshTab == "notifications" { loadAuditLog() }
                else if visibleRefreshTab == "account" { loadBilling() }
                return
            }
            if visibleRefreshTab == "sessions" { loadRuntimes() } else if visibleRefreshTab == "account" { loadBilling() } else if visibleRefreshTab == "computers" { loadMetrics(); loadHostMetrics(); loadTailnet(probe: true) } else if visibleRefreshTab == "notifications" { loadAuditLog() } else { refreshAgents() }; return
        }
        if action.hasPrefix("onboarding-benchmark:") {
            guard OnboardingBenchmark.enabled,
                  let data = String(action.dropFirst(21)).data(using: .utf8),
                  let value = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any],
                  let phase = value["phase"] as? String,
                  let at = value["at_ms"] as? Double, at.isFinite,
                  let attempt = value["attempt"] as? String, attempt.count <= 20,
                  attempt.allSatisfy({ $0.isNumber }) else { return }
            let phases = ["confirm", "configuring_end_dom", "configuring_end_paint_upper"] +
                ["hidden", "step1", "choice", "configuring", "step3"].flatMap { state in ["dom", "frame", "paint_upper"].map { state + "_" + $0 } }
            guard phases.contains(phase) else { return }
            if phase == "confirm" { onboardingAttempt = attempt }
            OnboardingBenchmark.record(phase, attempt: attempt, at: at)
            if phase == "step3_paint_upper" { onboardingAttempt = "" }
            return
        }
        if action.hasPrefix("telemetry-event:"), let data = String(action.dropFirst(16)).data(using: .utf8), let params = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any], let event = params["event"] as? String, !event.isEmpty {
            var payload: [String: Any] = ["client": "menubar", "event": event]
            if let fields = params["fields"] as? [String: Any] { payload["fields"] = fields }
            control.call("telemetry.record", payload, timeout: 5) { _ in }
            return
        }
        if action.hasPrefix("fenbase-agent-location:"), activeServiceContext != nil,
           let data = String(action.dropFirst("fenbase-agent-location:".count)).data(using: .utf8),
           let params = (try? JSONSerialization.jsonObject(with: data)) as? [String:Any] {
            serviceCall("agents.settings.set", params) { [weak self] result in
                guard let self else { return }
                if case .failure(let error) = result {
                    self.render("renderAgentToggleResult", [["agent":params["agent"] ?? "","action":"enable","ok":false,"error":error.localizedDescription]])
                }
                self.render("resetNativeAccountViews")
                self.refreshAgents()
            }
            return
        }
        if action.hasPrefix("toggle-takeover:") {
            let agent = String(action.dropFirst(16))
            let enabling = !takeoverAgents.contains(agent)
            mutate("takeover.set",["agent":agent,"enabled":enabling]) { [weak self] success, _ in
                if success && enabling { self?.configureDefaultLoginItem() }
            }
            return
        }
        if action.hasPrefix("enable-agent:") {
            let agent = String(action.dropFirst(13))
            let epoch = accountEpoch
            OnboardingBenchmark.record("bridge_receive", attempt: onboardingAttempt)
            viewRevision += 1
            render("renderAgentEnableResult", [["agent":agent,"status":"pending"]])
            control.call("takeover.set",["agent":agent,"enabled":true,"import_provider":true,"confirm_enable":true], timeout: 60) { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                OnboardingBenchmark.record("enable_reply", attempt: self.onboardingAttempt)
                switch result {
                case .success(let value):
                    // The mutation reply already carries verified active agents.
                    // Apply it now instead of waiting for the next state poll.
                    self.viewRevision += 1
                    if let services = value as? [String:Any], let selected = services["selected"] as? [String], let active = services["active"] as? [String] {
                        self.takeoverAgents = Set(selected)
                        self.render("renderTakeover", [["agents":selected,"activeAgents":services["broker_ready"] as? Bool == true ? active : [],"changing":false,"selectionKnown":true]])
                    }
                    self.configureDefaultLoginItem()
                    self.render("resetNativeAccountViews")
                    self.render("renderAgentEnableResult", [["agent":agent,"status":"configured"]])
                    self.render("renderAgentToggleResult", [["agent":agent,"action":"enable","ok":true]])
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? "configuration_failed"
                    NSLog("Fennec enable agent %@ failed: %@", agent, error.localizedDescription)
                    self.render("renderAgentEnableResult", [["agent":agent,"status":code]])
                    self.render("renderAgentToggleResult", [["agent":agent,"action":"enable","ok":false,"code":code,"error":error.localizedDescription]])
                }
                self.lastState = nil
                self.pollState()
            }
            return
        }
        if action.hasPrefix("disable-agent:") {
            let agent = String(action.dropFirst(14))
            // FEN-1264: the row stays busy until this returns, so the result
            // is reported either way, with the reason on failure.
            let epoch = accountEpoch
            viewRevision += 1
            guard controlReady else {
                render("renderAgentToggleResult", [["agent":agent,"action":"disable","ok":false,"code":"not_ready"]])
                return
            }
            control.call("takeover.set",["agent":agent,"enabled":false,"cleanup":true], timeout: 60) { [weak self] result in
                guard let self, self.accountEpoch == epoch else { return }
                switch result {
                case .success:
                    self.loadRuntimes()
                    self.render("resetNativeAccountViews")
                    self.render("loadProvidersAfterChange")
                    self.render("renderAgentToggleResult", [["agent":agent,"action":"disable","ok":true]])
                case .failure(let error):
                    let code = (error as NSError).userInfo["FennecCode"] as? String ?? "configuration_failed"
                    NSLog("Fennec disable agent %@ failed: %@", agent, error.localizedDescription)
                    self.render("renderAgentToggleResult", [["agent":agent,"action":"disable","ok":false,"code":code,"error":error.localizedDescription]])
                }
                self.lastState = nil
                self.pollState()
            }
            return
        }
        if action.hasPrefix("approve:") || action.hasPrefix("deny:") { let id = String(action.split(separator:":",maxSplits:1).last ?? ""); mutate("approvals.decide",["id":id,"allow":action.hasPrefix("approve:")]); return }
        for prefix in ["send-session:","read-session:","stop-session:","copy-attach:","browser-attach:","launch-agent:","select-model:","get-model:","get-agent-account:","agent-account-logout:","agent-account-cloud-sign-in:","get-local-model:","start-agent-login:","finish-agent-login:","cancel-agent-login:"] where action.hasPrefix(prefix) {
            guard let data = String(action.dropFirst(prefix.count)).data(using:.utf8),let params = (try? JSONSerialization.jsonObject(with:data)) as? [String:Any] else { return }
            let id = params["session_id"] as? String ?? "", address = params["address"] as? String ?? ""
            switch prefix {
            case "start-agent-login:":
                let agent = params["agent"] as? String ?? ""
                let key = "login:" + agent
                // The selected Fenbase service signs the agent in on its own server.
                let loginService: [String:Any] = activeServiceContext != nil ? ["backend":"fenbase"] : [:]
                let start: (String) -> Void = { [weak self] requestID in
                    guard let self else { return };self.launchRequests[key] = requestID
                    var startParams: [String:Any] = ["agent":agent,"session_id":requestID]
                    for (name,value) in loginService { startParams[name] = value }
                    self.mutate("agent.login.start",startParams) { [weak self] success,value in
                        guard let self else{return}
                        guard success,let receipt=value as? [String:Any],let sessionID=receipt["session_id"] as? String,let runtimeID=receipt["runtime_id"] as? String else {self.render("renderAgentLoginStarted",[NSNull(),agent]);return}
                        self.openBrowserSession(["session_id":sessionID,"expected_runtime_id":runtimeID]) { opened in
                            self.render("renderAgentLoginStarted",[opened ? receipt : NSNull(),agent])
                        }

                    }
                }
                let allocate: () -> Void = { [weak self] in
                    guard let self else{return}
                    self.launchRequests[key]=""
                    self.mutate("sessions.allocate") { [weak self] success,result in
                        if success,let allocation=result as? [String:Any],let requestID=allocation["session_id"] as? String {start(requestID)}
                        else {self?.launchRequests.removeValue(forKey:key);self?.render("renderAgentLoginStarted",[NSNull(),agent])}
                    }
                }
                if let requestID=launchRequests[key] {
                    if !requestID.isEmpty {
                        var finishParams: [String:Any] = ["agent":agent,"session_id":requestID]
                        for (name,value) in loginService { finishParams[name] = value }
                        mutate("agent.login.finish",finishParams) { [weak self] success,value in
                            guard let self else{return}
                            if success,let state=value as? [String:Any] {
                                if state["signed_in"] as? Bool == true {
                                    self.launchRequests.removeValue(forKey:key)
                                    self.render("renderAgentLoginStarted",[NSNull(),agent])
                                    self.render("resetNativeAccountViews")
                                    return
                                }
                                if state["running"] as? Bool == false {allocate();return}
                            }
                            // Unknown outcomes retain the same launch identity.
                            start(requestID)
                        }
                    }
                } else {allocate()}
            case "finish-agent-login:":
                var finishParams = params
                if activeServiceContext != nil { finishParams["backend"] = "fenbase" }
                mutate("agent.login.finish",finishParams) { [weak self] success,value in
                    if let state=value as? [String:Any],state["signed_in"] as? Bool==true || state["running"] as? Bool==false {self?.launchRequests.removeValue(forKey:"login:"+(params["agent"] as? String ?? ""))}
                    self?.render("renderAgentLoginFinished",[success ? value ?? NSNull() : NSNull()])
                }
            case "cancel-agent-login:":
                var cancelParams = params
                if activeServiceContext != nil { cancelParams["backend"] = "fenbase" }
                mutate("agent.login.cancel",cancelParams) { [weak self] success,_ in
                    if success {self?.launchRequests.removeValue(forKey:"login:"+(params["agent"] as? String ?? ""))}
                    self?.render("renderAgentLoginCanceled",[success])
                }
            case "copy-attach:": copyCloudAttachCommand(address,id)
            case "browser-attach:":
                var browserParams = params
                if activeServiceContext != nil { browserParams["backend"] = "fenbase" }
                openBrowserSession(browserParams)
            case "stop-session:":
                let generation = fenbaseDataGeneration
                var stopParams = params
                if activeServiceContext != nil { stopParams["backend"] = "fenbase" }
                mutate("sessions.stop",stopParams) { [weak self] success,_ in
                    guard let self, self.fenbaseDataGeneration == generation else { return }
                    self.render(success ? "renderSessionStopped" : "renderSessionActionError",success ? [id] : [])
                }
            case "send-session:":
                var sendParams = params
                if activeServiceContext != nil { sendParams["backend"] = "fenbase" }
                mutate("sessions.send",sendParams) { [weak self] success,_ in self?.render("renderSessionSent",[id,success]) }
            case "read-session:":
                sessionReadRevision += 1; let revision = sessionReadRevision
                var readParams = params
                if activeServiceContext != nil { readParams["backend"] = "fenbase" }
                mutate("sessions.read",readParams) { [weak self] success,value in guard let self,self.sessionReadRevision == revision else { return }; self.render("renderSessionDetail",[success ? value ?? ["error":true] : ["error":true]]) }
            case "get-agent-account:":
                let epoch=accountEpoch
                serviceCall("agent.account.get",params) { [weak self] result in
                    guard let self,self.accountEpoch==epoch else{return}
                    if case .success(let value)=result {self.render("renderNativeAccount",[value])}
                    else {self.render("renderNativeAccount",[["agent":params["agent"] as? String ?? "","location":params["location"] as? String ?? "local","status":"unavailable","accounts":[]] as [String:Any]])}
                }
            case "agent-account-logout:":
                let epoch=accountEpoch
                serviceCall("agent.account.logout",params) { [weak self] result in
                    guard let self,self.accountEpoch==epoch else{return}
                    if case .success(let value)=result {self.render("renderNativeAccount",[value])}
                    else {self.render("renderNativeAccount",[["agent":params["agent"] as? String ?? "","location":params["location"] as? String ?? "local","status":"unavailable","accounts":[]] as [String:Any]])}
                }
            case "agent-account-cloud-sign-in:":
                let epoch=accountEpoch
                control.call("agent.account.cloud_sign_in",params) { [weak self] result in
                    guard let self,self.accountEpoch==epoch else{return}
                    if case .success(let value)=result {
                        var payload=value
                        if var object=payload as? [String:Any]{object["location"]="cloud";payload=object}
                        self.render("renderNativeAccount",[payload])
                    }
                    else {self.render("renderNativeAccount",[["agent":params["agent"] as? String ?? "","location":"cloud","status":"unavailable","accounts":[]] as [String:Any]])}
                }
            case "get-local-model:":
                let epoch=accountEpoch
                control.call("model.local.get",params) { [weak self] result in
                    guard let self,self.accountEpoch==epoch else{return}
                    if case .success(let value)=result {self.render("renderLocalModel",[value])}
                    else {self.render("renderLocalModel",[["agent":params["agent"] as? String ?? "","error":true] as [String:Any]])}
                }
            case "get-model:":
                let epoch=accountEpoch
                serviceCall("model.get",params) { [weak self] result in
                    guard let self,self.accountEpoch==epoch else{return}
                    if case .success(let value)=result {self.render("renderNativeModels",[value])}
                    else {self.render("renderNativeModelFailure",[params["agent"] as? String ?? ""])}
                }
            case "select-model:":
                render("renderModelSaving",[true])
                serviceCall("model.set",params) { [weak self] result in
                    let success: Bool
                    let value: Any?
                    switch result { case .success(let payload): success = true; value = payload; case .failure: success = false; value = nil }
                    if success, let value {
                        if let reply = value as? [String:Any], let routes = reply["routes"] {
                            self?.render("renderRouteResults", [routes])
                        } else {
                            self?.render(params["location"] as? String == "local" ? "renderLocalModel" : "renderNativeModels",[value])
                        }
                    }
                    if !success { self?.render("renderModelSaveFailed",[params["agent"] as? String ?? ""]) }
                    self?.render("renderModelSaving",[false])
                }
            case "launch-agent:":
                let key = (params["agent"] as? String ?? "") + ":" + (params["directory"] as? String ?? "")
                let launch: (String) -> Void = { [weak self] requestID in
                    guard let self = self else { return }
                    self.launchRequests[key] = requestID
                    var request = params; request["session_id"] = requestID
                    self.mutate("sessions.launch",request) { [weak self] success,_ in if success { self?.launchRequests.removeValue(forKey:key); self?.loadRuntimes() } }
                }
                if let requestID = launchRequests[key] { if !requestID.isEmpty { launch(requestID) } }
                else {
                    launchRequests[key] = ""
                    mutate("sessions.allocate") { [weak self] success,result in
                        guard success, let value = result as? [String:Any], let requestID = value["session_id"] as? String else { self?.launchRequests.removeValue(forKey:key); return }
                        launch(requestID)
                    }
                }
            default: break
            }
            return
        }
        switch action {
        case "fox-motion-ready":
            guard popup.isVisible, !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion else { return }
            animateFoxIcon()
            if let data = try? JSONSerialization.data(withJSONObject: ["started":foxMotionStarted,"duration":foxMotion.duration,"frames":foxMotionFrames]) {
                web.evaluateJavaScript("window.animateFox?.(\(String(decoding:data,as:UTF8.self)))", completionHandler:nil)
            }
        case "close-panel": popupPresentationID = nil; popup.orderOut(nil)
        case "ready","refresh": lastState = nil; pollState(); refreshAgents(); renderLoginItem()
        case "login": pendingInteractiveLogin = true; mutate("account.login")
        case "cancel-login": pendingInteractiveLogin = false; openedLoginURL = nil; mutate("account.cancel")
	    case "reauthenticate": pendingInteractiveLogin = true; mutate("account.login",["reauthenticate":true])
        case "logout":
            if selfHosted {
                // Unpairing confirms with the paired machine ID; without it the daemon refuses.
                if !selfHostedMachine.isEmpty { mutate("byoc.unpair", ["machine_id": selfHostedMachine]) }
            } else {
                mutate("account.logout")
            }
        case "load-billing": loadBilling(); loadMetrics()
        case "load-plan": loadPlan()
        case "plan-payment-open": openPlanPayment()
        case "load-providers": loadProviders()
        case "provider-complete": if authorized { showPopupInForeground() }
        case "load-metrics": loadMetrics(); loadHostMetrics()
        case "tailnet-status": loadTailnet(probe: visibleRefreshTab == "computers")
        case "tailnet-login": startTailnetLogin()
        case "tailnet-logout": tailnetLoginUntil = nil; tailnetCall("tailnet.logout")
        case "tailnet-open-login": if let url = tailnetAuthURL { NSWorkspace.shared.open(url) }
        case "open-remote-login": if let url = URL(string: "x-apple.systempreferences:com.apple.Sharing-Settings.extension") { NSWorkspace.shared.open(url) }
        case "export-logs": exportLogs()
        case "open-dashboard": if let url = URL(string: activeDashboardURL), url.scheme == "https" { NSWorkspace.shared.open(url) }
        // Fennec plans and top-ups live on the Runta dashboard.
        case "open-billing":
            if let base = URL(string: activeDashboardURL), base.scheme == "https" { NSWorkspace.shared.open(base.appendingPathComponent("billing")) }
        case "open-plans":
            if let base = URL(string: activeDashboardURL), base.scheme == "https",
               var components = URLComponents(url: base.appendingPathComponent("usage"), resolvingAgainstBaseURL: false) {
                components.queryItems = [URLQueryItem(name: "view", value: "plans")]
                if let url = components.url { NSWorkspace.shared.open(url) }
            }
        case "update-check": mutate("update.check") { [weak self] success,value in if success,let value { self?.render("renderUpdateState",[value]) } else { self?.lastState = nil; self?.pollState() } }
        case "update-download": mutate("update.download") { [weak self] success,value in if success,let value { self?.render("renderUpdateState",[value]) } else { self?.lastState = nil; self?.pollState() } }
        case "update-install": installReadyUpdate()
        case "retry-runtime":
            recoverCloudComputer()
        case "cancel-session-read": sessionReadRevision += 1
        case "quit": quitApp()
        case "login-item:on": setLoginItem(true)
        case "login-item:off": setLoginItem(false)
        case "login-item:status": renderLoginItem()
        case "login-item:settings": if #available(macOS 13.0, *) { SMAppService.openSystemSettingsLoginItems() }
        default: break
        }
    }
    private func loadAuditLog() {
        guard controlReady else { return }
        control.call("audit.list", ["filter": activeAuditFilter, "limit": 100]) { [weak self] result in
            if case .success(let value) = result { self?.render("renderAuditLog", [value]) }
        }
    }
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        pageLoaded = true
        if let request = popupPresentationID { presentPopup(request, remaining: 40) }
        if popup.isVisible { web.evaluateJavaScript("window.requestFoxMotion?.()", completionHandler:nil) }
	    authorized = false
	    authorizationRendered = false
        let version = Bundle.main.object(forInfoDictionaryKey:"CFBundleShortVersionString") as? String ?? "0.2.0"
        render("renderAppVersion", ["Fennec " + version])
        importPreferences();lastState = nil; pollState(); refreshAgents(); renderLoginItem()
    }
	private func importPreferences() {
	    guard controlReady else{return}
	    web.evaluateJavaScript("window.exportLocalPreferences?.()") { [weak self] value,_ in
	        guard let self,let preferences=value as? [String:Any] else{return}
	        self.control.call("settings.import",preferences){[weak self] _ in self?.lastState=nil;self?.pollState()}
	    }
	}
    func applicationWillTerminate(_ notification: Notification) {
        stateTimer?.invalidate()
        closeTerminal()
        // The LaunchAgent and remote sessions intentionally outlive the UI.
    }

}

@main
struct FennecMain {
    static func main() {
        if CommandLine.arguments.count == 3, CommandLine.arguments[1] == "--platform-ui-running" {
            exit(isInstalledUIRunning(CommandLine.arguments[2]) ? 0 : 1)
        }
	    if CommandLine.arguments.count==3,CommandLine.arguments[1]=="--platform-stop-ui" {
	        exit(runStopUIAdapter(CommandLine.arguments[2]) ? 0 : 1)
	    }
        if CommandLine.arguments.count == 3, CommandLine.arguments[1] == "--platform-login-item" {
            exit(runLoginItemAdapter(CommandLine.arguments[2]) ? 0 : 1)
        }
        if CommandLine.arguments.contains("--update-relaunch-fallback"),
           isInstalledUIRunning(Bundle.main.bundleURL.path, finished: false) {
            exit(0)
        }
        #if FENNEC_QA
        if let benchOut = ProcessInfo.processInfo.environment["FENNEC_MENUBAR_BENCH"], !benchOut.isEmpty {
            let samples = Int(ProcessInfo.processInfo.environment["FENNEC_MENUBAR_BENCH_SAMPLES"] ?? "") ?? 10
            let source = ProcessInfo.processInfo.environment["FENNEC_MENUBAR_BENCH_SOURCE"] ?? ""
            let app = NSApplication.shared
            let delegate = MenubarBenchDelegate(outputPath: benchOut, sampleCount: samples, sourceCommit: source)
            app.delegate = delegate
            withExtendedLifetime(delegate) { app.run() }
            return
        }
        #endif
        let app = NSApplication.shared
        let delegate = Companion()
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
    }
}
