# FEN-1337 backend parity audit

- Resident cloud stats use internal/runtime.SystemMetrics, including history and network rates; Fenbase had no server metrics endpoint. Added runtime.metrics and machines.list, with the same fields, live sampling and owner authorization.
- Resident workers use internal/tailnet, not compute leases or the paired Mac. Added the same status/login/logout/add/remove/primary/this_mac operations. Tenant-owned state, service names, SSH keys, probe caches and short socket paths are isolated. Enrolled workers are included in session SSH machines through the existing scoped SSH agent and pinned host keys.
- Resident Providers use Magpie /api/providers and its account/key/sign-in operations. provider.profile is an agent routing profile, not a provider account. Added magpie.providers with the shared path allowlist, provider removal semantics, scoped web processes and existing localhost OAuth callback bridge over Fenbase RPC. Operator config magpie_binary selects the same pinned Magpie binary; no credential imports from the Mac are implicit.
- Agents: harness.list is protocol capability metadata, not installation/account state. Added agents.list using the shared agent catalog and actual executable availability. Existing provider.account, provider.models, provider.configure and provider.model.set remain scoped. The dev VM has no configured harness commands; do not label harness capabilities as installed agents.
- Sessions: existing sessions.list/attach/send/read/stop and daemon Fenbase listing adapter already exist; session ownership/routing stays explicit. Menubar keeps the existing session renderer.

## Shared Menubar integration (FEN-1337)

Use fenbase.call op runtime.metrics for the existing runtime metrics renderer, tailnet.status (params probe:true) for worker rows, and the same tailnet.* operation names for controls. machines.list aggregates cloud/tailnet/paired data. Use magpie.providers with the unchanged params {method,path,body} for the existing provider list and account/API-key dialogs; daemon wraps it with the existing OAuth bridge. Use agents.list for catalog rows; provider.account/models for per-agent detail. Retain compute.list for leases and machine.read for paired Mac only. Never synthesize a cloud machine as a lease or provider accounts from routing profiles.

Menubar now routes the shared metrics, workers, agent discovery and provider management calls through the selected service. Duplicate Fenbase lists are removed. Service changes discard provider editors/pending requests, worker dialogs/cache and telemetry history; late replies cannot repaint another context. The paired local Mac is not counted as a Fenbase worker without enrollment. Agents show configured harness installation state using the existing catalog rows; Runta takeover controls are not applied to Fenbase harnesses.

Development VM provider accounts and Tailscale identity must be authorized independently; production cloud/Mac credentials are not copied. Mac provider import now uses the same local discovery and selection UI, captured Fenbase link, native-to-Magpie conversion, scoped SyncMagpie merge and explicit provider unhide. Import consent is scoped to server/user/workspace and never enables Runta sync. Tailscale installed successfully on fenbase-dev. Runta-hosted deployments need the same `*.tailscale.com` TLS passthrough rule as Fennec (`internal/runta/passthrough.go`); without it registration returns HTTP 400. The dev VM now has that rule and has produced an authorization URL. Joining awaits the owner's browser authorization; real worker enrollment remains unverified.


## Provider import and agent installation

`providers.local_imports` is handled on the Mac by `fenbase.call`: list contains account labels only; import_agent/import_magpie sends only the selected credential stores to the owner-only `providers.import` endpoint. The server reuses credential validation, refresh-aware merge and explicit provider unhide in the scoped service home. No secrets are returned to the WebView.

`agents.install` validates the shared installer allowlist and starts a bounded, deduplicated background installation in the user/workspace service home using Fennec's NodeSetupScript and EnsureAgentScript. `agents.list` reports executable presence plus installing/install_error; the existing agent row offers installation, progress, retry and completion. Installation does not imply a configured session model or certified harness launch profile. Operator profiles remain separate from installed binaries.

## Session launch

A session of an installed agent starts without operator configuration: the server derives the launch profile from the workspace's installed executable and enables the imported account's native profile at the first start (see README, Harness setup). The sandbox proxy binds each allowed provider host on its real port inside the private network namespace, which real HTTPS providers need. On the Mac, `sessions.read` returns `{terminal, screen}` like the cloud computer, and the Menubar session view opens its terminal on `fen fenbase attach --context NAME SESSION` for a live session. The Menubar has no control that creates a session for either service; `sessions.start` with `backend: "fenbase"` creates one.

## Agent defaults and local sessions (FEN-1340)

The shared Agents fold now uses Fenbase `agents.settings` / `agents.settings.set`
for cloud/local location, and `model.get` / `model.set` for the existing native
model and reasoning-effort picker. Preferences are workspace-owner scoped in the
Fenbase journal. Existing installations default to cloud. These are defaults for
new sessions; model changes do not unload running hosts. Account read/sign-out
uses the selected service; a local account operation explicitly uses this Mac.

The Mac daemon's `sessions.start {backend:"fenbase",agent:...}` reads those
preferences before launching. Cloud sessions retain the FEN-1339 harness path.
Local sessions use the existing local-agent resolver and resident terminal core,
with context-scoped labels and Fenbase-selected model/effort arguments. They are
included in the same session listing and support read, send, stop and CLI attach.
The attach command pins its context. Local credentials stay on the Mac.

Control comparison:

| Tab | Controls | Fenbase behavior |
| --- | --- | --- |
| Sessions | Refresh, groups/counts, row expansion, terminal input/resize, stop menu, copy attach | Same UI, Fenbase cloud sessions plus context-scoped local terminals |
| Sessions | Open in browser | Enabled: the Mac daemon serves the same loopback browser terminal and bridges it to the session's attach terminal (FEN-1341) |
| Agents | Fold, show more/less, install/progress/retry | Shared rows; installation remains a scoped server operation |
| Agents | Run in cloud, location | Persisted on Fenbase; new Mac daemon sessions launch on cloud or this Mac |
| Agents | Native model, effort, new-session note | Shared picker and native catalog; saved on Fenbase, running hosts stay loaded |
| Agents | Account identity, refresh, sign out | Cloud uses scoped Fenbase accounts, local uses the Mac's native account |
| Agents | Cloud account sign-in/import | Providers import works; a signed-out agent also offers Sign in on cloud, which runs the agent's own sign-in on the server in a browser terminal (FEN-1341) |
| Agents | Cross-provider Magpie model routing | Codex and Claude Code list the workspace gateway's other-provider models in the same picker; choosing one routes new sessions through the scoped gateway (FEN-1341) |
| Providers | Account list, presets, API-key/OAuth dialogs, refresh/delete, local import/consent | Existing shared management calls the scoped Fenbase Magpie service; OAuth still needs the person's consent |
| Machines | Cloud details/metrics, this Mac details/metrics, worker rows | Shared renderers; this Mac is no longer hidden |
| Machines | Tailnet login/logout, add/remove, primary, allow this Mac | Existing scoped Fenbase tailnet operations; enrollment still requires authorization |

Known limits: worker computers can execute tools/builds but are not agent-host
locations in the current Menubar implementation (Fennec itself has a cloud/local
switch, not a worker agent-host selector). A remote worker host, credential scope,
terminal attachment and recovery protocol must exist before offering it here.
Local sessions are recorded on the server and resumable on their own Mac (see
FEN-1341 below); another client reads them but cannot run them. The local command
builder accepts models/effort only for agents supported by Fennec's shared
threadrunner; unsupported choices fail instead of silently choosing another model.
Codex Desktop remains a cloud harness; local desktop-app launch is not a local
CLI session. No new Menubar New Session control is added (neither backend had one).

The experimental service selector is not a global CLI interception selector.
Existing ordinary `codex`/other shims and unqualified Fennec operations keep
Fennec routing; use the explicit Fenbase daemon session API or attach command.
Raw server `session.create` cannot host a process on the caller's Mac and rejects
a local default rather than silently launching it in the cloud. Global shim
switching needs an explicit daemon-owned active-service protocol (a saved context
or the experimental feature flag must not redirect existing Fennec operations).

Verified on fenbase-dev and the installed Mac build: cloud `snowy-barley` returned
`FEN1340_CLOUD_OK`; local `tomato-cookie` returned `FEN1340_LOCAL_OK`, both listed
and stopped. The signed-in Codex provider supplies nine native choices including
GPT-6 Astra. `light-butter` retained its GPT-6.2 Sol runtime after model/location
changes and returned `FEN1340_MODEL_OK`; newly created `reef-food` used GPT-6
Astra. Original defaults were restored. Location survived a server restart.

## Closing the FEN-1340 gaps (FEN-1341)

Browser terminal. `sessions.browser {backend:"fenbase"}` returns the same
loopback URL as Fennec. The daemon runs its own `fen fenbase attach` for the
session on a pseudo-terminal and carries it over the existing browser-terminal
frames, so cloud and local sessions share one path. A server terminal (agent
sign-in) is carried through the owner-only `terminal.read` (long poll after a
byte offset), `terminal.write` and `terminal.resize` operations.

Local sessions. `session.create {location:"local",host}` makes a server record
for a session that runs on its owner's Mac; the Mac uses the server's session
ID for its terminal. The daemon uploads the agent's transcript as
`turn.started` / `item.updated` / `turn.completed` events with
`session.record {state,native_id,cursor,next,events}`; the cursor makes a
repeated upload harmless and a mismatch returns `conflict` with the server's
cursor. Every client lists the session with its host, state, model and project
and reads its trajectory. `sessions.resume` on the hosting Mac relaunches the
agent with its own resume arguments under the same ID. Start, input, stop and
fork from the server answer `local_session` and name the host: the agent's
credentials and files stay on that Mac, so another client cannot run it.

Per-session model and project. `session.create {model,project}` stores both on
the session. A native model is written to that session's own agent home at
start and never changes the workspace default; a `provider/model` of the
gateway starts that one session through the gateway; an unknown model fails
the start with `model_unavailable`. `project` is the workspace board's project
by ID or name and needs an initialized board. The daemon's `sessions.start
{backend:"fenbase",model,project}` passes both for cloud and local sessions
and opens the session with the same project introduction as Fennec.

Gateway routing. Each scoped Magpie process serves its gateway on a persisted
loopback port (`.config/fennec/gateway-port` in the workspace home).
`magpie.gateway` lists its models and each agent's route. `model.get` adds
`gateway_models`, `route_mode` and `route_model`; `model.set` with a
`provider/model` writes the agent's gateway configuration and switches its
profile to `magpie`, and with one of the agent's own models returns it to
`native`. Only Codex (and Codex Desktop) and Claude Code have gateway
configurations here; other agents keep their own models.

Agent sign-in. `agent.login.start|finish|cancel` take the agent in `agent` and
the login ID as the request's session (the client reserves `session_id` for
it). Start stages the login in the workspace home and opens the agent's own
sign-in there as `fenbase _login`, with only that home in its environment.
A sign-in that exits cleanly is activated and the agent's native profile is
enabled; cancel stops the terminal and discards what it wrote. Supported
agents are the ones Fennec signs in this way: codex, claude, pi, kimi, zcode,
cursor and grok.

Checked on fenbase-dev (2026-12-11): a Codex session created with a model
other than the default and bound to the board project answered on that model;
a Claude Code session with `codex/gpt-6-luna`, and another after making that
the agent's default, answered through the gateway (the gateway's call log shows
agent claude, provider codex, status 200); the default was returned to native.
A Pi sign-in opened, showed its prompt over `terminal.read`, resized and was
canceled with every existing account still signed in. A new API-key provider
was added, given a second key, had that key removed and was deleted, leaving
the two existing accounts unchanged. An OAuth sign-in was started (state
waiting, authorization link issued), polled and canceled; finishing one needs
the person's consent in a browser, so it was not completed. A local session
record accepted its events, reported a cursor conflict, refused a foreign
event kind and refused server-side start and input.

Checked on the MacBook with the installed build 0.3.12112023-dev (58e88517):
`sessions.browser` returned a loopback URL for a cloud session started with
its own model and project; the page loaded and the socket carried metadata,
receipt, data and input credit, showed the reply and answered a typed prompt.
A local session with its own model and project was recorded on the server
with its host and three events, opened in the browser terminal, was readable
from the server after it stopped, resumed under the same ID and recalled its
earlier reply (six events). A Pi sign-in started from the daemon showed its
prompt in the browser terminal and was canceled; the other accounts stayed
signed in. Test sessions were deleted and the agent location restored.

Not changed: ordinary `codex` and other shims still do not follow the selected
service, and worker computers are still not agent hosts.

## FEN-1340 visual parity correction

The Menubar is the shared WKWebView renderer (`native/macos/UI/panel.js`),
not a separate SwiftUI Agents view. Both backends continue to use its agent row,
fold, switch, model trigger/menu, provider management and machine cards.
Fenbase provider-managed agents now use the provider-managed presentation: no
extra location selector or native account card/effort row. The location remains
in the row header and the Run in cloud switch changes it. Native-only agents
retain the same native account presentation as Fennec. Model choices carry the
shared provider icon/group metadata; defaults remain service scoped.

The extra tenth entry was `codex-desktop`: server discovery resolved that alias
to the installed Codex CLI, incorrectly claiming a desktop app was installed.
Server discovery now returns the nine CLI entries in the shared catalog order.
Fennec can still show a real locally discovered Codex Desktop application; this
is a client capability, not a second CLI on the Fenbase server.

Removed the stale Fenbase CSS rule hiding the shared This Mac metrics card.
Provider/session counts, machine status and available models remain real data
from each service; they need not have identical values.

## Full Agents model rows and Providers disable controls (FEN-1342)

Gateway configuration (`fenbase/magpie_routes.go`) now covers all seven
provider-managed CLI agents (`codex`, `claude`, `pi`, `kimi`, `zcode`,
`opencode`, `grok`), matching `internal/agentconfig.Gateway` and leaving
native-only `agy` and `cursor` on their native accounts. `magpie.gateway`
returns the workspace gateway model catalog and all seven agent routes;
`model.get` and `model.set` handle agents without native model files (`zcode`,
`opencode`, `grok`) and return updated `routes`.

Menubar (`native/macos/Fennec.swift` and `native/macos/UI/panel.js`) now feeds
Fenbase `magpie.gateway` directly into the shared `renderModelCatalog` and
`renderRouteResults` flow, so all nine agents render the same expanded controls
as Fennec (Run in cloud + gateway Model picker for the seven provider-managed
agents, Run in cloud + native account card for `agy` and `cursor`). Switching
between Fennec and Fenbase clears and reloads gateway models and routes without
cross-service leakage.

Providers disable controls (`/api/provider/off`, `/api/provider/on`,
`/api/login/off`, `/api/login/on`) share the same Magpie allowlist and UI
(`providers.js`). The per-account power button appears whenever a provider has
multiple accounts or a disabled account (`logins.length > 1 || !login.on`), and
the provider-level Disconnect/Connect button is always available.

## Remaining Menubar audit (FEN-1359)

The normal UI continues to use the same row renderers. No new visual system or
ordinary CLI-shim routing is introduced.

| Area | Fennec versus Fenbase before this change | Result / review path |
| --- | --- | --- |
| Session titles | Fenbase omitted its existing first-prompt title; the adapter discarded local terminal titles | Return the existing trajectory title and preserve terminal title; Sessions rows |
| Session state | Working/blocked/idle/error already share the renderer; archived server records were marked live | Mark archived records exited, like stopped records; Sessions excludes exited rows |
| Session hierarchy/background | Adapter dropped terminal parent and background labels | Preserve both and map stored parent IDs; shared Sessions tree/filter |
| Session open/attach | Same inline terminal, copy command and browser terminal; explicit context attach already exists | Retained; expand a Sessions row, copy attach or open browser |
| Stop and refresh | Old service replies could overwrite a new list or stop a same-ID row; an unchanged successful reply after failure did not clear the error | Guard list/stop replies by service generation, invalidate read replies and failed-list cache |
| CLI list | Only low-level `fen fenbase call sessions.list`; ordinary list has no context selector | Add `fen fenbase sessions [--context NAME]` and explicit `fen sessions --context NAME`; JSON output, like ordinary list |
| Running location | Fenbase records local host/location; neither Menubar renderer displays a location column | No new column: product decision below |
| Account | Avatar/name opens the shared Account page, still showing the signed-in Runta account and its billing | Billing ownership is undecided; retained without invented Fenbase plan/quota |
| Settings | Theme, language, startup, notification sound, privacy, terminal choice and import are local app preferences; worker/Tailscale operations already use serviceCall | Shared settings retained; Settings from footer |
| Resource card/stats | Cloud CPU/memory/disk/network uses the shared metrics collector and renderer; This Mac was sampled only on tab entry; failed remote refresh kept old values | Return actual server memory capacity instead of falling through to the 16 GB UI default; sample This Mac while Machines is visible; show existing unavailable state on failed cloud metrics |
| Notifications/activity | Local device approvals/audit and local notification settings remain local; server operations.audit and canonical notifications exist separately | Keep device activity scope; remote push registration and aggregation are decisions below |
| Automatic/manual refresh | Sessions polls every 2 seconds; machine metrics every second; worker state every 5 seconds; provider usage every 120 seconds while visible | Preserve cadence and shared controls; fix recovery and cross-service stale responses above |

### Decisions still needed

- Define Fenbase identity versus the Runta profile, plan, payment methods, usage
  and quota ownership before changing Account or its billing actions.
- Decide whether both services should gain a running-location field in Sessions;
  neither currently renders it. Worker-hosted agent execution is a separate
  backend capability, not a different label for cloud sessions.
- Decide client `/v1` migration and notification/push credential ownership.
  Local Mac security activity must not be silently replaced by server execution
  audit; a combined remote activity feed needs an explicit scope decision.
- Decided in FEN-1380: plain `codex` and other terminal commands, Desktop,
  the menu bar and `fen` follow one selected service; see "The selected
  service" in `docs/fenbase-connection.md`.

Validation follows the project delivery policy: no feature-thread compilation
or test suite gate. Regression coverage for metadata preservation is committed
for nightly. Shared build/delivery and development-server deployment are recorded
in the request report.

## Desktop parity audit (FEN-1363)

All `fenbase` branch changes (FEN-1170, FEN-1202, FEN-1224, FEN-1323, FEN-1325,
FEN-1327, FEN-1332) were already merged into `main`, including the hidden
developer panel (`Control`-click the sidebar footer avatar five times), the
daemon `fenbase` switch (`desktopPreferences.Fenbase`, default `false`), the
six-field connection form, `attach_argv` (`--context`), and `stop_session_params`
(`expected_runtime_id`). However, after FEN-1325 required explicit
`backend: "fenbase"` routing, Desktop was never updated to select a Fenbase
context or send `backend: "fenbase"` for session listing and creation.

Desktop continues to reuse Fennec's existing sidebar rows, icons, terminal
views, and flat hairline developer-panel rows without introducing separate UI
styles or technical brand wording. When the developer `fenbase` switch is off
(the default for all existing users), `fenbase_active_context()` is always
`None` and zero `fenbase.*` RPCs or behavioral changes occur on the default
path.

| Area | Fennec versus Fenbase before this change | Result / review path |
| --- | --- | --- |
| Developer service switch | Developer panel listed saved contexts with `Use` and `Log out`, but had no Desktop active-backend state and no way to return to Fennec without deleting (`Log out`) a saved context | Added `Fennec` (default) row and explicit `active_context` state in `desktop/src/app/fenbase.rs`; switching clears stale views and restarts `follow_cloud` immediately; `Control`-click avatar 5× |
| Sessions list & refresh | `follow_cloud` (`desktop/src/app/cloud.rs`) called `sessions.wait` / `sessions.list` with no `backend`, so Fenbase sessions never appeared; switching backends waited up to 20 s; `fenbase_disabled` did not reset Desktop state | Pass explicit `backend: "fenbase"` and `expected_runtime_id: "fenbase:<ctx>"` when a Fenbase context is selected; replace `cloud_task` on switch; guard replies by generation and active context; handle `fenbase_disabled` via `fenbase_went_off`; Sidebar → Sessions |
| Session open / attach / terminal / stop | `attach_argv` (`fen attach --context <ctx> <id>`), `ensure_cloud_view_once` (`fennec.cloud-runtime`), `close_cloud_session` (`expected_runtime_id`), and `thread_peek` (`sessions.read` fallback) already supported Fenbase; `desktop.session.seen` failed on `fenbase:` runtimes and retried every 2 s | Retained existing attach/stop/peek paths; skip `desktop.session.seen` when runtime starts with `fenbase:` in `desktop/src/app/activity.rs`; click or right-click any Fenbase session row |
| New session & run location | `Sessions +` (`open_new_session_menu` / `start_cloud_session`) always read Fennec `/v1/agents`, offered unsupported `Cloud Terminal` (`shell`), and called `sessions.start` without `backend: "fenbase"`; local Fenbase start returned unnormalized UUIDs | When a Fenbase context is active, read launchable agents from `fenbase.call` (`agents.list`), omit unsupported `Cloud Terminal` while keeping `Local Terminal`, call `sessions.start` with `backend: "fenbase"` + `expected_runtime_id` (daemon honors Fenbase `agents.settings` cloud/local location), and normalize `session_id` in `startLocalFenbase`; Sidebar → `Sessions +` |
| Projects / Threads / Board | Desktop Projects, Main channel, Activities, Monitors, Usages, and Model order use `board.context` + `board.call` (`/v1/projects/...` HTTP REST + Mac replica); Fenbase has per-workspace RPCs (`board.read`, `board.threads`, `board.channel.read`) without a multi-project layer | Left on existing Fennec board without breaking Projects; `/v1` migration and workspace-to-project mapping are decisions below |
| Agents / Providers / Machines & cloud stats | Desktop has no global Agents, Providers, Machines, or cloud CPU/memory/disk resource panels (those live in Menubar and reached parity in FEN-1337/1340/1342/1359) | Kept scope aligned with Fennec Desktop; only `Sessions +` ready agents wired to Fenbase |
| Settings & notifications | General (notification sounds, custom sound, appearance, language, font size), padding, shortcuts, and log export are local preferences shared by both backends; Billing & plan (`account.billing`) and Archive (`cloud.archive.*`) remain Runta-backed | Local settings and notifications retained; billing ownership, archive/backup mapping, and remote push `/v1` migration are decisions below |

### Desktop decisions still needed

- **Projects / Threads `/v1` migration & workspace mapping**: Decide how Desktop
  should present Fenbase workspaces (one workspace per board without a project
  layer) versus Fennec's multi-project `/v1/projects` sidebar, main channel,
  Activities, Monitors, Usages, and Model order.
- **Billing & plan / Account ownership**: Desktop Settings › Billing & plan and
  the sidebar footer profile still read Runta (`account.profile` /
  `account.billing`); align with the Menubar Account billing decision.
- **Archive vs. Fenbase backup**: Decide whether Desktop Settings › Archive
  (`cloud.archive.*`) should bridge to Fenbase server backups when Fenbase is
  active.
- **Remote push credentials & `/v1` notifications**: Same as Menubar (FEN-1359);
  local Desktop notification sounds and dock badges already work for Fenbase
  sessions.
- **Sessions running-location column & cloud shell**: Decide whether both
  Fennec and Fenbase should add a running-location indicator in Desktop
  Sessions, and whether Fenbase should add a raw cloud `shell` harness.
- **Global Agents / Providers / Machines / cloud stats in Desktop**: Fennec
  Desktop does not currently have these panels (they live in Menubar); confirm
  whether Desktop should remain focused on Projects + Sessions or add them.
- **Direct `codex` / CLI shim routing**: Unchanged; awaits the existing product
  decision.
