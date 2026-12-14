import XCTest
@testable import Fennec

final class RoutineTests: XCTestCase {
    func testSummaryAndDetailLoadImplementationSeparately() throws {
        let summary = Data(#"{"ingestions":[{"name":"ci","title":"CI","builtin":false,"health":"ok"}],"faces":{"ci":{"what":"Watch CI","state":"active"}}}"#.utf8)
        let feed = try JSONDecoder().decode(RoutineFeed.self, from: summary)
        XCTAssertEqual(feed.activeRoutines(builtins: false).count, 1)
        XCTAssertNil(feed.faces?["ci"]?.script)
        let payload = Data(#"{"status":{"name":"ci","logs":["finished"]},"face":{"what":"Watch CI","script":"run-ci","state":"active"},"events":[],"more":false}"#.utf8)
        let detail = try JSONDecoder().decode(RoutineDetail.self, from: payload)
        XCTAssertEqual(detail.face?.script, "run-ci")
        XCTAssertEqual(detail.status.logs, ["finished"])
        let legacy = try JSONDecoder().decode(RoutineDetail.self, from: Data(#"{"status":{"name":"ci"},"events":[]}"#.utf8))
        XCTAssertNil(legacy.face)
    }

    func testLegacyServiceGroupingDoesNotHideRoutines() throws {
        let data = Data(#"{"ingestions":[{"name":"bot","builtin":false},{"name":"dm","builtin":false}],"integrations":[{"id":"chat","members":["bot","dm"]}]}"#.utf8)
        let feed = try JSONDecoder().decode(RoutineFeed.self, from: data)
        XCTAssertEqual(feed.activeRoutines(builtins: false).map(\.name), ["bot", "dm"])
    }

    func testBuiltinsHaveDistinctIconsAndConditionalSchedules() throws {
        let names = ["work-progress", "board-patrol"]
        let rows = try names.map { name in
            try JSONDecoder().decode(RoutineStatus.self, from: Data("{\"name\":\"\(name)\",\"builtin\":true,\"cadence\":600000000000}".utf8))
        }
        let icons = rows.compactMap { $0.icon(nil) }
        XCTAssertEqual(icons.count, 2)
        XCTAssertEqual(Set(icons).count, 2)
        XCTAssertNotEqual(rows[0].displayTitle, "work-progress")
        XCTAssertNotEqual(rows[0].schedule(nil), L10n.text("desktop.routine_every", values: ["every": RoutineTime.span(600)]))
    }

    func testBuiltinRoutineProposalAndStatusTitlesLocalizeInBothLanguages() throws {
        let builtins: [(name: String, key: String, legacyTitle: String)] = [
            ("board-patrol", "board_patrol", "Board patrol"),
            ("demand-review", "demand_review", "Demand review"),
            ("work-progress", "work_progress", "Work progress"),
            ("agenda", "work_progress", "Work progress"),
        ]
        for item in builtins {
            let expectedEN = L10n.text("desktop.ingestion_title_\(item.key)", language: "en-US")
            let expectedZH = L10n.text("desktop.ingestion_title_\(item.key)", language: "zh-CN")
            XCTAssertNotEqual(expectedEN, expectedZH)
            XCTAssertNotEqual(expectedEN, item.name)
            XCTAssertNotEqual(expectedZH, item.name)
            XCTAssertNotEqual(expectedZH, "Board patrol")

            let ref = RoutineReference(name: item.name, title: item.legacyTitle)
            XCTAssertEqual(ref.displayTitle(language: "en-US"), expectedEN)
            XCTAssertEqual(ref.displayTitle(language: "zh-CN"), expectedZH)

            let emptyRef = RoutineReference(name: item.name, title: "")
            XCTAssertEqual(emptyRef.displayTitle(language: "en-US"), expectedEN)
            XCTAssertEqual(emptyRef.displayTitle(language: "zh-CN"), expectedZH)

            let status = RoutineStatus(name: item.name, builtin: true, title: item.legacyTitle, cadence: 300_000_000_000)
            XCTAssertEqual(status.displayTitle(language: "en-US"), expectedEN)
            XCTAssertEqual(status.displayTitle(language: "zh-CN"), expectedZH)
            XCTAssertEqual(status.summary(nil, language: "en-US"), L10n.text("desktop.ingestion_line_\(item.key)", language: "en-US"))
            XCTAssertEqual(status.summary(nil, language: "zh-CN"), L10n.text("desktop.ingestion_line_\(item.key)", language: "zh-CN"))
            XCTAssertNotEqual(status.purpose(nil, language: "en-US"), status.purpose(nil, language: "zh-CN"))
        }

        let customRef = RoutineReference(name: "ci-main-standing-fix", title: "Keep CI green")
        XCTAssertEqual(customRef.displayTitle(language: "en-US"), "Keep CI green")
        XCTAssertEqual(customRef.displayTitle(language: "zh-CN"), "Keep CI green")

        let customStatus = RoutineStatus(name: "ci-main-standing-fix", builtin: false, title: "Keep CI green")
        XCTAssertEqual(customStatus.displayTitle(language: "en-US"), "Keep CI green")
        XCTAssertEqual(customStatus.displayTitle(language: "zh-CN"), "Keep CI green")
    }

    func testChannelDropsAgendaEventsAndKeepsOtherMessages() throws {
        let data = Data(#"{"messages":[{"id":1,"author":"agenda","system":true,"body":"Agenda updated"},{"id":2,"author":"system","system":true,"body":"Agenda updated","event":{"number":0,"state":"agenda_updated"}},{"id":3,"author":"person","body":"Agenda updated"},{"id":4,"author":"system","system":true,"body":"Thread ended","event":{"number":494,"status":"done"}},{"id":5,"author":"system","system":true,"body":"Other event","event":{"number":0}}],"older":true,"working":true}"#.utf8)
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: data)
        XCTAssertEqual(channel.messages?.map(\.id), [3, 4, 5])
        XCTAssertEqual(channel.older, true)
        XCTAssertEqual(channel.working, true)
    }

    func testChannelCollapsesInterleavedThreadEventsAndHidesRoutineEvents() throws {
        let data = Data(#"{"messages":[{"id":201,"author":"system","system":true,"body":"FEN-627 failed","event":{"number":627,"status":"failed"}},{"id":202,"author":"system","system":true,"body":"FEN-647 failed","event":{"number":647,"status":"failed"}},{"id":203,"author":"system","system":true,"body":"FEN-559 review","event":{"number":559,"status":"review"}},{"id":204,"author":"system","system":true,"body":"FEN-543 routine","event":{"number":543,"status":"resolved","trigger":"ci-main-standing-fix"}},{"id":205,"author":"system","system":true,"body":"FEN-647 working","event":{"number":647,"status":"working"}},{"id":206,"author":"system","system":true,"body":"FEN-627 working","event":{"number":627,"status":"working"}},{"id":206,"author":"system","system":true,"body":"FEN-627 dup","event":{"number":627,"status":"working"}},{"id":207,"author":"owner","agent":true,"body":"Checking in"},{"id":208,"author":"system","system":true,"body":"FEN-627 review","event":{"number":627,"status":"review"}}]}"#.utf8)
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: data)
        XCTAssertEqual(channel.messages?.map(\.id), [203, 205, 206, 207, 208])
    }

    func testRoutineGroupsUseFlagsAndLegacyDeclarations() throws {
        let data = Data(#"{"ingestions":[{"name":"renamed-system","builtin":true},{"name":"custom","builtin":false},{"name":"reauth","builtin":false},{"name":"legacy-system"},{"name":"retired"},{"name":"retired-health","builtin":false,"health":"retired"}],"faces":{"renamed-system":{"what":"System"},"reauth":{"state":"active","connection":"reauth"},"retired":{"state":"retired"}}}"#.utf8)
        let feed = try JSONDecoder().decode(RoutineFeed.self, from: data)
        XCTAssertEqual(feed.routines(builtins: true).map(\.name), ["renamed-system", "legacy-system"])
        XCTAssertEqual(feed.routines(builtins: false).map(\.name), ["custom", "reauth", "retired", "retired-health"])
        XCTAssertEqual(feed.activeRoutines(builtins: false).map(\.name), ["custom", "reauth"])
        XCTAssertEqual(feed.archivedRoutines().map(\.name), ["retired", "retired-health"])
        XCTAssertEqual(L10n.text("desktop.routine_archived", language: "en-US"), "Archived")
        XCTAssertEqual(L10n.text("desktop.routine_archived", language: "zh-CN"), "\u{5df2}\u{5f52}\u{6863}")
    }

    func testChannelKeepsImageReferencesWithoutInlineThumbnails() throws {
        let data = Data(#"{"messages":[{"id":1,"attachments":[{"id":"image-id","size":123,"width":640,"height":480}]}]}"#.utf8)
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: data)
        let image = try XCTUnwrap(channel.messages?.first?.attachments?.first)
        XCTAssertEqual(image.id, "image-id")
        XCTAssertEqual(image.width, 640)
        XCTAssertNil(image.thumbnail)
    }

    func testChannelHidesLegacyAgendaProposalsAndKeepsOtherProposals() throws {
        let data = Data(#"{"messages":[{"id":1,"body":"Agenda","proposal":{"action":"agenda","state":"pending","watcher":{}}},{"id":2,"body":"Keep CI healthy","proposal":{"action":"create","state":"started","watcher":{"name":"ci","title":"CI"}}}]}"#.utf8)
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: data)
        XCTAssertEqual(channel.messages?.map(\.id), [2])
        XCTAssertTrue(channel.messages![0].proposal!.isRoutine)
    }

    /// FEN-769 (#2949): an ended screen keeps its text and says what ended.
    func testEndedScreenSaysScreenSharingEndedNotDone() throws {
        let data = Data(#"{"messages":[{"id":2946,"agent":true,"author":"owner","body":"Sign in to Z.ai","computer":{"id":"c8f11913ae965463e4a2a8d5485a6b41","state":"done"}},{"id":2947,"agent":true,"author":"owner","body":"Live","computer":{"id":"a","state":"active"}},{"id":2948,"agent":true,"author":"owner","body":"Closed","computer":{"id":"b","state":"failed"}}]}"#.utf8)
        let messages = try JSONDecoder().decode(RoutineChannel.self, from: data).messages ?? []
        XCTAssertEqual(messages.map(\.body), ["Sign in to Z.ai", "Live", "Closed"])
        XCTAssertEqual(messages[0].screenEndedLabel, L10n.text("desktop.computer_ended"))
        XCTAssertNil(messages[1].screenEndedLabel)
        XCTAssertEqual(messages[2].screenEndedLabel, L10n.text("desktop.computer_closed"))
        XCTAssertNotEqual(messages[0].screenEndedLabel, L10n.text("desktop.done"))
    }

    /// FEN-921: only the latest active screen in a channel stays live; earlier
    /// active screens collapse to the compact ended status, matching Desktop.
    func testOnlyLatestActiveScreenStaysLive() throws {
        let data = Data(#"{"messages":[{"id":4112,"agent":true,"author":"owner","body":"Sign in to Stripe","computer":{"id":"1111","state":"active"}},{"id":4115,"agent":true,"author":"owner","body":"Sign in to Metronome","computer":{"id":"2222","state":"active"}}]}"#.utf8)
        let messages = try JSONDecoder().decode(RoutineChannel.self, from: data).messages ?? []
        let liveID = RoutineChannel.liveComputerMessageID(in: messages)
        XCTAssertEqual(liveID, 4115)
        XCTAssertEqual(messages[0].screenEndedLabel(liveMessageID: liveID), L10n.text("desktop.computer_ended"))
        XCTAssertNil(messages[1].screenEndedLabel(liveMessageID: liveID))
    }
    func testZeroTimeIsNotARun() {
        XCTAssertNil(RoutineTime.date("0001-01-01T00:00:00Z"))
        XCTAssertNotNil(RoutineTime.date("2026-12-01T18:00:00.123456Z"))
    }

    func testStructuredResultsUseAppLanguage() throws {
        let data = Data(#"{"id":1,"kind":"action","verb":"retry","text":"Legacy English text"}"#.utf8)
        let event = try JSONDecoder().decode(RoutineEvent.self, from: data)
        XCTAssertEqual(event.displayText, L10n.text("desktop.ingestion_v_retry"))
    }

    func testStoppedRoutineKeepsPurposeAndScript() throws {
        let data = Data(#"{"ingestions":[{"name":"ci","title":"CI","cadence":60000000000}],"faces":{"ci":{"state":"retired","what":"Keep CI healthy","script":"echo FIRE"}}}"#.utf8)
        let feed = try JSONDecoder().decode(RoutineFeed.self, from: data)
        XCTAssertEqual(feed.faces?["ci"]?.state, "retired")
        XCTAssertEqual(feed.ingestions?.first?.purpose(feed.faces?["ci"]), "Keep CI healthy")
        XCTAssertEqual(feed.faces?["ci"]?.script, "echo FIRE")
    }

    func testRoutineMessageDecodesNotifyFlag() throws {
        let json = """
        {
          "messages": [
            {"id": 1, "agent": true, "notify": true, "body": "Need your decision"},
            {"id": 2, "agent": true, "notify": false, "body": "Routine update"},
            {"id": 3, "agent": false, "body": "Hi"}
          ],
          "working": false
        }
        """
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: Data(json.utf8))
        let messages = try XCTUnwrap(channel.messages)
        XCTAssertEqual(messages.count, 3)
        XCTAssertEqual(messages[0].notify, true)
        XCTAssertEqual(messages[1].notify, false)
        XCTAssertNil(messages[2].notify)
    }

    func testDecisionProposalKindDecoding() throws {
        let json = """
        {
          "messages": [
            {
              "id": 1,
              "agent": true,
              "body": "Rename the TV in Tailscale.",
              "proposal": {
                "action": "decision",
                "state": "pending",
                "decision": {"number": 9, "ref": "PRI-9", "kind": "action"}
              }
            },
            {
              "id": 2,
              "agent": true,
              "body": "Switch DNS back to AdGuard?",
              "proposal": {
                "action": "decision",
                "state": "pending",
                "decision": {"number": 10, "ref": "PRI-10"}
              }
            }
          ],
          "working": false
        }
        """
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: Data(json.utf8))
        let messages = try XCTUnwrap(channel.messages)
        XCTAssertEqual(messages.count, 2)
        let actionProposal = try XCTUnwrap(messages[0].proposal)
        XCTAssertTrue(actionProposal.isDecision)
        XCTAssertTrue(actionProposal.isActionDecision)
        XCTAssertEqual(actionProposal.decision?.ref, "PRI-9")
        let approveProposal = try XCTUnwrap(messages[1].proposal)
        XCTAssertTrue(approveProposal.isDecision)
        XCTAssertFalse(approveProposal.isActionDecision)
        XCTAssertEqual(approveProposal.decision?.ref, "PRI-10")
    }

    func testReopenSummaryLayoutParsesCompactRowsWithUTF8Offsets() throws {
        let intro = "Today's self-accepted updates are live on main — café ready."
        let item1 = "**BLO-11** · First-paint guard — CI budget check"
        let item2 = "- [BLO-12](fennec://thread/12): Article `JSON-LD` résumé metadata"
        let tail = "No other routine issues."
        let firstBlock = "\(intro)\n\n\(item1)"
        let secondBlock = "\(firstBlock)\n\n\(item2)"
        let body = "\(secondBlock)\n\n\(tail)"
        let end1 = firstBlock.utf8.count
        let end2 = secondBlock.utf8.count
        let json = """
        {
          "messages": [
            {
              "id": 42,
              "agent": true,
              "body": \(String(data: try JSONEncoder().encode(body), encoding: .utf8)!),
              "reviews": [11, 12],
              "review_items": [
                {"number": 11, "end": \(end1), "reopen": true},
                {"number": 12, "end": \(end2), "reopen": true}
              ]
            }
          ],
          "working": false
        }
        """
        let channel = try JSONDecoder().decode(RoutineChannel.self, from: Data(json.utf8))
        let message = try XCTUnwrap(channel.messages?.first)
        let layout = try XCTUnwrap(message.reopenSummaryLayout(workspaceKey: "BLO"))
        XCTAssertEqual(layout.lead, intro)
        XCTAssertEqual(layout.tail, tail)
        XCTAssertEqual(layout.rows, [
            ReopenSummaryRow(number: 11, reference: "BLO-11", summary: "First-paint guard — CI budget check"),
            ReopenSummaryRow(number: 12, reference: "BLO-12", summary: "Article JSON-LD résumé metadata"),
        ])
    }
}
