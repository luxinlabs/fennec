import XCTest

/// Workspaces (THI-124) in the demo: home is the workspace (FEN-108), a new request
/// that starts Running at once (FEN-332) and a reviewed request.
/// Screenshots go to /tmp/fennec-workspaces for review.
final class WorkspacesUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    /// The + menu offers only the agents you already have sessions with
    /// (8b9b6e71): the preview has Kimi Code sessions but none with ZCode.
    func testPlusMenuOffersAgentsWithSessions() {
        let app = launch()
        XCTAssertTrue(app.buttons["new-request"].waitForExistence(timeout: 10))
        app.buttons["new-request"].tap()
        let agent = app.buttons["new-request-agent-kimiCode"]
        XCTAssertTrue(agent.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["new-request-agent-zcode"].exists, "ZCode has no session")
        shot(app, "agents-with-sessions-picker")
        agent.tap()
        XCTAssertTrue(app.buttons["send-request"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Kimi Code"].firstMatch.exists)
        shot(app, "kimi-new-request")
    }

    /// FEN-764: a failing board keeps the skeleton while it is read again,
    /// and says so quietly (no button) only after 30 s.
    func testWorkspaceFailureKeepsSkeletonThenSaysSo() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-PreviewWorkspacesState", "failed", "-appLanguage", "en-US"]
        app.launch()
        let failed = app.descendants(matching: .any)["load-failed"]
        sleep(5)
        XCTAssertFalse(failed.exists, "a fresh failure keeps the skeleton")
        XCTAssertTrue(failed.waitForExistence(timeout: 40))
        XCTAssertFalse(app.buttons["workspaces-retry"].exists)
        shot(app, "workspaces-failed")
    }

    func testEmptyWorkspacesEndsLoading() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-PreviewWorkspacesState", "empty", "-appLanguage", "en-US"]
        app.launch()
        XCTAssertTrue(app.buttons["workspaces-retry"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Couldn’t load the list."].exists)
        shot(app, "workspaces-empty")
    }

    func testStalledWorkspacesStopsShowingSkeleton() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-PreviewWorkspacesState", "loading", "-appLanguage", "en-US"]
        app.launch()
        XCTAssertTrue(app.descendants(matching: .any)["load-failed"].waitForExistence(timeout: 60))
        shot(app, "workspaces-timeout")
    }

    private func launch() -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-RuntaEnvironment", "production", "-appLanguage", "en-US"]
        app.launch()
        return app
    }

    private func shot(_ app: XCUIApplication, _ name: String) {
        let screenshot = app.screenshot()
        let attachment = XCTAttachment(screenshot: screenshot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        let directory = URL(fileURLWithPath: "/tmp/fennec-workspaces")
        try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try? screenshot.pngRepresentation.write(to: directory.appendingPathComponent("\(name).png"))
    }

    /// FEN-108: home is the workspace, with no tab bar, no session list and no
    /// new-session menu; search finds requests.
    func testHomeIsTheWorkspace() {
        let app = launch()
        XCTAssertTrue(app.descendants(matching: .any)["request-117"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertFalse(app.tabBars.firstMatch.exists, "home shows a tab bar")
        XCTAssertFalse(app.buttons["new-session-menu"].exists, "home offers a new session")
        XCTAssertFalse(app.switches["show-workspaces"].exists)
        shot(app, "18-home")
        app.buttons["search-requests"].tap()
        let field = app.searchFields.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText("117")
        // Home lists request 117 too (FEN-1121), behind the sheet.
        let hit = app.scrollViews["search-results"].descendants(matching: .any)["request-117"].firstMatch
        XCTAssertTrue(hit.waitForExistence(timeout: 5))
        shot(app, "24-search")
        hit.tap()
        XCTAssertTrue(app.buttons["request-menu"].waitForExistence(timeout: 5))
    }

    /// FEN-332: there is no Queued status. The list has no Queued group and
    /// a new request opens Running, with no Run next in its menu.
    func testNewRequestStartsRunning() {
        let app = launch()
        XCTAssertTrue(app.descendants(matching: .any)["request-117"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertFalse(app.staticTexts["Queued"].exists, "the list shows a Queued group")
        shot(app, "18-workspaces-tab")

        app.buttons["new-request"].tap()
        let pick = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'new-request-agent-'")).firstMatch
        XCTAssertTrue(pick.waitForExistence(timeout: 5))
        pick.tap()
        let text = app.textViews["new-request-text"]
        XCTAssertTrue(text.waitForExistence(timeout: 5))
        text.tap()
        text.typeText("Fix the settings layout")
        app.buttons["send-request"].tap()
        let card = app.descendants(matching: .any)["thread-wait"].firstMatch
        XCTAssertTrue(card.waitForExistence(timeout: 5))
        XCTAssertTrue(card.label.contains("Running"), "a new request isn't Running: \(card.label)")
        XCTAssertFalse(app.staticTexts["Queued"].exists, "a new request shows Queued")
        shot(app, "25-thread-running")
        app.buttons["request-menu"].tap()
        let linkRow = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "Link to request")).firstMatch
        XCTAssertTrue(linkRow.waitForExistence(timeout: 3))
        XCTAssertFalse(app.buttons["Run next"].exists, "a request offers Run next")
        XCTAssertFalse(app.buttons["Mark done"].exists, "a running request offers Mark done")
        shot(app, "30-thread-menu")
    }

    /// The workspace menu has no Pause workspace or Reorder queued (FEN-332),
    /// and no Knowledge (FEN-916: the knowledge bundle is for agents only).
    /// Activities and Workspace settings are hidden on iOS.
    func testWorkspaceMenuHasNoPauseOrReorder() {
        let app = launch()
        XCTAssertTrue(app.descendants(matching: .any)["request-117"].firstMatch.waitForExistence(timeout: 10))
        app.buttons["workspace-menu"].tap()
        XCTAssertTrue(app.buttons["Usages"].waitForExistence(timeout: 3))
        XCTAssertFalse(app.buttons["Activities"].exists)
        XCTAssertFalse(app.buttons["Workspace settings"].exists)
        XCTAssertFalse(app.buttons["Knowledge"].exists)
        XCTAssertFalse(app.buttons["Pause workspace"].exists)
        XCTAssertFalse(app.buttons["Resume workspace"].exists)
        XCTAssertFalse(app.buttons["Reorder queued"].exists)
        shot(app, "19-workspace-menu")
    }

    /// Home opens on every live session, not a workspace's requests, under a
    /// plain title with no workspace menu, and a session opens its chat.
    func testHomeShowsLiveSessions() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "sessions", "-PreviewSignedIn", "YES", "-RuntaEnvironment", "production", "-appLanguage", "en-US"]
        app.launch()
        let session = app.descendants(matching: .any)["session-s3"].firstMatch
        XCTAssertTrue(session.waitForExistence(timeout: 10), "home does not list live sessions")
        XCTAssertFalse(app.descendants(matching: .any)["request-117"].firstMatch.exists, "the sessions home lists requests")
        XCTAssertTrue(app.descendants(matching: .any)["home-title"].firstMatch.exists)
        XCTAssertFalse(app.buttons["workspace-menu"].exists, "the sessions home offers the workspace menu")
        shot(app, "18-home-sessions")
        session.tap()
        XCTAssertTrue(app.textViews.firstMatch.waitForExistence(timeout: 5), "a session did not open its chat")
    }

    /// FEN-236: with the keyboard up, its rounded top corners show Fennec's
    /// background, not the system black. The whole screen is captured, since
    /// the keyboard is not part of the app's own screenshot.
    func testKeyboardCornersShowFennecBackground() {
        let app = launch()
        let reviewed = app.descendants(matching: .any)["request-117"].firstMatch
        XCTAssertTrue(reviewed.waitForExistence(timeout: 10))
        reviewed.tap()
        let composer = app.textFields["thread-composer"].exists ? app.textFields["thread-composer"] : app.textViews["thread-composer"]
        XCTAssertTrue(composer.waitForExistence(timeout: 5))
        composer.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        sleep(1) // the keyboard finishes sliding in
        let screenshot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: screenshot)
        attachment.name = "36-thread-keyboard"
        attachment.lifetime = .keepAlways
        add(attachment)
        let directory = URL(fileURLWithPath: "/tmp/fennec-workspaces")
        try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try? screenshot.pngRepresentation.write(to: directory.appendingPathComponent("36-thread-keyboard.png"))
    }

    func testRunningRequestDoesNotOfferMarkDone() {
        let app = launch()
        let running = app.descendants(matching: .any)["request-119"].firstMatch
        XCTAssertTrue(running.waitForExistence(timeout: 10))
        running.press(forDuration: 1)
        XCTAssertFalse(app.buttons["Mark done"].exists)
        app.terminate()
        app.launch()
        let title = app.staticTexts["Show times in the local time zone"].firstMatch
        XCTAssertTrue(title.waitForExistence(timeout: 10))
        title.tap()
        XCTAssertTrue(app.descendants(matching: .any)["thread-composer"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["Mark done"].exists)
        shot(app, "fen621-running-thread")
    }

    /// FEN-757: the thread header names the model the thread runs, as on
    /// Desktop: the one its run started on, else the one it asked for.
    func testThreadHeaderShowsTheModel() {
        for (language, appearance) in [("en-US", "light"), ("en-US", "dark"), ("zh-CN", "light"), ("zh-CN", "dark")] {
            let app = XCUIApplication()
            app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-RuntaEnvironment", "production",
                                   "-appLanguage", language, "-appearance", appearance]
            app.launch()
            for (number, model) in [(125, "magpie/kimi-code/k3.1-pro"), (117, "claude-opus-5-5")] {
                let row = app.descendants(matching: .any)["request-\(number)"].firstMatch
                XCTAssertTrue(row.waitForExistence(timeout: 10))
                row.tap()
                let header = app.navigationBars.descendants(matching: .any)
                    .matching(NSPredicate(format: "label CONTAINS %@", model)).firstMatch
                XCTAssertTrue(header.waitForExistence(timeout: 5), "\(language) \(appearance): no \(model) in the header")
                shot(app, "fen757-thread-model-\(number)-\(language)-\(appearance)")
                if number == 125 { app.navigationBars.buttons.element(boundBy: 0).tap() }
            }
            app.terminate()
        }
    }

    func testReviewedRequestOffersMarkDone() {
        let app = launch()
        let reviewed = app.descendants(matching: .any)["request-117"].firstMatch
        XCTAssertTrue(reviewed.waitForExistence(timeout: 10))
        reviewed.tap()
        XCTAssertTrue(app.buttons["Mark done"].waitForExistence(timeout: 5))
        shot(app, "28-thread-review")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        // The bottom-left picker chooses the agent; + opens its blank page
        // in one tap (FEN-184, was a + menu at the top right in FEN-110).
        app.buttons["new-request"].tap()
        let codex = app.buttons["new-request-agent-codex"]
        XCTAssertTrue(codex.waitForExistence(timeout: 5))
        shot(app, "32-new-request-agents")
        codex.tap()
        XCTAssertTrue(app.buttons["send-request"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.descendants(matching: .any)["empty-conversation"].exists)
        // The page can attach images (FEN-64).
        XCTAssertTrue(app.buttons["new-request-image"].isHittable)
        shot(app, "33-new-request")
        let text = app.textViews["new-request-text"]
        text.tap()
        text.typeText("Check the login screen")
        app.buttons["send-request"].tap()
        // Send opens the new thread in place of the blank page.
        XCTAssertTrue(app.staticTexts["Check the login screen"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["send-request"].exists)
    }
}
