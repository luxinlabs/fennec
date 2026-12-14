# iOS Performance Benchmark & Nightly Guard (FEN-649)

This document describes Fennec iOS's performance benchmark inventory, full UI and network coverage, thresholds, and nightly regression guard.

## 1. Pre-existing iOS Performance Test Inventory

Before FEN-649, `ios/` had no `XCTest` `measure(...)` / `XCTMetric` benchmarks and no scheduled iOS performance guard:
- `ios/FennecTests/RoutineTests.swift`: one unit assertion checking notification sound trigger-to-play latency (`< 50 ms`).
- `ios/FennecTests/KnowledgeTests.swift`: one unit test simulating a 30 KB/s + 500 ms link for knowledge index first page (`< 2 s`).
- `ios/FennecUITests/`: 17 functional/screenshot UI tests with no latency or frame-rate tracking.

## 2. Benchmark Coverage & Measurement Boundaries

All benchmarks run against a real-account-scale fixture generated from a copy of `~/.fen/board` (or an equivalent synthetic dataset with 20 projects, 300 threads, and 500 channel messages when run standalone). The live board is never modified.

### UI Operations (`ios/FennecUITests/IOSLaunchPerformanceUITests.swift` & `ios/FennecTests/IOSPerformanceBenchmarkTests.swift`)
- **Launch & Sign-In** (out-of-process `XCUIApplication` on iOS Simulator, 5 iterations after 1 warmup; `FENNEC_IOS_LAUNCH_ITERATIONS`, passed as `TEST_RUNNER_FENNEC_IOS_LAUNCH_ITERATIONS`, changes the count). Since FEN-1093 the budget metrics come from a **release build**: `-scheme FennecLaunchBenchmark -configuration Release SWIFT_ACTIVE_COMPILATION_CONDITIONS=PERF_BENCHMARK` (that scheme holds only the app and UI tests; `FennecTests` needs `@testable import`, which Release cannot build). `PERF_BENCHMARK` compiles the fixture transport and probes (`PerfBenchmark.swift` and its hooks, otherwise `#if DEBUG`) into an optimized build without `ENABLE_DEBUG_DYLIB`, and turns telemetry off so benchmark launches never report as the stable channel. Shipped Release/TestFlight builds do not set it. A Debug build of the same suite writes every launch metric with a `_debug` suffix (`ios.cold_start_debug_ms`, …); those are diagnostics without budgets, kept to compare with older runs. The test asserts that every probe marker came from the same build as the test bundle.
  - `ios.cold_start_ms`: launch dispatch to the second display-link tick after the loaded home search button appears. The app records the ready timestamp; the runner checks the kernel process-start timestamp to reject stale markers. This includes launch dispatch, process creation, fixture loading, data decoding and initial layout. It excludes XCTest work after the home is already ready.
  - `ios.cold_start_pre_app_init_ms`: diagnostic, kernel process start to the first line of `FennecApp.init` (dyld, the debug dylib in Debug, the Go runtime and package initializers of `FennecCore.xcframework`, Swift static initializers).
  - `ios.cold_start_xctest_wall_ms`: retained diagnostic of the original launch-to-accessibility-poll wall time, including automation session setup, XCTest idle waits and polling delays. It has no separate budget.
  - `ios.warm_start_ms`: backgrounded app reactivation (`press(.home)` -> `activate()`) to the second display-link tick after the active loaded home screen commits (`PerfWarmReadyProbe`, rejecting stale markers).
  - `ios.warm_start_xctest_wall_ms`: retained diagnostic of the original `activate()` + `waitForExistence` accessibility-poll wall time (~1.07 s mandatory first-poll sleep). It has no separate budget.
  - `ios.post_login_first_screen_ms` (FEN-1093): measured in the app by `PerfLoginReadyProbe`, from the benchmark sign-in button's action to the second display-link tick after the home has its projects and the selected project's threads. Stale markers are rejected (the action must come after the test's tap). Before FEN-1093 this name meant the XCTest stopwatch below.
  - `ios.post_login_first_screen_xctest_wall_ms`: retained diagnostic of the original `signInButton.tap()` + `waitForExistence` wall time, which carries about 2 s of XCTest idle waiting and accessibility polling.
  - `ios.post_login_tap_to_ready_ms`: diagnostic from just before XCTest's `tap()` to the in-app ready tick; the gap to the primary metric is touch synthesis and delivery.
- **Interactive Views & Scroll** (in-process `UIHostingController` + `CATransaction.flush()` + `CADisplayLink` frame commit inside `Fennec.app` on iOS Simulator, 7 iterations after 1 warmup):
  - `ios.open_channel_cold_ms` / `ios.open_channel_warm_ms`: opening `RoutineChannelView` uncached vs warm cache.
  - `ios.switch_project_ms`: switching between the two largest projects in `WorkspacesView`.
  - `ios.send_to_screen_ms` / `ios.send_to_server_ack_ms`: sending a message to optimistic on-screen render vs server confirmation reconciled.
  - `ios.open_thread_ms`: opening `RequestThreadView` to full thread messages rendered.
  - `ios.scroll_p95_frame_ms`, `ios.scroll_worst_frame_ms`, `ios.scroll_hitch_ratio_pct`: scrolling a long channel (up to 160 rich markdown messages) while `CADisplayLink` measures every frame interval against the 16.7 ms (60 Hz) budget.
  - `ios.open_settings_ms`: opening Workspace settings (`WorkspaceSettingsView`).
  - `ios.form_submit_ms`: submitting an inline `MessageFormView` to settled confirmation state.
  - `ios.foreground_refresh_ms`: foreground return `WorkspaceStore.refresh()` to updated home list frame commit.

### Network Operations (`ios/FennecTests/IOSPerformanceBenchmarkTests.swift`)
- **Normal profile** (11 iterations after 1 warmup, pure iOS `WorkspaceStore` decode + state merge + transport):
  - `ios.net_project_list_ms`, `ios.net_channel_first_page_ms`, `ios.net_channel_older_page_ms`, `ios.net_thread_list_ms`, `ios.net_thread_detail_ms`, `ios.net_send_message_ms`, `ios.net_status_change_ms`.
- **Weak 3G profile** (5 iterations after 1 warmup, deterministic Network Link Conditioner 3G model: 150 ms RTT, 100 KB/s bandwidth cap, ±15 ms jitter):
  - `ios.net_weak_project_list_ms`, `ios.net_weak_channel_page_ms`, `ios.net_weak_thread_list_ms`, `ios.net_weak_thread_detail_ms`, `ios.net_weak_send_message_ms`, `ios.net_weak_status_change_ms`.

The weak-link model charges response transfer against encoded bytes for GETs and uncompressed bytes for mutations, matching the mobile SSH command policy. It includes local compression-model work and JSON decoding; it is not a live remote-server benchmark. GET commands request the versioned `br1` lossless payload from `board-call`, retaining the existing gzip shell wrapper for compatibility: old servers ignore the environment option and their JSON still gets gzip compression. The client unwraps gzip, then decodes `br1` when present. The benchmark shares the production Brotli encoder; Go's gzip encoder models the outer shell gzip stream. Encoder-specific outer-frame byte differences and SSH framing are not modeled. Raw unit reports retain per-call decoded bytes, modeled wire bytes, request bytes, profile and delay. Thresholds, sample counts, RTT and bandwidth are unchanged.

The modeled delay uses zero timer tolerance, so OS wakeup coalescing cannot add a second, uncontrolled jitter distribution. A separate 12-pair, alternating-order calibration on Jarvis requested 550 ms sleeps: default tolerance measured 581.43 ms median / 586.83 ms maximum, while zero tolerance measured 552.07 ms median / 552.53 ms maximum. This explains why unchanged 40.6 KB responses alternated between 586 ms and 617 ms P95. The explicit 150 ms RTT, 100 KB/s transfer rate and +/-15 ms network jitter remain intact. Calibration source and raw samples are retained with the FEN-655 private artifacts.

Network thread operations select the largest full thread in the snapshot, so a newly opened, tiny request cannot make the detail regression disappear. UI thread-open samples still cycle through all eight snapshot threads. Before/after comparisons must reuse the same immutable fixture; retain its SHA-256 and thread numbers in the result sidecar. The original FEN-649 snapshot was deleted by its runner, so its historical numbers cannot be presented as a perfectly matched workload.

## FEN-655 measurement audit

The original FEN-649 list and project weak-link samples charged uncompressed JSON even though `mobile/board.go` already piped those reads through `gzip` before the SSH link. HTTP gzip alone does not establish the mobile wire format: the mobile client runs `board-call` on the cloud computer. Thread-detail reads previously used the uncompressed resident command path; FEN-655 compresses those reads too while preserving resident-channel reuse and read retry behavior.

The original launch log provides direct evidence of harness overhead: a measured launch begins at 6.82 s, automation setup begins at 7.05 s, idle waiting starts at 9.37 s, and the accessibility check begins at 11.29 s but first polls at 12.30 s. The resulting 5.66 s includes automation and polling work, not just app readiness. The replacement keeps the same start boundary and records readiness in the app after loaded content commits; the old wall-clock observation remains in every launch report for comparison. Changing a threshold or dropping a slow sample is not permitted.

Status changes now request a compact persisted receipt, update the existing row and thread from that receipt and preserve conversation history. They no longer synchronously download the whole request list followed by the whole thread. A refused or malformed response restores the prior status. Older servers that ignore the receipt query still return a decodable full request.

Mobile list and detail reads opt into `?view=mobile`. This preserves every conversation message, attachment, related request and run/session reference while omitting dispatch-only `input_uids` and `input_after` from run records and `uid`/`run_id` from messages. In the fixed FEN-655 snapshot the longest thread carries 28,570 bytes of input UID arrays that the Swift models never decode. General API responses and stored dispatch state retain those fields. The fixture caches each projected byte response, like its existing recorded endpoints, rather than repeatedly parsing and re-encoding mock server JSON on the phone.

Long threads render visible messages with `LazyVStack` and explicit scroll-position tracking. Initial placement and new messages still target the start of the latest reply; the long-history UI regression test verifies that the opening viewport contains that reply and that older messages remain reachable. Concurrent detail reads share an in-flight task; equal snapshots avoid publishing duplicate observation updates. Inline Markdown caches its composed `Text` as well as parsed runs.

## System keyboard and Return to compositor pixels (FEN-674)

The inventory is now **31 guarded metrics**. The original 29 budgets and workloads
are unchanged. Their `ios.send_to_screen_ms` starts at `WorkspaceStore.reply`, not at
a system keyboard event, and therefore does not cover Return dispatch.

| Metric | Samples | P95 budget | Regression slack |
| --- | ---: | ---: | ---: |
| `ios.keyboard_to_pixel_ms` | 50 | 100 ms | 10 ms |
| `ios.return_to_pixel_ms` | 50 | 200 ms | 20 ms |

These budgets use the same input and send responsiveness targets as the Desktop
guard (FEN-669). A partial input run with fewer than 50 samples fails as missing;
no slow samples are dropped. The existing two-consecutive-run, 20% median
regression rule also applies to both metrics.

`IOSLaunchPerformanceUITests.testKeyboardInputBenchmarks` prepares the production
`ChatView` and `ComposerTextView`, loads all nonempty primary-channel message
bodies from the private board snapshot into `ChatMessage`, focuses the composer,
and records pixel coordinates using the screenshot's CGImage scale. It clears
any draft left by a failed trial. This is a projection of real channel text and
Markdown into the chat view, not a live agent transcript or an attachment test.
The fixture records the actual rendered count and SHA-256. The thread-reply and
new-request composers deliberately use Return for a newline; this benchmark
does not change that behavior.

The host Go executable in `scripts/ios-perf-guard/siminput` holds a connection to
the selected Simulator's DTUHID service. Its small Objective-C bridge supplies
the native CoreSimulator/XPC/IOSurface APIs. It enqueues USB keyboard down/up
events (`m`, `w`, Return) through the system keyboard path; it never assigns the
text binding or invokes `insertText`/send directly. The stopwatch starts
immediately before enqueueing the key event. It ends only after a new compositor
presentation notification and IOSurface readback match the calibrated glyph
pixels. XCTest polling and idle waits are outside this interval. This includes
event delivery, application handling, layout, composition, animation, observer
polling and readback. It excludes a physical keyboard, panel scanout and photons.

Two unmeasured send pairs warm the keyboard before two input calibration pairs.
The first HID keys can show or hide the system keyboard, which moves the
composer by hundreds of points. So after the warm-up, the observer asks XCTest
for the composer and message frames again (`input-reframe` →
`input-reframed.json`, answered once the frame stops moving). It takes the input
and send regions from those frames, not from the pre-warm-up `input-ready.json`.
Without this, the input region can land on the keyboard's bottom row, and
calibration fails with "insufficient distinct glyph pixels" (FEN-835).
Each measured sample types one character into an empty composer, then fills a
unique six-character message outside the input timer and times Return. The six
bits of the sample number choose `m`/`w`; no measured message repeats in a run.
Pixel masks require broad glyph differences (not a caret), reject a target
already present before injection, and match 99% of the selected pixels within
24 RGB levels. Input times out after three seconds.

For sends, the observer timestamps compositor frames for 1.5 seconds in the
newest-message strip (the 200 points immediately above the composer). After recording, XCTest
verifies the exact unique message and its visible rectangle. The observer builds
a glyph-and-outline mask from that verified message and searches the recorded
frames in timestamp order, allowing vertical movement within the strip. The
reported end is the first matching recorded frame, not the later XCTest check or
template creation. Missing confirmation, a stale glyph, an off-screen message,
or no matching recorded frame fails the run. This prevents an old identical
bubble or the keyboard clearing from masquerading as the new message. No layout,
accessibility-value or display-link callback is accepted as the timed endpoint.

The DEBUG-only transport fixture uses the real pending-message model and its
production bubble view, with measured acknowledgement delayed one second. Setup
holds the first acknowledgement for ten seconds and requires its pending bubble
to be visible, guarding against accidentally selecting the demo-chat branch.
The observer
does not wait for acknowledgement: if a bubble appears only after acknowledgement,
the measured send includes that delay and fails the 200 ms budget. This separates
local optimistic rendering from server speed without sending to the user's board.
The fixture and route are absent from Release/TestFlight builds.

`input.sh` runs XCTest and the native observer on the same explicitly selected
Simulator, with parallel destination cloning disabled. It requires the Xcode 27
DTUHID and screen APIs and fails visibly if they are unavailable; it does not fall
back to an internal function timer. Native measurements run on Jarvis, never via
the user's active window, Simulator UI, or hardware keyboard focus. All native
keyboard events target only the selected Simulator's service.

Additional artifacts: `raw-input.json`, per-sample `input-samples.jsonl`, fixture
provenance, glyph templates and unmeasured pending-state screenshots. Raw reports,
logs and the immutable fixture are retained under `raw/<timestamp>-<commit>/` in
the private results directory. Reports record the source commit, host hardware,
OS/Xcode, UTC sample timestamps, fixture workload and measurement boundary.
The local-rendering test has no remote server/provider/region; client location
and ISP are explicitly unknown. Do not report it as WAN or physical-device latency.

The on-demand runner runs the new suite after the existing suites. FEN-936
disables the 04:30 (UTC+8) timer; old `status.txt` reports describe their recorded
commit and measurement window, not current main. Worker exclusion covers the
shared fixture/output paths. Harness
failures now write `FAIL` instead of leaving a stale previous `PASS`.
The native-framework cache key includes `mobile`, shared `internal` packages,
`third_party`, `go.mod` and `go.sum`; changing shared Go code cannot silently
reuse a framework built from an older source snapshot. The archived
`build-provenance.log` records these source trees, the framework digest and tools.

## FEN-679 send-to-screen motion & launch audit

- **Send-to-screen (`ios.return_to_pixel_ms`)**: `ChatView` previously wrapped `sendMessage` in a 250 ms `withAnimation(.easeOut(duration: 0.25))` with `.transition(.asymmetric(insertion: .move(edge: .bottom).combined(with: .opacity), removal: .identity))` plus a 250 ms animated `scrollTo("bottom")`. Because the bubble faded from opacity 0 to 1, compositor pixels did not settle until ~250 ms after dispatch (~332 ms p50 / ~354 ms p95). `ChatView` now uses `MessageEnterMotion` / `MessageEnterModifier` aligned with Grok Bot 1.4.0 and Fennec Desktop (`desktop/src/app/main_channel/enter.rs`): instant scroll to bottom on submit, full opacity (`1.0`) on frame 1 at `+12 pt` vertical offset, rising smoothly to `0 pt` over `240 ms` with `cubic-bezier(0.23, 1, 0.32, 1)` (zero offset under Reduce Motion).
- **Cold start (`ios.cold_start_ms`)**: same-fixture A/B on Jarvis showed no code regression between `0292f119` (p95 3460.1 ms) and `57e7cee2` (p95 3461.4 ms); the ~550 ms increase relative to FEN-655's idle 04:21 run came from Jarvis load. To add real headroom on the startup path, `NotificationSound.prewarmAsync()` moves `AVAudioSession`/`AVAudioPlayer` initialization off `@MainActor`, and `PerfFixtureBoard.load(fromFile:)` serializes unused fixture endpoints, stitches channel pages, and hashes the file lazily instead of synchronously in `AppModel.init()`.
- **Warm start (`ios.warm_start_ms`)**: same-fixture A/B showed `0292f119` (p95 1583.4 ms) and `57e7cee2` (p95 1590.9 ms) were identical. Launch logs showed `app.activate()` + `runningForeground` took ~410 ms while `waitForExistence` slept ~1070 ms before its first accessibility check (the same XCTest polling artifact FEN-655 audited in cold start). `PerfWarmReadyProbe` now records the second display-link tick after returning to `.active` on a loaded home screen, keeping the `app.activate()` start boundary and retaining the old XCTest poll wall time as `ios.warm_start_xctest_wall_ms`. Budgets are unchanged.

## FEN-1093 release-build launch numbers

- `scripts/ios-perf-guard/launch-rounds.sh FIXTURE [ROUNDS] [SIM]` builds Release+`PERF_BENCHMARK` and Debug from the current checkout, runs the launch suite `ROUNDS` times on one dedicated Simulator alternating the two builds, pools samples (median/p95), and records one `GODEBUG=inittrace=1` launch of the release app. Run it on Jarvis through `fennec-terminal build-exec --platform macos --worker shiqis-jarvis --wait 60m -- bash scripts/ios-perf-guard/launch-rounds.sh …`. It shares the guard's `~/.cache/ios-perf-guard/run.lock` and core cache.
- First measurement (2026-12-07 01:25–01:41 UTC+8, Jarvis, dedicated `FennecFEN1093` iPhone 18 Pro / iOS 27.2 Simulator, frozen fixture `8d53b031`, 4 alternating rounds, n=20 per metric and build): Release cold start median 4001 / p95 5190 ms against Debug 4093 / 4210 ms. Release spends about as long before `FennecApp.init` as Debug (median 1966 vs 1993 ms), so `ENABLE_DEBUG_DYLIB` is not where the pre-main time goes. A Time Profiler trace of a plain `simctl` Release launch puts ~1.52 s of the 1.78 s before app code inside the Simulator's `dyld_sim` (`dyld4::prepareSim`: loading 59 dylibs and applying ~82k fixups); static initializers, Go's included, take ~15 ms. `GODEBUG=inittrace=1` in the Simulator sums Go package init to ~10 ms (largest: `gen2brain/webp` 3.1 ms, `modernc.org/libc/honnef.co/go/netdb` 2.3 ms, `internal/board` 1.2 ms), and a c-archive runs it off the main thread. The Simulator's dyld cost is not evidence about a device launch; device numbers are still unknown. Post-login in-app median 579 / p95 661 ms against the XCTest wall's 2095 / 2246 ms.
- `nightly.sh` builds both configurations: the Release launch report is `raw-launch.json` (judged), the Debug one `raw-launch-debug.json` (archived, not judged). Unit and keyboard suites still run on Debug.

## Cached cold start (FEN-1104)

`ios.cold_start_cached_ms` measures launch dispatch to the second display-link
tick of the loaded projects/request-list home, using the same readiness condition
as `ios.cold_start_ms`. A separate, untimed launch reads the frozen fixture through
the fixture board, refreshes the store, and synchronously writes the production
`WorkspaceStore.Cached` JSON to the normal environment-specific cache URL. Preparation
must finish before the measured process starts. The cache contains the project
list and the selected project's cached request page, including pagination fields;
it is not a copy of every response/message in the fixture.

The measured process calls the production `WorkspaceStore.loadCache` synchronously.
It does not parse the fixture or attach a fixture/network backend, so refresh cannot
replace the cached first screen. The probe verifies the prepared and loaded project
count, request count and byte count match, and requires a fresh process marker.
`ios.load_cache_ms` times the synchronous file read plus `JSONDecoder.decode` on
the main thread, before applying the decoded values to the store. Both metrics
carry `_debug_ms` in Debug; only Release + `PERF_BENCHMARK` represents release-code
performance. All additions are compiled out of ordinary Release builds.

The original `ios.cold_start_ms` still includes fixture setup and the asynchronous
fixture board read. It answers a different question and is retained unchanged.
Neither case measures a full real-account sign-in/network refresh. Cached cold
start is **process cold**, with one excluded warmup per case; the operating system's
file cache is not evicted. Simulator results are not device results, and the
display-link endpoint is a rendered-home proxy, not a screenshot pixel assertion.

`launch-rounds.sh FIXTURE [ROUNDS] [SIM]` runs both cases on the same Simulator.
Odd rounds run cached then fixture; even rounds reverse that order. Release/Debug
order also alternates. Each case contributes five samples per round after its
warmup; pooled output includes median and nearest-rank P95 for cached launch and
loadCache, alongside the existing metrics. Reports retain cache counts and case
order in provenance. Use a dedicated Simulator and verify the frozen fixture SHA
before measurement, for example on Jarvis (the runner also checks it stays unchanged
before every suite):

```sh
fennec-terminal build-exec --platform macos --worker shiqis-jarvis --wait 60m -- \
  bash -c 'test "$(shasum -a 256 "$HOME/.cache/fen1097/fixture.json" | cut -d " " -f1)" = 8d53b031d6057fb3401b0ef701fad0d6bfd17baa18ad9b0a9c94785be1f771c3 && bash scripts/ios-perf-guard/launch-rounds.sh "$HOME/.cache/fen1097/fixture.json" 4 FennecFEN1104'
```

Measurement on 2026-12-07, 03:38–04:03 (UTC+8): four alternating rounds,
20 retained samples per metric/configuration, one excluded warmup per case/round.
Jarvis: Apple M4 Pro, 64 GiB, macOS 27.0.1, Xcode 27.2 (27B52), dedicated
`FennecFEN1104` iPhone 18 Pro / iOS 27.2 Simulator
(`7332B6DF-7D91-4058-970E-A5E67B5AEB29`). Hardware/OS came from host queries;
builds, timings and counts came from the runner. Location/provider are unknown;
destination is the local Simulator, with no measured network/cloud-region path.
Device results are unknown.

| Metric | Median (ms) | P95 (ms) |
| --- | ---: | ---: |
| Release cached cold start | 3838.84 | 5495.41 |
| Release loadCache read + decode | 6.40 | 9.11 |
| Release fixture cold start | 4035.86 | 5056.80 |
| Debug cached cold start | 3899.62 | 3992.28 |
| Debug loadCache read + decode | 6.48 | 6.89 |
| Debug fixture cold start | 4108.99 | 4272.87 |

The prepared cache was 30,189 bytes: 3 projects and 24 requests in every report.
Release cached medians by round were 5438.55, 3838.48, 3769.82 and 3724.86 ms;
fixture medians were 4773.58, 4070.07, 3973.94 and 3944.72 ms. High host load
was observed during the first round; its slow samples remain in the pooled P95.
These different input paths and host drift do not establish an optimization gain.
The fixture P95 still exceeds the existing 3500 ms budget; this run did not change
budgets or claim a passing performance guard. Both builds and all eight launch
suite executions passed. The task-owned Simulator was shut down afterward.

The largest Release read/decode sample was 9.43 ms, well below 100 ms. This workload
does not justify changing synchronous cached first-screen display. Continue
measuring pre-app-init and first-frame work, especially on a device, before
prioritizing cache decoding. No production optimization was made here, including
the unmerged FEN-1097 date-parser optimization.

Measured source snapshot: `0b53a08291f61ee84745ef962be449eedaf3cf3d`, based on
`dd9aab14`; the final Swift app/test sources match it. The final runner additionally
checks fixture stability before each suite and creates the probe directory.
Core source hash: `d4c364cb138bbc287e3412d33e33512ac70f7466586e0e4fba12e31509b50ef7`.
Fixture SHA matched the frozen value above before and after the run. Raw reports
and logs remain on Jarvis under
`~/.cache/ios-launch-rounds/0b53a082-da39a3ee/20261207-033608-61648/`;
the eight JSON reports and measured-source patch are also retained in cloud
session `5a11210ed91a9f84052d1a457f48ea8e/fen1104-results/`.

## 3. Thresholds & Regression Policy

Evaluated by `scripts/ios-perf-guard/judge.go`:
- **Budget breach (`budget`)**: fails immediately when a metric's `p95` exceeds its threshold.
- **Sustained regression (`regression`)**: fails when a metric's `median` is `> 20%` slower than the rolling baseline (median of the last 5 good runs) **and** exceeds its noise slack for **two consecutive runs**, reporting the commit range `since..until`.
- **Workload growth (`workload`, FEN-835)**: the nightly fixture is regenerated from the live board, so a regression can come from more data rather than slower code. Before judging, `nightly.sh` asks `judge -dry` for each two-run regression's last good commit (`since`) and measures that commit on the same fixture (results in `raw/<run>/ab-<sha>/`). A regression stays a failure only when the new median is still `> 20%` and over the slack above the old commit's median. Otherwise it is listed under "Workload growth" in `latest.md` (`GROWTH` in the table, `workload_growth=` in `status.txt`) and does not fail the run; the metric's baseline restarts at that run. Budgets are never relaxed: a p95 over budget fails regardless. If the old commit produces no samples, the regression stays a failure with the A/B note.
- **Missing metric (`missing`)**: fails if any expected metric has zero samples.

## 4. On-demand Guard & Result Files

Runs on demand on the cloud computer, executing on Jarvis's dedicated `FennecPerfGuard` iPhone 18 Pro Simulator clone via `scripts/ios-perf-guard/nightly.sh`. FEN-936 disables `ios-perf-guard.timer`; reproducible service/timer definitions and retirement instructions live in `deploy/perf-guard/`.

Results are stored in `~/.fen/ios-perf-guard/` on the cloud computer:
- `status.txt`: single-line summary (`PASS | ...` or `FAIL | ...`) suitable for a Routine monitor.
- `latest.md`: one-line verdict, failure details with commit range, and full median/p95/budget table.
- `latest.json`: machine-readable report (`summary_line`, `run`, `provenance`, `notes`).
- `history.jsonl`: append-only run history for trend & 2-consecutive-run regression detection.
- `runs/<timestamp>.json`: archived full JSON snapshot per run.
- `raw-unit.json` / `raw-launch.json`: latest raw XCTest outputs.
- `fixture.json` / `fixture.sha256`: private retained input for reproducing the latest run. Set `IOS_PERF_GUARD_FIXTURE=/absolute/path/to/fixture.json` to repeat a comparison without reading a changing board. Do not commit real-account fixtures or message contents.
