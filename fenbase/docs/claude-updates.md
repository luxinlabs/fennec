# Claude Code version management

Fenbase installs Claude Code in the authenticated user's workspace service home,
then mounts the resolved package read-only in each session. The installation is
fixed until the operator replaces it. `agents.install` only installs a missing
agent; it does **not** upgrade an existing installation, and a Fennec release does
not automatically upgrade it either.

All Claude harnesses (native terminal and stream-json, native account and gateway
profiles) receive `DISABLE_AUTOUPDATER=1` and `DISABLE_UPDATES=1` after provider
preparation. These are the publisher's [managed-distribution controls](https://code.claude.com/docs/en/env-vars):
the first stops background updates; the second also blocks manual `claude update`
and `claude install`. Keep the package mount read-only and the model-host network
allowlist unchanged. Do not enable updater egress to work around an immutable
installation.

## Operator upgrade

Run upgrades outside the session sandbox on the Fenbase host. Select an explicit
published version and the intended user's workspace service home. Use the same
per-agent installation lock and versioned prefixes as `agents.install`, verify
the staged executable, then atomically replace the active symlink. This is also
the upgrade path for deployments that preinstall agents in their image.

Example on Linux, after setting `service_home` to the scoped service directory
and `claude_version` to the approved exact version:

```sh
set -eu
: "${service_home:?set the scoped service home}"
: "${claude_version:?set the approved exact version}"
printf '%s\n' "$claude_version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'
node_bin="$service_home/.local/fennec/node/bin"
agent_root="$service_home/.local/fennec"
umask 077
mkdir -p "$agent_root/install-locks" "$agent_root/agent-versions" "$agent_root/agents/bin" "$service_home/.local/bin"
exec 9>"$agent_root/install-locks/claude.lock"
flock -w 180 9
stage=$(mktemp -d "$agent_root/agent-versions/claude-$claude_version.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT HUP INT TERM
env -i HOME="$service_home" PATH="$node_bin:/usr/local/bin:/usr/bin:/bin" \
  NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt \
  NPM_CONFIG_FETCH_TIMEOUT=60000 NPM_CONFIG_FETCH_RETRIES=2 \
  "$node_bin/npm" install --global --no-audit --no-fund --loglevel=error \
  --prefix "$stage" -- "@anthropic-ai/claude-code@$claude_version"
actual=$(env -i HOME="$stage" PATH="$node_bin:/usr/bin:/bin" DISABLE_AUTOUPDATER=1 DISABLE_UPDATES=1 "$stage/bin/claude" --version)
[ "$actual" = "$claude_version (Claude Code)" ]
# Retain the verified package even if alias publication fails; never delete a
# prefix that a concurrently started session might already have resolved.
trap - EXIT HUP INT TERM
binary="$agent_root/agents/bin/claude"
previous=$(readlink -f "$binary" || true)
ln -s "$stage/bin/claude" "$binary.next.$$"
mv -Tf "$binary.next.$$" "$binary"
alias="$service_home/.local/bin/claude"
ln -s "$binary" "$alias.next.$$"
mv -Tf "$alias.next.$$" "$alias"
printf 'Claude Code %s installed; previous executable: %s\n' "$claude_version" "$previous"
```

Record the selected version and package hash in the deployment record. Keep old
prefixes while sessions use them. New harnesses resolve the new executable;
already running sessions retain their original binary until unloaded/restarted.
For rollback, atomically repoint the active symlink to the recorded previous
executable under the same lock. Explicit `config.json.harnesses.claude` profiles
instead require the operator to update their pinned `command`, `read_only` and
`version` together. No provider login or credential changes are needed.

## FEN-1387 diagnosis

On fenbase-dev, the session-local HTTP CONNECT proxy asks
`networkBroker` in `network_linux.go` to dial an exact `hostname:port` from
`launch_profile.go`. A refused destination returns HTTP 502 and logs
`destination denied`; the request never reaches Runta's outer egress proxy.

`downloads.claude.ai:443`, `registry.npmjs.org:443` and
`storage.googleapis.com:443` are not in Claude's model/login allowlist. The
publisher documents the first for native updates, npm's registry for npm
installations, and Google storage for older native updaters and plugin metadata
([network requirements](https://code.claude.com/docs/en/network-config)). Host
access to the current native release endpoint succeeds while the same request
through the session proxy is denied.

The FEN-1384 native terminal path already set both update controls. Its captured
history contains denied requests to `downloads.claude.ai` and
`storage.googleapis.com`, but a hostname alone does not identify an updater:
Claude also fetches its model catalog and plugin metadata there. Do not label
these generic proxy diagnostics as an auto-update failure or open these shared
domains for unrelated features. FEN-1387 applies the same managed-update policy
to protocol hosts, including gateway and explicit operator profiles, and records
the operator upgrade procedure above. Telemetry/plugin policy and login are
separate concerns.
