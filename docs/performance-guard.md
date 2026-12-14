# Performance guard (FEN-600, FEN-648, FEN-669)

Two automated guards keep Fennec Desktop, Menubar, cloud board, and Mac→cloud
network operations fast.

**On every push (CI, Linux):** `make test-board-performance` times the cloud
board operations behind project listing, channel paging, thread list & detail,
sending + long-poll wake, Mark done status changes, and Monitors on a
synthetic board sized like a real account (30 projects, 500-message channel with
~1.7 KB messages, 300 threads). Any median or worst time over budget fails CI.

**On demand (cloud computer; timer disabled by FEN-936):**
Unit definitions and retirement instructions live in `deploy/perf-guard/`.
The historical reports are retained and are not a current health signal.
`scripts/perf-guard/nightly.sh` measures `origin/main` end to end and appends to
history. It needs no interactive account and wakes no owner agent.

1. **Cloud-local board (`board.*`)**, on a copy of the live board. Posts and
   status toggles run only against the copy; the live board is never written.
2. **Desktop UI (`desktop.*`)**, on Jarvis in a separate background Desktop
   process using an isolated channel cache and a preview fixture generated from
   the board copy (real project count, channel lengths, threads, and a synthetic
   pending form message, with no network). Sends hold the board reply for 3 s so
   optimistic bubbles must appear without waiting.
3. **Menubar UI (`menubar.*`)**, on Jarvis in an isolated background
   non-activating `NSPanel` + `WKWebView` (`FENNEC_MENUBAR_BENCH`), measuring
   cold load and repeated popup open-to-interactive without stealing focus or
   touching the running daemon.
4. **Mac local & Mac → cloud network (`mac.*`)**, when the Mac is online.
   Separates local daemon replica reads (`mac.local_daemon_ms`) from Mac→cloud
   TTFB (`mac.ttfb_ms`), network RTT (`mac.network_rtt_ms`), and per-operation
   round trips over the resident stream (`project_list`, `channel_head`,
   `channel_page`, `older_page`, `thread_list`, `thread_detail`, `routines`,
   and safe 404 write probes for `send` and `mark_done`).
   Each read is the one the Desktop makes over the cloud link: `thread_list`
   is the project's first `/requests/index` page (FEN-665; the whole
   `/requests` list, ~1 MB on a busy project, is read from the Mac's replica,
   and over the link took ~5.5 s), `channel_page` the bare `last/30` page.
   Cloud egress is paced (bulk ~96 KB/s), so a Mac→cloud read costs about
   one round trip plus its gzipped size at that rate: keep payloads small.
5. **System keyboard to compositor pixels**, in an exclusively leased Tart VM
   on Jarvis. `vm-input.sh` installs the same signed build in the disposable
   guest, prepares its main composer, and injects RFB key-down/key-up events
   through Virtualization.Framework's virtual keyboard. It never activates or
   types into a host window. The guest is released even on failure. Both VMs are
   shared with agents' `fennec-test-slot` runs. It acquires with `--priority`:
   while it waits, no new agent lease may take either VM, so it gets the next
   one to free up. Stale holders (thread session ended, or no heartbeat for
   2 h) are reclaimed and logged (see `scripts/qa/README.md`). It still gives
   up after `PERF_INPUT_SLOT_TIMEOUT` (default 3600 s) (FEN-681).

6. **Cloud browser in a message (`computer.local_*`, `mac.computer_*`)**
   (FEN-708). `scripts/computer-latency` starts its own TigerVNC + Chrome
   session (separate profile, synthetic page; the person's shared browser is
   never touched) behind the real computer service, presses keys and clicks,
   and waits for the end of the framebuffer update whose decoded pixels show
   the change. Every night it runs on the cloud computer with no network
   (`computer.local_key_to_pixels_ms` p95 100 ms,
   `computer.local_click_to_pixels_ms` 150 ms), and when the Mac is online it
   runs there over its own SSH connection and resident stream, through the
   shared traffic broker while agents use the egress
   (`mac.computer_key_to_pixels_ms` 600 ms,
   `mac.computer_click_to_pixels_ms` 1000 ms). By hand, from a Mac:
   `computer-latency -remote <linux build on the cloud> -samples type:30,click:20 -out r.json`;
   `-upload N` adds bulk uploads, and the report splits every sample into
   uplink, render, encode, service and downlink stages.

## First visits and system input (FEN-669)

The original `open_cold` clears in-memory channel state after already visiting
the channel. Although preview runs use an empty isolated disk cache and skip
disk writes, it does not prove a first visit to a previously unseen channel.
`open_first` instead opens ten distinct fixture project IDs, each exactly once.
They share the real channel workload through the fixture's server responses,
but have no current, kept, or on-disk channel state. The action refuses a cache
hit. The fixture aliases exist only in the private runner fixture, deleted
afterward. Its 300 ms p95 budget matches the existing cold-channel budget;
the boundary remains action dispatch to visible-row CPU paint, not WAN fetch.
Nightly invokes `desktop -only open_first` in a separate process and report,
so these extra sidebar projects cannot change the original 41 workloads.

`desktop.system_input_to_pixels_ms` starts the host monotonic clock immediately
before the RFB key-down write and ends when the received guest compositor
framebuffer matches the new glyph. A preparation command focuses the real
composer and seeds `i`; calibration and all measured `m` and BackSpace events
go through the VM keyboard, never `set_value` or application event dispatch.
Preparation activates only the guest application and then stops the synthetic
background frame driver before timing; input uses the normal display path.
The VM receives a fixed additional 30-second settling period before samples.
Calibration compares settled `i`/`im` images, excludes changing pixels such as
the caret, and requires a two-dimensional glyph. Each of 50 samples first
observes the reset pixels, preventing stale typed frames from passing. A
missing glyph, failed reset, partial run, or unavailable VM fails closed.

The report includes every sample, p50/p95/worst, capture round-trip samples,
glyph pixel count, before/after composer crops, source, host/guest OS and
hardware, host load, Tart version, UTC timestamp, and the exact boundary.
Location/provider are explicitly unknown; transport is local host loopback,
with no cloud server. This is a virtual keyboard-to-observed-compositor
measurement, **not hardware key-switch-to-photon latency**: it includes guest
input, rendering, composition and VNC capture/transport, and excludes keyboard
electronics and physical display scanout. Capture cost is not subtracted.
One authenticated loopback RFB connection carries keys and pixel updates;
connection setup is outside the per-key measurement.
It must not be compared directly with CPU-paint-only or real-device numbers.

The p95 ceiling is **100 ms**, using Google's RAIL input-to-paint response goal
(`https://web.dev/articles/rail`, Response section: tap-to-paint under 100 ms).
This is an end-to-end responsiveness ceiling, not a claim that 100 ms typing
is ideal or a measured Grok Bot result. The existing two-consecutive-run
20% median regression guard also applies, with 10 ms noise slack. Both new
metrics are required, increasing the existing suite from 41 to 43 checks;
the same `latest.md` and failure Monitor handle regressions and missing data.

iOS's existing 29 checks do not claim hardware input-to-presentation coverage.
This probe targets the macOS virtual keyboard/compositor; it does not relabel
XCUITest `typeText` return time or SwiftUI layout callbacks as displayed pixels.
The Tart base has no Xcode/iOS simulator, so iOS physical-input coverage remains
outside this run rather than contributing a misleading baseline.

## Mac stability (`mac.offline_*`) and large boards (FEN-836)

When the Mac is online, `perf-guard stability -ssh <mac>` reads the daemon's
`board sync failing/recovered` lines for the trailing 24 h and reports
unexpected offline episodes (budget 10), the longest one (30 s) and the p95
recovery time (15 s). Restarts for an installation are excluded. Logs before
FEN-879 say `queue sync` instead of `board sync`; both are read (FEN-953). The daemon
stamps its log in the Mac's local time, so the probe reads the Mac's offset
(`date +%z`) with the logs; before FEN-836 it used the cloud's UTC, which
moved the window 8 hours into the past on a UTC+8 Mac. A relay fix shows up
here only once the 24 h window no longer reaches back before its install.
`-window 2h` checks the recent hours by hand.

Thread detail and Mark done must stay fast as the account grows (FEN-836, on
633 threads and a 26 MB, 61,000-event `replica.json`): a thread's links come
from per-file request and mention caches, so a write no longer makes the next
detail read rescan every request (90 → 5 ms), and the journal keeps the
encoding of events it already saved, so a write encodes only its new events
(Mark done 130 → 43 ms median).

Agent commands on the cloud computer (`fennec-terminal thread …`,
`board-call`) are each a new process without those in-memory caches.
`make bench-board-cli` times them on a board of that size; see
[agent board commands](benchmarks/agent-board-commands.md).

## Daemon and board load, cached-launch flash (FEN-1087)

Two on-demand checks for release comparisons; neither runs in CI.

**Daemon and board load** (`scripts/perf-guard/daemon-load.sh <base> <rev> <out>`).
Three processes as in production: the test process repeats the Desktop
window's always-on loops (`follow_main_heads`, the open channel's held read,
the local `board.wait`), a child runs the daemon's real control socket and
`installBoard` handlers with a signed-in, replicating board, and a grandchild
is the cloud side: a `terminalstream` server whose board socket is the real
board handler. Seven synthetic projects of 40 messages. It counts calls into
the daemon and requests reaching the board by route, and each process's CPU
time over a quiet window (default 300 s) and the 60 s after one send. The
loops are the same code on every revision, so differences come from the
daemon and board under test. Excludes WAN, rendering and the Desktop's other
control calls (sessions, account). Both revisions run at once each round, so
they share the machine. The test (`internal/cli/daemon_board_load_test.go`) is
copied onto each revision; without `FENNEC_DAEMON_LOAD_OUT` it skips.

**Cached-launch flash** (`desktop/src/app/main_channel/startup_flash_tests.rs`,
part of the Desktop test suite). The window starts from the on-disk project
list and channel cache (FEN-1084, FEN-582); then the daemon's list and the
channel's first network page arrive through the real channel loop. Each step
draws a frame and records the skeletons, project ids and on-screen message
rows (with their y). It fails when a later frame paints a skeleton, replays
the fade-in or rise, changes the project list, or moves or drops an on-screen
row. With `FENNEC_STARTUP_FLASH_OUT=<dir>` it writes each case's frames as
JSON. Rows off screen are not compared: the list culls them differently from
frame to frame. It is a gpui frame record, not a screen recording: OS
compositing and the first frame's timing against the disk read are outside it.

## Pass / fail rules

- **Threshold (p95):** any metric whose `p95` exceeds its budget fails
  immediately (`kind: "budget"`). Budgets are absolute and are never relaxed or
  waived by data changes.
- **Regression (median, 2 consecutive runs, same-fixture verified):** if a
  metric's median is more than **20%** (+ noise slack) slower than the median
  of the last five clean runs:
  - 1st consecutive slow run: recorded in `warnings` (`regression_pending`).
  - 2nd consecutive slow run: before failing, `nightly.sh` runs `perf-guard
    candidates` to identify the candidate metrics and re-measures them on the
    last clean baseline commit (or the parent commit when no clean baseline
    exists) against the **exact same fixture** (`-compare-source` / `-compare`).
    - If the current commit is still >20% (+ slack) slower than the baseline
      commit on the same fixture (or no matched-fixture comparison is
      available), the run fails (`kind: "regression"`) and names the commit
      range `since..until` plus the same-fixture baseline reading.
    - If the baseline commit is equally slow on the same fixture, the slowdown
      came from account data growth rather than a code change: it is recorded
      under `data_changes` (`kind: "data_change"`, `DATA CHANGE` in
      `latest.md`) and does **not** fail the run or file an automatic
      regression request.
- **Missing required metric:** any missing `desktop.*`, `menubar.*`, or
  `board.*` metric fails (`kind: "missing"`). `mac.*` metrics are skipped when
  the Mac is offline.

## Results location and format (for Monitors)

Results are stored on the cloud computer in `~/.fen/perf-guard/`:

- `latest.md`:
  - **Line 1** is a single-line status summary for automated monitoring:
    - `STATUS: PASS | commit=<sha8> | 0 failed | <N> checks`
    - `STATUS: FAIL | commit=<sha8> | <K> failed: <metric1>, <metric2>`
  - Followed by failure/warning/data-change bullets (metric, ms,
    budget/baseline, `slow since <good>..<bad>`, or matched-fixture comparison)
    and a full Markdown table (`Check | Category | Median | p95 | Worst |
    Budget | Status`).
- `latest.json`: machine-readable JSON with top-level `"status_line"`, `"run"`
  (`passed`, `status_line`, `medians`, `p95`, `worst`, `counts`, `failed[]`,
  `warnings[]`, `data_changes[]`, `skipped[]`), `"provenance"`, and `"notes"`.
- `history.jsonl`: append-only JSONL, one `Run` object per execution.
- `runs/<timestamp>.json`: immutable per-run JSON snapshots.
- `raw-board.json`, `raw-desktop.json`, `raw-first-visit.json`, `raw-input.json`, `raw-menubar.json`, `raw-mac.json`:
  latest raw component reports with full sample arrays and provenance.
- Systemd journal: `journalctl -u perf-guard`.

## Running manually

Desktop and iOS request Monitors with
`/ingestions?include_retired=1&view=summary` (FEN-854). This opt-in view
contains row identity, health, descriptions, icons, connection state and
catch IDs for the existing activity pulse. It omits scripts, run/probe
details, event bodies and ledger data. The unchanged default list preserves
older clients. `/ingestions/{name}` adds an optional `face` containing that
Monitor's implementation; clients retain their listed face when talking to
an older server. Existing detail skeletons remain visible until the read
finishes.

For payload comparisons, `perf-guard board` includes `routines_payloads`
for both list views on the same board copy: JSON bytes and gzip bytes at
the server's BestSpeed compression level. `perf-guard mac` defaults to the
summary view, and accepts `-routines-view legacy` for an interleaved control
run. Its `payloads` report counts uncompressed control-socket response bytes
(including the RPC envelope) and flags whether a script field is present.
Do not compare those counts directly with HTTP body sizes. Pass `-source`
only after verifying the serving cloud binary; deploying a client alone
does not upgrade an existing resident stream's board handler.

Run at least three rounds of each view with the same project and sample
count, recording client/server versions, location, provider, region/zone
(or explicitly unknown), concurrent load and measurement time alongside
the raw reports. A summary response that still contains scripts means the
cloud handler has not been upgraded. Compare the other Mac metrics from
the same runs; unrelated UI budgets still belong to the full nightly run.

```sh
go build -o /tmp/perf-guard ./scripts/perf-guard
/tmp/perf-guard fixture -home <copy> -out fixture.json
/tmp/perf-guard board -home <copy> -out board.json -source <sha>
/tmp/perf-guard desktop -binary .../fennec-desktop -fixture fixture.json -dir /tmp/pg -out desktop.json -source <sha>
/tmp/perf-guard desktop -binary .../fennec-desktop -fixture fixture.json -dir /tmp/pg-first -out first-visit.json -source <sha> -only open_first
bash scripts/perf-guard/vm-input.sh /absolute/Fennec.app /absolute/fixture.json /absolute/perf-guard <sha> /absolute/input.json
FENNEC_MENUBAR_BENCH=/tmp/menubar.json FENNEC_MENUBAR_BENCH_SOURCE=<sha> .../Fennec.app/Contents/MacOS/Fennec
/tmp/perf-guard mac -ssh Shiqis-MacBook-Pro.local -project <id> -out mac.json
/tmp/perf-guard judge -results ~/.fen/perf-guard -source <sha> board.json desktop.json first-visit.json input.json menubar.json mac.json
```
