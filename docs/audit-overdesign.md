# Fennec audit: remaining overdesign and fragile tricks (FEN-935)

Research only. Nothing was deleted or changed. Baseline: `origin/main` at
`9608e09c` (2026-12-04 22:55 UTC+8). Line numbers are approximate.

Scope: Go backend and cloud runtime, owner agent prompts/tools, threadrunner
and board, Desktop (Rust/GPUI), Menubar (Swift + WebView), iOS and
`mobile/`, scripts, CI, build, delivery and install chain.

This audit follows FEN-911 and only lists what is still present. Already done
and not repeated here: Integrations to `.agent/skills` (FEN-915), legacy thread scheduling
(FEN-931), watcher auto-demotion and regex demand mining (FEN-914), zero-risk
dead code (FEN-913), QA code out of release builds (FEN-912). Monitors to
Wakeups (FEN-926) is in progress; its leftovers are listed in #6.

Two kinds of finding:

- **[Overdesign]**: modules, settings, switches, compatibility layers,
  migrations, duplicate implementations or UI entries that users do not
  benefit from, or that the owner agent or skills already cover.
- **[Trick]**: guesses, heuristics, string or regex matching, fixed sleeps
  and timeouts, clock comparisons, implicit conventions, versions pinned in
  several places, special-case branches, hand-synced state.

**USER-VISIBLE** marks items where deleting or fixing changes what a real
Fennec user sees. Those need the user's decision. Everything else is
internal.

Evidence notes:

- `nightly-bisect` history: 8 runs, 15 failures handled, 0 located.
- `Nightly tests`, last 30 runs: 29 started by hand, 20 cancelled, 8 failed,
  1 passed.
- `Static checks` (cron every 15 min): 7 of the last 24 runs failed.
- MacBook delivery: block delta used 89 times, file-delta fallback 4, relay
  fallback 3.

---

## Top 10 by benefit

| # | Item | Kind | Size | User-visible | Risk |
|---|------|------|------|--------------|------|
| 1 | CI on cron instead of push; nightly-bisect never located a failure | Overdesign + Trick | about -2,200 lines, 1 timer | No | Low |
| 2 | Patrol logic that grades itself, plus the "watcher review" meta-watcher | Overdesign + Trick | about -2,000 Go + 750 test lines, plus client cards | **Yes** (logic cards, fewer owner wakes) | Low |
| 3 | Three "agent still working" detectors and two idle clocks | Trick | about -300 lines, one state machine | No (nudge timing shifts slightly) | Medium |
| 4 | Fennec's own prompts recognised by wording; replies deduplicated by text | Trick | about 50 lines | Fixes latent visible bugs | Low |
| 5 | Clients turn the server's English sentences back into categories | Trick | 4 client tables plus Go string checks | No | Low |
| 6 | FEN-926 leftovers: unreachable Monitors/Routines UI | Overdesign | about -4,000 lines | No | Low |
| 7 | iOS notification switches that do nothing | Overdesign | about -200 lines | **Yes** | Low |
| 8 | Fork of `golang.org/x/crypto` frozen at v0.31.0 (Dec 2024) | Trick (security) | -82k vendored lines | **Yes** (+1 round trip on a cold SSH connection) | Low |
| 9 | Two-way credential merge between Mac and cloud decided by token heuristics | Trick | about -1,500 lines | **Yes** (sign-in flow) | Medium-high |
| 10 | iOS CI timeout stack (`long-verify`, `ci-guard`, perl alarm …) | Overdesign + Trick | about -600 to -900 lines | No | Medium |

---

## Items that need the user's decision (user-visible)

| Item | What users would notice |
|------|-------------------------|
| #2 Patrol logic and watcher review | Logic proposal cards stop appearing in the channel (rare). The owner agent wakes less often for "review" (lower token cost). |
| #7 iOS notification switches | Five switches that never worked disappear, or they get wired up for real. |
| #8 x/crypto fork | About one more round trip (~0.2 s) when a new SSH connection is opened. |
| #9 Credential merge | The sign-in flow changes: one side owns each credential. |
| #17 Agent takeover entry wrappers | An agent started by absolute path from a GUI or a non-interactive script is no longer taken over. |
| #24 Desktop shipped but hidden | Either Desktop leaves release builds or it becomes a visible setting. |
| #25 ChatGPT.app interception | `fen chatgpt on` stops working. |
| #27 Frosted modal backdrop | A flat scrim instead of a blur. |
| #30 App Review demo backend | Only Apple's reviewers see a difference; they need a seeded real account. |
| #38 Download cost guard | Users only notice when they are throttled. |
| #44 Mermaid on iOS (FEN-911, still open) | Mermaid blocks show as code. |

---

## Full list, highest benefit first

### 1. CI runs on cron, and nightly-bisect has never located a failure [Overdesign + Trick]
- **Where:**
  - `.github/workflows/static-checks.yml:3`: `cron '*/15'` and `workflow_dispatch` only, no push or PR trigger. It also takes a Jarvis build slot for `desktop-compile`.
  - `scripts/nightly-bisect/` (about 2,200 lines) plus a timer every 10 min.
  - `checks.json` still lists job names from the deleted `ci.yml`.
- **Now:** a failure is noticed up to 15 min later and has to be bisected back to a commit.
- **Why:**
  - Bisect: 8 runs, 0 located.
  - FEN-864: bisect had no passing record to start from.
  - FEN-817, FEN-789.
- **Do:** trigger `static-checks` on push to main. Delete nightly-bisect and its timer. Run `git bisect run` by hand when needed.
- **Impact:** about -2,200 lines and one timer. Not user-visible. Low risk.

### 2. Patrol logic that grades itself, plus the watcher-review meta-watcher [Overdesign + Trick]
- **Where:**
  - `internal/board/watcher_logic.go` (685 lines): `PatrolLogic` versions, rollback, `outcomeSignals`, lessons written to knowledge, logic proposal cards. `StuckAfter` (:103) also lengthens the threshold when the thread title contains certain words.
  - `internal/threadrunner/patrol_outcomes.go:161-195`: `JudgeOutcome` decides whether a nudge "helped" with English and Chinese regexes (`busyWords`, `stuckWords`) over the worker's reply. Words such as "sorry" or "resuming" count as "was stuck".
  - Owner tool actions `outcomes` and `lesson` (`internal/agents/owner/ingestions.go:50,130,221`).
  - Card UI in `desktop/src/app/ingestions/watcher_ledger.rs`, `main_channel/proposal.rs` and `ios/Fennec/Projects/RoutineModels.swift`.
  - `internal/agents/owner/watchreview.go` (938 lines):
    - a `releaseWords` regex (:470) treats a report mentioning deploy-style words as a release;
    - `askedBefore` (:509-604) detects a "repeated question" by Jaccard word overlap of at least 0.5;
    - `isQuestion` looks for a question mark or a few Chinese question words;
    - a 4-hour fallback timer, debounce and settle timers;
    - six `FENNEC_WATCHER_REVIEW_*` environment settings (:82).
- **Why:**
  - The generated `watcher-lessons.md` shows about 10 graded nudges ever.
  - The only logic change (v2, 2026-12-02) came through a card the user approved, and it amounts to two constants: 20 min idle, 60 min while a command runs.
  - The owner already receives thread status events directly.
  - This is the same family of text-guessing that FEN-914 removed (FEN-442 origin; FEN-828 and FEN-845 incidents).
- **Do:** delete both. Hard-code the two thresholds in `patrol.go` and keep the plain thread events.
- **Impact:** about -2,000 Go lines, -750 test lines, plus Rust and Swift card code. **USER-VISIBLE:** logic cards disappear and the owner gets fewer review wakes. Low risk.

### 3. Three "agent still working in the background" detectors and two idle clocks [Trick]
- **Where:**
  - (a) `internal/threadrunner/runner.go:52-89` matches herdr's status text with the regex `^\d+ shells? still running$`.
  - (b) `internal/chatlog/wait.go` `LocalWait` understands Kimi tasks, Claude `ScheduleWakeup` and Codex `task_complete`. `runner.go:351` calls it for Kimi and Claude only; `:417` also includes Codex.
  - (c) `internal/chatlog/background.go` (FEN-927) matches tool output such as `Output is being written to:` and `Process running with session ID`.
- **Two idle clocks:**
  - Runner "stalled": 15 min, or 2 min for Claude only (`runner.go:127-146`).
  - Patrol (`patrol.go:43-60`): stuck after 20/60 min, gone after 5 min, asking after 3 min, ended after 1 or 10 min.
  - The two split the work by herdr status word (`patrol_ended.go:257`).
- **Claude-only patrol log parsing:** `PendingTool`, `RepeatedError`, `SessionAfter` and `LogTurnEnded` only parse Claude's `tool_use` and `tool_result` lines. For Codex, Kimi and Cursor they never fire, and `patrol.go:362` can wrongly tell the owner "No command or background task is running".
- **Why:**
  - FEN-446: an errored session was invisible to both clocks.
  - FEN-777 fixed (b); FEN-927 was the same bug returning because the patrol never used (b).
  - FEN-828: a worker was pushed into a 15-second foreground polling loop.
- **Do:**
  - One `chatlog.Pending(session)` per agent, used by both the runner and the patrol.
  - One runner state machine marks a thread stalled; the patrol only escalates and has no thresholds of its own.
- **Impact:** about -300 lines. Not user-visible; nudge timing changes slightly. Medium risk; the FEN-777 and FEN-927 tests cover it.
- **Status (FEN-937):** detectors merged. `chatlog.Reader.Pending` reads one log pass for the open foreground call (Claude, Codex, Kimi, Antigravity, matched by call ID), background tasks and native waits; `Pending.Until` is the one deadline the runner stalls on and the patrol shows. The runner no longer limits the check to some agents; the patrol no longer uses the Claude-only `PendingTool`. Kept: the herdr status `N shells still running` (herdr-core gives no other "turn over, shells open" bit; per-task records are used for the done-root case), the runner's per-agent stall windows and the patrol's versioned stuck thresholds (changing either would change user-visible timing), and the Claude-only `RepeatedError` / `LogTurnEnded` / `SessionAfter` (herdr `error` covers ended turns for every agent).

### 4. Fennec's own prompts recognised by wording; replies deduplicated by text [Trick]
- **Where:**
  - `internal/board/typed.go:21-29` `SessionInput` treats session input as Fennec's own if it contains `" reply <id> <n> "`, starts with `<fennec-event`, or contains `"[KEY-N · "` together with `" reply resolved|you|failed"`. Otherwise it compares message bodies within a window of -1 to +10 min.
  - `internal/board/runs.go:280,496,562` drops a reply or progress message whose text equals an earlier one.
- **Why:**
  - Shortening the worker prompt (FEN-862) already forced an edit here (`ba25b8a7`).
  - Any future prompt wording change would mirror Fennec's own prompts into the thread as messages from the person, and reopen threads that are in review.
  - A genuine repeated "still waiting on CI" progress line is silently lost.
- **Do:**
  - Record an ID or hash for every delivery Fennec sends and match it exactly; a delivery marker already exists in `image_paste.go`.
  - Give each reply or progress command an idempotency key.
- **Impact:** about 50 lines plus plumbing. Fixes latent user-visible bugs. Low risk.
- **Status (FEN-937):** done. Every `terminal.send` (and a prompt given on the command line) is journalled before it is sent (`board.RecordSent`, `internal/board/sent.go`); the typed-message mirror matches log messages against that journal (`board.SentByFennec`), so prompt wording no longer matters. `thread reply` / `thread progress` carry an idempotency key (`Message.Key`, `FENNEC_IDEMPOTENCY_KEY` to retry one command); identical text from a new command is a new message. The scheduler's recovered-response dedup (`StallWithReport`) is unchanged.

### 5. Clients turn the server's English sentences back into categories [Trick]
- **Where:**
  - **Failure reasons:**
    - `desktop/src/board.rs:325-355` `failure_key`: a `starts_with` table plus `contains(". Sign in from the Fennec app")`.
    - `ios/Fennec/Projects/ProjectModels.swift:~210-235`: the same table.
    - The source sentences are in `internal/board/stop.go`.
  - **Wakeups records:**
    - `ios/.../WakeupsView.swift:562-578` matches "Answered your message", "Self-accepted" and "Filed ".
    - `desktop/src/app/wakeups.rs:878` is the same.
    - `internal/board/wakeups.go` `isNoopAutoSummary` matches five English summaries produced by `internal/agents/owner/wakes.go`.
  - `internal/agents/owner/direct.go:181` checks `strings.Contains(out, " No Mark done for ")`, which is coupled to the message in `tools.go:230`.
  - `magpie.go:503` classifies errors by "quota", "credit" or "auth" substrings.
- **Why:**
  - FEN-910 (`ee032382`): a new failure sentence showed as "stopped unexpectedly".
  - FEN-687 is why the table exists.
  - A heading that happens to contain "direction" becomes a Goal.
- **Do:**
  - The board returns `failure_code`.
  - Wake records get `kind` and `noop` fields.
  - Clients trust `role`.
  - Owner tools return typed errors.
  - Delete all heading and sentence tables. The `check-english` allowlist entries for the Chinese heading parsers (`cmd/check-english/main.go:33,36`) go away too.
- **Impact:** about -250 lines across Go, Rust and Swift. Not user-visible. Low risk.

### 6. FEN-926 leftovers: unreachable UI [Overdesign]
- **Status:** Partially done. Desktop `ingestions.rs` with its window state, qa routes and board client types, and the iOS `RoutinesView`, `RoutineDetailView`, `RoutineIcon` and `ProjectStore.routines()` are removed. The iOS routine models and tests and the owner prompt wording remain.
- **Where:**
  - **Desktop:** `desktop/src/app/ingestions.rs` (2,227 lines). `follow_ingestions` and `ingestions_view` are never called, and `open_ingestion` is only reachable from the QA-only `show()` route. References in `app.rs`, `keyboard.rs:207`, `leaving.rs:116` and `board.rs`. `ingestions.rs:618` sleeps 4 s because "the thread service looks every 3 s".
  - **iOS:** `RoutinesView`, `RoutineDetailView`, `RoutineModels.swift` (510), `RoutineIcon.swift` (84), `ProjectStore.routines()`, `RoutineTests.swift` (335). These have had no entry point since `eae4daee`; `RoutineChannelView` is only used by a DEBUG harness.
  - **Owner prompt:** `internal/agents/owner/prompt.go:31,55,61,66` still tells users they can stop a task "in Monitors details".
- **Do:** delete the code and fix the prompt wording as part of finishing FEN-926. Clean the board data once first.
- **Impact:** about -4,000 lines. Not user-visible. Low risk.

### 7. iOS notification switches that do nothing [Overdesign]
- **Where:** `ios/Fennec/Views/SettingsViews.swift:71-75,128-131,239`.
- **Now:**
  - Settings shows "Notify when" switches for approval, question, finished and request needs you, plus "Message notification sound".
  - Approval, question and finished have never been read since they were added (`cd50b2f3`, 2026-11-17).
  - The other two are read only by `RoutineChannelView` (unreachable, see #6).
  - Push notifications (`PushNotifications.swift`, FEN-830) ignore all of them.
- **Do (user decides):** either delete the five switches, `NotificationPrefs`, `NotificationSound.swift` (145) and `message.wav` and link to iOS system notification settings, or send the preferences to the board's push filter so they work.
- **Impact:** about -200 lines. **USER-VISIBLE.** Low risk.

### 8. `golang.org/x/crypto` fork frozen at v0.31.0 [Trick, security]
- **Where:** `go.mod` `replace golang.org/x/crypto => ./third_party/golang.org/x/crypto`. The fork is 82,188 lines; the 8 `FENNEC PATCH` markers are in `ssh/client_auth.go`. The guard test is `internal/sshpatch`, and the manual upgrade recipe is in `third_party/golang.org/x/crypto/FENNEC.md`.
- **Now:** two client-auth shortcuts save about 0.45 s per new SSH connection at 220 ms latency (FEN-248, `40b09ab1`). Every upgrade means re-copying the release and re-applying the patches by hand.
- **Why:**
  - The fork has not moved since Dec 2024. Fennec runs its own SSH server (`localssh`) and client in every binary, including the iPhone core.
  - Later x/crypto releases fixed SSH issues. Run `govulncheck` to confirm exposure.
  - Connection reuse (sshcarrier and the resident channel) already hides most of the saved round trip.
- **Do:** return to upstream at the latest version and drop the patches, or upstream them.
- **Impact:** -82k vendored lines. **USER-VISIBLE:** about one more round trip on a cold connection only. Low risk.

### 9. Mac/cloud credential merge decided by token heuristics [Trick]
- **Where:**
  - `internal/setup/credential_merge.go` (853 lines): `revokedCodexFolder` around :662 and `newerSameSubscription` around :731.
  - `internal/setup/native_credential_merge.go` (291).
  - `internal/cli/credential_sync.go` (490).
  - `internal/cli/magpie_credential_sync.go` (150) and `internal/setup/magpie_credential_sync.go`.
- **Now:** both machines share one OAuth refresh grant, so the code guesses which copy wins. It:
  - decodes access-token fields (`iat`, `sub`, `chatgpt_account_id`) with a 300 s clock-skew allowance;
  - checks whether a `lapsed` field contains "revoked";
  - renames `auth.json` to `auth.json.revoked`;
  - calls the provider's account endpoint to test a token.
- **Why:** commits `7a076d9e`, `68cd1581`, `e655712a` (one store changed on both sides blocked the whole sync), `60d4e087`, `aa85b189`, `c8254562`, and thread FEN-902.
- **Do (user decides):** give each credential one owner. Either the Mac pushes on change with no merge, or the cloud has its own login. Delete the merge rules.
- **Impact:** about -1,500 lines plus tests. **USER-VISIBLE:** the sign-in flow changes. Medium-high risk.

### 10. iOS CI timeout stack [Overdesign + Trick]
- **Where:** `scripts/check-ios.sh`, `verify-ios.sh`, `long-verify.sh`, `cmd/long-verify` (351 + 222 test lines), `with-ios-simulator.sh`, `cmd/ci-guard` (433 + 244).
- **Now, eight nested layers:**
  1. Job timeout of 180 min.
  2. `ci-guard` session reaper.
  3. Build-pool wait (`FENNEC_DEV_LOCK_TIMEOUT=5400`).
  4. `long-verify --startup 30m --total 40m` around `make ios`.
  5. Seven `long-verify` budgets that regex-parse xcodebuild output.
  6. Xcode per-test allowance of 180 s and watchdog of 240 s.
  7. `perl -e 'alarm 120'` around `go build`.
  8. Signal traps in `with-ios-simulator.sh`.
- **The inner budgets add up to 190 min, longer than the 180-min job.**
- **Why:**
  - FEN-864: two 180 s timeouts fought each other and ended the iOS round with exit 124.
  - FEN-923: `long-verify` sets `Setpgid`, so a cancel never reached xcodebuild. The orphan held the build lock, and the earlier signal-forwarding fix `734abfec` never took effect. `ci-guard` was then added on top.
  - FEN-828.
- **Do:** delete `long-verify`. Rely on xcodebuild's own allowances plus one outer `timeout`. Shrink `ci-guard` to `setsid` plus killing the process group.
- **Impact:** about -600 to -900 lines. Not user-visible. Medium risk; re-test cancellation on Jarvis.

### 11. MacBook delivery: three transfer modes and many process tricks [Overdesign + Trick]
- **Where:** `scripts/deliver-macos-batch.sh` (299), `wait-delivered.sh` (85), `dev-install-wait.sh` (42), `deploy/ci/fennec-macos-delivery.{service,timer}` (every 30 s).
- **Now:** rsync block delta plus zstd (lines ~95-140), then xz file delta (~142-190), then a gzip relay (~191-235).
- **Tricks:**
  - Hard-coded `Shiqis-MacBook-Pro.local` and a `shiqis-jarvis` to `jarvis` rename.
  - `TZ=Asia/Singapore` timestamps.
  - A fixed `sleep 30` "in case the relay dropped" and a `sleep 20` polling loop.
  - Nested timeouts of 1800 / 1500 / 1400 s.
  - The newest tool chosen by `ls -td … | head -1`, i.e. by modification time, not revision.
  - The install result read from the last log line (`INSTALL_OK|SKIP|FAILED`).
  - `dev-install-wait.sh` reports FAILED when `pgrep -f dev-install-mac.sh` finds nothing and the log is 15 s old, which matches any installer on the machine.
  - A leftover `~/.cache/fennec-delivery/failed-reported` from the feature FEN-907 removed.
- **Why:** 12 delivery fix commits in about 30 hours (`d0f985ff`, `a3e636ac`, `5ae30eb9`, `b44e4119`, `57b59050`, `f24d8c7d`, `71c3264f`, `9b7b1346`, `36d287fc` …), plus FEN-847, 855, 859, 863, 868. The fallbacks were used 7 times out of 96.
- **Do:** keep only the block delta. The installer writes a JSON result file. Pick tools by revision.
- **Impact:** about -150 lines. Not user-visible. Low risk.

### 12. Delivery confirmed by scraping agents' terminal screens [Trick]
- **Status (FEN-939):** Retained: the pinned herdr-core already supplies started/turn, but its draft_wait is a human-input timeout, not TUI draft confirmation. Dropping the screen fallback or changing dialog replies can change delivery behavior. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Where:**
  - `internal/agentinput/pending.go` matches Cursor's `┌─ follow-ups ─`, "Plan, search, build anything", its ASCII logo and `ctrl+c to stop`.
  - `kimi_ready.go` parses Kimi's input box and its "Never Ask" / "Ask When Needed" footer.
  - `setup.ZCodeQuotaMessage` looks for error code "1113".
  - `image_paste.go:176-194` uses a 45 s settle window, a 60 s confirm window, a 2 s resubmit delay and up to 10 automatic Enter presses.
  - `internal/threadrunner/question.go:281-400` `TypeAnswer` answers Claude's question dialogs with digits, Tab and Esc keystrokes and 300 ms pauses, waits 6 s, and falls back to a regex over herdr status text (`answer: Q (a · b)`, :37).
- **Why:** commits `0a4563b0`, `726e061f`, `5fff3354`, `76746d8c`, `e94108d9`; thread FEN-153; FEN-933 (a 30 s vs 60 s mismatch, settled at 90 s). Any TUI redesign by a vendor breaks these silently.
- **Do:** rely on herdr-core's send receipt (`started` / `turn`) and move draft detection into herdr-core (`draft_wait`). Answer questions with an ordinary follow-up message, or keep only the transcript path.
- **Impact:** about -550 lines. Not user-visible unless delivery regresses. Medium risk for Cursor and Kimi.

### 13. Daemon restart handover by marker-file age and a drain race [Trick]
- **Status (FEN-939):** Partially implemented: explicit LaunchAgent exit timeout and SIGTERM self-drain replace the current drain RPC, with a pre-drain call only for legacy registrations. Kept markers/client behavior: unconditional connection retries would turn a genuinely absent daemon's prompt failure into a 60-second wait. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Where:**
  - `internal/control/restart.go:32-61`, `control/client.go:30-60`, `cli/control_daemon.go:115-140`, `localssh/drain.go`, `cli/chatgpt_drain.go`.
  - Desktop copy in `desktop/src/control.rs:43-60,78-115`.
  - `scripts/dev-install-mac.sh` writes the same marker.
- **Now:**
  - `<socket>.restarting` counts as fresh if its mtime is within the max age and no more than 5 s in the future.
  - `daemon.drain` gets 55 s, racing launchd's short Background `ExitTimeOut`; old daemons answer `method_not_found` and the code falls through.
  - Clients retry for up to 60 s based on error text plus the marker.
- **Why:** FEN-855, FEN-863 (`de79df43`, `5363953e`), FEN-828 (`346183a5`), `90a1ed5b`, `8f7d9606`. A stale marker can stall the UI for 60 s.
- **Do:** set `ExitTimeOut` explicitly in the LaunchAgent plist and let the old daemon drain itself on SIGTERM. Clients retry on the `daemon_restarting` error code and connect failure only. Delete the marker and the drain RPC.
- **Impact:** about -220 lines. Not user-visible. Medium risk.

### 14. Infra updates itself from `origin/main` on every tick [Trick]
- **Where:**
  - `fennec-macos-delivery.service` `ExecStartPre` checks out `origin/main` every 30 s.
  - `run-macos-batch-cloud.sh` does the same.
  - `nightly-bisect.sh` rebuilds itself.
  - `ci-guard.sh` and `long-verify.sh` run `go build` inside every CI step under `perl alarm 120`.
- **Why:** any push to main immediately changes the delivery, batch and CI tooling, so a bad push can stop the pipeline that would deliver its own fix.
- **Do:** pin the infra checkout to a tag, or install the tool binaries once and update them deliberately.
- **Impact:** small. Not user-visible. Reduces risk.

### 15. Batch controller and build metrics nobody acts on [Overdesign]
- **Where:**
  - `cmd/dev-build-batch` (461 lines: preemption below 30% progress, stagger, estimate).
  - `dev-build-record` (464), `dev-build-metrics` (395, run twice per tick), `dev-build-ready` (112), a timer every 1 min.
  - `run-macos-batch-cloud.sh:21-34` pulls GitHub's activity API and pushes it to Jarvis to measure push-to-installable time (FEN-829). `metrics.json` is read only by perf-guard.
- **Do:** "build `origin/main` if it is newer than the last build, then publish", in about 40 lines of shell.
- **Impact:** about -1,500 lines. Not user-visible. Low risk.

### 16. Settings: derived values, double key names, migrations, six readers [Overdesign]
- **Where (Go):** `internal/cli/control_settings.go:33-184,358-537`.
  - `Magpie` is recomputed from "is Magpie installed" on every load and written back.
  - `MagpieOffAgents` is always cleared since FEN-843 but still read in 16 places, and `setup/zcode.go:230` parses `magpie_off_agents`.
  - `SandboxMode` only mirrors `PermissionMode`.
  - The same setting has two names: `auto_update`/`no_auto_update`, `ssh_nodelay`/`no_ssh_nodelay` (still sent by `developer.js:220`), and `agents_wrapped`/`no_agents_wrapped`.
  - Migrations still run for FEN-171 `fennec_terminal`, FEN-793 `theme_set` and FEN-588 `shareAppearance`.
  - `newDesktopSettings()` is rebuilt in 16 handlers.
  - Six other places parse `settings.json` with their own structs (`telemetry.go:313,522`, `runta/environment.go:121`, `setup/zcode.go:232`, `cli/board_starter.go:32`, `launcher/predictive.go:26`).
- **Where (Desktop):** settings are spread over `settings.json`, `desktop-settings.json`, `desktop-sounds.json`, `desktop-board-state.json`, the legacy `desktop-state.json` and the flag file `channel-inline-thumbnails` (`app_preferences.rs:116-175,252-292`, `local_state.rs`, `internal/cli/desktop_window_settings.go`).
  - Permanent migrations: FEN-378 `rail_default`, FEN-588, FEN-793, FEN-470/489 renames, FEN-298 `MAIN_DRAFT`.
  - `desktop.settings.watch` long-polls for 20 s, retries every 5 s and spins at 200 ms during its own save.
- **Where (Menubar):** language lives in three places: `localStorage` (`locale.js:17-22`), Swift `nativeLanguage`, and the daemon's `settings.language`. The tag mappings disagree (Swift lacks zh-MO and en-GB), and the language list is hard-coded twice (`locale.js:4`, `Fennec.swift:1544`).
- **Do:**
  - Compute derived values when needed; drop `magpie_off_agents`, `sandbox_mode` and the old key names.
  - Delete migrations older than about two months.
  - Use one settings package; Desktop prefs become a `desktop` sub-object; the daemon is the only source of language.
- **Impact:** about -600 lines. Mostly invisible; a one-time reset of Desktop width and sidebar for the few alpha users. Low risk. Note that `AGENTS.md` says `sandbox_mode` is kept for older clients, so check that first.

### 17. Three agent-takeover mechanisms; one rewrites third-party binaries [Overdesign + Trick]
- **Where:** `internal/launcher/entry.go` (462; `installMovedEntry` around :204 hard-links and replaces the user's executables), `entry_versions.go`, `shims.go`, and the `shell_*.go` files, all installed from `internal/cli/terminal_integration.go:146-170`.
- **Why:**
  - `local.go` says "No original binary is replaced", which is false.
  - The entry wrappers broke Claude Code's and Cursor's self-updaters (`a09ffab7`); that fix's own comment says the shims and shell functions cover these agents.
  - Also `fe8141c8`, `1354eefb`.
- **Do (user decides):** delete the entry wrappers, their `takeover.json` entries, `ManagedEntryPaths` and the restore code in `uninstall.go`.
- **Impact:** about -750 lines and -750 test lines. **USER-VISIBLE:** an agent started by absolute path from a GUI or a script is no longer taken over. Low-medium risk.

### 18. Cloud preparation cache behind a hand-bumped schema string and six state files [Trick]
- **Where:** `internal/cli/prepare_checkpoint.go:22-32` (`preparationSchema = "fennec-preparation-v4"`, with a comment saying "Bump when…"). State files: `prepared-runtime.json`, `installed-runtime.json`, `preparation.json`, `preparation-input-digests.json`, `preparation-cache-status.json`, `route-results.json`.
- **Why:**
  - THI-123 (`a0f0098f`): the cache remembered agy as signed out.
  - FEN-902 needed a bump to v4.
  - FEN-560.
- **Do:** derive the fingerprint from the real setup scripts and code, or drop the Mac-side cache and rely on the cloud health check `checkpointHealthScript` already runs.
- **Impact:** about -250 lines. Not user-visible.

### 19. Magpie driven through its private files and human-readable output [Trick]
- **Where:**
  - `internal/setup/magpie_config_write.go` (247) writes Magpie's per-agent config under Magpie's own lock.
  - `local_magpie_model.go:73-100` and `routes.go:22` parse output such as `"<Agent> model <x>"`.
  - `reconcile_routes.go:91` recognises a routing group by the label suffix `"· routing group"`.
  - Magpie is pinned by version in setup (`2697d7ba`, FEN-612).
- **Why:** FEN-765 (`4bb6baaf`). Any Magpie format change breaks this silently.
- **Do:** use one structured interface: a JSON Magpie CLI, or the gateway HTTP API that already serves `/v1/models`.
- **Impact:** about -450 lines. Not user-visible.

### 20. Exact protocol version match plus 26 capability flags [Overdesign]
- **Where:** `internal/terminalstream/transport.go:248` (a frame version mismatch fails the connection), `cmd/fennec-terminal/main.go:774` (exact `--protocol=11`), and 26 `Capability*` constants (`protocol.go:60-118`, `image.go`, `packet.go` …) checked at about 30 call sites.
- **Also:**
  - Desktop falls back for "older clouds" by matching error text: `board.rs:1566-1625` sets `BARE_REFUSED` for 600 s when an error contains "Not found", plus `board.rs:1702-1707,1820` and `app.rs:1315`.
  - `mobile/transcript.go:20` treats the error "expected launch or attach" as "the cloud's `fennec-terminal` is too old". That is actually the generic usage error (`cmd/fennec-terminal/main.go:751`), so any argument mismatch silently switches to the old reader.
  - Similar branches exist in `mobile/board.go:213` and `agents.go:18`.
- **Why:** two version systems at once. Preparation always installs the Mac's own binary on the cloud.
- **Do:** treat capabilities older than about 30 days as always present and delete their fallbacks and the error-text checks.
- **Impact:** about -300 lines. Not user-visible as long as iOS keeps up.

### 21. Build and tool versions pinned implicitly in many places [Trick]
- **Status (FEN-939):** Consolidated the existing Zig 0.16.0 pin in .zig-version and its workflow/script consumers; other toolchain selections remain unchanged. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Zig:** the path `~/.local/opt/zig-aarch64-macos-0.16.0` is hard-coded in `check-macos.sh:47`, `dev-install-mac.sh:76`, `check-owner-telemetry-desktop.sh:5`, `nightly-bisect/probe.go:76` and three times in `desktop-archive-visual.yml`. Only that workflow installs it.
- **Rust:** no `rust-toolchain.toml`.
- **Node:** `'22'` in three workflows vs `22.22.0` in the BYOC Dockerfile.
- **Go:** in `go.mod` and again in the Dockerfile.
- **Xcode:** not pinned; the newest simulator runtime is picked with jq.
- **herdr-core:** still in three places (`core-version`, the submodule tag, the `herdrCoreSums` map); FEN-930 made disagreement fail loudly. `internal/setup/herdr.go:93-95` reads the running version with `sed`, and a newer core on the cloud makes setup exit 69.
- **iOS marketing version:** bumped by hand in 101 commits named "chore(ios): Fennec for iPhone 0.1.N" (14 today). No script creates them, numbers skip, and each bump is a new main head that triggers a batch build.
- **Mac dev version:** `build-macos.sh:13` builds `0.3.$(TZ=Asia/Singapore date +%m%d%H%M)`. It collides within a minute, goes backwards on 1 January, and `CFBundleVersion` is always 1.
- **Do:**
  - `desktop/rust-toolchain.toml` and one versions file for Zig and Node.
  - Parse the herdr version in Go and accept a newer core.
  - The iOS version comes from the packaging script (tag or commit count).
  - Mac dev versions use commit count plus short SHA.
- **Impact:** small. Not user-visible. Removes about 20 noise commits a day.

### 22. Hand-maintained test list skips tests [Trick]
- **Where:** the `Makefile` `check-ui` target lists about 50 `node` invocations by hand. `scripts/tests/wrapped-notes-omit.cjs` and `wrapped-story-export.cjs` (`c0ee40de`, `9d8d0f6f`) are never run. `check-macos.sh platform` also hand-picks tests with `-run` regexes.
- **Do:** loop over `scripts/tests/*.cjs`.
- **Impact:** about -40 lines. It finds a real gap. Zero risk.

### 23. Four or five disk cleaners [Overdesign]
- **Where:**
  - `scripts/macos-disk-guard.sh` (98, launchd every 5 min) is nearly a copy of `macos-build-pool.sh:83-190`. Both use the magic directory `fennec-be42eeedaf` and the launchd copy hard-codes `/Users/shiqi`.
  - `internal/diskguard` plus `cmd/cloud-disk-guard` (about 1,700, every 15 min).
  - `scripts/qa/slotsweep/artifacts.go`.
  - Snapshot pruning in `run-macos-batch.sh:15`.
  - `perf-guard/judge.go:104` sets a budget on the cleaner's own run count.
- **Why:** FEN-668, 800, 848, 851.
- **Do:** one cleaner per machine.
- **Impact:** about -250 lines. Not user-visible.

### 24. Desktop ships in every release but is hidden and off [Overdesign]
- **Where:**
  - `scripts/package-release-macos.sh:91-92` requires `FENNEC_BUILD_DESKTOP=1`, so every release builds and signs the Zig and Ghostty output (`build-macos.sh:118-121`).
  - The runtime switch `fennec_desktop` defaults to off (FEN-320) and is only in the developer dialog (Ctrl plus 5 clicks, `native/macos/UI/developer.js`).
  - A FEN-171 `fennec_terminal` migration remains.
  - The same developer dialog ships in release with endpoint switching and an SSH `TCP_NODELAY` switch. iOS limited its equivalent to TestFlight/DEBUG in FEN-912.
- **Do (user decides):** either build Desktop only for dev/alpha and drop the runtime switch, or make it a real visible setting. Gate the developer dialog behind `FENNEC_QA` and hard-code `NODELAY`.
- **Impact:** a large cut in release build time and bundle size. **USER-VISIBLE** for alpha users. Medium risk.

### 25. ChatGPT.app interception (FEN-911 #7, still present) [Overdesign + Trick]
- **Where:** `internal/cli/chatgpt_*.go` and `internal/runtime/chatgpt_*.go`, about 6,600 lines.
- **Tricks:**
  - A replayed, saved `101` handshake answers before the real server (`chatgpt_handshake.go:12-60`).
  - Startup reads are served from a disk cache (`chatgpt-reads.json`).
  - `launchctl setenv CODEX_APP_SERVER_WS_URL` affects every GUI app.
  - Conversation files are moved on certain RPCs (`runtime/chatgpt_migrate.go:21`).
  - Flaky tests: `c361e05f`, `4f060f9a`.
- **Do (user decides):** delete it after confirming nobody uses `fen chatgpt on`.
- **Impact:** about -6,600 lines. **USER-VISIBLE** for anyone using it.

### 26. Polling loops that never stop [Trick]
- **Menubar:** `native/macos/Fennec.swift:205,961-1140` calls `state.get` every 0.5 s (2 s hidden) and compares sorted JSON bytes. Any change re-runs every render, and the agent list is rebuilt N+2 times (`panel.js:325-330,952-962,2010-2020,1093`). Timers such as `pendingAgentRender` exist only to stop rebuilds cutting off animations. FEN-275 (25% of daemon CPU), FEN-468.
- **Desktop:**
  - `local_state.rs:168`: snapshot diff every 400 ms.
  - `tabs.rs:300`: 100 ms layout tick.
  - `computer.rs:10`: 1 s poll.
  - `wakeups.rs:42`: 3 s tick with `round % 5`.
  - `app_archive.rs:232`: 700 ms poll.
- **iOS:**
  - `ProjectStore.swift:771` loops every 100 ms `while localRequests[key] != nil` with no timeout (negative request numbers are local placeholders by convention); also `:897`, `:950`.
  - `ProjectsView.swift:114,125,86` uses 6 s, 2/5/30 s and 10 s timers.
- **Do:**
  - Push state from the daemon (a `board-watch`-style subscription) with per-section revisions.
  - Per-thread serial task queues on iOS.
- **Impact:** a few hundred lines changed. Not user-visible; lower idle CPU. Medium risk.

### 27. Desktop rendering tricks [Overdesign + Trick]
- **Status (FEN-939):** Removed the five rendering kill switches and their old paths, plus the unused Go notification-sound RPC/player. The live Rust player, shared sound asset, modal appearance and window reveal behavior remain. See [the implementation and skip report](audit-overdesign-fen939.md).
- **`/tmp` kill switches:** `bench.rs:208-247` keeps `old_idle` (12 sites), `no_native`, `no_cull`, `no_cache` and `gpui_caret`. The release stubs return `false`, but each call site still carries the pre-FEN-392/452/464 branch. Delete them (about -150 lines, zero risk).
- **Window show:** `main.rs:~322-400`:
  - calls private `displayLayer:` and `viewDidChangeBackingProperties`;
  - polls `board_ready` every 8 ms for up to 600 ms;
  - sleeps a fixed 40 ms "so images start loading" (`9cf9adeb`);
  - keeps a 60 Hz capture loop that only QA uses.
  - Show the window on the first frame or board-ready event instead.
- **Frosted modal backdrop:** `session_modal.rs:917-960` reads back the whole frame and box-blurs it on the CPU. This is the only reason `render-to-image` is still on in the release `Cargo.toml`. **USER-VISIBLE:** replace with a flat scrim.
- **Core Animation overlay** (`native_motion.rs` 607, `motion_layer.rs` 488): runs alongside GPUI and switches back whenever an overlay opens. FEN-634 (`87fd8351`), FEN-735. Collapse to one path.
- **Notification sound:**
  - `sound.rs` (823 lines of objc2) needs two switches, one of them in a `desktop-sounds.json` with no UI.
  - The Go `desktop.notice.sound` RPC (`internal/desktopactivity/sound.go`) has no callers.
  - FEN-550, 638, 718; `c0e64271`.
  - Keep one implementation.
- **Impact:** about -1,000 lines in total. Mostly invisible.

### 28. Owner telemetry dedupe and latency on the client clock [Trick]
- **Where:** `desktop/src/telemetry.rs:18-63`, copied in iOS `Telemetry.swift`.
- **Now:**
  - In-process `HashSet`s are wiped at 4,096 entries, and a restart re-emits `client_reply_*`.
  - `duration_ms` is the Mac's `now` minus `sent_at_ms`, which is stamped by the daemon, possibly on the cloud (`internal/telemetry/trace.go:25`). Clock skew enters the number.
- **Why:** FEN-846.
- **Do:** emit `displayed` with message and run IDs; the server dedupes and computes latency from its own clock.
- **Impact:** about -100 lines. Better data.

### 29. Small classifiers by error text [Trick]
- **At least five "is this a network error" lists:**
  - `mobile/errors.go:101` (bare `"timeout"` and `"eof"`);
  - `launcher/disconnect.go:50`;
  - `localssh/relay_observation.go:30-36`;
  - `tailnet/computers.go:303-309` and `tailnet/bootstrap.go:107-111`;
  - `cli/control_byoc_job.go:174-196`.
- **Matching other tools' error text:**
  - `cli/board_local_core.go:171` matches herdr's `"no holder"` + `"is not current"` (`6272fff8`, `e53e0aa0`).
  - `internal/installation/seal.go:~274` matches codesign's `"signer"` + `"does not match"`.
- **Three error normalizers in the patrol:** `patrol.go:486`, `patrol_ended.go:74`, `board/fix.go:142`. There is also a seven-phrase `deterministicTurnError` list (`patrol_ended.go:95-114`) and an 80-character prefix match (FEN-612, `2697d7ba`).
- **Do:**
  - One classifier based on error types and exit codes.
  - Ask herdr for structured error codes.
  - One normalizer; drop the phrase list.
- **Impact:** about -200 lines. Fewer wrong retries.

### 30. App Review demo backend in the App Store build [Overdesign]
- **Where:** `ReviewDemo.swift` (149), `ReviewDemoContent.swift` (237), `ProjectStore.swift:1148-1328`, `SessionStore.demo()`, 16 `hasBackend` branches, and `ReviewDemo.enabled` in 8 files.
- **Why:** it drifts from the product; it still uses the project key "THI" and the old queues (`d62142eb`, `1c5d0b36`).
- **Do (user decides):** give reviewers a seeded real account and keep a small DEBUG fixture.
- **Impact:** about -700 lines. **USER-VISIBLE** to Apple's reviewers only. Medium risk.

### 31. Menubar to WebView message passing by hand [Trick]
- **Where:**
  - `Fennec.swift:957`: about 90 `window.<name>(json)` strings sent with `evaluateJavaScript`.
  - `Fennec.swift:1535-1683`: 25 `"prefix:" + JSON` messages decoded with hand-counted `dropFirst(n)`. All 13 counts checked are correct today.
  - `onboarding.js:611-670` and `get-started.js:254-275` replace `window.render*` functions with wrappers. The result depends on the order of deferred script tags, and `?.` calls fail silently.
- **Do:** one `{type, payload}` envelope on the Swift side and a CustomEvent bus in JS.
- **Impact:** medium refactor. Not user-visible.

### 32. Release-components pipeline with an empty manifest [Overdesign]
- **Status (FEN-939):** Removed the component publishing and update/reassembly pipeline. Full ZIP verification/staging remains; older updaters use their existing missing-manifest full-download fallback. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Where:** `cmd/release-components` (403 lines), `internal/updater/components*.go`, `stage_components*.go` (about 1,500 lines). The tool runs in `build-macos.sh:159-164`, `verify-macos-package.sh:60`, `package-release-macos.sh:135-142` and `nightly-release-macos.sh:85`.
- **Why:** this was built to avoid re-downloading `Chromium.app`, which has since left the app. The manifest is always empty (FEN-911 A3; FEN-913 skipped it only because the scripts still reference it).
- **Do:** delete it and keep "missing manifest means full download" for old updaters.
- **Impact:** about -1,900 lines. Not user-visible if that compatibility is kept.

### 33. Two pools of pre-opened SSH channels [Overdesign]
- **Where:** `sshcarrier/session_pool.go:26` (2 idle channels) and `localssh/mac_relay.go:50,569-740` plus `mac_relay_lanes.go` (2 per lane, up to 4 lanes, warmed after 1 s, closed after 1 min).
- **Why:** pooled channels go stale when the Mac daemon restarts. FEN-824 (`b2008f95`), FEN-855, 863, `de3f26ea`, `638e6133`, `c81c3b62`.
- **Do:** keep one pool implementation, or use OpenSSH ControlMaster as `mac_relay_lanes.go:9` already suggests.
- **Impact:** about -400 lines. Possibly one extra round trip on a cold command. Medium risk.

### 34. Wakeups (new) already has three data sources [Overdesign + Trick]
- **Where:** `internal/board/wakeups.go`.
- **Now:**
  - It reads `owner-wakes.jsonl`.
  - It reads a legacy backfill from `owner-usage.jsonl` (:171, :329), deduplicated by timestamps within ±2 s.
  - It reads `owner-activities.json`, written by the new owner `activity` tool.
  - The no-op filter is the string matching in #5.
- **Do:** drop the backfill (it only covers 30 days), add a `noop` flag, and pick one timeline source.
- **Impact:** about -150 lines. Pre-deploy heatmap history disappears.

### 35. Nightly release as a chain of dispatches and polling [Overdesign + Trick]
- **Where:** the cloud `fennec-nightly.timer` (03:00 UTC+8) runs `nightly-release-macos.sh`, which:
  1. dispatches a workflow in a second repo;
  2. finds that run by its `displayTitle` (`sleep 10` × 30);
  3. runs `gh run watch` on it;
  4. uploads the release, dispatches `release-r2`, and polls a redirect (`sleep 15` × 60);
  5. dispatches `nightly-status.yml`, an Ubuntu job that prints text and exits 1 to show red.
- There is no test gate.
- **Do:** one scheduled workflow publishes to R2 directly. Delete `nightly-status.yml` and the cloud timer. Keep the `/download/fennec/nightly` URL.
- **Impact:** about -150 lines. Not user-visible.

### 36. Perf-guard timers outside the repo, failing unattended [Overdesign]
- **Where:**
  - `/etc/systemd/system/perf-guard.timer` and `ios-perf-guard.timer` are installed on the cloud computer but not committed.
  - `~/.fen/perf-guard/latest.md` has reported FAIL (7 checks) since 2026-12-04 04:26 (UTC+8), and nobody has acted on it.
  - perf-guard is about 3,600 lines and ios-perf-guard about 1,700.
  - The cloud computer runs 8 polling timers in total.
- **Do:** commit or stop the units. Run perf guards on demand.
- **Impact:** not user-visible.

### 37. `dev-install-mac.sh` process and output tricks [Trick]
- **Shutdown (:298-313):** `pgrep -f '^/Applications/Fennec.app/…'`, `kill -TERM`, waits 20 × 1 s, then `rm -rf` without SIGKILL.
- **Readiness:**
  - a restart marker file;
  - `fen daemon status | grep <build id>` polled 90 × 2 s;
  - `fen status` parsed with `plutil`, also 90 × 2 s.
- **Signature check:** greps `codesign -dvv` for `Authority=…` against a hard-coded executable list.
- **Keychain password:** kept in a plain file.
- **Why:** FEN-468, 855, 859, 863.
- **Do:** a single `fen` readiness command, and `codesign --verify -R <requirement>`.
- **Impact:** not user-visible.

### 38. Three layers of download-abuse protection [Overdesign]
- **Where:** `scripts/cloudflare-waf.sh` (114), `website/deploy/cost-guard.js` (228), the `DownloadLimiter` and `UsageMeter` Durable Objects and the `DOWNLOAD_GUARD` KV namespace (FEN-849, FEN-876).
- **Tricks:**
  - `worker.toml`'s `run_worker_first` list duplicates the routes in `worker.js:248-265`, so they must be kept in sync by hand.
  - `UNLIMITED_IPS` is a hard-coded address.
  - Marketing deploys run `go run ../cmd/export-website-ui` and redeploy the push and SSH gateways too.
- **Do (user decides):** keep the WAF rule; drop the cost guard.
- **Impact:** about -300 lines. Only noticed when throttled.

### 39. Data migrations that run on every start [Overdesign]
- **Status (FEN-939):** Removed the unread FixRootAfter constant. Kept board migrations because clean state cannot be established for all users and offline peers. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Where:**
  - `internal/board/tags_removed.go` (94, FEN-326) runs at every runner start (`runner.go:183`) and takes the board lock on every request file.
  - `migrateGoal` (GOAL.md → AGENDA.md, `knowledge_edit.go:141-210`).
  - `FixRootAfter` (`fix.go:139`) is "kept for compatibility" and never read.
- **Do:** confirm the boards are clean, then delete.
- **Impact:** about -150 lines. Faster start.

### 40. Dead code that still runs or ships [Overdesign]
- **Status (FEN-939):** Removed the dead exact-version agent installer, unsupported-distribution branch and write-only cloud manifest. Retained development-binary patching, the exposed serve preview and historical iOS password-form rendering. See [the implementation and skip report](audit-overdesign-fen939.md).
- **Dead agent install path:** `internal/setup/install.go:17-36,184-241`. `InstallAgents` has no caller outside tests, so `AgentInstallScript`, its zcode `0.18.0` pin and the opencode rename are dead. `ErrAgentDistributionUnsupported` is never returned on the live path.
- **Manifest nothing reads:** `SyncAgentManifest` writes `~/.config/fennec/agents.json` on the cloud during every preparation (`prepare_runtime.go:363`).
- **`fen serve` stub:** `internal/handoff`, `internal/daemon/server.go:26` and `fen serve` (`cli/cli.go:431`) always return "scaffold" / "not-connected".
- **iOS password forms:** `MessageFormView` `SecureField`, `ProjectStore.submitForm:256-268` and `mobile/forms.go` cannot be reached, because `formvault.ClientPublicKey` is empty.
- **Unnecessary binary patch path:** `internal/setup/terminal_binary.go:138-175` plus `terminal_patch.go` keep a patch path, although R2 downloads already cover releases.
- **Do:** delete all of it.
- **Impact:** about -800 lines and one fewer remote command per preparation. Zero risk.

### 41. Traffic budget assumes a 4 Mbps link and probes Cloudflare hourly [Trick]
- **Where:** `internal/traffic/capacity.go:33-38`: an hourly 128 KiB upload to `speed.cloudflare.com/__up`, capped at `4_000_000/8*9/10`.
- **Why:** about 14 tuning commits (`ad8c138a`, `e56fc217`, `9553de0c`, `a7c9acff`, `471ef70d` "keep experimental after mixed WAN results").
- **Do:** delete the probe, together with `trafficbroker` (FEN-911).
- **Impact:** about -300 lines (more with trafficbroker). Not user-visible.

### 42. Update verification re-hashes the whole app around codesign [Overdesign]
- **Where:** `internal/installation/seal.go` (311) records hash, inode, mode and `com.apple.cs.*` attributes for every file before and after `codesign`. `verifyTreeSettled` retries 250 ms → 2 s while macOS changes files.
- **Why:** `5d783b34`, `6fcc9c42`, `7e424cc3`, `b8e7aeb2`.
- **Do:** `codesign --verify --strict -R '<designated requirement>'` on the staged copy, then rename it into place.
- **Impact:** about -300 lines. Not user-visible.

### 43. Personal hosts and paths in the product repo [Trick]
- **Where:** `shiqis-jarvis` in 8 places, `Shiqis-MacBook-Pro.local` in 3 scripts, `/Users/shiqi`, and `TZ=Asia/Singapore` in more than 6 scripts. Also the test-slot lease heuristics in `scripts/qa/test-slot.sh` (765) and `slotsweep` (~500): a `STALE_AFTER` heartbeat, and "booting" inferred from a missing `meta.env` (FEN-681).
- **Do:** one project config file. Leases with a TTL, or disposable VMs.
- **Impact:** not user-visible.

### 44. Still open from FEN-911 (unchanged since that report)
These are still in the tree at `9608e09c`. Sizes were re-measured; the FEN-911 rationale still applies.

| Item | Current size |
|------|--------------|
| `cua/` (separate product, separate go.mod) | 102,760 lines |
| `internal/wrapped` (Your Year with Agents) | 21,788 lines + 4.2 MB assets |
| `internal/predict` + `predictstats` + `cmd/record-composer` (6 TUI scrapers) | 9,901 lines |
| `trafficbroker` + `commandstream` + `sshcarrier` | 4,290 lines |
| `hookbridge` + `cmuxhooks` (one plugin) | 2,223 lines |
| `formvault` (key compiled empty) | 836 lines |
| `discord`/`notion`/`email`/`linear` packages still compiled into `fennec-terminal` | 13,753 lines |
| iOS `mermaid.min.js` (**USER-VISIBLE**) | 5.5 MB |
| `cmd/dmg-layout` (hand-written `.DS_Store`) | 601 lines |

---

## Suggested order

1. **Zero-risk deletions, no user decision needed:** #1, #6, #22, #40, #39, the kill switches in #27, #32, #15, #23. About 12k lines.
2. **Replace guesses with explicit signals:** #4, #5, #3, #13, #12, #20, #29. These touch the bugs that keep coming back.
3. **Toolchain and pipeline hygiene:** #21, #14, #11, #10, #35, #36, #37.
4. **User decisions:** #2, #7, #8, #9, #17, #24, #25, #30, #38 and the FEN-911 items in #44.
