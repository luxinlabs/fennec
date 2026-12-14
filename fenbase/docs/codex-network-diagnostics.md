# Codex network diagnostics

Fenbase runs the same native Codex TUI arguments as Fennec's terminal runtime,
but additionally confines the process to a network namespace. Its HTTP proxy
and direct-host forwards can obtain sockets only for exact `network_allow`
destinations. Fennec's ordinary cloud terminal does not use this Fenbase broker.

Codex synchronizes installed remote plugins during startup. The plugin service
returns signed bundle URLs on regional `sdmntpr*.oaiusercontent.com` hosts.
FEN-1400 observed failures in Codex's `remote_installed_plugin_sync` logs for
six hosts; the default Codex profile now permits those exact hosts on port 443.
This restores plugin downloads without disabling synchronization or opening
arbitrary destinations. Operator-defined harness profiles retain their own
policy. A new region or redirect host requires investigation and an explicit
policy update; it is not automatically trusted.

Each session keeps background proxy and sidecar output in `diagnostics.log`
next to its `home` directory (mode 0600). The supervisor opens the file before
entering the sandbox and passes its writer only to the background processes.
The agent retains its own terminal stdout/stderr and does not inherit the
extra diagnostic descriptor. A diagnostic-file open failure prevents startup
rather than silently losing diagnostics. Direct-forward connection failures
are logged too. Proxy errors include only the destination and failure, never
signed download URLs or request headers.

Denied proxy requests return HTTP 403 with an instruction to check the session
log and policy. Unavailable upstreams return HTTP 502 with a retry instruction.
The agent still receives connection failures and can report them in its own
UI; the proxy never writes asynchronous text over that UI. Startup failures
continue to return through the normal launcher error path.

The optional startup announcement at `raw.githubusercontent.com/openai/codex/main/announcement_tip.toml`
remains outside this allowlist. Codex falls back to its built-in tips. Do not
allow all GitHub raw content merely to remove that diagnostic.
