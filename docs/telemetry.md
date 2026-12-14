# Telemetry

Fennec sends a small set of usage events so we can see where people get
stuck (signing in, preparing the cloud computer, creating the first project)
and which everyday actions are slow (opening a channel, switching projects,
sending a message, loading lists, reconnecting). This page lists everything
that is sent. The code that sends and receives it is in this repository, so
you can check it.

After you sign in, events are linked to your Fennec account ID (no email or
name), so we can follow up on problems a particular account runs into.
Events sent while signed out carry only the random `install_id`. Fennec
versions before schema 2 sent no account ID at all.

Where it lives:

| Part | Where |
| --- | --- |
| Event and field list (the schema) | [`website/deploy/telemetry-schema.json`](../website/deploy/telemetry-schema.json) |
| Receiver (Cloudflare Worker) | [`website/deploy/telemetry.js`](../website/deploy/telemetry.js), routed from [`worker.js`](../website/deploy/worker.js) |
| Sender on Mac, Linux and the cloud computer | [`internal/telemetry`](../internal/telemetry) |
| iOS sender and privacy disclosure | [`ios/Fennec/Telemetry.swift`](../ios/Fennec/Telemetry.swift), [iOS reporting](ios-telemetry.md) |
| Menu bar app and Fennec Desktop | hand their events to the sender above through the local Fennec service; they never send anything themselves |

Telemetry is **on by default**, and you can turn it off at any time (see
[Turning it off](#turning-it-off)). When it is off, nothing is sent.

## What is never collected

- Your email address, name or user name. (Signed-in events carry only your
  account ID, see `user_id` below.)
- Code, file names or paths, terminal output, prompts, messages, project or
  thread names and contents.
- Error messages or logs. Only the *kind* of error is sent, from a fixed list
  (for example `network` or `timeout`).
- URLs or request bodies. Only the kind of request is sent, from a fixed list.
- Your IP address and location. The receiver does not store the request's IP
  address, headers or country, and the Worker's logging is set to keep only
  what its code writes, not a record of each request
  ([`worker.toml`](../website/deploy/worker.toml)).
- Crash reports. They stay on your device, with personal details removed, and
  are only sent when you choose to send one. On iOS, crash reports come from
  Apple's own crash reporting.

The receiver enforces this, whatever a client sends: it keeps only the events
and fields listed in the schema, and every text field must be one of the
values listed there, so free text such as a path or an email address cannot
be stored. Anything else in a request is dropped.

## Common fields

Every event carries these:

| Field | Meaning | Values |
| --- | --- | --- |
| `event` | Event name | see [Events](#events) |
| `schema` | Schema version the client was built with | integer, currently `2` |
| `client` | Which part of Fennec sent it | `menubar`, `desktop`, `ios`, `cli`, `cloud` |
| `version` | Fennec version | for example `0.5.38`, `0.5.38-nightly.20261203.abcdef012345` |
| `channel` | Release channel | `stable`, `nightly`, `dev` |
| `os` | Operating system family | `darwin`, `linux`, `ios` |
| `arch` | CPU architecture | `arm64`, `amd64` |
| `install_id` | A random ID made on this device only for telemetry. Turning telemetry off deletes it; turning it back on makes a new one. | random UUID |
| `session_id` | A random ID made each time the app starts, so the events of one run can be put in order | random UUID |
| `user_id` | Your Fennec account ID, only while you are signed in (schema 2 and later). Never your email or name. | lower-case UUID |
| `project_id`, `message_id`, `run_id` | Optional owner correlation IDs; session sends use `run_id` for a terminal identity digest; `relay_*` events use `run_id` for a random `outage_id` linking one outage's drop, reconnect rounds, and recovery | UUID format |
| `occurred_at_ms` | Time the sender recorded the event, distinct from the collector's `timestamp` | Unix milliseconds |
| `instrumentation` | Owner-lifecycle capability, absent on older schema-2 senders | `1` |
| `env` *(routing only)* | Runta backend environment derived from the active Runta API domain; chooses the dataset (`fennec_telemetry` vs `fennec_telemetry_integration`) and is not stored as a column | `prod`, `integration` |

## Events

### `update_state`

The Mac updater reports `checking`, `latest`, `found`, `download`, `retry`,
`verify`, `unpack`, `signature`, `prepare`, `waiting_for_install`, and `install`.
`waiting_for_install` means a verified update is staged and awaiting a user
click; background checks do not install it on idle, quit, or restart.
Repeated checks report that state again so a missed initial event is recoverable.
Background checks blocked by the setting or connectivity report `disabled` or
`offline`, at most once per check interval (normally five minutes).
An installation that cannot replace itself reports `not-bundle`, `read-only`,
`uninstalled-location`, `development-build`, or `not-writable`.

`operation_finished` also accepts `update_check`, `update_download`, and
`update_install`, with duration, outcome and classified error. Download includes
verification and preparation; its `step` identifies the last stage reached.
Install starts at the explicit install request and can include downloading.
Events use the running sender's version, not the target release's version.
Install completion is best-effort because the old daemon is replaced; an `ok`
means apply returned successfully, not proof that the replacement app started.
Confirm adoption with subsequent events on the same install ID and new version.
These events cannot diagnose older clients retroactively, and a missing event
alone does not prove a hung updater or distinguish opt-out from an offline app.
Deploy the receiver schema before releasing clients that emit these events.

### `app_started`

Fennec started. Used to count how many installs reach each later step. No
other fields.

### `operation_finished`

A user-facing operation finished: how long it took and whether it worked.
For `message_send`, `message_kind` distinguishes `channel`, `request`,
`followup`, and `session`. Successful channel and new-request sends carry
the accepted message's random project and message IDs. A transport failure
has no accepted-message ID.

Session sends type into a terminal and do not wake the owner. Their `run_id`
is the first 16 bytes of SHA-256 of `fennec-terminal:` plus the session ID
(iOS/Menu bar) or terminal address (Desktop), formatted with UUID v4 version
and variant bits. It is a correlation digest, not an owner execution ID;
filter by `message_kind` before joining owner runs. Raw session names,
addresses and input are never sent. `session_id` still identifies the app
process. Desktop records Enter input handed to its terminal transport
with zero duration; `ok` does not confirm remote delivery or an agent reply.
iOS/Menu bar record their send operation's actual duration and outcome.

The complete owner lifecycle, health signals, column mapping, support queries,
privacy propagation, and installed-guest verification are documented in
[Owner telemetry](owner-telemetry.md). All of these events use the same Worker,
Analytics Engine dataset, and analysis-sharing switch described here.

| Field | Meaning | Values |
| --- | --- | --- |
| `op` | Which operation | see below |
| `outcome` | How it ended | `ok`, `failed`, `timeout`, `canceled` |
| `duration_ms` | How long it took, in milliseconds | number |
| `error` | Kind of error, when it did not work | `timeout`, `network`, `canceled`, `auth`, `billing`, `rate_limited`, `http_4xx`, `http_5xx`, `remote_command`, `disk`, `not_found`, `conflict`, `quota`, `provider`, `no_model`, `decode` (an answer that could not be read), `unavailable` (the cloud computer could not be reached, not a timeout or network error), `invalid` (the request was refused before it was sent), `model` (the sign-in is there, but no model could be chosen or the cloud computer does not list one yet), `unknown` |
| `rpc_code` | Which failure it was, when the error carried a code | see [Failure codes](#failure-codes-rpc_code-and-credential_state) |
| `status` | HTTP status code, when the operation is a single request | number |
| `route` | Kind of request, for `op` = `request` or `background_request` | `sign_in`, `account`, `runtime`, `projects`, `threads`, `messages`, `send`, `computer` |
| `first` | For `project_create`: whether this was the first project created on this install; for `owner_reply_persisted`: whether this was the run's first saved reply | `true`, `false` |
| `attempts` | For `preparation`: how many passes it took. For a failed browser `login`: how many token polls Runta answered after the code was shown (absent when it ended before the code came back, so the browser was never opened; FEN-1219) | number |
| `method` | For `login`: how you signed in (`qr`: the iPhone scanned the Mac's code, FEN-1282) | `apple`, `google`, `github`, `email`, `browser`, `qr` |
| `step` | Sub-classification for some operations: `login` timeout cause (`code_expired` when browser authorization was not completed before expiry, `poll_network` when token polling failed on network errors until expiry, `other` for server retryable errors or other timeouts; FEN-1113); a canceled `login`: who ended it, `app` for Cancel in the app (or `fen`, iPhone), `denied` for Deny on the Runta page in the browser, `uninstall` when an uninstall stopped it; FEN-1219); `update_download` last stage; `channel_open_fresh` and `project_switch_fresh` cache status (`cache_hit` or `cache_miss`) | see `enums.step` |

Operations (`op`):

| `op` | Measured from … to … |
| --- | --- |
| `login` | starting sign-in to signed in (or the failure). A successful sign-in is sent once the account ID is known, so it carries `user_id` (FEN-1115; sent without it if the ID does not come within two minutes on a Mac) |
| `agent_location` | switching an agent's run location in the menu bar app or with `fen takeover`; `step` is `cloud` (to the cloud computer) or `local` (back to this Mac). The agent's name is not sent |
| `preparation` | starting to prepare the cloud computer to ready (or giving up) |
| `project_create` | asking for a new project to it existing |
| `project_switch` | choosing another project to its content showing (cache or first load) |
| `project_switch_fresh` | choosing another project on Desktop to fresh server data showing (or failing/timing out); `step` is `cache_hit` or `cache_miss` |
| `channel_open` | opening a channel to its messages showing (cache or first load) |
| `channel_open_fresh` | opening a channel on Desktop to fresh server data showing (or failing/timing out); `step` is `cache_hit` or `cache_miss` |
| `message_send` | sending a message to the cloud computer accepting it |
| `projects_load`, `threads_load`, `messages_load` | asking for the list to receiving it |
| `reconnect` | this device going offline while it prepares the cloud computer to the cloud computer being ready again (not the Mac's Relay link: see `relay_disconnected`) |
| `request` | one request to Fennec's cloud service, of the kind in `route` |
| `background_request` | the same, for a request Fennec makes by itself with nobody waiting for it (the Mac's refresh of the cloud computer's resource limits, `route` = `runtime`). On a slow network it can time out without anyone noticing, so count it apart from `request` (FEN-1358) |

Who measures what today:

Mac/Desktop and CLI board reads share the daemon's operation recorder.
`threads_load` includes each request-index page and incremental changes read,
as well as the legacy list; counts are requests, not list openings. Board faults
retain timeout, cancellation, network and decoding causes; an unavailable
channel without a more specific cause is `unavailable`. Unknown errors still
use `unknown`. Payload JSON validation happens in the daemon; client-specific
model decoding after a successful reply is outside this measurement.

| Client | Operations and events |
| --- | --- |
| Menu bar app (and its Fennec service) | `app_started`, `login`, `agent_location`, `preparation`, `preparation_failed`, `preparation_slow`, `preparation_step`, `credential_import`, `reconnect`, `request`, `project_create`, `projects_load`, `threads_load`, `messages_load`, `message_send`, `ui_hang`, `relay_disconnected`, `relay_reconnect_step`, `relay_reconnected` |
| Fennec Desktop | `project_switch`, `project_switch_fresh`, `channel_open`, `channel_open_fresh`, and the service's operations above for the requests it makes (in-flight timings are discarded when the app goes to background or the window is minimized/hidden) |
| `fen` command line | the same service operations, as `client` = `cli` |
| iOS | `app_started`, `login`, `channel_open`, `project_switch`, `message_send`, `projects_load`, `threads_load`, `messages_load`, `client_reply_received`, `client_reply_displayed` |
| Cloud computer (`client` = `cloud`) | owner events ([Owner telemetry](owner-telemetry.md)), `cloud_session_started`, `cloud_sessions_active`, `cloud_session_exited`, `thread_service_started`, `thread_service_stopped` |

### `cloud_session_started` and `cloud_sessions_active`

Sent by the cloud computer itself (`client` = `cloud`, with the signed-in
account's `user_id` and the same sharing switch as the device that set it up),
so agent sessions are counted however they were started: an agent command on
a Mac whose run location is the cloud computer, Fennec Desktop, iOS, Codex
Desktop or a thread (FEN-1115).

- `cloud_session_started`: an agent session was launched there. `step` is
  `interactive` (a person's agent session), `background` (an agent a program
  started without a terminal, such as Codex Desktop's) or `thread` (a board
  thread's run). Login shells are not counted. A launch that then fails to
  start is still counted once.
- `cloud_sessions_active`: once an hour while any run, `in_flight` is how many
  agent sessions of kind `step` (`interactive` or `thread`) are running.

Never the agent, folder, prompt, title or session ID.

FEN-1316: a session opened by Get started's Open in Terminal also carries
`run_id`, the random attempt ID of that click (see
[First cloud session attempts](#first-cloud-session-attempts)). Every other
session sends no `run_id`.

### `cloud_session_exited`

Sent by the cloud computer when one of its agent sessions ends (FEN-1254),
from the facts Herdr keeps about a finished terminal. Analytics Engine has no
free columns, so the fields reuse existing ones:

| Field | Meaning | Values |
| --- | --- | --- |
| `step` | Kind of session | `interactive` (a person's session), `thread` (a board thread's run) |
| `method` | The agent | `claude`, `codex`, `agy`, `grok`, `kimi`, `cursor`, `opencode`, `pi`, `zcode`, `other` |
| `op` | Herdr's reason | `exited` (the program ended by itself), `killed` (a stop request), `signaled`, `holder_lost`, `stopped_by_restart`, `host_shutdown`, `server_stop`, `other` |
| `exit_code` | Exit code, when it exited | number |
| `status` | Signal number, when a signal ended it (9 = SIGKILL, 15 = SIGTERM) | number |
| `duration_ms` | How long the session ran | number |

Never the title, folder, command line, output or session ID. Herdr keeps a
finished terminal for a day and the cloud computer looks every 30 seconds,
so a session removed within 30 seconds of ending can be missed.

### `thread_service_started` and `thread_service_stopped`

Why the cloud computer's thread service (the board runner, also reported as
`queue_service`) started or stopped (FEN-1254). Fennec's own install and
repair code leaves a note naming itself and the reason just before it
restarts or starts the service; the service keeps a record of its own run, so
the next start can tell whether the previous one stopped in order.

| Field | Meaning | Values |
| --- | --- | --- |
| `step` | What started or stopped it | Fennec itself: `unit_installed`, `binary_changed` (the service binary moved, such as an upgrade), `unit_changed`, `inactive_start` (it was not running), `process_start` (no systemd); otherwise `external` on start (boot, systemd's own restart, the user manager starting), and on stop `systemd_stop` (systemd stopped the unit: someone else's systemctl, or the user manager exiting), `system_shutdown`, `signal` (a signal from outside systemd), `unknown`, `none` |
| `method` | Which Fennec code, when Fennec did it | `board_connect` (a device connecting to the board), `install_command` (`fennec-terminal thread-service install`) |
| `op` | Started: how the previous run ended. Stopped: what ended this one | started: `stopped`, `unclean` (killed or crashed without stopping), `reboot`, `none` (no earlier record); stopped: `sigterm`, `sigint`, `returned` |
| `surface` | How the service is supervised | `system` (systemd system unit), `user` (systemd user unit), `process` |
| `run_id` | The service binary's SHA-256 as a UUID: its first 32 hex digits with the UUID v4 version and variant bits set | UUID |
| `duration_ms` | Started: time since the previous start on the same boot. Stopped: this run's uptime | number |
| `attempts` | OOM kills the kernel counted (`/proc/vmstat` `oom_kill`) since the previous start, or during this run | number |
| `in_flight` | OOM kills in the computer's own cgroup (`memory.events`), the same way; absent where there is none | number |

The version is the common `version` field. An `unclean` previous run with
`attempts` above zero points at the out-of-memory killer; `unclean` with
none points at another SIGKILL or a crash.

### The sign-in → cloud agent funnel

The main path (FEN-1115, #5186) is: sign in → switch one or more agents' run
location to the cloud computer → agent sessions that run on the cloud computer.

| Step | Event | Sent by |
| --- | --- | --- |
| Sign in | `operation_finished`, `op` = `login`, `outcome` = `ok` | Menu bar app / `fen` (Mac), iOS |
| Run location to cloud | `operation_finished`, `op` = `agent_location`, `step` = `cloud` | Menu bar app / `fen` (Mac); Desktop and iOS have no such setting |
| Cloud agent session | `cloud_session_started` (`step` `interactive` or `background`), `cloud_sessions_active` | The cloud computer |

The steps come from different devices, so join them by `user_id` (blob16),
not `install_id`. Opening a project, the channel's messages and replies
(`project_switch`, `channel_open`, channel `message_send`, `client_reply_*`)
belong to the alpha setup and are not part of this funnel.

```sql
SELECT
  SUM(IF(login_at < toDateTime('2100-01-01 00:00:00'), 1, 0)) AS signed_in,
  SUM(IF(login_at <= cloud_at AND cloud_at < toDateTime('2100-01-01 00:00:00'), 1, 0)) AS switched_to_cloud,
  SUM(IF(login_at <= cloud_at AND cloud_at <= session_at AND session_at < toDateTime('2100-01-01 00:00:00'), 1, 0)) AS cloud_session
FROM (
  SELECT blob16 AS account,
    MIN(IF(blob1 = 'operation_finished' AND blob9 = 'login' AND blob10 = 'ok', timestamp, toDateTime('2100-01-01 00:00:00'))) AS login_at,
    MIN(IF(blob1 = 'operation_finished' AND blob9 = 'agent_location' AND blob12 = 'cloud' AND blob10 = 'ok', timestamp, toDateTime('2100-01-01 00:00:00'))) AS cloud_at,
    MIN(IF(blob1 = 'cloud_session_started' AND blob12 IN ('interactive', 'background'), timestamp, toDateTime('2100-01-01 00:00:00'))) AS session_at
  FROM fennec_telemetry
  WHERE timestamp > NOW() - INTERVAL '7' DAY AND blob16 != '' AND blob4 = 'stable'
  GROUP BY account
)
```

### Daily signed-in and run-location snapshots (FEN-1220)

`signed_in_snapshot` observes an already signed-in account, including a
session restored at startup. It is a state observation, not an interactive
login attempt or a new conversion. `agent_location_snapshot` records `step`
as `cloud` when any supported agent or Codex Desktop is configured to run
there, and `local` otherwise. It reads saved choices so startup does not
temporarily report local while the cloud connection is still being restored.
Cloud selection does not imply a ready connection or a running session.
Malformed or unreadable preferences defer the location snapshot.

The Mac/CLI daemon checks at startup and every 15 seconds while running.
It waits for restored authorization and the validated account ID; signed-out
observations do not consume the day's allowance. Both events are restricted
to stable clients with telemetry enabled. The existing opt-out, account UUID,
installation identity and environment routing rules apply. No account name,
agent name, credential, path or project data is included. Desktop delegates
to this daemon; this change does not add an iOS snapshot.

Each event is allowed once per installation per Singapore calendar day
(UTC+8), including across process restarts, account changes and upgrades.
The daemon persists dates only in `~/.config/fennec/telemetry-daily.json`,
using a file lock and atomic replacement before enqueueing. Turning telemetry
off does not remove these non-identifying dates or reset the day's allowance.
Clock rollback does not reopen a previous day. Write errors or a damaged
watermark suppress reporting instead of risking duplicate counts. As with
other best-effort telemetry, a crash after persisting the date but before
delivery can lose that day's observation; this is not a delivery guarantee.
No historical events are backfilled. FEN-1159's cloud launch watermark is
unchanged.

These are additive schema-2 events using existing columns (`blob1` for the
event, `blob12` for location, `blob16` for account); the schema version stays
2. At implementation time the newest release tag is 0.5.47. The intended
first stable version is 0.5.48, provided it includes this commit. Deploy the
updated receiver and schema before that release: the production Worker does
not automatically deploy with main, and an old receiver drops unknown events.

Recommended dashboard definition (the dashboard is not changed here):

1. Build a cohort of distinct nonempty account IDs active on each Singapore
   day. Include `signed_in_snapshot`, successful interactive login and other
   authenticated product activity, including cloud session events. A running
   signed-in daemon counts as active here; this is not a foreground-use metric.
2. Within that cohort, count accounts with a cloud location snapshot or a
   successful explicit `agent_location` switch to cloud that day. For a
   cloud-use funnel, actual cloud session activity also proves cloud use,
   even when the Mac was asleep. Keep the raw configuration-only count
   available separately so missing Mac observations remain visible.
3. Count accounts with `cloud_session_started` that day, intersected with the
   same cohort. Optionally include `cloud_sessions_active` to measure use of
   sessions started on earlier days; label that as cloud activity rather
   than new sessions. Keep interactive/background/thread breakdowns explicit.

Join across Mac and cloud by account, never installation. Use event time
(`occurred_at_ms`, with collector time only for older senders) in UTC+8, and
filter stable production data and known internal/test accounts consistently.
Do not require login-before-location-before-session ordering for these daily
state observations: long-running sessions and asynchronous delivery violate
that ordering without implying drop-off. Retain the earlier strict ordered
query only for a separately labelled new-user conversion cohort. Compare
pre-snapshot clients separately; missing observations are not confirmed
abandonment. Multiple installations must not multiply an account's daily
count, and raw event totals are not a funnel denominator.

### `preparation_failed`

One pass of preparing the cloud computer failed. Fennec usually retries by
itself. The detailed reason stays in the logs on your device and on your cloud
computer; only these fields are sent:

| Field | Meaning | Values |
| --- | --- | --- |
| `step` | The step that failed | `prepare_precheck` (local session/computer/quiesce/environment pre-check), `prepare_credentials` (gathering local agent sign-ins for full preparation), `reconfigure_channel` (acquiring or waiting for the existing resident channel), `reconfigure_credentials` (gathering local sign-ins during reconfigure), `reconfigure_config` (local model/route preferences or request validation during reconfigure), `reconfigure_remote` (reconfigure RPC or result decoding), `reconfigure_publish` (publishing reconfigure events), `resolve_discover`, `resolve_start`, `resolve_wait_ready`, `resolve_ssh`, `resolve`, `shell_check`, `start_resident`, `install_magpie`, `start_magpie`, `sync_accounts`, `install_node`, `install_agents`, `route_prerequisites` (reading model preferences before agent downloads), `recover_routes`, `capacity` (checking the cloud computer's CPU and memory), `herdr` (installing or starting the session service, Herdr Core), `terminal_binary` (installing Fennec's terminal service), `unknown` |
| `error` | Kind of error | as above |
| `exit_code` | Exit code of the command that failed on the cloud computer; absent when the connection ended before the command reported one (`error` is then `network`) | number |
| `retrying` | Whether Fennec will retry by itself | `true`, `false` |
| `attempts` | Which pass this was | number |
| `duration_ms` | How long the failed pass ran (or, for resolve failures, how long the failed phase ran) | number |
| `runtime_state` | Resolve failures only: the last state of the cloud computer that Fennec read | number, see below |
| `rpc_code` | Which failure it was, when the error carried a code; for `sync_accounts` usually one of the three `operation_*` codes | see [Failure codes](#failure-codes-rpc_code-and-credential_state) |

Finding and connecting to the cloud computer (resolve) has four phases, sent
as the step: `resolve_discover` (finding or creating it), `resolve_start`
(asking Runta to start or resume it), `resolve_wait_ready` (waiting, at most
10 minutes, until it runs with SSH enabled) and `resolve_ssh` (preparing and
opening the SSH connection). `resolve` is a client older than this split or a
paired self-hosted computer; query `step LIKE 'resolve%'` for all of them.

`runtime_state` is one number because every text column is taken:
status code × 100, plus 10 when the computer reports itself degraded, plus 1
when SSH is enabled, or -1 when no state was read. Status codes: 1 running,
2 provisioning, 3 creating, 4 starting, 5 paused or suspended, 6 shutdown or
stopped, 7 failed, error or crashed, 8 unavailable, 9 deleting or deleted,
99 anything else. For example 100 is running without SSH yet and 110 is
running but degraded. It never carries the computer's ID.

When the wait ends because of the computer's own state (stopped, paused,
failed or deleted), `error` is `unavailable`, or `billing` when Runta holds
the computer for billing; `runtime_state` says which state it was. Right
after Fennec's start or resume was accepted, a state that still reads stopped
or paused is waited through, so it is only reported when nothing is starting
the computer (FEN-1313).

### `preparation_slow`

Preparation has not finished 3 minutes after it started. Sent once per
preparation, with `step` (the stage it is on: `allocating`,
`migrating_credentials`, `installing_session_service`, `installing_magpie`,
`starting_magpie`, `configuring_routes`, `agents_installed`, or one of the
steps above; `prepare` while it still reads this device's settings, `starting`
while the cloud computer starts or resumes, `resolve` while it connects, the
failed step while a failed pass waits for its retry, `retry_wait` between
passes), `duration_ms` and `attempts`.

### `preparation_step`

Sent once per step when a cloud computer preparation succeeds, so slow
successful preparations can be attributed to the step that took the time. Uses
the same `step` names as `preparation_slow` (`prepare`, `allocating`,
`starting`, `resolve`, `installing_session_service`, `installing_magpie`,
`starting_magpie`, `migrating_credentials`, `configuring_routes`,
`agents_installed`), `duration_ms` (how long that step ran in the successful
pass), and `attempts` (which pass succeeded).

FEN-1114 separates the tail into `install_node` (including the installation
marker), `install_agents` (up to four concurrent binary installs and route
configurations), `recover_routes` (including retry backoff),
`refresh_model_catalog` (remaining wait for the parallel read-only refresh),
`save_preparation_checkpoint` (remote marker and local checkpoint),
`finalize_preparation` (return/cleanup), and `check_connectivity` (the final
controller connectivity refresh). Internal timing messages do not change UI
progress. Cache hits skip work they do not execute. These steps describe the
successful pass, not the elapsed time across all retries. Catalog fetching now
overlaps Node/agent preparation; result publication and checkpoint writes remain
serialized. Route recovery still waits 30, 60 and 120 seconds when transient
model failures persist; existing per-agent availability remains independent.

`preparation_step` and `preparation_usable` omit install, user, session, project,
message and run IDs at the sender; the receiver also strips them, including on
older preparation-step events. These are aggregate-only measurements: they
cannot be joined per person or installation or filtered by an internal account.
Separate stable/development channels and environments when querying. The new
sender requires the matching receiver deployment; old receivers reject events
without an install ID. Client and receiver source changes alone are not evidence
of production rollout.

### `preparation_usable`

Emitted once per daemon preparation pass when `broker_ready` first makes session
operations available (the same flag exposed to the existing menu bar UI).
`duration_ms` starts at the service preparation pass, excluding earlier account
and controller setup. A pass with an already-ready broker reports approximately
zero. A stale account epoch and repeated broker-ready notifications do not emit
another milestone. It is sent immediately, even if later preparation fails.
This is service availability, not proof of a rendered screen, a successful model
inference or every agent being installed. Individual agent launch can still wait
for its binary, credentials and route; `operation_finished` with `op=preparation`
continues to mean the complete preparation returned successfully.

### `credential_import`

Each preparation gives the cloud computer's agents, and the Magpie there that
the project's agent answers through, the agent sign-ins found on this device
(including when this Mac has no Magpie). Only these fields are sent, never an
account name, an email or a credential:

| Field | Meaning | Values |
| --- | --- | --- |
| `step` | Whether any sign-in reached the cloud computer | `imported`, `no_credentials` |
| `accounts` | How many agents are signed in on the cloud computer afterwards | number |
| `magpie` | Whether a local Magpie's accounts were included | `true`, `false` |
| `rpc_code` | Failures only: which failure it was, when the error carried a code | see [Failure codes](#failure-codes-rpc_code-and-credential_state) |
| `credential_state` | Failures only: whether this device had any agent sign-in or Magpie store to give | `signed_in`, `not_signed_in`, `unknown` (none found, and some agent's credentials could not be read) |
| `outcome`, `error`, `duration_ms` | as above | |

`no_credentials` with `accounts` = 0 means no agent can answer on the cloud
computer; the project channel then asks you to sign in to an agent in the
menu bar (owner event `owner_notice`, see [Owner telemetry](owner-telemetry.md)).

### `ui_hang`

The app's interface did not respond for at least 1 second, with `surface`
(`panel`, `channel`, `thread`, `terminal`, `settings`, `onboarding`, `other`)
and `duration_ms`.

### `relay_disconnected`, `relay_reconnect_step` and `relay_reconnected`

The menu bar app's Fennec service keeps a link (the Relay) from this Mac to
the cloud computer so agents there can run commands on the Mac. These events
count how often that link drops, how long it takes to come back, and which
setup stage each reconnect round spent time or failed in (FEN-1111, FEN-1221).
A drop is a link that had been verified (its first health check passed) and
then ended, or a stop and start of the Fennec service. `relay_disconnected` is
sent for each drop, `relay_reconnect_step` for each setup stage of the first 5
reconnect rounds during that outage, and `relay_reconnected` when the link is
verified again. All three are emitted by the Mac daemon (`client` = `menubar`
or `cli`) and carry the same random UUID v4 `outage_id` in `run_id` (`blob19`)
when `attempts` = 1.

| Field | Meaning |
| --- | --- |
| `step` | `relay_disconnected` / `relay_reconnected`: why it dropped (see below). `relay_reconnect_step`: setup stage (`relay_ssh`, `relay_master`, `relay_tunnel`, `relay_probe`, `relay_probe_rebuild`), or `relay_waiting_paused` |
| `attempts` | `relay_disconnected` / `relay_reconnected`: how many drops (or recoveries) the event stands for, normally 1. `relay_reconnect_step`: 1-based round number in this outage (for a round run, the last round of the run) |
| `duration_ms` | `relay_disconnected`: total time connected before dropping. `relay_reconnect_step`: stage duration (for a round run, the total time of its rounds, each from its start to its end). `relay_reconnected`: total time offline |
| `calls_started` | `relay_reconnected` (when `attempts` = 1): cumulative reconnect rounds attempted during this outage. `relay_reconnect_step`: present only on a round run, the number of consecutive rounds it stands for |
| `outcome`, `error` | `relay_reconnect_step` only: `ok`, `failed`, `timeout`, or `canceled`, and the classified failure reason (`timeout`, `refused`, `auth`, `canceled`, `network`, `unavailable`, `remote_command`, `invalid`, `unknown`) without hostnames, IPs, or raw stderr |
| `run_id` | Random UUID v4 `outage_id` joining `relay_disconnected`, `relay_reconnect_step`, and `relay_reconnected` for the same outage (omitted on folded multi-outage summaries) |

Reconnect round stages (`relay_reconnect_step.step`):

| `step` | Meaning |
| --- | --- |
| `relay_ssh` | Acquiring or handshaking the SSH connection to the cloud computer (`SharedSSH` or `Connect`). On a reconnect round that borrows the shared connection it includes one round trip that checks the connection still answers (FEN-1291) |
| `relay_master` | Cloud resident `connector_prepare` / relay master bootstrap and pairing key setup |
| `relay_tunnel` | Cold pairing/relay/alias setup (when needed) and opening the first reverse bridge |
| `relay_probe` | First end-to-end health probe (`connector_health` -> cloud resident `ProbeMac`). A first probe that ran out of time is tried once more on the same link, so one round can carry two `relay_probe` events (FEN-1291) |
| `relay_probe_rebuild` | First health probe failed specifically while rebuilding the replacement SSH ControlMaster (`ProbeMac` `rebuilding=true`) |
| `relay_waiting_paused` | Not a stage. The cloud computer is paused or stopped, so the Mac stopped reconnecting until it resumes (FEN-1367). Sent once per outage with `outcome` = `ok` and no `duration_ms`; `attempts` is how many rounds the outage had run by then. While it waits, no rounds are run and none are reported |

Note that `ProbeMac` runs inside the cloud computer's resident (`fennec-terminal`):
the cloud resident does not emit separate relay telemetry events, but once it
runs a version with FEN-1221 it classifies OpenSSH stderr locally into a fixed
reason word (`timeout`, `refused`, `auth`, `canceled`, `network`,
`remote_command`) without leaking hostnames, IPs, or raw stderr, so the Mac's
`relay_probe` failure reason is more specific than generic exit status 255.

Drop reasons (`relay_disconnected.step` / `relay_reconnected.step`):

| `step` | Meaning |
| --- | --- |
| `daemon_restart` | The Fennec service stopped and started again: an update, a restart, quitting the app or shutting down the Mac. Sent by the next start |
| `unclean_restart` | The service exited without stopping (it crashed or was killed). Sent by the next start; downtime counts from the last healthy check |
| `rotation` | The service replaced its own link (a new local connector, account or cloud computer) |
| `sleep_wake` | The Mac slept while connected |
| `network_change` | The network changed or went offline |
| `channel_closed` | The cloud computer's end of the connection closed. The Mac cannot tell a server stop from a cut path |
| `eof`, `timeout`, `reset` | The connection ended, stopped answering or was reset |
| `probe_failed` | Health checks through the link failed for another reason |
| `unknown` | None of the above |

The first three are not network drops; leave them out when counting real
drops. `relay_disconnected` and `relay_reconnected` are each sent at most 12
times an hour; during a burst of drops the rest are added up and sent later,
as one event per reason with their total `attempts` and `duration_ms`, so count
drops with `SUM(attempts × _sample_interval)`, not rows. `relay_reconnect_step`
stage events are sent only for the first 5 rounds of each outage and at most
60 an hour, while `relay_reconnected.calls_started` still records the total
rounds attempted during the outage.

An outage that goes past those 5 rounds, or loses a stage event to the hourly
budget, also reports every one of its rounds (from round 1) as round runs
(FEN-1291), so a long recovery can be read back round by round. A round run is
a `relay_reconnect_step` event with `calls_started`: that many consecutive
rounds ended at the same stage (`step`: the first stage that failed, or
`relay_probe` with `outcome` = `ok` for the round that verified the link) with
the same `outcome` and `error`. `attempts` is the last round of the run, so the
run covers rounds `attempts - calls_started + 1` to `attempts`, and
`duration_ms` is their total time. A link that fails the same way round after
round is therefore one event. Round runs have their own budget of 120 an hour;
runs beyond it wait on this Mac (at most 256) and are sent later, so
`timestamp` can be later than the rounds. Select stage events with
`calls_started` unset (`double9 <= 0`) and round runs with `double9 >= 1`.
Sleep is detected from the gap between the
wall clock and the clock that stops while the Mac sleeps; no system logs are
read. The service keeps the link's state in
`~/.config/fennec/ssh/relay-link.json` on this Mac to tell a restart from a
drop and keep the outage ID and round count across restarts; nothing from it is
sent other than these fields.

## Matching a bug report to its events

Signed-in events carry your account ID, so we can find them from your
account. Events from before you signed in (or while signed out) carry only
`install_id`; if you report a problem with those, you can give us that ID:

- **Settings → Export logs** puts it in `telemetry.txt` inside the zip, with
  the current `session_id` (or says that telemetry is off).
- **Settings** shows it under *Share analytics*, with a Copy
  button, while you are signed out (signed in, your events carry the account
  ID instead, so the install ID is not shown).
- **`fen telemetry status`** prints it.

Only then do we know that those events are yours, and only for that report.
We look them up like this (counts use `_sample_interval`, see below):

```sql
SELECT timestamp, blob1 AS event, blob2 AS client, blob3 AS version,
       blob9 AS op, blob10 AS outcome, blob11 AS error, blob12 AS step,
       double2 AS duration_ms, _sample_interval AS weight
FROM fennec_telemetry
WHERE blob7 = '<install_id>' AND timestamp > NOW() - INTERVAL '7' DAY
ORDER BY timestamp
```

```sql
SELECT blob9 AS op, blob10 AS outcome, SUM(_sample_interval) AS events,
       SUM(_sample_interval * double2) / SUM(_sample_interval) AS avg_ms
FROM fennec_telemetry
WHERE blob7 = '<install_id>' AND blob1 = 'operation_finished'
GROUP BY op, outcome
```

## Where it goes and how long it is kept

Clients send events in small batches over HTTPS to
`https://runfennec.com/api/telemetry`, a Cloudflare Worker run by the Fennec
team. It writes production events to `fennec_telemetry` and integration events
(`api.runta.xyz`) to `fennec_telemetry_integration` in Cloudflare Workers
Analytics Engine, which keeps each event for **three months** and then deletes
it. Only the Fennec team can query it. Nothing is sold or shared.

Starting with FEN-1147, the receiver drops events from builds older than
`0.5.45` (pre-`0.5.45` releases, `0.3.<MMDDHHMM>-dev` builds before
`12060353` UTC+8, iOS `0.1.126` and earlier, and unversioned events) before
writing to Analytics Engine, while still returning HTTP 202 so older clients do
not retry.

How each field is stored (for anyone reading queries or the receiver):
`blob1`… are the text fields and `double1`… the numbers, in the order listed
under `columns` in the schema. A field an event does not have is stored as an
empty string or `-1`. `index1` is a random value the receiver makes for each
event; it is not a field and links nothing. Analytics Engine may still store
only a sample of events when there are very many, so queries count with
`SUM(_sample_interval)` rather than `count()`.

## Turning it off

Any of these turns it off; when it is off nothing is sent and the
`install_id` is deleted:

- **Menu bar app:** Settings → *Share analytics*.
- **Fennec Desktop:** uses the same setting as the menu bar app.
- **`fen` command line and the cloud computer:** `fen telemetry off`
  (`fen telemetry on` to turn it back on, `fen telemetry status` to see the state and your `install_id`).
- **Environment:** `FENNEC_TELEMETRY=off` or `DO_NOT_TRACK=1` in the
  environment Fennec runs in.

The cloud sender stays silent until a client has synchronized this preference.
The Mac daemon retries synchronization every five seconds after changes; iOS
synchronizes on preference/identity changes and before board calls. Both
refresh the setting during use. A disconnected client cannot update its guest
until it reconnects. An opt-out from any synchronized installation takes
precedence over other installations opting in. Reenable it on the installation
that disabled it. There is no second cloud switch in the interface.

A separate random preference-source ID is retained locally and in the guest's
private preference file, including while opted out, so another installation
cannot overwrite its opt-out. It is never sent to Analytics Engine. Neither
are the local health files or raw guest diagnostics. Preference changes discard
queued cloud events before the next send, including an off/on change between
flushes. Existing environment opt-outs on the guest still override consent.

## The older preparation failure report

Fennec 0.5.36 to 0.5.38 send a more detailed report when preparing the cloud
computer fails, to `https://runfennec.com/api/preparation-failure`: the step,
exit code, a shortened error message with emails, home folder names and
anything shaped like a secret removed, and the cloud computer's ID. The
receiver only writes it to the Worker's log, which Cloudflare keeps for a few
days at most; it is not stored in Analytics Engine. Later versions no longer
send it; they send the `preparation_failed` event instead, and the
detailed reason stays in the logs on your device and your cloud computer.

### Failure codes: `rpc_code` and `credential_state`

Added by FEN-1319. A failure inside Fennec's own service is a control fault: a
fixed code plus a sentence for the screen. Only the sentence used to reach the
error classifier, so enabling an agent without a sign-in, or before the cloud
computer listed its models, was sent as `error` = `unknown`. The code now
decides `error` (`credentials_required`, `login_required`, `not_signed_in` →
`auth`; `model_unavailable`, `model_selection_required` → `model`;
`provider_import_unsupported` → `provider`; `billing_restricted` → `billing`;
`not_ready`, `runtime_unavailable`, `unavailable`, `cloud_disabled` →
`unavailable`; `consent_required`, `invalid_params` → `invalid`; `not_found`;
`conflict`). A timeout or cancellation still wins, and a code without a kind
stays `unknown`.

`rpc_code` sends the code itself, as one of the values below, on failed
`operation_finished` (including `op` = `agent_location`), failed
`onboarding_action` (`agent_enable`, `credential_import`, `sync_accounts` and
the failed preparation step), `preparation_failed` and failed
`credential_import`. It is left out when the error carried no code. The
sentence, paths, commands and credentials are never sent; a code that is not in
the list is sent as `other`.

| `rpc_code` | Meaning |
| --- | --- |
| `credentials_required` | The agent is not signed in on this device, or its sign-in was not recognised |
| `provider_import_unsupported` | The agent is signed in, but this kind of sign-in cannot be imported automatically |
| `provider_remove_failed` | The agent was turned off, but its credentials stayed on the cloud computer |
| `model_unavailable` | The sign-in was imported, but the cloud computer did not list a model for it in time |
| `model_selection_required` | A model has to be chosen first |
| `consent_required` | Synchronizing the provider was not confirmed |
| `configuration_failed`, `verification_failed` | The cloud computer could not configure or confirm the agent's model |
| `local_gateway_not_found`, `unsupported_agent`, `local_provider_unavailable`, `local_credential_command`, `unsupported_operation` | The local setup cannot be carried to the cloud computer as it is |
| `not_ready`, `runtime_unavailable`, `unavailable`, `cloud_disabled`, `busy` | The cloud computer or the service was not ready for the request |
| `login_required`, `not_signed_in`, `not_installed`, `account_changed`, `billing_restricted` | Account or installation state refused the request |
| `invalid_params`, `not_found`, `conflict`, `internal` | The request itself |
| `operation_outcome_unknown` | A cloud operation (such as account synchronization) lost its connection before answering |
| `operation_failed` | The cloud computer answered the operation with an error; `error` is then the kind the cloud computer gave its own failure, when it sent one |
| `operation_not_confirmed` | The cloud computer's answer was not a result |
| `channel_unavailable` | Reconfigure could not acquire a resident channel to the cloud computer (FEN-1374) |
| `channel_not_ready` | The acquired resident channel was not ready during reconfigure (FEN-1374) |
| `credential_gather_failed` | Gathering local agent or gateway credentials failed before upload (FEN-1374) |
| `cloud_quiesce_failed` | Stopping stale resident services before preparation did not finish (FEN-1374) |
| `other` | A code outside this list |

`credential_state` is sent with a failed `credential_import` and says what this
device recognised, never which account: `signed_in`, `not_signed_in`, or
`unknown` (credentials were found but could not be read, which is not the same
as signed out). On `onboarding_action` it describes the one agent being
enabled; on the `credential_import` event it describes the whole preparation.

Both reuse existing columns on these events only, because all 20 text columns
are taken: `rpc_code` is stored in `blob14` (elsewhere `surface`) and
`credential_state` in `blob13` (elsewhere `route`; `operation_finished` keeps
`route` there and has no `credential_state`). The schema version stays 2.
Availability: the first Mac and cloud build containing this change, and only
after the receiver has the matching schema; an older receiver keeps the event
but drops these two fields and the new `error` value `model`.

### Model wait stages (FEN-1346)

Enabling an agent on the cloud computer imports its sign-in and then waits, up
to 30 seconds, for the cloud computer to list a model of that provider. When
the wait ran out, `agent_enable` failed with `rpc_code` = `model_unavailable`
and nothing said which stage held it up (FEN-1344). The wait now sends one
`onboarding_action` with `step` = `model_wait` when it ends, whether or not a
model came, just before the `agent_enable` result of the same request. It
changes nothing about the wait itself. It carries counts, durations and fixed
words only: no model, provider or account name, no error text, no credential.

| Field | Meaning |
| --- | --- |
| `action` | `success` (a model of the provider was listed), `failed`, or `cancel` (the request was canceled) |
| `agent` | The agent being enabled |
| `duration_ms` | The whole wait |
| `attempts` | Model catalog reads made (one about every 500 ms) |
| `calls_completed` | Of those, reads the cloud computer answered without an error |
| `calls_with_usage` | Of those, reads that listed at least one model of any provider. Above 0 on a failure means the catalog had models, but none of this provider |
| `last_completion_ms` | Time from the start of the wait, which begins right after the import returned, until a read first listed a model of the provider. Absent when none did |
| `error` | Failures only: `no_model` (Magpie said the provider offers no models and a fresh catalog read agreed), the kind of the last catalog read's error when that read failed, or `timeout` (reads were answered until the limit) |
| `rpc_code` | Failures only: the code `agent_enable` fails with, `model_unavailable` or `model_selection_required` |
| `provider_state` | What cloud Magpie's provider list last said of the provider, see below |
| `native_sync` | How the latest push of the agent's own sign-in to the cloud computer went by the end of the wait, see below |

`provider_state` is read from the same Magpie answer the wait already asks
for. Magpie is first asked after a catalog read was answered, so it is
`unprobed` when none was, or when this build cannot ask.

| `provider_state` | Meaning |
| --- | --- |
| `unprobed` | Magpie was not asked |
| `probe_failed` | Magpie did not answer, or its answer could not be read |
| `cached` | Magpie answered with its saved list from before, not its current state |
| `listed` | The provider is there and has models |
| `fetching` | There without models, while Magpie is asking providers for their lists |
| `fetch_pending` | There without models, no list fetched since the wait began and none being asked for: Magpie's next round has not come, or its last request failed and it waits to retry. Magpie does not say which |
| `list_error` | There, and Magpie reports that its list request failed |
| `empty` | There, and a list fetched since the wait began has no models |
| `no_models`, `off` | There, but set to serve no models, or switched off |
| `signed_out` | Not served: the agent is signed out where Magpie looks |
| `excluded` | Not served: Magpie is still waiting for a credential read, or the provider was removed |
| `file_error` | Not there, and Magpie cannot read its providers file |
| `missing` | Not there at all: Magpie has not discovered the sign-in |

With several accounts or providers, the one nearest to offering models is
reported, in the order of the table from `listed` down.

| `native_sync` | Meaning |
| --- | --- |
| `written` | The cloud computer stored the sign-in |
| `skipped` | The cloud agent has its own cloud sign-in, so the Mac's was not written |
| `in_sync` | The cloud computer already had this copy |
| `deferred` | Both computers changed it; the next preparation decides |
| `failed` | The push failed and stays queued |
| `no_link` | The push is queued: no connection, or the cloud computer is too old for it |
| `unavailable` | This device could not read the sign-in |
| `queued` | Queued and not pushed yet |
| `not_allowed` | Synchronizing this agent's sign-in is not turned on |
| `empty` | This device has no sign-in file of this agent to push |
| `idle` | Nothing was queued for this agent since the sync started |
| `none` | The agent has no sign-in file that is synchronized this way |
| `not_running` | The live sync is not running |

All 20 text and 20 number columns are taken, so on `onboarding_action` these
reuse columns the event did not use: `provider_state` is stored in `blob9`
(elsewhere `op`), `native_sync` in `blob20` (elsewhere `message_kind`), and the
counts under the number columns of the same names (`attempts` `double5`,
`calls_completed` `double10`, `calls_with_usage` `double11`,
`last_completion_ms` `double16`, absent stored as -1). The schema version stays
2. Availability: the first Mac build containing this change, and only after the
receiver has the matching schema; an older receiver drops the whole
`model_wait` action.

```sql
SELECT blob15 AS agent, blob10 AS action, blob11 AS error, blob14 AS rpc_code,
       blob9 AS provider_state, blob20 AS native_sync,
       double2 AS wait_ms, double5 AS reads, double10 AS answered, double11 AS with_models, double16 AS first_model_ms
FROM fennec_telemetry
WHERE blob1 = 'onboarding_action' AND blob12 = 'model_wait' AND blob10 != 'success'
```

## Rules for changing telemetry

These keep the data comparable over time and keep this page true.

- **Names.** Events are `snake_case`, a noun then a past-tense verb
  (`operation_finished`, `preparation_failed`). Field names and values are
  `snake_case` too. Timings are always `duration_ms`. A new timed action is a
  new `op` value, not a new event.
- **Fixed fields.** Every client sends all the common fields. Text fields only
  take values from the lists in the schema; adding a value means adding it to
  the schema.
- **One change, three places.** Any change touches the schema, the receiver
  (which reads the schema), and this page in the same pull request.
  `website/deploy/telemetry.test.js` and `internal/telemetry` tests check that
  they agree.
- **Versions.** Adding an event, a field or a value is backwards compatible
  and keeps `schema` the same. Changing what an existing field or value means,
  or removing one, raises `schema`, so queries can tell old and new events
  apart. Storage columns are only ever appended, never reused for another
  field.
- **Nothing personal.** Apart from `user_id`, no field may hold free text,
  identifiers of a person or their data, or anything listed under
  [What is never collected](#what-is-never-collected).


## Usage inventory and onboarding (FEN-1259)

The receiver's `website/deploy/telemetry-schema.json` is the complete event and
field inventory. This audit retains the operation, owner/reply, updater,
preparation, relay, credential-import and service lifecycle families: they still
answer reliability or latency questions. No free text is added.

| Family | Existing coverage | Gap / decision |
| --- | --- | --- |
| Login / daily snapshots | `operation_finished` (`op=login`, `outcome=ok`), `signed_in_snapshot`, account-bearing activity | Include restored and older signed-in accounts; missing UUIDs cannot be recovered. |
| Preparation | successful `operation_finished` (`op=preparation`); anonymous `preparation_usable` / `preparation_step` | Anonymous timings must remain anonymous; never join them to a person. |
| Cloud selection | successful `agent_location`, `agent_location_snapshot` | Existing cloud configuration is evidence of enablement; a consent click alone is not. |
| Session launches | `cloud_session_started` (`step=interactive/background/thread`) | Launch journal intent, no harness, can include failed starts; retain as historical requests, never sum with creation events. |
| Session activity / exits | `cloud_sessions_active`, `cloud_session_exited` | Heartbeats and exits are not daily creations. Retain for activity/reliability. |
| Old project/message/reply funnel | operation and owner/reply events | Retire as the primary onboarding funnel; keep events for latency and historical readiness evidence. |
| `queue_service` heartbeat | legacy thread-service health | Candidate for removal after consumers migrate to `thread_service_started/stopped`; not removed while older clients/queries use it. |

### New event contract

| Event | Fields | Existing AE slots |
| --- | --- | --- |
| `onboarding_step` (FEN-1258 sender) | `step=signed_in/cloud_ready/agent_enabled/first_cloud_session`; `agent` on the last two | step → blob12, agent → blob15 |
| `agent_cloud_toggle` (FEN-1258 sender) | `agent`, `action=enable/disable`, `result=confirm/cancel` | agent → blob15, action → blob9, result → blob10 |
| `agent_session_created` | `agent`, `location=local/cloud`, `step=interactive/background/thread` | agent → blob15, location → blob14, step → blob12 |

`agent` is allowlisted: claude, codex, agy, pi, kimi, cursor, opencode, grok,
zcode, other. Schema 2 and all 20 blob / 20 double positions remain unchanged.
The per-event `columns` aliases only select sanitized enum fields. Other event
meanings in those slots do not change. Common account UUID, installation,
client, version and environment retain the existing privacy/opt-out behavior.
Never send titles, paths, command arguments, content, credentials or session IDs.

Cloud creation comes from confirmed Herdr terminal records (`terminal.list all`),
not the pre-spawn journal. A separate persisted creation-time watermark starts
at installation of this observer, scans every 30 seconds, and includes terminals
that already finished. Shells and native-login terminals are excluded. Reattach
and repeated scans do not create another event. First install does not backfill.
As with the existing observers, delivery is best effort: disabled telemetry,
crashes, failed mark writes, a full sender queue or terminals pruned while the
resident is offline can lose or repeat observations. No exactly-once guarantee.

Local coverage is interactive dispatch through Fennec, handed to the existing
Mac daemon immediately before exec, with a 100 ms local-socket budget. It is
not a confirmed agent conversation: an exec failure can overcount. Direct native
CLI launches, bypassed/headless subprocesses, management/help/version commands,
missing daemons and telemetry opt-out are not observed. No arguments leave the
process. Cloud and local rows stay separate in the dashboard.

### Dashboard and historical interpretation

`https://dashboard.fennec/#onboarding` shows cumulative steps through the chosen
end date, Users and evidence Events, plus every retained account UUID and its
furthest observed stage (explicit `onboarding_step` or inferred). This panel alone
includes pre-0.5.45 retained rows to avoid dropping old signed-in accounts;
other panels retain the existing version floor. Environment and explicit
client/channel/platform filters apply. Internal/test accounts remain included.
Any account-bearing activity proves sign-in. Successful cloud preparation or
legacy project/message/reply activity supports cloud-ready; cloud selection or
cloud session activity supports enabled; launch requests support an inferred
first session. A new confirmed cloud creation also supports completion.
Toggle confirm/cancel alone never advances the funnel. These are reached
milestones, not current enabled/disabled settings. Events count supporting
observations and can support more than one step; Users deduplicate by account.
Signed-in Events count only explicit milestones, successful logins and signed-in
snapshots; inferred accounts can have zero sign-in events. Background activity
proves account presence but is not counted as a login.

`#agent-sessions` shows UTC+8 receipt-day session totals by harness/location and
by account/harness/location/kind. These are daily, not cumulative. Legacy cloud
requests are a separate table with unknown harness, never added to confirmed
creations. Empty new-event data means no observations, not zero usage.
Counts use `_sample_interval`; distinct users are sampled observations.

Analytics Engine retains only three months. The list includes all identifiable
signed-in users in retained telemetry, not a lifetime registered-account roster.
Unknown-account login counts remain visible and cannot be assigned by guessing;
no email/database lookup is introduced. Previously dropped versions, opted-out
users and expired rows cannot be reconstructed. At the 10,000-row query cap the
panel reports unavailable rather than silently presenting partial totals.

### Version availability

Existing cloud launch requests began with FEN-1115; FEN-1159 fixes restart
replays. Exit harness data begins with FEN-1254, but cannot be substituted for
creation-day counts. `agent_session_created` starts with the first Mac release
containing FEN-1259 (and its installed cloud terminal), not with server deployment.
`onboarding_step` / `agent_cloud_toggle` start with the release containing
FEN-1258. At implementation time the latest stable release is recorded in the
FEN-1259 delivery report; do not assign a future release number before publication.

## Detailed onboarding observations (FEN-1259 follow-up)

`onboarding_action` extends the same schema-2 sender, native `telemetry.record`
bridge, receiver allowlist and AE dataset. It does not replace `onboarding_step`
or `agent_cloud_toggle`. Common properties are `user_id`, `version`, `os`, `arch`,
`client`, `channel`, `env`, installation/process IDs and occurrence time.
The receiver requires an account, a valid `step`, and a valid `action`.

| Step | Trigger / actions | Extra properties |
| --- | --- | --- |
| `sign_in` | Sign-in page shown/closed, button submit/cancel, login operation start/success/failed/cancel; milestone success also covers restored login | safe `error`, operation `duration_ms` |
| `checklist` | Checklist shown, action click, hide = skip, visibility close | visible dwell `duration_ms` on close |
| `cloud_request` | Preparation pass start; current checklist step shown/click/close | `attempts`, visible dwell |
| `allocating` | Actual create-shared-runtime request start/success/failed/cancel | operation duration, safe error |
| `resolve_start` | Actual runtime start/resume request start/success/failed/cancel | operation duration, safe error |
| `resolve_wait_ready` | Ready polling start/success/failed/cancel, including deadline | operation duration, safe error |
| Existing preparation steps (`prepare`, `resolve`, `starting`, `installing_session_service`, `starting_magpie`, `configuring_routes`, etc.) | State transitions start/success; actual preparation failure reports the failed step immediately | duration, error, attempts |
| `cloud_ready` | Actual completed preparation / observed ready milestone success | operation duration when available |
| `agents_page` | Enter Agents click, actually visible shown/close | visible dwell |
| `agent_list` | List discovery start/success/failed; actual visible nonempty list shown/close | failure `unavailable`, visible dwell |
| `agent_detail` | Actual user click vs expanded detail shown/close (auto-expand is shown only) | `agent`, visible dwell |
| `agent_consent` | Enable modal shown, confirm submit, cancel (including dismissal through its cancel callback) | `agent`, modal duration |
| `agent_enable` | Toggle click; `takeover.set` start/success/failed/cancel | `agent`, duration, safe error, `rpc_code` on failure; success means request completed, not usable route |
| `credential_import` | Cloud Magpie import start and actual response success/failed/cancel; missing local credentials fail with `auth`, unavailable transport with `unavailable` | `agent` for native/agent-scoped imports; bulk Magpie import has no single agent; duration, safe error, `rpc_code` on failure, and `credential_state` when the agent's own sign-in decided the failure |
| `model_wait` | After a sign-in was imported, the bounded wait for the cloud computer to list a model of that provider: success/failed/cancel, sent only when the wait ran | `agent`, duration and the stage fields under [Model wait stages](#model-wait-stages-fen-1346); `rpc_code` and `error` on failure |
| `sync_accounts` | Existing preparation account synchronization transport start/success/failed/cancel | duration, safe error, `rpc_code` on failure; distinct from explicit provider import |
| `agent_enabled` | Observed transition to active usable cloud agent success; current checklist step shown/click/close | `agent` for success, visible dwell |
| `session_create` / `session_harness` | Desktop New session click; selector shown/click/submit/close | selected `agent`; shell selections are not agent sessions |
| `session_request` | Desktop control request or CLI launch-broker request/plan start/success/failed/cancel, including failures before reaching cloud | `agent`, duration, safe error; plan success is not terminal creation |
| `session_launch` | Cloud `LocalRuntime.Launch` start/success/failed/cancel for agent sessions | `agent`, duration, safe error; attempts/resumes can repeat, never use this event as the daily session count |
| `first_cloud_session` | Current checklist step shown/click/close and observed first-session milestone success | `agent` for success, visible dwell |

`action` is one of `shown/click/submit/start/success/failed/skip/close/cancel`.
Only actions that exist at a boundary are emitted: background allocation does
not manufacture a click or skip. The new module observes the FEN-1258 interface;
poll-driven rerenders do not repeat exposure events. Tab changes, panel blur,
visibility changes and page hide end visible dwell; a process crash cannot emit
close and is not assigned a fabricated duration. Selector close also occurs
when a choice is accepted; it is not itself proof of abandonment.

`duration_ms` is the actual operation duration or visible dwell as specified
above. `retry_delay_ms` is reused **only for this event** as elapsed milliseconds
since the preceding onboarding action recorded in this sender process/account;
-1 means no preceding observation. It is not a cross-device journey duration or
wall-clock time since an inferred historical milestone. Account-ID-delayed
observations are released together, so their inter-event delay is not a measure
of time spent on the login page; use explicit dwell/operation duration instead.
`step` uses blob12, `action` borrows outcome/blob10, `agent` borrows method/blob15,
error uses blob11, duration uses double2, previous elapsed uses double14. No AE
columns are added or historical column meanings changed.

Account attribution uses a bounded, in-memory wait (up to 200 events / two
minutes) while login resolves its ID. Successful login and onboarding events
never fall back to anonymous emission on expiry or sign-out. Telemetry-off
clears held observations. A person who never signs in has no account ID to
attach: existing anonymous login diagnostics remain available, but cannot be
invented as an account in this funnel. No titles, paths, commands, messages,
credential contents, provider account names, raw error strings or email are sent.

The dashboard keeps the historical four-stage account inventory and adds
observed detailed stages, all actions/dwell, safe failure reasons and each
account's last observed action. Users are distinct observed accounts; Events
are weighted by AE sampling. Missing next is an account-set difference through
the selected cutoff, not subtraction of independent totals or proof of ordered
conversion. Optional paths (auto-expanded details, existing credentials, terminal
launch instead of Desktop selection), mixed client versions, sampling and dropped
telemetry can all produce gaps. No observations is shown explicitly before these
clients ship. Raw detail query limits produce unavailable results, never partial
totals. The detailed stages do not backfill old users with invented actions.

Availability: first Mac/Desktop/CLI and cloud deployment containing this
follow-up, on top of FEN-1258 `333a1012`. No released version is claimed until it
actually contains the change. iOS has no new UI call sites in this task; its cloud
launches use the shared backend after cloud upgrade. Daily session counts remain
`agent_session_created`, never counts of onboarding attempts or launch requests.

FEN-1262: Get started terminal actions use `onboarding_action` with
`step=first_cloud_session`, the selected `agent`, and `action=submit` for
Open in Terminal or `action=click` for Copy. Opening failures use `action=failed`
and `error=refused/unavailable`. Opening a terminal is not the milestone: the existing
real cloud-session observation emits completion. These controls are excluded
from the generic checklist click observer to avoid counting both paths alike.

#### First cloud session attempts

FEN-1316: FEN-1315 could not tell what happened after an Open in Terminal
click: an opened terminal sent nothing, and the cloud computer's session
events could not be tied to the click. Each click now makes one random
attempt ID (UUID v4), sent as `run_id` (`blob19`, an existing column):

| Where | Event | Meaning |
| --- | --- | --- |
| Mac | `onboarding_action` `first_cloud_session` / `submit` | The click |
| Mac | `onboarding_action` `first_cloud_session` / `success` **with** `run_id` | The system terminal opened the agent command (a receipt, new) |
| Mac | `onboarding_action` `first_cloud_session` / `failed` | The terminal could not be opened (`error` `refused` / `unavailable`) |
| Cloud computer | `cloud_session_started`, `agent_session_created` | The session this click's command launched / its confirmed terminal |
| Cloud computer | `cloud_session_exited` | How it ended: `op` (Herdr's reason), `exit_code`, `status` (signal), `duration_ms` |

`first_cloud_session` / `success` **without** `run_id` is still the milestone
(a live cloud session seen by the menu bar app); only rows with `run_id` are
terminal receipts. The exit's reason fields are sent for every session, so an
exit within the first minute is `duration_ms < 60000` on the attempt's
`cloud_session_exited`; no conversation, output or command line is sent.

The ID is made in the panel, written into the temporary `.command` file as the
environment variable `FENNEC_LAUNCH_ATTEMPT` (never on the visible command
line), read and removed from the environment by the agent command, and put on
the cloud terminal as the label `fennec.attempt`. It names nothing: it is not
the session ID and is used for nothing but these events. Only a lower-case
UUID v4 is accepted at each hop. A session started any other way, a Copy
click, or a cloud computer or Mac older than this change has no `run_id`, and
an agent that runs on the Mac starts no cloud session at all.

```sql
SELECT blob19 AS attempt, blob1 AS event, blob2 AS client, blob10 AS action, blob9 AS reason,
       double4 AS exit_code, double3 AS signal, double2 AS duration_ms,
       IF(double8 > 0, double8, toUnixTimestamp(timestamp) * 1000) AS at_ms
FROM fennec_telemetry
WHERE blob16 = '<account ID>' AND blob19 != ''
  AND ((blob1 = 'onboarding_action' AND blob12 = 'first_cloud_session')
    OR blob1 IN ('cloud_session_started', 'agent_session_created', 'cloud_session_exited'))
ORDER BY attempt, at_ms
```

### Update download transfer measurements (FEN-1347)

`operation_finished` with `op=update_download` and the staging `update_state`
rows carry these optional fields. Older senders omit them (numeric columns -1).

| Field | AE column | Meaning |
|---|---|---|
| `download_method` | blob15 | Last attempt's `parallel`, `single`, or `fallback` (single stream after a range decision or a failed parallel attempt). |
| `fallback_reason` | blob13 | Fixed category: `range_ignored` (probe returned 200), `invalid_content_range`, `range_unsatisfiable`, `below_threshold` (probed size), `size_mismatch`, or `parallel_error` (a later attempt actually selected single after parallel failed). |
| `download_parts` | double9 | Number of part transfers needed in the last attempt; normally 4 for parallel, 1 for single, 0 if entirely cached. Excludes the range probe and already complete part files. |
| `download_bytes` | double10 | Response body bytes actually read across all attempts, including probes, partial failed reads and repeated bytes; excludes bytes reused from disk and HTTP/TLS overhead. |
| `package_bytes` | double11 | Archive size from response/probe, falling back to release metadata; 0 means unknown. |
| `download_ms` | double16 | Sum of active download attempt wall times, including request/probe latency, excluding retry backoff, SHA verification, joining parts, unpacking, signature checking and preparation. Parallel spans overlap, so their times are not added individually. |

The existing `duration_ms` remains the complete staging duration. An initial
state before asset fetching has no transfer measurements. State rows thereafter
are cumulative snapshots. A parallel error still retries according to the
existing policy; it does not introduce a single-stream fallback. A successful
parallel retry reports parallel. No URL, path, response header or error text is
sent. Event column aliases fall back to the original field for other operations
(e.g. login method and HTTP route), preserving their historical storage.

### Update feed diagnostics (FEN-1399)

`operation_finished op=update_check` distinguishes `error=timeout` (including
checksum requests) from `error=metadata` (incomplete or failed metadata), and
retains `canceled`. A failed feed never supplies an unverified target ZIP to
staging. The R2 feed and its checksum mirrors have a 10-second budget; GitHub
feed fallback uses the remaining part of the shared 30-second check budget.
A shorter caller deadline and cancellation always win.

| Field | AE column | Meaning |
|---|---|---|
| `update_source` | blob13 | Final feed source: `r2`, `github`, or `custom`; not the ZIP or checksum host. |
| `target_version` | blob20 | Final attempt's parsed numeric release version (`N.N.N` only), if known. Custom suffixes and build metadata are omitted. Sender `version` is unchanged. |
| `update_stage` | blob12 | `feed`, `checksum`, `asset`, or `complete`. |
| `update_reason` | blob15 | `ok`, `fallback` (recovered through GitHub), `request_failed`, `http_status`, `invalid_response`, `missing_asset`, `missing_url`, `missing_digest`, `timeout`, or `canceled`. |

HTTP status is retained in `status` when the final error carries it. These
optional aliases apply only to `update_check` and reuse its route/message_kind/step/method slots.
Common project/message/run identity columns are never overridden. Other operations
keep their existing column meanings; old update checks without the new fields
retain their original values. Initial and
intermediate requests are not separate operation completions. A successful
fallback reports its selected release and `github/complete/fallback`; it does
not claim that R2 succeeded. A failed fallback reports its final attempt, while
both typed errors remain available locally. No URL, path, header, asset name,
error message or custom version suffix is uploaded. Deploy the receiver changes
before expecting these new fields or `metadata` to be retained in production.
