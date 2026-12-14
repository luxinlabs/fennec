# Connecting Fennec to Fenbase

## Experimental CLI entry

The developer switch is off by default. Enable it with the existing hidden
`fen settings fenbase on` command; `fen fenbase --help` then shows experimental
commands. `fen settings fenbase off` disables this namespace, including dashboard
launches, with `fenbase_disabled`. The switch lives in
`~/.config/fennec/settings.json`; saved contexts and environment variables never
enable it. Hosted creation remains disabled, including `fen fenbase context create`.

Ordinary `fen login` and `fen logout` always retain their Runta behavior, even
with arguments. Ordinary `fen context`, `fen contexts`, `fen call` and `fen admin`
retain main's unknown-command behavior. The main help matches main exactly,
including its pre-existing `attach --fenbase` compatibility line. New experimental
help appears only under `fen fenbase`.

`fen attach --fenbase ...` retains main's original parser, environment-based URI,
protocol, output and exit codes regardless of the developer switch. It does not
read the new context/credential files. The new implementation requires
`fen fenbase attach ...` or `fen attach --context NAME ...` with the switch on.


The fen CLI, Fennec Desktop and the menu bar share one client connection layer,
`internal/fenbaselink`, on top of package `fenbase` (URI grammar, SCRAM,
`control/1` session protocol). It adds kubectl-style contexts and their
credentials, a connection that reconnects with capped backoff (1–10 s), and
session following that re-attaches from the last applied durable sequence
after a disconnect or a sequence gap. Mutations are never retried: an
uncertain outcome names the operation ID to query with `session.operation`.

Connection string: `fennec://user:pass@host[:port]/workspace`, default port 7443.

To connect through a Runta SSH gateway (`ssh.runta.com`, `ssh.runta.xyz`, etc.) to a Fenbase server listening on a cloud computer's loopback port, append `?ssh=fenbase@<runtime-id>.<gateway>[:22]`:

```text
fennec://owner:pass@127.0.0.1:7443/default?ssh=fenbase@<runtime-id>.ssh.runta.com
```

The SSH login must use the dedicated restricted `fenbase` system user on the cloud computer (no shell, no arbitrary command execution, no agent/X11/tunnel forwarding, and `PermitOpen` restricted exclusively to `127.0.0.1:7443` / `[::1]:7443` for Fenbase and its admin dashboard). `internal/fenbaselink` reuses Fennec's existing Runta SSH gateway client (`internal/runta`), device key (`~/.config/fennec/cloud/runtime_key`), HTTPS-pinned gateway host key, and signed-in Runta token (`ScopedCredentials`) to reach the cloud computer, then authenticates as `fenbase` against the cloud computer's dedicated loopback `sshd` (`127.0.0.1:2222`, pinned key in `~/.config/fennec/fenbase/ssh/<runtime-id>.{key,known_hosts}`) and opens an SSH `direct-tcpip` channel to `host[:port]`. Because the SSH tunnel encrypts and authenticates the transport, loopback targets (`127.0.0.1`, `localhost`, `::1`) over `?ssh=` use `ws` inside the tunnel without `--insecure-loopback`; non-loopback targets still require `wss`. Every client (`fen`, Desktop, Menubar, and `fen fenbase admin dashboard`) inherits SSH-gateway support through `internal/fenbaselink`.

## Contexts, like kubectl

`fen fenbase login` verifies a connection string, saves it as a named context and
makes it current. Everyday commands then use the current context with no
connection flag, as `kubectl` uses its current context.

```sh
fen fenbase login fennec://alice@fenbase.example/demo        # asks for the password; context demo@fenbase.example
fen fenbase login fennec://owner@127.0.0.1/default?ssh=fenbase@<runtime-id>.ssh.runta.com  # via Runta SSH gateway
fen fenbase login --name work --password-stdin fennec://bob@fenbase.work:9443/team < password-file
fen fenbase context list                                      # * marks the current context
fen fenbase context current                                   # prints the name; --check also connects
fen fenbase context use demo@fenbase.example
fen fenbase context rename demo@fenbase.example demo
fen fenbase attach <session-id>                               # opens the native agent UI on the current context
fen fenbase call sessions.list                                # one protocol operation, JSON result
fen fenbase call --session <id> session.runtime
fen fenbase logout work                                       # same as fen fenbase context delete work
```

| Command | kubectl counterpart |
| --- | --- |
| `fen fenbase login [--name N] URI` | `kubectl config set-credentials` + `set-context` + `use-context` |
| `fen fenbase context list` | `kubectl config get-contexts` |
| `fen fenbase context current [--check]` | `kubectl config current-context` (`--check`: `kubectl cluster-info`) |
| `fen fenbase context use NAME` | `kubectl config use-context NAME` |
| `fen fenbase context rename NAME NEW` | `kubectl config rename-context` |
| `fen fenbase context delete NAME` / `fen fenbase logout NAME` | `kubectl config delete-context` + `unset users.…` |
| `--context NAME` on attach/call | `kubectl --context NAME` |

The default context name is `workspace@host` (plus `:port` when it is not
7443; `host` alone for a management connection with no workspace; for `?ssh=`
URIs it uses `workspace@<ssh-user>`, e.g. `default@<runtime-id>`, so multiple
cloud computers on `127.0.0.1` do not collide). Logging in
again with the same name replaces that context's server and password.
Deleting the current context leaves none current rather than switching to
another server silently.

`fen fenbase login` accepts a connection string or `-` to read it from stdin.
`fen fenbase logout NAME` removes that experimental context. Neither command
changes the Runta account login.

## One command against another server

In order: `--context NAME`, `FENBASE_URI` (a full connection string, password
included; `--insecure-loopback` allows a loopback server without TLS),
`FENBASE_CONTEXT`, then the current context. Overrides affect only that
command; the daemon, Desktop and the menu bar always use the current context.

`fen fenbase attach` explicitly selects Fenbase. Plain `fen attach` never
selects it from environment variables, current context, arbitrary flags or
malformed configuration. `fen attach --context NAME` is an explicit experimental
selection only while the developer switch is on.

## Native session attachment

Interactive `fen fenbase attach ID` opens the agent's native UI. Desktop,
the menu bar and terminal agent shims use this same entry.

Codex stays in its lightweight cloud app-server. The local original Codex
binary runs `--remote unix://... resume THREAD` against a private local socket;
Fenbase carries the native JSON-RPC messages over its authenticated connection
to a session-private app-server socket. History, input, approvals and interrupts
use the real Codex protocol. The UI may operate only its attached thread, not
change server credentials, create unrelated threads or invoke an unconfined
execution API. Closing the UI leaves the supervisor and thread alive.

For other agents, interactive sessions use the same hc terminal protocol as
Fennec. Install `hc` beside the Fenbase server binary. The holder runs the
native agent inside the existing Fenbase sandbox, with its scoped provider
configuration and workspace. Attach forwards the real terminal paint, input
and resize events; Ctrl-\ detaches without ending the agent. Reattachment
restores hc's screen and scrollback. Native conversation files remain in the
session's private home and use the shared Fennec history/resume resolvers.

New UI launches persist `native_ui:true`. Existing non-Codex protocol sessions
switch on explicit attach only when no turn is running. Background protocol
clients continue to work without a terminal. A busy legacy session reports
that its turn must finish before the presentation can switch.

`--json [--after SEQUENCE]` is the explicit durable-event export interface.
Interactive attach never silently falls back to the former line-oriented
`Attached at sequence ...` client. A lost connection ends the attachment
without replaying uncertain input; reconnect to the retained cloud session.

## Server administration

Administrators (the `fenbase init` account, or `fenbase user-add --admin`) can
read the server's status from any context, including a management context with
no workspace:

```text
fen fenbase admin status [--json] [--context NAME]       summary plus running sessions
fen fenbase admin sessions [--json] [--context NAME]     running sessions only
fen fenbase admin workspaces [--json] [--context NAME]   per-workspace sessions and storage
fen fenbase admin dashboard [--context NAME]             https://host:port/admin/ for this context
```

`--json` prints the `admin.status` result unchanged, the same data the web
dashboard at `/admin/` shows. Other accounts get "this Fenbase account is not a
server administrator". Through a Runta SSH gateway (`?ssh=`) the CLI works as
is. `fen fenbase admin dashboard --context NAME` automatically connects through `DialSSH`,
checks `/admin/`, opens a temporary `http://127.0.0.1:<port>/admin/` address in the
browser, and stays running until Ctrl+C (or SIGTERM). Exiting closes the local
listener, browser connections, and SSH client. Gateway disconnects and forwarding
failures end the command with an error. Browser launch failure leaves the printed
address usable manually. `--no-open` skips browser launch; `--json` prints
`{"url":"..."}` and also skips launch. Both still keep the forward alive until
the command exits. Direct contexts continue to print their original URL and exit.
The browser still requires Fenbase administrator sign-in; no credentials are put
in the local URL. No manual `ssh -L` or Runta backend changes are needed.

## Files and how the clients share them

| File | Contents | Mode |
| --- | --- | --- |
| `~/.config/fennec/fenbase/config.json` | `current-context`, contexts `{name, server, insecure_loopback, origin}`; servers are redacted (`fennec://user@host/workspace`) | 0600 |
| `~/.config/fennec/fenbase/config.credentials.json` | password per context name | 0600 (refused otherwise), directory 0700 |

`FENBASE_CONFIG` (an absolute path) moves the context file; the credentials
file follows it (`X.json` → `X.credentials.json`). Passwords live only in the
credentials file and in memory, never in the context file, output, logs or RPC
replies. Writes are atomic renames.

The CLI and the daemon both read and write these files through
`internal/fenbaselink`. Desktop and the menu bar have no copy of their own:
they ask the daemon, which keeps one connection to the current context. After
`fen fenbase login`, `fen fenbase context use|rename|delete` or `fen fenbase logout`, the CLI calls
`fenbase.reload`; the daemon also compares the files' modification stamp on
every `fenbase.status`, so a change made while the daemon was not listening is
picked up on the next status read. Desktop's Log in / Use / Log out go through
the daemon, which writes the same files, so `fen fenbase context list` shows them too.

### The selected service

`config.json` also holds `selected`: the one service choice for new sessions
(FEN-1380). While it is true and the developer switch is on, new sessions start
on the current context; otherwise on Fennec. Logging in or saving a context
never sets it. It is set by the menu bar's service switch, Desktop's Use, and
`fen fenbase context use NAME` (all `fenbaselink.Use`), and cleared by choosing
Fennec there (`fenbase.select {name: ""}`, `fen fenbase context use --fennec`)
or deleting the context. Every entry reads this same choice, so a switch
applies at once without restarting a terminal or an app:

| Entry | How it follows |
| --- | --- |
| Menu bar | `state.get` settings carry `fenbase_service` (the context name) while Fenbase is selected; the panel adopts it, also after a restart |
| Desktop Sessions | a `sessions.wait` that names no backend answers `{service: "fenbase:<context>"}`; Desktop then lists and creates there, and goes back when its wait (`service: true`) reports `service_changed` |
| `codex`, `claude`, ... in a terminal | a command that would open a Fennec cloud session calls `sessions.start {backend: "fenbase", directory, arguments}` and attaches with `fen fenbase attach` |
| `fen sessions`, `fen attach ID` | list the selected context; attach there when it knows the ID, else as before |

Running sessions are not moved or stopped by a switch. With the developer
switch off none of these paths reads the context file.

The macOS Keychain is not used yet: the signed `fennec-credentials` helper
stores the single Runta token and the `security` tool would put the password
in argv. A Keychain-backed credentials store can replace the file behind the
same functions later.

## Daemon control methods

`fenbase.status` → `{configured, context, selected, contexts: [{name, server, current}],
status: {state, context, target, user, workspace, source, origin, error, since}, hosting}`
(servers and `target` never include the password),
`fenbase.connect {uri, name?, insecure_loopback?}` (log in: verify, save as a
context, make it current), `fenbase.use {name}` (also selects it as the
service), `fenbase.select {name}` (the service switch; an empty name is
Fennec), `fenbase.logout {name?}`
(default: the current context), `fenbase.reload`,
`fenbase.call {op, session?, params?}` (not `session.attach` or `auth.*`), and
`fenbase.hosted.create {name?, workspace?, user?, context?}`, which creates an
isolated Runta cloud computer via `POST /v2/runtimes`, installs and starts
`fenbase` on `127.0.0.1:7443`, creates the initial workspace, returns the
SSH-gateway connection string once, and logs in as the current context
(see `docs/design/fen-1170-fenbase-menubar/runta-hosting.md`). `fenbase.status.hosting`
reports `"available"`.

Desktop and the menu bar show Fenbase only in their hidden developer panels
(FEN-1327); ordinary Settings, Account, Machines and onboarding have no entry
and make no `fenbase.*` call. Both panels open the same way: hold Ctrl and
click the account avatar five times within 1.8 s (Desktop: the avatar at the
foot of the sidebar; menu bar: the avatar at the top left). Each has a
"Fenbase (experimental)" switch that reads and writes the daemon's `fenbase`
setting (off by default; the same one `fen settings fenbase on|off` writes).
Desktop's panel (`desktop/src/app/developer.rs`, `app/fenbase.rs`) also lists
the contexts (Use / Log out) and logs in with a connection string when none is
current, but only while the switch is on. The menu bar's dialog
(`native/macos/UI/developer.js`, FEN-1332) also lists contexts with Use / Log out,
and always offers a masked connection-string field while enabled. Paste
`fennec://user:password@host/workspace` and click Connect; Refresh rereads
contexts changed by another client. Both clients use the same daemon RPCs.
The menu bar clears input and status on close or disable, ignores late replies,
and treats `fenbase_disabled` from another client as a disabled switch.
Turning the switch off
closes the daemon's connection and drops any Fenbase session list Desktop
holds, so the list returns to its existing source; saved contexts, credentials
and remote sessions are left alone. The earlier Account-card design in
`docs/design/fen-1170-fenbase-menubar/` is superseded.

Ordinary `sessions.*` calls from Desktop and the menu bar stay on the existing
Runta backend whatever the switch says (FEN-1325): the daemon routes a call to
Fenbase only while the switch is on and the call names it explicitly
(`backend: "fenbase"` or `expected_runtime_id: "fenbase:<context>"`). iOS is
not connected.

`session.start` starts the native process asynchronously. `session.runtime`
reports `loaded` and, for a loaded runtime, `ready`; a loaded process may still
be initializing. The shared client waits for readiness before sending the
first prompt after attach auto-start or returning a Desktop start/resume.
Initialization failure or timeout is returned to the caller. Desktop initial
message failures are also returned instead of being silently discarded.
Low-level `fen fenbase call session.start` callers must check readiness before input.
An uncertain input is never automatically resent; query `session.operation`
using its operation ID first.

## Replaced commands

The first fenbase-branch commit had `fen fenbase connect|status|disconnect|call`
and `fen fenbase attach --fenbase [--uri]`, and a single-connection file
`~/.config/fennec/fenbase.json`. They were never released. The old commands
now fail with the replacement to use (`fen fenbase login`, `fen fenbase context current
--check`, `fen fenbase logout`, `fen fenbase call`, plain `fen fenbase attach`); the old file is not
read: run `fen fenbase login` once.
