# Fenbase server

Go server and reference client for centrally hosted agent sessions. See
[DESIGN.md](DESIGN.md) and [measured results](benchmarks/README.md).

Workspace threads, channel messages, forms, approval projections and the scoped
owner agent are described in [board services](docs/board-services.md).

## Start

The server runs on Runta Linux amd64 with user/mount/PID/network namespaces
and seccomp notifications enabled. Native harnesses are installed separately;
shell launchers must be resolved to their actual executable/runtime entry point.
macOS supports the client/worker, not central harness confinement.

Build entry points: `go build ./fenbase/cmd/fenbase` and
`go build ./fenbase/cmd/bench`. In the Fennec checkout use build admission for
builds and experiments (`fennec-terminal build-exec --platform linux -- ...`).

```sh
fenbase init --data /srv/fenbase --user alice < /secure/account-password
fenbase user-add --data /srv/fenbase --user bob < /secure/bob-password
fenbase serve --data /srv/fenbase
```

Password files are operator-provided, mode 0600, and never committed. Passwords
must be 12–1024 bytes. `user-add` takes the instance lock: stop the server first.
The data directory must be private (0700). Configure `config.json` before serving:

```json
{
  "listen": "0.0.0.0:7443",
  "tls_cert": "/secure/fenbase.crt",
  "tls_key": "/secure/fenbase.key",
  "mcp_url": "https://fenbase.internal:7443/mcp/",
  "hba": [
    {"cidr":"10.0.0.0/8","user":"*","workspace":"*","method":"scram-sha-256"}
  ],
  "harnesses": {}
}
```

Use a hostname matching the certificate. The center must reach `mcp_url`; its
address is explicitly allowed inside each sandbox. Local fixtures can use
`--insecure-loopback` with a loopback listener. Deployment traffic uses TLS.
All hosted components, including workspace volumes, image registry, object
storage and execution VMs, reside on Runta. This binary does not provision the
registry/object-storage service or install Desktop UI.

## Administration

The account created by `fenbase init` is the server administrator; add more
with `fenbase user-add --admin` (server stopped). `fenbase serve` prints the
dashboard address: the same listener serves it at `/admin/`, for example
`https://fenbase.internal:7443/admin/`, or `http://127.0.0.1:7443/admin/` for a
loopback fixture. Sign in with an administrator account; the page refreshes
every 5 seconds. The CLI reads the same `admin.status` operation:

```sh
fen admin status [--json]       # sessions, CPU, memory, disk, workspaces, users
fen admin sessions [--json]     # running sessions with CPU, memory, storage
fen admin workspaces [--json]   # per-workspace sessions and storage
fen admin dashboard             # print this context's dashboard address
fen call admin.status           # raw operation, for agents
```

Field definitions and the security model are in `DESIGN.md` (Server
administration).

## Connect, grant and run

URI: `fennec://user:pass@host[:port]/workspace`; default port **7443**. A password
can be omitted and read from stdin. Prefer `FENBASE_URI` to putting it in argv.
Percent-encode reserved password characters; bracket IPv6 addresses.

```sh
export FENBASE_URI='fennec://alice@fenbase.internal/'
fenbase connect --op workspace.create --json '{"name":"demo"}' < /secure/account-password
export FENBASE_URI='fennec://alice@fenbase.internal/demo'
fenbase connect --op workspace.grant --json '{"user":"bob"}' < /secure/account-password
fenbase connect --op session.create --json '{"harness":"codex"}' < /secure/account-password
fenbase connect --op session.start --session SESSION_ID < /secure/account-password
fenbase connect --op session.input --session SESSION_ID --json '{"text":"Read the workspace"}' < /secure/account-password
fenbase connect --op session.attach --session SESSION_ID --json '{"after":0}' < /secure/account-password
```

Use the returned session UUID. `session.attach` streams until interrupted;
`session.detach` disconnects an observer, `session.stop` stops the native host.
The Go `Client` supports multiple attached sessions on one connection. This
protocol is not the native Codex app-server protocol; point native Codex TUI at
an explicitly authorized native bridge, not `/v1`.

On a controlled execution machine:

```sh
export FENBASE_URI='fennec://alice@fenbase.internal/demo'
fenbase worker --work /srv/fenbase-jobs --name linux-worker < /secure/account-password
```

The worker executes arbitrary commands explicitly requested by granted workspace
members. Use a dedicated execution account/machine. It receives a bounded file
snapshot, runs in a temporary job directory, returns changes, and removes that
temporary directory. Model credentials are never sent to it. A connected worker
has no SSH listener requirement. Desktop enrollment remains separate work.

## Client attach and recovery

Log in once with `fen login fennec://alice@fenbase.internal/demo` (fen asks for
the password, or `--password-stdin` reads it), which saves a kubectl-style
context and makes it current; then use `fen attach <session-id>`. `--context
NAME`, `FENBASE_URI` or `FENBASE_CONTEXT` override the current context for one
command (see `docs/fenbase-connection.md`). The optional `--after <sequence>`
resumes from a previously consumed durable event; `--json` emits the original
event sequence. `fen login --insecure-loopback` is available only for explicit
local development. Do not put connection passwords in command arguments or
shared shell history.

The interactive client accepts messages and `/approve <request-id>
<reject|allow_once>`, `/request <request-id>`, `/operation <operation-id>`,
`/runtime`, `/interrupt <turn-id>` and `/quit`. It reconnects subscriptions, but
never automatically resends an uncertain input or approval. Query its durable
identity before deciding what to do next. The session must be started through
`session.start`; attach alone does not launch a process.

After SCRAM, `/v1` accepts the existing Fennec control envelope:

```json
{"version":1,"id":"attach-1","method":"sessions.attach","params":{"session_id":"SESSION","after":42}}
```

The response uses `control.Response` and contains session metadata, `after`,
`cursor`, `turn` and `pending`. `cursor` is a metadata high-water mark, not an
acknowledgement: apply events from `after + 1`. Negotiate `protocol: "control/1"`
in `auth.begin` to receive `sessions.event` notifications with shared
`agentservice.SessionNotification` parameters. The client checks the advertised
protocol before using these methods. The original Fenbase envelope remains a
read/attach compatibility adapter; input requires `operation_id`.

The implementation, safety boundaries, fixture coverage and remaining group-3–5
work are documented in [reuse-gap.md](docs/reuse-gap.md#fen-1146-implementation-sessions-and-recovery-group-2).

## Harness setup

`config.json.harnesses` maps the ten IDs returned by `fenbase harnesses` to:

| Field | Meaning |
| --- | --- |
| `command` | Absolute pinned executable plus arguments; no shell wrapper. |
| `read_only` | Exact runtime installation paths needed by that executable. Never mount a production home or credential directory. |
| `environment` | Non-secret child environment. Host `env:NAME` expansion is rejected; provider credentials belong to the authenticated service scope. |
| `files` | Loopback development fixtures only; production provider files come from scoped account/configuration operations. |
| `network_allow` | Exact model `hostname:port` destinations; everything else is blocked. |
| `remote_tools_only` | Must be true; the kernel sandbox still enforces no local subprocess tools. |
| `session_model`, `thought_level` | ZCode native model selection when needed. |
| `version` | Pinned installation/version identity, included in the runtime compatibility key. |

An agent installed through `agents.install` needs no entry here. When
`harnesses` has no command for a session's agent, Fenbase starts the
executable its installer put in that user's workspace service home, with the
same confinement: the native platform binary or scoped runtime read-only, its
package directory read-only, and the provider's sign-in and model hosts as
`network_allow`. All installed catalog agents (`codex` / `codex-desktop`,
`claude`, `agy`, `pi`, `kimi`, `zcode`, `opencode`, `grok`, `cursor`) are
covered (`launch_profile.go`). An operator entry always wins. A session also
enables the native provider profile of an account imported via
`provider.accounts` or `providers.import`, so it receives that account's
credentials in its private session home.

Claude Code stays at its installed version; session self-updates are disabled.
See [Claude version management](docs/claude-updates.md) for the operator upgrade
procedure and the distinction between updater traffic and other blocked hosts.

Fenbase supplies session-scoped HTTP MCP configuration. Native file and shell
tools stay on: the workspace is a writable (noexec) bind mount and the shell
is the central subset (see Agent machines). ACP clients advertise no terminal
or file callbacks, so ACP agents use their own tools.
The verified provider setup for every installed harness is in
`cmd/bench/mock.go` and `cmd/bench/setup.go`. For a complete local configuration
with **dummy authentication only**, keep this fixture running:

```sh
go run ./fenbase/cmd/bench --profiles /tmp/fenbase-harnesses.json
```

Insert that JSON object as `config.json.harnesses`, then start the server in
another terminal. This resolves the installed binaries and writes native mock
provider settings for all ten harnesses. The model endpoint lives only until
the fixture exits; regenerate profiles when restarting it. No device login,
production API key or personal credential is consulted. For an actual provider,
use the scoped provider operations below; do not reuse mock tokens.

## Scoped accounts and configuration

Provider operations are authenticated `/v1` requests and require a current
workspace grant. Their owner is always the connected user, never a user ID
supplied in the payload. Credentials live under
`services/users/<user-id>/workspaces/<workspace-id>/`; the harness receives
only its agent's configuration in its private session home. Workspace grants
allow shared workspace data, not use of another member's provider account.

| Operation | Input / behavior |
| --- | --- |
| `provider.accounts` | `accounts`: existing Fennec `ModelAccountsRequest` native envelope; uses existing credential merge/conflict rules and enables the listed native agents. |
| `provider.credential.set` / `.watch` | `credential` / `watch`: existing native credential push/watch envelopes. Watches recheck grants before returning. |
| `provider.account` / `.logout` | `agent`: existing native account summary/logout; logout disables that agent profile and unloads only this user's affected runtimes in this workspace. |
| `provider.magpie.sync` | `files`: existing base64 Magpie provider/login/plugin-auth stores, merged into this service's private home. |
| `provider.profile` | `agent`: redacted profile, configuration and credential revisions. |
| `provider.configure` | `profile`: agent, `native`/`magpie`/`disabled` mode, model, and the last observed `revision` (zero initially). Stale writes fail. |
| `provider.models` | `agent`: scoped gateway catalog or stored native model metadata; never launches an unconfined CLI to discover models. |
| `provider.model.set` | `model`: native selection envelope; `profile.revision`: expected revision. |

A Magpie profile additionally supplies `gateway`, `token`, and `gateway_files`.
The operator must approve the exact HTTPS gateway base URL in `config.json`
`gateways`. The token is used to verify the selected model against that
gateway's catalog. `gateway_files` contains base64 configuration already
generated by Magpie, using the portable names in
`internal/agentconfig/gateway.go` (for example `codex/config.toml`). Include
only the listed configuration files, not OAuth files or arbitrary paths.
They must already target that approved gateway and contain its working
authentication settings. The adapter preserves provider definitions, context
limits and reasoning metadata and reuses Fennec's model selection functions;
it does not implement another Magpie provider/config generator. ZCode's export
must already select the requested model and its reasoning options. Cursor and
Antigravity remain native-account-only.

Provisioning/signing in to Magpie and browser/Keychain consent remain with the
existing client or an explicitly provisioned credential source. Syncing its
stores does not provision a server-wide gateway or copy credentials to an
external gateway. No tenant uses the daemon's home, system Magpie service or
process environment. Existing single-user Fennec callers use the default
service scope and retain their original directories and platform adapters.

Send credential-bearing input from a mode-0600 file:

```sh
fenbase connect --op provider.configure --json-file /secure/profile.json < /secure/account-password
```

The URI can remain in `FENBASE_URI`, without a password. Credential watch
responses require `--response-file /secure/new-response.json`, created with
mode 0600 without overwriting an existing file. Do not put secrets in `--json`.

## Runtime lifecycle

`harness.capabilities` reports adapter capabilities. `session.runtime` reports
the loaded state, current turn, redacted effective configuration and runtime
compatibility key. The key includes user, workspace, harness/version,
credential reference/revision, configuration, principal epoch and sandbox.
Session-specific confinement is still part of the key: sharing native
processes is **not enabled** by this change.

`session.interrupt {turn:...}` requests cancellation of that exact active turn
for Codex and OpenCode; an accepted response is not a terminal-event receipt.
Other adapters explicitly report unsupported interruption. `session.unload`
stops the runtime while retaining native history, session metadata and event
logs; `session.stop` remains its compatibility alias. Detach only removes the
subscription. Archive and delete are separate durable lifecycle contracts and
are explicitly unsupported until their later integration; neither is an alias
for stop, detach or interrupt.

First-prepared provenance is immutable. Each later preparation records its
resume native ID and effective revision in the existing durable event log.
Claude stores its native `session_id` and resumes that conversation explicitly.
The existing event sequence and cursor replay remain authoritative; native
resume does not replace them with a history snapshot.

## Agent machines (FEN-1235)

Agents use their own shell and plain `ssh`; Fenbase offers no machine or SSH
tool and never reroutes a harness's tools. On the central machine the shell is
a subset: `ssh`/`scp`/`sftp`, `fenbase` and common file tools (`ShellTools` in
`shell.go`) are the only programs in the sandbox; anything else prints

```text
fenbase: python3: not available on this central machine. Only ssh, scp, fenbase and file tools run here (…).
Run builds, tests, interpreters and package managers on a machine: ssh <machine> '<command>'. Your machines: fenbase machine ls (the Host entries in ~/.ssh/config). A new Runta cloud computer: fenbase machine new <name>.
```

What an agent runs:

```sh
fenbase machine ls                 # machines this session can use
ssh box 'make test'                # a connected machine of the workspace
fenbase machine new build          # a Runta cloud computer, about 15 s; default lease 60 min
ssh build 'git clone … && go test ./...'
scp report.txt build:              # copy files either way yourself
fenbase machine renew build 120    # minutes, at most 240 per call
fenbase machine rm build           # release; the cloud computer is deleted
```

Machines are visible per session: the workspace's connected machines plus the
cloud computers that session created; `ls`, `ssh`, `renew` and `rm` never see
another session's. Each session home (its own `HOME`) has `~/.ssh/config` (one `Host` per ready machine, with
`ProxyCommand /usr/bin/fenbase machine connect <name>`) and `known_hosts`
(pinned host keys). Private keys stay in Fenbase behind a per-session
ssh-agent socket (`SSH_AUTH_SOCK=/run/fenbase/ssh-agent.sock`) that signs only
with the keys of that session's machines. The sandbox network is unchanged
(model endpoints and the session's Fenbase endpoint only); Fenbase opens the
machine's SSH stream for the ProxyCommand and relays bytes: the Runta SSH
gateway (direct, or Runta's HTTPS tunnel when port 22 is filtered), the
paired machine's relay, or an `ssh_hosts` address. Cloud computers are
released when the session stops; expired leases by the background reconciler.

Operator-registered machines appear as connected machines for the listed
workspaces:

```json
{"ssh_hosts":[{"name":"linux-box","address":"10.0.0.5:22","user":"agent","host_key":"ssh-ed25519 AAAA...","identity_file":"/srv/fenbase/keys/linux-box","workspaces":["demo"]}]}
```

Keep harness installs in their own directories: every `read_only` path in a
harness profile is mounted executable, so pointing one at `/usr/bin` would
expose the whole directory to the agent's shell.

## Runta leases

Cloud provisioning is disabled by default (`max_runtimes:0`). Configure an
explicit budget and an existing operator-authorized service credential:

```json
{"cloud":{"endpoint":"https://RUNTA_API_HOST","token_env":"FENBASE_RUNTA_TOKEN","max_runtimes":2,"warm_runtimes":1}}
```

Agents use `fenbase machine new` above. The client API below remains for
operators: `compute.acquire {provider:"runta",seconds:900}` reserves durable
allocation intent, creates an isolated runtime and pins SSH identity; the
executor helper is uploaded only when `compute.execute` first needs it.
It returns the lease when usable; `compute.renew` / `compute.release` take its
`lease` UUID. `compute.execute {command:[...]}` routes to a connected worker or
a ready cloud lease. SSH credentials stay on the server, not in RPC responses.
The caller receives a managed execution capability rather than unrestricted SSH
credentials. Warm capacity is budgeted and replenished by a background worker.
FEN-1235 measured Integration cloud computers acquired by an agent: ready
in 14–16 s; the 100 ms warm-pool target is not measured. An unknown creation consumes budget until reconciliation finds
its unique runtime name; inspect `compute.list` rather than retrying creation.

V1 limits: Linux amd64 central hosting, per-session host processes, bounded
snapshot transfer (8 MiB/file/result; 8 MiB aggregate cloud input), explicit
stop/start instead of idle eviction, no automatic backup/restore or metadata
compaction, and no fully atomic multi-file commits. Native resume behavior varies:
Codex/ACP/ZCode IDs are retained, Pi has a session file; Claude live hosting works
but restart currently creates a fresh native conversation. Trajectories remain
available in every case. Native TUI support and capacity boundaries are in the
design and benchmark report.
