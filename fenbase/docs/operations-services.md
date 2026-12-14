# Machines and operations services (FEN-1153)

Group 4, 2026-12-07 (UTC+8). This extends the group-1 service scopes and the
group-3 board mapping. All methods use the existing SCRAM/HBA connection and
recheck workspace grants. The central server does not run tool commands.

## Machines and leases

`machine.enroll` takes the existing `localssh.LinkBootstrap` JSON: `device`,
`alias`, `host_key`, optionally `relay_revision`. Only the workspace owner can
enroll, read or remove a paired machine. Enrollment reuses the existing relay
process/port validation, private pairing identity, alias registration and host
key format. It requires an already installed pairing identity and resident
relay under that user's **scoped home**, not the daemon user's global home.
It never copies a private key from another account or starts a local tool.
Cold platform setup still uses Fennec's existing pairing/relay installation;
there is no new Mac approval or enrollment UI in this change.

`machine.read` returns the public binding; `machine.remove` removes that
workspace's binding. Epoch changes revoke the binding. The endpoint must have
a matching `fenbase` binary on its approved command path. Jobs go through
`localssh.DialPairedRelay`, which reuses the pinned inner SSH handshake and
existing resident relay, then the shared SSH snapshot/result transport. The
Mac's existing SSH approval boundary remains authoritative. Failure does not
retry the command through another transport or execute it centrally.

Connected Fenbase workers remain supported. New workers advertise
`cancel_v1` and `stream_v1`; script monitors explicitly reject old workers
without streaming support. A workspace uses its connected worker first,
otherwise its enrolled paired endpoint, otherwise a ready Runta lease.
This is endpoint binding, not group-5 build placement.
The scoped board also injects model validation from the group-1 provider
profile, so importing threadrunner cannot activate its resident CLI probe
through the board's legacy global model-check hook.

`compute.acquire`, `compute.renew` and `compute.release` require the workspace
owner. `compute.list` is available to workspace members. Runta creation,
readiness, owned SSH and deletion still use `internal/runta`. The isolated
deletion predicate is now part of that shared package, and retries retain the
recorded deletion revision. The shared-desktop-only `cloudstate.Service`
is intentionally not applied to isolated workspace leases.

`cloud.max_runtimes` remains the operator's global budget;
`cloud.max_runtimes_per_user` defaults to one. Leases record `principal`,
`funding`, creation time and runtime revision. `funding: "service"` explicitly
means the operator's configured Runta account pays; it is not user billing
attribution. Slow provisioning/deletion no longer holds the global lease
reservation lock. Runtime-specific locks protect preparation, deletion and
jobs. Expiry and unknown-creation reconciliation remain durable.

## Execution and diagnostics

`compute.execute` accepts an optional `operation_id`. (Harnesses no longer
have `remote_exec`; they run plain `ssh` from their own shell, FEN-1235.)
Reuse it after losing a response: a second submission cannot execute again.
`operations.job` takes either `id`, or `session` plus `operation_id`, and
returns the authenticated user's record inside this workspace. Records carry
workspace/session/turn/job/runtime-generation correlation, command hash,
timestamps, exit code and error category, without command text or credentials.

Jobs interrupted by disconnect, cancellation or server restart remain
`unknown`; they are not automatically replayed. `operations.reconcile` takes
the same lookup plus `resolution: "verified" | "abandoned"`, after the caller
checks the endpoint and durable trajectory. It records that acknowledgement;
it does not rerun a command or silently apply uncertain files. `tool.received`
retains a received result before file application, and `tool.result` retains
the application outcome. Existing file CAS/conflict semantics remain in use.
Reservations that failed before submission are `failed`, so callers can
distinguish unavailable capacity from an uncertain remote side effect.

Turn interruption/unload cancels matching jobs. Worker cancellation is handled
while the job is running, not after its command exits. SSH jobs retain a
control input stream: closing it cancels the worker process group. Changes
are checked against the current generation/turn and authorization before
application. A late worker result cannot win a replacement job's reply.

`max_jobs_per_user` defaults to four across that user's workspaces.
`operations.status` exposes that caller's outstanding/uncertain records and
the workspace worker's busy state. `operations.audit` takes a bounded `limit`
and reuses `internal/audit.Store` in the user's scope. Error categories reuse
`internal/telemetry.ErrorKind`; this does not enable global analytics upload
or bypass telemetry consent. Duration records and lease ownership describe
resource use, not a new billing engine.

## Previews and transfer

The preview service is `internal/preview.Store` with an injected
session-to-workspace resolver. Immutable snapshots, HTML resource embedding,
metadata, hashes and `preview.Reference` remain shared implementations.
Artifacts live under workspace-shared service storage, with credential homes
still private per user. Board attachment enrichment uses the same preview
storage through `board.Store.PreviewHome`.

| Method | Input / result |
| --- | --- |
| `preview.register` | Session ID, workspace-relative `path`, optional `title`; returns `preview.Reference` |
| `preview.metadata` | Session ID and `ref`; returns existing metadata including SHA-256 |
| `preview.read` | Session ID, `ref`, `offset`, `limit`; returns bytes, metadata and next offset; at most 1 MiB per chunk |
| `files.download` | Workspace-relative `path`; returns base64 `stream` containing the existing sessiondownload header, bytes and SHA-256 trailer |
| MCP `preview_register` | Session-bound `path` and optional `title`; no caller-selected session |

Board channel posts, forms and thread reports accept existing `previews`
references. References must resolve to a session in the authorized workspace.
MCP `thread_report` supports the same references. Owner posts/forms/decisions
use the same validation. A preview ID is not a bearer capability or public URL.

`sessiondownload.ServeWorkspace` factors the existing bounded, root-confined,
hash-checked download implementation; the old session/home entry still calls
the same core. The API envelope keeps Fenbase's 8 MiB file limit. Preview
registration keeps the shared 64 MiB limit. This does not introduce a second
sync engine or change the native runtime's private resume-artifact layout.

## Monitors and knowledge

Monitor definitions, proposal/decision transitions, ledger, wake deduplication,
trigger state, logs and health use `internal/board`,
`internal/ingestion.Supervisor` and `internal/threadrunner.Watcher/BoardSink`.
The watcher has injected command and script executors; the resident defaults
are preserved. Timer/thread checks are store reads; command/probe/script
processes execute on the workspace endpoint. Script stdout and stderr stream
separately into the existing trigger parser and logger. The existing fire,
NEXT, retirement and crash-backoff logic is shared, not reimplemented.

`board.monitor.list/propose/decide/stop/ledger/status` expose those shared
operations. Propose takes `action`, `watcher`, `body`; decide takes `message`,
`decision`, `reason`; stop takes watcher `id`. Mutations require the workspace
owner. Enabling an owner agent or proposing a monitor binds a durable monitor
session and principal epoch. Revocation stops its supervisor and remote work.
Definition revisions replace registrations; stopped watchers are unregistered.
Owner `watcher` and `ingestion` tools use the same scoped services.
An unknown remote result pauses further command/script executions in that
workspace's monitor session until it is reconciled; supervisor retries cannot
blindly repeat an uncertain external action.

Script sources and state are transferred through normal workspace snapshots
under `.fenbase-monitors/<name>/src` and `state`. Only trigger-specific
environment values cross the execution boundary, never the server environment.
The remote job's existing ten-minute deadline and 64 KiB per output-stream
budget apply; exceeding the streaming budget cancels the job. Indefinite
scripts therefore run as bounded supervised executions. State returns only
after a successful authorized CAS; conflicts remain explicit. No production
integration credentials or platform tools are installed automatically.
Live trigger file attachments are not forwarded mid-job; use committed
workspace files and preview registration after the snapshot returns.

`board.knowledge.list` returns bounded metadata pages (`offset`, `limit`),
`read` and `changes` take note `id`, and `edit` takes existing
`board.KnowledgeEdit` as `edit`. The authenticated author replaces supplied
`By`. Fixed notes,
history, indexing, normalization and edits remain in `internal/board`.
The owner gains `knowledge` and `agenda`; its knowledge adapter allows agenda
edits only to Working/Next, preserving human-owned Goals. Autonomous agenda
dispatch remains off, consistent with the group-5 scheduling boundary.

## Validation and remaining scope

Regression sources cover immutable/scoped preview access, path traversal,
unknown-job deduplication with no central execution, stale-generation and
cancelled-result rejection, metadata pagination and human-owned Goals.
Formatting, whitespace and a source import-cycle scan were performed.
No compilation, tests, CI polling, paid VM provisioning, production account
access or live Mac/worker acceptance was performed in this feature thread.

Group 5 retains mobile push, browser/computer surfaces, archive/fork/retention,
backups, idle unload and build scheduling. Native host pooling, secret form
delivery and Desktop/iOS UI migration are not enabled here. The existing
8 MiB snapshot limits and non-transactional multi-file CAS remain explicit.
