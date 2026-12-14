# Fenbase

The centralized always-on home for your agents.

FEN-1130, updated 2026-12-07 (UTC+8). Implementation is authorized. The owner's workspace-first decisions supersede the original design-only, single-user and per-session-directory proposals.

## Workspace first

Fenbase centrally hosts agent loops, their trajectories and fast file storage. A **workspace** is the shared directory on which sessions and execution machines operate. It is the primary object, not a project. There is no project, organization, task/thread or knowledge-note layer in v1.

| Object | First-version rule |
| --- | --- |
| User | Authenticated account; may own multiple workspaces. No plaintext password storage. |
| Workspace | Globally unique name, immutable UUID, owner, access grants and one shared directory. Renaming changes only the name. |
| Session | Belongs to one workspace; pinned harness, resumable state and append-only trajectory. Sessions in that workspace see the same files. |
| Execution machine | A machine an agent acquires itself and reaches over SSH: a Runta cloud computer lease or a machine connected to the workspace. |

`fennec://user:pass@host[:port]/workspace` selects a globally named workspace; the user/password authenticate access, not a namespace. The port is optional and defaults to **7443**; IPv6 uses brackets, for example `fennec://alice:password@[::1]:8443/foo`. To tunnel to a Fenbase server behind an SSH gateway (such as a Runta cloud computer reached through `ssh.runta.com` or `ssh.runta.xyz`), append `?ssh=fenbase@<runtime-id>.<gateway>[:<ssh-port>]` (default SSH port 22), for example `fennec://owner:password@127.0.0.1:7443/default?ssh=fenbase@<runtime-id>.ssh.runta.com`; the SSH login must use the dedicated restricted `fenbase` system user (no shell, `ForceCommand /usr/sbin/nologin`, `restrict,port-forwarding,permitopen="127.0.0.1:7443"`), and the client opens an SSH `direct-tcpip` channel to `host[:port]` on the remote machine, so a loopback target over SSH uses `ws` inside the encrypted, host-key-authenticated SSH tunnel without requiring public TLS or `--insecure-loopback`. If Alice creates `foo`, Bob cannot create another `foo`; Bob can connect to Alice's `foo` only after a grant. Owner access is implicit; only the owner or server administrator changes grants. Revocation affects open connections and stops hosts started by a revoked member. Use UUIDs in storage paths and internal references; never join a caller's workspace name onto a filesystem path. This follows PostgreSQL's cluster-wide database names and owner/GRANT model, while exposing no SQL or user-defined tables.

Each workspace has a **nominal 100 GiB** allowance. Do not preallocate/reserve it: all workspaces share actual disk capacity. Creating 100 workspaces does not allocate 10 TiB. File mutations check actual tree size and keep 64 MiB physical headroom. Trajectories/private harness state consume the same disk; v1 reports their costs through host monitoring, not a separate reservation. Exhausted journal writes stop the host rather than acknowledging lost output.

Lifecycle: create directory and durable metadata; grant/revoke access; create/resume sessions; attach execution machines; rename without moving data. Destructive workspace deletion is not an MVP operation. Disconnecting a client does not stop a session or delete its files.

## Connection, authentication and access

- Parse the URI with standard URL parsing and percent-decoding. Reject unsupported schemes, invalid workspace names and malformed/out-of-range ports. An empty workspace path is a management connection for create/list; session/file operations still require workspace authorization. Redact userinfo in errors/logs. Read account passwords on stdin and client URIs from `FENBASE_URI`, not shell history.
- Use TLS in deployment. Authentication is SCRAM-SHA-256 with random salts, bounded iterations, client/server nonces, client proof and server signature. Store only salted verifier material; do not send plaintext passwords in the protocol. Reject replay, malformed proof and nonce mismatch. Local isolated development may explicitly opt into loopback cleartext transport.
- An ordered `hba` configuration matches source CIDR, username and workspace, then `scram-sha-256` or `reject`; first match wins, implicit reject. HBA admission does not substitute for workspace grants. Never trust client-supplied forwarded IPs by default.
- A grant permits using that workspace's shared files, sessions and execution machines. Workspace membership is a shared trust boundary; ungranted users cannot list, attach, export or access files there. Credential changes/revocation must invalidate affected live access.
- Machine enrollment authenticates an ordinary granted user and selects the workspace UUID after name resolution. V1 has no separate machine-account/token system. Never forward model credentials or mount server metadata into a worker.

## Execution and the shared directory

The central machine runs **only the core agent loop and the workspace's files**. Harnesses read and write the workspace directly with their own file tools and use their own Bash/Shell tool, but that shell is a **subset**: `ssh`/`scp`/`sftp`, the `fenbase` CLI and common file tools run; builds, tests, interpreters and package managers do not. Workloads run on a Runta cloud computer or a machine connected to the workspace, **which the agent reaches itself with plain `ssh`** (FEN-1235, the owner's original design). Fenbase does not hijack or forward a harness's tools, offers no machine or SSH tool of its own ("agents have bash; bash and ssh are in their training data"), and copies no files between the workspace and a machine. A prompt instructing an agent not to execute locally is not enforcement; the kernel sandbox below is.

### The central shell subset

What the agent sees:

```text
$ python3 -V
fenbase: python3: not available on this central machine. Only ssh, scp, fenbase and file tools run here (bash sh ssh scp sftp cat ls head tail grep … uname).
Run builds, tests, interpreters and package managers on a machine: ssh <machine> '<command>'. Your machines: fenbase machine ls (the Host entries in ~/.ssh/config). A new Runta cloud computer: fenbase machine new <name>.
$ fenbase machine ls
NAME  KIND       STATE  LEASE UNTIL
box   connected  ready  -
$ ssh box 'cd repo && make test'
$ fenbase machine new build      # Runta cloud computer, ready in about 15 s; adds Host build
$ ssh build 'git clone … && go test ./...'
$ fenbase machine renew build 120   # minutes; fenbase machine rm build releases (deletes) it
```

The allowlist is `ShellTools` in `shell.go`: `bash sh ssh scp sftp cat ls head tail less grep egrep fgrep rg find sed awk sort uniq wc cut tr paste comm nl column diff cmp patch cp mv rm mkdir rmdir touch ln chmod stat file du tree basename dirname realpath readlink mktemp tee xargs tar gzip gunzip zcat base64 sha256sum md5sum od xxd jq echo printf true false test pwd env which date sleep id uname`, each only if the host has it. Enforcement is the mount namespace, not command parsing:

- `/usr/bin` in the sandbox contains only the allowlisted binaries (each bound read-only from its resolved host path) and `/usr/bin/fenbase` (the server binary itself); `/bin` links to it. System libraries (`/usr/lib`, `/usr/lib64`, `/usr/share`, `/etc/ssl`) are read-only. Nothing else from the host is visible except the harness's own pinned install directories.
- A private `devpts` instance gives shells that need a pseudo-terminal (agy runs its shell tool in one) `/dev/ptmx` and `/dev/pts`.
- The workspace, the session home and `/tmp` are writable but mounted **noexec**, and seccomp refuses `execveat`, so a binary or script the agent writes cannot be executed directly (`bash script.sh` still runs it as bash, which only reaches the same allowlist).
- seccomp otherwise allows fork/exec but refuses namespace creation (`unshare`, `setns`, `clone` with `CLONE_NEW*`, `clone3`), mount, ptrace, module loading, BPF, keyrings, `io_uring` and `perf_event_open`.
- A missing command reaches bash's `command_not_found_handle` (from `BASH_ENV`, `/etc/bash.bashrc` and `/etc/profile`), which prints the guidance above and exits 127. A command named by absolute path that does not exist gets bash's ordinary "No such file or directory".
- Known gap: a harness that runs on Node (Pi, OpenCode, Cursor, ZCode in the bench profiles) needs its `node` mounted executable at its pinned absolute path, so `/abs/path/to/node -e …` works for an agent that knows the path. Likewise a few executables inside `/usr/lib` (for example helper binaries some packages ship there) are reachable by absolute path. These are not on `PATH` and are not part of the guidance; the network and filesystem limits below still apply to them.

The previous exec-deny design (every `execve` after the harness's start refused by a seccomp user-notification filter) was replaced because it also refused the harness's own shell; a path-checking exec filter was rejected because the checked path can change between check and exec.

### Machines over plain ssh

Each session home has `~/.ssh/config`, written by Fenbase at session start and whenever the session gets or returns a machine:

```text
Host box
  HostName box
  User agent
  ProxyCommand /usr/bin/fenbase machine connect box
  HostKeyAlias box
  IdentityAgent /run/fenbase/ssh-agent.sock
  StrictHostKeyChecking yes
  UserKnownHostsFile ~/.ssh/known_hosts
```

- **Visibility is per session.** Each session sees the workspace's connected machines (the paired machine, through its Fennec relay as user `fennec`; operator-registered `ssh_hosts`) plus the Runta cloud computers **it** created with `fenbase machine new`; another session's cloud computers do not exist for it. Nothing is global: `HOME` in the sandbox is the session's own `sessions/<id>/home`, so `~/.ssh/config` and `known_hosts` there are that session's files and plain `ssh build` / `scp x build:` read them without `-F`. The same set backs every other path: `fenbase machine ls` lists only it; `new`/`renew`/`rm` look leases up by session and name (two sessions may each have a `build`; naming the other session's machine gives "not a cloud computer of this session"); the connect endpoint answers 404 for any other name, so even a hand-written `ProxyCommand` cannot reach it; and the session's ssh-agent holds only its own machines' keys. The config is rewritten (under a per-session lock) at session start, after `new` and `rm`, and when the reconciler releases an expired lease, so a released machine's `Host` and `known_hosts` lines disappear from that session only.
- **Keys.** No private key is written into the sandbox. `SSH_AUTH_SOCK` / `IdentityAgent` point at a per-session ssh-agent socket served by Fenbase (`sessionAgent`), which lists and signs with only the keys of that session's ready machines: the per-lease Runta key (`machines/<lease-id>/runtime_key`, FEN-1232's `PrepareOwnedSSH` flow), the pairing identity, or the `ssh_hosts` identity file. It refuses add/remove/lock. Host keys are pinned in `~/.ssh/known_hosts` (the Runta gateway key fetched over authenticated HTTPS, the paired machine's recorded key, or the configured `host_key`).
- **Network.** The sandbox network is unchanged: only the configured model endpoints and the session's Fenbase endpoint are reachable. ssh never dials out directly; the `ProxyCommand` (`fenbase machine connect <name>`) asks Fenbase over that endpoint (`GET /mcp/machines/<name>/connect`, HTTP Upgrade, session bearer token) to open the TCP stream to the machine's SSH address: the Runta gateway (`ssh.runta.com` / `ssh.runta.xyz:22`, user = runtime ID), the paired relay's local port, or the `ssh_hosts` address. Fenbase only checks that the name is one of the session's ready machines and relays bytes; the SSH session is end to end between the agent's ssh and the machine. A name that is not the session's gets 404; `ssh` to any other host fails name resolution.
- **Cloud computers.** `fenbase machine new <name> [minutes]` (`POST /mcp/machines {"action":"new"}`) reserves a lease (per-user budget `max_runtimes_per_user`, default 1; server budget `max_runtimes`), creates the Runta cloud computer in the background (`CreateIsolated`, `WaitReady`, per-lease key attached, gateway host key pinned) and waits; the CLI polls every 25 s until ready. Default lease 60 minutes, at most 4 hours per call; `renew` extends, `rm` releases and deletes the cloud computer. A session's cloud computers are released when its host exits; expired leases are released by the background reconciler. A name that is already a connected machine is refused.
- **Trajectory.** `machine.acquired`, `machine.ssh` (each connection), `machine.ssh.closed` (bytes each way), `machine.released`. Commands inside the SSH session are not recorded by Fenbase (it cannot see them); the harness's own trajectory records its shell calls.

Removed: the MCP tools `remote_exec`, `machine_acquire`, `ssh`, `machine_list`, `machine_renew`, `machine_release`, `workspace_read` and `workspace_write`, and the ACP `terminal/*` client methods (ACP clients advertise `terminal: false`, so ACP agents use their own shell). The underlying job executor remains only for explicit operator/client calls (`compute.execute`, script monitors and `computer_action`).

### Workspace files

The workspace's `work/` directory is a **writable bind mount** in each harness sandbox; harnesses use their own Read/Write/Edit tools. ACP clients advertise `fs.readTextFile/writeTextFile: false`, so ACP agents write themselves instead of asking Fenbase. The old MCP `workspace_write` and ACP `fs/*` proxy write path is removed. Why it existed, and what replaces each part:

| Reason for the proxy write | Now |
| --- | --- |
| Central execution was denied, so the workspace was mounted read-only as a second barrier | The workspace is writable but noexec; only the read-only allowlisted tools run. The mount namespace exposes only this workspace, the session home and read-only runtime files. |
| Nominal quota (100 GiB) and 64 MiB physical headroom checked on every write | Checked at every turn end and every 30 s while the host runs; exceeding either stops the host with a `session.error` naming the cause. A single turn can overshoot until the next check. |
| Path safety (`os.Root`, no traversal, no symlink escape) | The harness sees only the bind-mounted workspace, so symlinks resolve inside its own view. Server-side readers keep `os.Root`. Non-regular entries an agent creates make `compute.execute` manifests fail explicitly. |
| SHA-256 base revisions between concurrent sessions | Dropped by owner decision (16:50 UTC+8): concurrent writes to the same file are the agents' own business. Client `files.write` and executor results keep their base revisions. |
| Audit/recording of changes | Not provided by the proxy either: it recorded no events. Nothing depended on it. |

Every harness, Codex included, writes natively. Codex previously kept MCP `workspace_read`/`workspace_write` because with its shell disabled it had no file tool; with its shell back (`exec_command` and `apply_patch`, which re-executes the pinned codex binary from its read-only mount) that fallback is removed.

## Process architecture and sandbox

Deployment assumption: **Fenbase (session hosting and Persistent Workspaces), the OCI image registry, object storage, and Runta VMs all run on the Runta platform.** User-connected execution devices reach that deployment over authenticated connections. The central Runta workspace volume is authoritative; registry images provide execution environments, and object storage is for persistence/backup artifacts, not the live workspace filesystem. The first server uses local durable volumes and Runta's runtime API; registry image selection and object-storage backup automation are separate integrations, not silently simulated by local files.

![Fenbase architecture: Control, Model calls and Workload](docs/architecture.svg)

[Static PNG fallback](docs/architecture.png). The diagram describes the target architecture, not a claim that every backend or harness is implemented.

Solid blue-gray **Control** links carry prompts into sessions and output back to clients. Dashed violet-gray **Workload** links carry explicit commands to execution machines and results back; connected devices, including mobile devices, can serve both roles. Runta VMs use the same workload contract as user-connected machines. Fine light-gray **Model calls** links carry requests and replies between sessions and model providers; OCI images and object storage support environment reuse and workspace persistence separately.

The self-contained SVG repeats two slow 20-second turns: a mobile prompt reaches a session, the session exchanges a model request/reply, dispatches a command to Linux Server (then Runta VMs on the next turn), receives its result, and streams output to both MacBook and mobile. These turns illustrate execution choices; mobile devices can also receive commands and return results over their Workload connection. Persistent workspaces are shared across sessions, so opening another session does not fetch a second copy of the same workspace. Remote execution still transfers changes at tool boundaries as described above. Agent glyphs are embedded from the existing `website/public/icons/` assets; provider names are text only. Clients use monochrome device outlines. Reduced-motion viewers retain the static architecture.

![Fenbase vs. LLM Gateway](docs/fenbase-vs-llm-gateway.svg)

An LLM gateway (such as LiteLLM, OpenRouter, or Magpie) is a stateless proxy for the model-call layer—prompt in, completion out—governing how an agent talks to a model. Fenbase is stateful: it governs where agents live and execute work (always-on sessions, persistent workspaces, isolated execution machines and multi-device access), and already includes a built-in gateway layer (while remaining composable with an external gateway between Fenbase and model providers).

Postgres uses one main server executable (`postgres`) with a supervisor, per-connection backend processes, background processes and shared state. Client tools such as `psql` are separate binaries. Fenbase uses **one Go binary with subcommands**, consistent with this repository's Go implementation rule and root module, plus separately installed harness binaries:

```text
fenbase init / serve                 supervisor, authentication, routing, durable state
  |-- workspace + harness hosts     isolated child processes; agent loops
  `-- maintenance                   lease reconciliation and idle reclaim
fenbase connect / worker            reference client and execution endpoint
go run ./fenbase/cmd/bench          separate experiment binary
```

Connections multiplex sessions; they do not own session lifetime. Go's supervisor uses `os/exec`, not raw fork of a running Go runtime. State stays in the supervisor and durable files; one mutex-protected writer orders changes. V1 starts **one confined native host per session**, plus its network helper; OpenCode also needs a confined HTTP sidecar. This makes crash/restart and credentials independent. Native multi-session hosting is measured separately and is an optimization not yet wired into server scheduling. `session.stop/start` explicitly reclaims/restarts a host; automatic idle reclamation is deferred. Background lease reconciliation runs as a Go worker, not another binary.

**Isolation is by workspace trust boundary.** A multi-session host can share a workspace, but never combine workspaces or give a runtime access to their parent directories. This resolves the earlier conflict between native multiplexing and per-session isolation. Pin runtime versions; classify all ten harnesses as multi-session or single-session hosts from capability probes, not brand assumptions.

| Mechanism | Role |
| --- | --- |
| Mount/PID/user namespaces | Private filesystem/process view, workspace bind mount, immutable minimal runtime; no host home, Docker socket or secrets. |
| Landlock | Additional filesystem restrictions when ABI >=3 exists. ENOSYS/unsupported falls back to mandatory mount namespaces; other setup errors fail closed. The measured kernel lacks Landlock. |
| seccomp + no_new_privs | fork/exec allowed for the shell subset; `execveat`, namespace creation, mount, ptrace, module/BPF/keyring/io_uring/perf calls are denied. Which programs exist is decided by the mount namespace (see The central shell subset). No silent unsupported-platform fallback. |
| Network namespace + exact-destination broker | Only configured model endpoints and the session's Fenbase endpoint are reachable. The agent's ssh reaches its machines through `fenbase machine connect`, which Fenbase relays only to the session's machines; no direct SSH, no general host network. |
| Resource admission | Bounded RPC/file/output queues in v1; deploy the instance under Runta CPU/memory/PID limits. Per-host cgroup scheduling is not implemented. Idle RSS is not a peak limit. |

Only runtime necessities are mounted read-only; mutable files live in the workspace/private harness state. Agent-visible local capabilities are native reads/writes inside the workspace and session home, the shell subset (file tools, ssh to the session's machines, `fenbase machine`), model calls and the session's MCP tools. Network access must not expose host services, other workspaces or instance metadata. Native hooks/plugins and builtin executors are denied unless the adapter has an audited remote path. If a stock harness cannot satisfy this contract, retain a visible unsupported capability and document the upstream change needed.

Escape tests cover traversal, symlink/rename races, hard links, `/proc` and inherited FDs; shell/exec/execveat, interpreter execution, hooks/MCP, ptrace, namespace changes, raw sockets and metadata endpoints; forged workspace/session IDs; revoked connections; and CPU/FD/memory/output exhaustion. Test from real harness tool calls as well as the sandbox harness. macOS attachment results do not validate Linux sandboxing.

## Data and durability

```text
$FENBASE_DATA/
  config.json                       listeners, HBA, limits; no plaintext passwords
  state.log                         append-only users/verifiers/workspaces/grants
  workspaces/<uuid>/work/            shared authoritative directory
  workspaces/<uuid>/sessions/<id>/   private harness state + append-only trajectory
  machines/<lease-id>/              private pinned SSH state
```

Use an exclusive instance lock. Durable newline-delimited JSON records have version, sequence, CRC32C and JSON payload; sync before acknowledging a mutation or publishing an event. Recovery replays in order, truncates only an incomplete final record and rejects checksum/sequence corruption. Trajectories append independently per session. Known runtime credentials are redacted before storing native output; clients must not put secrets into prompts. State records currently contain full metadata snapshots; segmentation/compaction and automated object-storage backup are not implemented. Backup must capture metadata, trajectories and workspace files consistently.

## Small wire protocol

Version `fenbase/1`, JSON messages over TLS WebSocket `/v1`. Envelopes use numeric `v:1`; reject incompatible major versions, tolerate additive fields, and return an error response for unsupported operations. Fenbase's own listener has no Unix-socket mode yet; native Codex Unix attachment below is a different protocol.

| Class | Operations |
| --- | --- |
| Authentication | hello, SCRAM begin/final, authenticated, ping |
| Workspace | create/list/rename/grant/revoke; scoped file read/write/list |
| Session | create/list/attach/input/output/detach/stop |
| Execution | agents: plain `ssh` and `fenbase machine` over `/mcp/machines` (not part of this protocol); client `compute.*` and worker attach for explicit operator execution |
| Events/export | subscribe/cursor replay; bounded trajectory chunks (COPY-like) |
| Administration | `admin.status` (server administrators only; see Server administration) |

Envelopes carry request ID, workspace UUID and session ID; output embeds a durable event sequence. One connection keeps multiple sessions attached (FEN-1122). Multiple observers are supported; the first input sender controls a session until detach/disconnect. `session.attach {after:N}` subscribes to output; `trajectory.export {after:N}` returns up to 128 events with an aggregate byte bound. No separate global subscription service is needed in v1. Each connection has at most 32 outstanding requests and a write deadline; slow peers disconnect and replay later. Request IDs correlate responses, but are **not persisted deduplication keys**: inspect state after a lost mutation response, do not blindly retry. Cloud allocation intent/identity is persisted separately.

## Server administration (FEN-1233)

**Who is an administrator.** A server administrator is an account whose `admin` flag is set in the durable state. `fenbase init` creates the first account as an administrator; `fenbase user-add --admin` adds more (stop the server first, as for any `user-add`). There is no other path, no configuration-file override and no implicit "first user who connects". An administrator already bypasses workspace grants (`canAccess`) and may change grants; the status view below is read-only and adds no new power.

**One status, two entry points.** `Server.AdminStatus` is the only implementation. The protocol operation `admin.status` returns it to `fen admin` (and any agent using `fen call admin.status`); the built-in dashboard reads the same value from `GET /admin/api/status`. Neither path computes anything of its own. The operation needs no workspace, so a management connection (`fennec://admin@host/`) works; non-administrators get `server administrator required`.

| Field | Source |
| --- | --- |
| Running sessions | Loaded session hosts (`server.hosts`), with title, id, harness, workspace, owner, state, ready, start time, last activity, PID, and CPU/RSS summed over the host's process tree. |
| Totals | Users (and administrators), workspaces, stored sessions, deleted sessions (`deleted_sessions`, incremented by `session.delete`) and their sum as the cumulative total; open protocol connections and attached workers. |
| Host | CPU busy percentage between two samples of `/proc/stat`, load average, `MemTotal - MemAvailable`. |
| Service | Supervisor plus all descendants (session hosts, network helpers, sidecars): process count, CPU percentage of one core, RSS. |
| Disk | `statfs` of the data directory; allocated size of the data directory, workspace files and session state (trajectories plus private harness state), walked at most every 15 s. |
| Workspaces | Per workspace: owner, session count, running count, file and session-state bytes. |

A session's **title** is its first user prompt (the first `turn.started` user item in its trajectory), cut to its first non-empty line, whitespace collapsed, at most 80 characters with an ellipsis. Harness hosts run without a terminal, so there is no terminal title to reuse. Found titles are cached; a session that has not been prompted yet has no `title` field, and the dashboard shows "Untitled session" (`fen admin`: "(untitled)") with the id beneath it.

Linux figures come from `/proc`; on platforms without it those fields are omitted, not zero. The first read samples CPU twice 250 ms apart; later reads use the delta since the previous read.

**Dashboard.** Served by the Fenbase listener itself at `/admin/` (no extra port, process or build step; assets are embedded with `go:embed`). Sign-in runs the same SCRAM-SHA-256 exchange as the protocol over `POST /admin/api/auth/begin|final`: WebCrypto derives the proof in the page, so the password never reaches the server, and the page verifies the server signature. HBA is applied with an empty workspace, as for a management connection. Success issues a random 12-hour `HttpOnly`, `SameSite=Strict` cookie (`Secure` under TLS) held only in server memory; every status read re-checks that the account still exists, is still an administrator, has the same credential epoch and is still admitted by HBA. Non-administrators who authenticate get 403. POSTs must be JSON and same-origin; responses carry a strict CSP, `frame-ancestors 'none'` and `no-store`. WebCrypto requires a secure context: the dashboard works over TLS or on `localhost`/`127.0.0.1`, which is also how an SSH port forward presents it. Restarting the server signs everyone out.

**Through a Runta SSH gateway (FEN-1232).** A hosted Fenbase listens on the cloud computer's loopback and is reached by `direct-tcpip` through the gateway. `fen admin status|sessions|workspaces` use `internal/fenbaselink`, so they work on such a context unchanged. The dashboard lives on that same loopback listener: the administrator opens it through a local forward of the same tunnel at `http://127.0.0.1:<local-port>/admin/` (loopback is a secure context, so browser SCRAM works without TLS). `fen admin dashboard` uses `DialSSH` to create this local entrance automatically for `?ssh=` contexts, verifies the dashboard is reachable, opens the browser, and keeps the connection alive until Ctrl+C/SIGTERM. `--no-open` and `--json` suppress browser launch. The local HTTP proxy preserves Host/Origin for CSRF checks, restricts Host to its loopback address, and retains upstream TLS verification for non-loopback targets. Cookies on the local HTTP leg omit Secure but retain HttpOnly and SameSite. Shutdown closes the listener, active requests, and SSH connection; disconnects return a clear error. Direct contexts still print their original address and exit.

## Codex attachment: measured on Jarvis

2026-12-07 13:17–13:21 (UTC+8), Jarvis macOS 27.0.1 arm64, **Codex CLI/app-server 0.166.0**. The cloud's 0.172.0 and FEN-949's Linux measurements are different installations. Tests used a separate CODEX_HOME/work directory, a loopback deterministic Responses/SSE fixture and no production credentials or paid model calls.

Commands inspected/run: `codex --version`, `codex --help`, `codex resume --help`, `codex app-server --help`, `codex app-server daemon --help`, `codex app-server proxy --help`, `codex app-server generate-json-schema --out <scratch>/schema`, and isolated `codex app-server daemon start/stop`. Native TUI command:

```sh
CODEX_HOME=<isolated-home> codex --remote unix://<socket> --no-alt-screen -C <work> resume <thread-id>
```

| Question | Observed result |
| --- | --- |
| Can the native TUI join an app-server thread? | **Yes.** TUI sent `thread/resume` for the existing thread and rendered `FEN1130_STREAM_2_OK` emitted by another client. Typing into that TUI sent `turn/start` to the same thread. |
| Can two clients receive the same events? | **Yes.** Two independent JSON-RPC clients plus the native TUI received identical thread/turn IDs in `item/agentMessage/delta` and `turn/completed`. Both protocol clients also saw the turn started by the TUI. Disconnecting the creator left the thread loaded for the other client. |
| How does the daemon share sessions? | One managed daemon exposes a control socket; each client initializes its own connection and resumes/subscribes to the thread. Unix sockets carry **WebSocket frames**, not JSONL; stdio is JSONL. `proxy --sock` is advertised as the stdio bridge. |
| Which remote options exist? | `--remote` accepts ws/wss/unix; `app-server --listen` advertises stdio/unix/ws/off and WebSocket token authentication. Unix WebSocket attachment was exercised; external TCP/TLS deployment was not. |
| Any caveats? | Resuming a newly created thread before its first persisted turn returned `no rollout found`; retry after the real first turn succeeded. TUI also created temporary title-generation threads. A narrowly scoped bridge must account for these, configuration/skills queries and input arbitration; exposing the daemon wholesale is not workspace authorization. |

Thus Fenbase need not allocate a second Codex runtime merely to display a TUI. Use a version-pinned, authorized Codex-compatible endpoint or Fenbase's own protocol UI; keep native daemon APIs private. A per-session native TUI/PTY is a fallback for unsupported provider versions, with its full memory cost, not a reason to weaken the execution policy. These probes establish transport/session behavior, not real-model correctness, production throughput or sandbox safety.

## Harness coverage and measurements

All ten entries completed real installed-harness startup and mock-model output through Fenbase. FEN-1235 rerun (2026-12-08, UTC+8) with a scripted mock agent and each harness's own tools: write a workspace file with its write tool, run `python3 -V` in its shell (must come back with Fenbase's guidance), then `fenbase machine ls && ssh bench-machine '…'` (verified on the machine, not copied back). One Claude Code run used a real Integration Runta cloud computer with `fenbase machine new` / `ssh` / `fenbase machine rm` (results in `benchmarks/README.md`). No real-provider login was used. See [benchmark results](benchmarks/README.md) for versions, raw evidence, commands and limits. ACP-shaped transport is used where native ACP exists; Codex, Claude, Pi and ZCode keep their native protocols rather than pretending they all implement ACP.

| Harness | Installed probe | Host candidate / attachment evidence |
| --- | --- | --- |
| Codex Desktop (ChatGPT) | Shared Codex backend; Jarvis 0.166.0 | Multi-session app-server; Desktop is a client, not a Linux GUI to run centrally. Native TUI tested above; Desktop UI itself not driven. |
| Codex CLI | Cloud 0.172.0; Jarvis 0.166.0 | Multi-session app-server; remote TUI and simultaneous subscribers verified on Jarvis. |
| Claude Code | Cloud 2.1.337; Jarvis 2.1.323 | Single-session persistent stream-json host. `--background`/`attach` advertised on Jarvis; not evidence of arbitrary SDK multi-client attachment. |
| Antigravity CLI | Cloud 1.5.25; absent on Jarvis | Multi-session ACP candidate (FEN-949 verified 1.5.24); remote-control is not proof of native ACP TUI attachment. |
| Pi | Cloud 1.6.1; Jarvis 1.4.0 | SDK multi-session candidate; RPC CLI is single-session. Resume from a file is not live attach. Cloud supports MCP and builtin-tool allowlists. |
| Kimi Code | 2.8.0 | Multi-session ACP verified. Native TUI live attach to the ACP process not established. |
| ZCode | 0.18.0 | App-server candidate; `--attach` means a prompt file, not TUI attachment. |
| OpenCode | 2.4.2 | Multi-session HTTP server verified. Native ACP spawns a server and violates the no-second-exec rule, so Fenbase uses a Go protocol bridge plus a separately confined `serve` sidecar. Native TUI server option advertised; live TUI test not performed. |
| Grok Build | 1.0.92 | Multi-session `agent --no-leader stdio` ACP verified; remote MCP tools use native `search_tool`/`use_tool`. Native TUI live attach not established. |
| Cursor CLI | 2026.11.22-e9042b2 | Multi-session ACP verified; mock fixture implements the proprietary HTTP/2 model service and an MCP exec request. Native TUI live attach not established. |

FEN-949's five-minute idle RSS was Claude ~167, Codex ~164, Pi ~92 and agy ~245 MiB; extra short sessions in shared hosts cost ~3–5 MiB. These are historical pinned-version measurements, not a capacity result for the new server.

The benchmark sweeps allocated sessions under a 1 GiB process-tree PSS budget and completes one sequential mock turn each. It records RSS/PSS, CPU ticks, FDs, disk I/O and elapsed allocation/turn time. The primary API sweep includes Fenbase, mock provider, MCP and native hosts: Codex Desktop/CLI 32/32 sessions, Claude 7, agy 7, Pi 12, Kimi 2, ZCode 2, OpenCode 4, Grok 35, Cursor 5. Separate native shared/independent-host comparisons isolate the hosting choice. This is resident-session capacity under the stated budget, not the maximum of the entire shared machine or concurrent active inference throughput. OpenCode/Cursor shared runs hit the 2,048-session experiment cap; ZCode's 17th runtime was not ready. Real cloud acquisition/SSH p95 remains unmeasured; ten already-connected local lease allocations took 0.473–4.426 ms, which is not VM provisioning latency.

## Implementation order

1. Push this updated design; continue immediately under the owner's implementation authorization.
2. Users, named workspaces/UUID paths/grants, SCRAM/HBA, append-only state, shared file access and protocol clients.
3. Execution endpoint, workspace transfer/conflict handling and durable tool results; cloud lease integration. Superseded for harnesses by agent-acquired machines and SSH (FEN-1235).
4. Harness hosts and enforced central execution restrictions; probe every advertised adapter and report incompatibilities explicitly.
5. Reproducible capacity/resource and escape/recovery benchmarks; publish measured results and outstanding provider constraints.

## References

- PostgreSQL architecture: `https://www.postgresql.org/docs/current/tutorial-arch.html`; database management and authentication: `https://www.postgresql.org/docs/current/managing-databases.html`, `https://www.postgresql.org/docs/current/auth-password.html`.
- SCRAM-SHA-256: RFC 7677 / RFC 5802. Linux: `https://docs.kernel.org/userspace-api/landlock.html`, `https://docs.kernel.org/userspace-api/seccomp_filter.html`.
- Codex app server: `https://developers.openai.com/codex/app-server/`; installed help, generated schemas and the isolated Jarvis probes above take precedence for version-specific claims.
- Repository: `AGENTS.md`, `go.mod`, `scripts/bench/agent-idle/`; FEN-949, FEN-951, FEN-773, FEN-1122; FEN-1130 owner updates through #5317.
