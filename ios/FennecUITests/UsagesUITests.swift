import XCTest

final class UsagesUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func saveScreenshot(_ app: XCUIApplication, name: String) {
        let screenshot = app.screenshot()
        let attachment = XCTAttachment(screenshot: screenshot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let dir = ProcessInfo.processInfo.environment["SCREENSHOT_DIR"], !dir.isEmpty {
            let url = URL(fileURLWithPath: dir, isDirectory: true)
            try? FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
            try? screenshot.pngRepresentation.write(to: url.appendingPathComponent("\(name).png"))
        }
    }

    func testChineseDarkUsagesAndWorkspaceMenu() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-appLanguage", "zh-CN", "-appearance", "dark"]
        app.launch()

        let menu = app.buttons["workspace-menu"]
        XCTAssertTrue(menu.waitForExistence(timeout: 10))
        menu.tap()

        let usages = app.buttons["用量"]
        XCTAssertTrue(usages.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["路线图"].exists)
        XCTAssertFalse(app.buttons["活动"].exists)
        XCTAssertFalse(app.buttons["工作区设置"].exists)
        XCTAssertFalse(app.buttons["监控"].exists)
        XCTAssertFalse(app.buttons["例行任务"].exists)
        saveScreenshot(app, name: "ios-workspace-menu-dark")

        usages.tap()
        XCTAssertTrue(app.navigationBars["用量"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.otherElements["usages-list"].waitForExistence(timeout: 5) || app.staticTexts["Codex"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Codex"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Claude Code"].waitForExistence(timeout: 5))
        saveScreenshot(app, name: "ios-usages-dark")
    }

    func testEnglishLightUsages() {
        let app = XCUIApplication()
        app.launchArguments = ["-homeMode", "tasks", "-PreviewSignedIn", "YES", "-appLanguage", "en-US", "-appearance", "light"]
        app.launch()

        let menu = app.buttons["workspace-menu"]
        XCTAssertTrue(menu.waitForExistence(timeout: 10))
        menu.tap()

        let usages = app.buttons["Usages"]
        XCTAssertTrue(usages.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["Activities"].exists)
        XCTAssertFalse(app.buttons["Workspace settings"].exists)
        XCTAssertFalse(app.buttons["Monitors"].exists)
        XCTAssertFalse(app.buttons["Routines"].exists)

        usages.tap()
        XCTAssertTrue(app.navigationBars["Usages"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Codex"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Claude Code"].waitForExistence(timeout: 5))
        saveScreenshot(app, name: "ios-usages-light")
    }
}
