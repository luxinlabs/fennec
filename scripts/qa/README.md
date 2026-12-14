# Persistent authenticated inspection on Jarvis

FEN-686 separates fresh-install tests from authenticated UX inspection. Inspections
run on demand through the project skill `.agent/skills/fennec-patrol` (FEN-964); the
hourly `daily-e2e-ux` monitor was retired on 2026-12-04 (#4143) and must not be
recreated.

## Test and user isolation (FEN-697)

All tests, inspections, and QA harnesses must stay strictly isolated from the
user's daily production environment:

- **Independent machine**: run tests only on dedicated test machines (Jarvis
  Tart VMs `vm1`/`vm2`/`fennec-patrol`, `fennecqa`, or an isolated CI/sandbox
  machine). Never touch the user's MacBook windows, settings, or sessions.
- **Independent account and cloud computer**: authenticated tests and
  inspections must use a dedicated test account and an independent cloud
  computer (such as `FENNEC_PURPOSE=isolated-v1` on Integration with sandbox
  billing, or a separate test account's cloud computer). Never log a test VM,
  Grok Bot sandbox, or Lima VM into the user's production account and shared
  cloud computer (`shared-v1`).
- **Routing and primary-device guard**: `fennec-test-slot` automatically creates
  `~/.config/fennec/test-mode` and sets `FENNEC_TEST_MODE=1` in test VMs. With
  that marker or env var set, the daemon never writes `board/routing.json` or
  claims primary local scheduler ownership. In addition, non-primary peers
  cannot modify `routing.json`, and the cloud board's `Store.Sync` rejects
  `routing.json` mutations from any non-owner device or replica.

## Slot leases: heartbeat, reclaim, priority (FEN-681)

A lease that nobody uses any more is taken back automatically. A holder is
stale when either is true:

- **Its thread's session is no longer running.** Jarvis cannot read the board,
  so `scripts/qa/slotsweep` checks this on the cloud computer every 5 minutes
  (`fennec-test-slot-sweep.timer`). It reads each `FEN-<n>` holder's thread
  with `fennec-terminal thread read`. Only runs in state `running` or `asking`
  count as alive, and a failed lookup never reclaims. It then reclaims that
  exact lease (`reclaim <slot> --holder --acquired --reason`).
- **No heartbeat for 2 h** (`FENNEC_TEST_SLOT_STALE_AFTER`). Every command that
  uses a slot renews it (`ssh`, `scp-*`, `copy-app`, `open-app`, `screenshot`,
  input, `info`). If you hold a slot for longer without those commands, run
  `fennec-test-slot heartbeat <slot> --holder FEN-<n>`. It fails once the slot
  is no longer yours. A lease whose Tart VM process exited is stale too.
  Every `acquire` and the sweeper's `reclaim-stale` apply this rule.

Each reclaim stops the VM like `release` does (the patrol VM's disk is kept)
and appends one line to `~/.local/state/fennec-test-slots/reclaim.log`: the
time, the slot, the holder, the reason, how long it held the slot, and when
its last heartbeat was. `status` shows each lease's heartbeat age and the last
five reclaims. Live holders are never reclaimed.

The nightly perf-guard (`scripts/perf-guard/vm-input.sh`) acquires with
`--priority`. While it waits, no other acquire may take `vm1`/`vm2`; agents
get "a priority request (nightly perf-guard) is waiting" and should retry
later. The `jarvis` slot stays available. Its `--timeout` (1 h) is the
fallback, and a waiter that dies blocks nobody.

Install the sweeper once on the cloud computer:

    git -C ~/repos/runta-dev/fennec worktree add --detach ../fennec-slot-sweep origin/main
    cp scripts/qa/fennec-test-slot-sweep.{service,timer} /etc/systemd/system/
    systemctl daemon-reload && systemctl enable --now fennec-test-slot-sweep.timer

## Worker setup

Install `test-slot.sh` as `~/.local/bin/fennec-test-slot` and build the VNC
helper as `~/.local/bin/fennec-vm-vnc` on Jarvis
(`go build -o ~/.local/bin/fennec-vm-vnc ./scripts/qa/vmvnc`). Keys over Tart VNC (`key <slot> <combo>`):
`Alt_L` is Command, `Meta_L`/`Option` is Option; the server drops Page Up/Down,
Home and End, so `key` posts combos with those inside the guest as CGEvents
(FEN-1090). It retains
the existing vm1/vm2/jarvis leases and never adds a third running VM. Acquire
with `--holder FEN-<request> --slot vm --persistent [--timeout <sec>]`; it waits up to
`--timeout` for another holder's patrol lease. Inspect the returned SLOT.
Only one persistent lease can exist. A busy slot is not an authentication failure.

The fixed VM `fennec-patrol` is cloned from the signed-out `fennec-base` once.
All subsequent leases boot that same disk; release shuts it down without deleting
it. Keep its login keychain and user profile. Do not snapshot/clone an authenticated
disk, restore an old token, copy credentials, reset it, or run sign-out tests there.
Give the guest the computer name `Fennec Patrol QA`. Do not join Tailscale or change
the account's primary worker. Use an independent test account and an independent
cloud computer (never the user's production `shared-v1` cloud computer), and
keep `~/.config/fennec/test-mode` present so the guest can never publish shared
routing or claim primary execution.

### Host key unavailable after reboot (FEN-976)

Read-only SSH investigation, 2026-12-05 08:52–08:55 (UTC+8): Jarvis runs
macOS 27.0.1 (26A434), arm64, Tart 2.42.0. Boot time: 00:46:55 (UTC+8).
`who` is empty, `/dev/console` belongs to root, and the user's GUI launchd
domain is absent. FileVault is already off; `autoLoginUser` is absent.

Existing `~/.local/state/fennec-test-slots/vm1.tart.log` error chain:

```text
VZErrorDomain Code=-9 "The virtual machine encountered a security error."
NSLocalizedFailure=Unable to access security information.
NSPOSIXErrorDomain Code=22 "Invalid argument"
NSLocalizedFailureReason=Failed to get current host key.
NSLocalizedFailureReason=Failed to create new HostKey.
```

Unified logs for `com.apple.Virtualization.VirtualMachine` at 05:19:21
(UTC+8) identify Secure Enclave operations (key identifiers omitted):

```text
SecKeyCreateSignature failed: NSOSStatusErrorDomain Code=-25308
unable to sign digest; AKSError=-536870174
SecKeyCreateRandomKey_ios failed: NSOSStatusErrorDomain Code=-25308
Failed to generate keypair; errSecInteractionNotAllowed
Interaction is not allowed with the Security Server.
```

`security show-keychain-info ~/Library/Keychains/login.keychain-db` also
returns `User interaction is not allowed.` Signing fails before replacement
HostKey creation. This identifies Apple's virtual-platform host identity
path; the private framework does not expose the exact keychain item label.
No credential contents were read. This does not establish that replacing a
particular keychain item would fix boot.

The on-demand `.agent/skills/fennec-patrol` skill uses
`~/.local/bin/fennec-test-slot acquire --persistent`, which launches
`nohup tart run --vnc-experimental --no-graphics --no-audio fennec-patrol`
(`--no-graphics` keeps Tart from opening a Screen Sharing window that `tart stop`
leaves behind, FEN-1261). Disposable slots
first clone local `fennec-base`. Storage is local
`~/.tart/vms/<name>/{config.json,disk.img,nvram.bin}`; `tart list` works.
Tart 2.42.0 `Run.swift` opens `VMStorageLocal`; `VM.swift` calls
`VZVirtualMachine.start`. Default NAT is used, not Softnet. VNC already
suppresses the local VM window. Registry passwords (`Tart Credentials` in
`KeychainCredentialsProvider`) are a separate path, not the failing operation.
`fennec-patrol-record` / `fennec-patrol-pass-rate` only call the metrics binary;
the guest health helper runs after boot. None unlocks the host keychain.

The [Tart 2.42.0 headless FAQ](https://github.com/openai/tart/blob/2.42.0/docs/faq.md#headless-machines)
describes an unlocked login-keychain requirement from macOS 15 onward, with
terminal unlocking as an alternative to graphical login. Thus the installed
script's console-login-only hint is too strong. Also see
[upstream issue 1137](https://github.com/openai/tart/issues/1137) and
[versioned sources](https://github.com/openai/tart/tree/2.42.0/Sources/tart).

| Option | Security and effectiveness | Decision |
| --- | --- | --- |
| Interactive SSH unlock of existing login keychain | Upstream-supported, no desktop login or saved password; still needs a person after reboot and unlocks that user's other items. Use a private terminal prompt, without `-p`. | Candidate recovery; not tried on Jarvis. |
| LaunchAgent / LaunchDaemon | GUI agent waits for login; daemon runs earlier but supplies no keychain unlock. Root is not a bypass (same failure reported upstream). | No demonstrated fix. |
| Remove registry access / add `--no-graphics` / change networking | Local boot already avoids registry authentication and the local VM window. Does not address Apple's host identity failure. | Not a fix for this cause. |
| Separate keychain / dedicated VM host user | Adding a search-list keychain does not redirect Apple's login-keychain dependency; encryption still needs unlocking. Upstream's empty-password login-keychain recipe weakens protection. Separate user limits exposure but requires account/VM migration. | Security decision required; never replace the current login keychain or clone the authenticated patrol disk as a shortcut. |
| Password in a script, plist, environment file, or argument | Disclosure risk. Encryption with a key available to the same job is not independent protection; keeping the password in the locked keychain is circular. | Outside authorization. |
| External secret service delivering an unlock secret only in memory | Potentially avoids plaintext on disk; needs approved machine authentication, delivery/access policy, and verification of secure input to the unlock operation. Moves trust to service/bootstrap identity. | Architecture candidate only; no such integration established here. |
| Automatic login, then screen locking | Upstream-supported unattended workaround; changes login security and creates a user session after reboot. Locking afterward does not undo that exposure. | Outside authorization. |

No verified unattended solution meeting all three FEN-976 constraints was
found. This is a diagnosis, not a repaired boot path. No VM was started,
cloned, modified, or installed into; no Jarvis configuration, FEN-964 waiting
job, or MacBook was changed. No reboot, build, test suite, or CI wait.
Owner decision: retain human-assisted SSH unlocking or authorize a separately
reviewed unattended credential/security design. Recovery must be confirmed
by a successful leased VM boot, not merely console presence or keychain settings.

### Stable-only patrol machine (FEN-897)

Never install development or batch packages on `fennec-patrol`, including signed
development builds. Changing the credential helper's signing identity can make
the saved test login unreadable. For build acceptance acquire
`fennec-test-slot acquire --holder FEN-<request> --slot vm` **without**
`--persistent`; use the returned disposable vm1/vm2 clone.

`copy-app` checks the lease's actual VM name before any destination changes.
Patrol updates require a numeric stable version, the Fennec Developer ID
signature (team `4J499G24H7`), deep strict signature verification and Gatekeeper
acceptance, and must target `/Applications/Fennec.app`. Download the current
stable app from `https://runfennec.com/download/fennec/latest`.
`scp-to` is disabled for patrol because arbitrary archives and executables cannot
be verified as releases; `open-app` only accepts the installed app path.
Do not bypass these guards through raw SSH, tar, curl, another installer, or a
renamed bundle. SSH remains available for health checks and owner recovery;
these safeguards prevent accidental installation, not malicious guest access.

Persistent acquisition marks `/Library/Application Support/Fennec/patrol-machine`.
`dev-install-mac.sh` and `deliver-macos-batch.sh` reject installation on marked
machines or a guest named `Fennec Patrol QA`, including `--force` and reused
batch artifacts. Keep the marker across upgrades.

Owner recovery uses Jarvis's protected test account at
`~/.local/state/fennec-patrol-test/account.json` (directory 0700, file 0600)
with `FENNEC_PATROL_SLOT=<leased-slot> ~/.local/libexec/fennec-patrol/patrol-auth`.
Its source lives beside the binary;
the old `~/.cache/fen686/patrol-auth` location is not durable. Never print the
account file or tokens. After stable reinstall and recovery, verify the expected
Integration identity and isolated runtime, reboot the VM, verify `healthy` again,
then run `bun run fennec-patrol.ts record-auth healthy` from the patrol skill.

Install the latest notarized stable app inside the VM, not on the host. Sign in
with a dedicated test account through the normal device flow. The owner agent
approves it using protected test-account credentials. Never send a test login
link to the person or use their identity, including on Integration. If test-account
access is missing, report the exact permission needed. An expired code must not
trigger repeated login attempts. Tokens stay
in the guest's normal credential store. The current client restores saved credentials;
it does not provide a refresh-token mechanism, so never promise indefinite validity.

Build `go build -o fennec-patrol ./scripts/qa/patrol` on the cloud. Cross-compile
with `GOOS=darwin GOARCH=arm64` for the guest and install as
`/usr/local/bin/fennec-patrol`. This helper prints only a health classification.
Do not log slot `info`, VNC URLs/passwords, keychain output, or credential files.

## Every authenticated inspection

1. Acquire the persistent lease and open its installed app. Run in the guest:
   `/usr/local/bin/fennec-patrol health /Applications/Fennec.app/Contents/MacOS/fen`.
   This asks the normal daemon for the account profile and then checks its status;
   a server rejection invalidates the cached session. Profile caching lasts at most
   five minutes. A network/daemon failure is
   `unavailable`, not evidence of expiry.
2. On the cloud run `bun run fennec-patrol.ts record-auth <result>` from
   `.agent/skills/fennec-patrol` using the exact health result. `reauth-needed` is created exclusively:
   only the first failure in an episode returns `notify_owner:true`. Record the
   result in the inspection thread. The owner restores test-account authentication in FEN-686;
   inspection agents never call `account.login`. `healthy` clears the incident marker;
   `unavailable` preserves it. Do not suppress infrastructure failures as passes.
3. Only `healthy` permits signed-in scenarios. Use a dedicated QA project, and
   record actual live results and screenshots separately from fixtures/code review.
4. Release with `fennec-test-slot release <slot> --holder FEN-<request>`. It stops
   the guest, preserving its disk and keychain. Never delete `fennec-patrol`.

Before signed-in coverage, verify the recorded test user ID, Integration
environment and selected isolated-v1 runtime. Integration alone does not isolate
the person's account. Stable 0.5.35 predates the FEN-697 routing guard, so its
test-mode marker does not replace account and runtime isolation.

Only the fresh-install scene uses the ordinary disposable VM path. An unavailable
test-account login is skipped; continue signed-out coverage without reissuing codes.
Settings tests on the persistent machine must not include sign-out.

## Structured inspection results (FEN-865)

Every inspection must finish by recording one JSON object on the **Jarvis
host**, including blocked runs, before resolving its thread. The host ledger is
`~/.local/state/fennec-patrol/results.jsonl` (directory 0700, file 0600). It is
independent of disposable guests and lease cleanup. Do not store credentials,
device codes, VNC URLs or private user content in it. All isolation rules above
continue to apply; metrics collection never acquires a VM or signs in.

`scripts/qa/patrolmetrics` implements two commands. Install its binary as
`~/.local/libexec/fennec-patrol-metrics` on Jarvis through the worker build lane;
install `patrol-record.sh` and `patrol-pass-rate.sh` as
`~/.local/bin/fennec-patrol-record` and `~/.local/bin/fennec-patrol-pass-rate`.
The shell wrappers never compile or download anything. The read command opens
the ledger read-only, takes a shared lock and prints one JSON line. The append
command takes an exclusive lock, validates all records, appends and fsyncs.
Identical retries return `appended:false`; conflicting results for the same
thread fail instead of changing the denominator. Errors exit nonzero on stderr,
never masquerading as zero percent. An optional positional path selects a ledger;
`FENNEC_PATROL_METRICS_BIN` selects an installed binary.

At the end of the inspection, prepare `result.json` with this schema (replace
the illustrative values with actual evidence):

```json
{"schema":1,"thread":"FEN-123","completed_at":"2026-12-04T15:06:00+08:00","time_basis":"observed","scene":"first-project-request","version":"0.5.35","result":"blocked","evidence":"partial_live","source":"FEN-123 final inspection report","blocked_reason":"Dedicated test provider credentials unavailable; first request could not run.","findings":[],"backfilled":false}
```

```sh
ssh -o BatchMode=yes -o ConnectTimeout=10 shiqis-jarvis \
  '~/.local/bin/fennec-patrol-record' < result.json
```

Save the JSON and append acknowledgment in the thread. If SSH or recording fails,
retain the payload in the thread, report progress and retry; do not resolve the
inspection with an unrecorded result. Never fabricate a record for a run that has
no report. The skill's `brief` includes this completion step; `record --file` appends it.

- `completed_at`: actual inspection end in RFC3339 with `+08:00`. Historical
  reports without an exact end use their report timestamp and `time_basis:report`.
- `thread`: unique inspection request, one record per thread. Rechecks and fixes do
  not replace its original outcome. `version` is the version inspected before
  fixes, or `unknown` when the historical report does not establish it.
- `pass`: the assigned scene completed live, without a product defect or an
  untested required step. Code review, previews and unit tests cannot prove pass.
- `fail`: a product defect observed live in the assigned scene, even if fixed
  later in that thread. A live defect takes precedence over incomplete coverage;
  keep remaining blockers in `blocked_reason` and use `partial_live` evidence.
- `blocked`: authentication, capacity, infrastructure or harness limitations
  prevented completion and there is no live product defect. Preview/code-only
  findings remain in `findings` but do not become failed E2E coverage.
- `evidence`: `live`, `partial_live`, `fixture`, `code_review`, or `none`.
  Each finding contains `summary` and `fix_threads` (an array, empty if unassigned).
  `source` identifies the report and evidence boundary; `backfilled` marks history.

Stable scene IDs, in rotation order:

1. `install-onboarding`
2. `first-project-request`
3. `request-lifecycle`
4. `forms-files`
5. `project-history`
6. `settings-language-appearance`
7. `usages-quotas`
8. `network-sleep-recovery`
9. `menubar-computers`
10. `notifications-unread`
11. `keyboard-navigation`

The owner monitor on the cloud needs just one SSH command, with no model call,
VM boot, repository update or report parsing:

```sh
ssh -o BatchMode=yes -o ConnectTimeout=10 shiqis-jarvis \
  '~/.local/bin/fennec-patrol-pass-rate'
```

`bun run fennec-patrol.ts rate` in the patrol skill runs the same read.

`last_24h` and `last_7d` use `(as_of - duration, as_of]`. `pass_rate` is a fraction
`pass/(pass+fail)`, not a percentage. `blocked` is excluded from that denominator.
`covered_scenes` counts distinct scenes with pass/fail evidence; `recorded_scenes`
also includes blocked-only scenes, out of `total_scenes:12`. Neither means all
steps of those scenes passed. No decided samples gives `status:"no_data"` (no
data), `pass_rate:null`, never 0%. Missing files also give `ledger_missing:true`;
malformed records, invalid dates and duplicate IDs fail loudly. Monitor
`latest_completed_at`, sample counts and coverage alongside the rate: missing
hours are not implicit passes or blocked runs, and a stale ledger is not health.

The reviewed seed file `patrolmetrics/backfill-2026-12-04.jsonl` contains only
hourly reports FEN-596 through FEN-687 with identifiable evidence. Import each
line with the record command, never by overwriting the ledger. FEN-581's original
daily multi-scene walk, FEN-686 infrastructure acceptance and FEN-704 catch-up
are excluded from the hourly denominator. Older reports predate FEN-697 isolation;
their provenance records that limitation, not permission to repeat it. Backfill
does not imply complete historical coverage or that fixes are in today's release.

## Lease recovery

Slot metadata and VNC logs are private (umask 077); acquire output omits VNC secrets.
If boot fails, persistent leases deliberately remain locked for manual inspection.
Check the named VM process before recovery; never steal a lease, stop another task,
or delete the disk to clear a lock. After confirming the VM is stopped, remove only
the failed lease and patrol lock, then retry. No automatic credential refresh or
authorization is attempted.

Acceptance still requires the real FEN-603 checks in stable 0.5.35 or later:
two Return presses create one project; a new project includes all available agents;
the floating panel displays the form rather than its raw JSON.

## VM egress after a Jarvis reboot (FEN-964)

Tart VMs share Jarvis's network through macOS Internet Sharing, whose pf rule
NATs `192.168.64.0/24` to `(en0:0)`, en0's first IPv4. en0 also carries a
link-local `169.254.x` address; when that comes first after a reboot, guests reach
the gateway and DNS but every HTTP/HTTPS request times out. `vm-nat-guard.sh`
(installed as root at `/usr/local/libexec/fennec-vm-nat-guard`, LaunchDaemon
`dev.runta.fennec.vm-nat-guard`, log `/var/log/fennec-vm-nat-guard.log`) runs at
boot, on network changes and every 30 s, and reloads only the
`com.apple.internet-sharing/shared_v4` anchor with en0's DHCP address. It does not
change interfaces, Wi-Fi, network services or the main pf ruleset. Before a scene,
check egress from the guest with
`curl -sS -m 15 -o /dev/null -w '%{http_code}' https://api.runta.xyz`; a timeout is
an environment wait, not a blocked ledger record.

### Screenshot colors (FEN-1231)

Tart screenshots use `test-slot.sh` → `fennec-vm-vnc` → RFB Raw pixels → PNG.
Virtualization.framework sends little-endian BGRX even when the client requests
RGBX. The helper now explicitly requests BGRX and decodes it at the RFB boundary.
Do not swap channels in downloaded PNGs or screenshot wrappers. Reinstall the
helper on Jarvis after changing `scripts/qa/vmvnc`; an app update does not update it.

Pre-fix VM captures (including FEN-1156 billing evidence and patrol screenshots)
may have red/blue reversed; the old Python helper had the same assumption.
Previously corrected images must not be corrected again. Native macOS/CUA,
Menubar bitmap snapshots, Desktop renderer snapshots, browser screenshots and
iOS simulator captures do not use this helper. The Linux desktop RFB client
already requests BGRA and decodes it correctly.
