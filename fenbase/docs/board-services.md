# Board, forms and owner services

FEN-1148, 2026-12-07 (UTC+8). These are server APIs on the existing authenticated
Fenbase connection, including `/v1` control envelopes. `api.methods` advertises
`board_v1` and the methods below. Workspace GRANT and connection epoch checks
apply to every call. Internal project identifiers are not an additional
client-selected authorization scope.

## Enable a workspace

With `FENBASE_URI` already set to the workspace and a private password file:

```sh
fenbase connect --op board.initialize --json '{"agent":"codex"}' < /secure/account-password
fenbase connect --op board.thread.create --json '{"title":"Investigate","body":"Inspect the workspace","agent":"codex"}' < /secure/account-password
fenbase connect --op board.threads < /secure/account-password
fenbase connect --op board.channel.post --json '{"body":"Help organize this work","operation_id":"message-1"}' < /secure/account-password
```

Initialization is workspace-owner-only and idempotent. It creates/reuses the
workspace's existing board model. A thread run uses the caller's scoped agent
profile and principal epoch; membership does not expose someone else's provider
credentials. The existing configured harness and remote-tool sandbox are
required for execution. No central shell or resident terminal launcher runs.

The server's background service picks up durable board runs, binds them to
canonical sessions and projects lifecycle events. `board.thread.read` returns
the existing `board.Request`; `Runs[].Session` is the session to attach to with
the group-2 client. Final assistant output is posted for review, never accepted
as done on the person's behalf. Explicit agent reports take precedence.
Follow-ups arriving during a turn remain pending in the board and cause its
existing next-run transition when the turn reports; they are not silently typed
into a busy native host. Unknown delivery remains visible without automatic
resubmission.

## Methods and existing types

| Method | Parameters / result |
| --- | --- |
| `board.read`, `board.threads` | Board project metadata / request summaries |
| `board.thread.read` | `number` → `board.Request` |
| `board.thread.create` | `title`, `body`, optional `agent` → request |
| `board.thread.reply` | `number`, `body` → existing FollowUp transition |
| `board.thread.retry`, `board.thread.stop`, `board.thread.done` | `number`; done is the person's acceptance |
| `board.thread.report` | `number`, `run`, `body`, `outcome`, `operation_id`; current run principal/epoch required |
| `board.channel.read` | Existing `board.MainChannel`, including forms and thread events |
| `board.channel.post` | `body`, optional `operation_id` for client-message deduplication |
| `board.form.post` | `body`, `form` (`board.MessageForm`) |
| `board.form.submit` | `message`, `submission` (`board.FormSubmission`); author is authenticated |
| `board.approvals` | Current principal's live requests with `PendingRequest` and `MessageForm` projections |
| `board.approval.respond` | `session_id`, `request_id`, `decision`; delegates to `session.respond` |
| `board.owner.configure` | `agent`; empty disables, otherwise pins its scoped Magpie profile revision |

Ordinary forms live in the board and use its existing validated, idempotent
submission/delivery implementation. For an agent question, MCP `thread_ask`
binds the supplied form to that session's current board run. After asking, end
the turn; submission becomes a board follow-up. MCP `thread_report` accepts
`body`, `outcome` (`resolved`, `you`, `failed`) and `operation_id`, and cannot
report for another run. Native agents can still use their group-2 permission
callbacks independently of ordinary forms.

Approval forms are projections, not extra board messages or independently
submittable copies. Submit their `request.id` through `board.approval.respond`,
not `board.form.submit`. Repeated same answers use the existing WAL CAS;
conflicting answers cannot deliver a second native response. An uncertain
delivery is queried with `session.request`, never blindly retried. Old runtime
generations cannot receive answers after restart. The callback retains its
session owner, epoch, turn/item and deadline even when clients disconnect.

## Owner agent

First configure an existing scoped Magpie provider profile through the group-1
provider methods. Its gateway must be in the server's operator-approved list.
Then the workspace owner can enable the existing owner runner:

```sh
fenbase connect --op board.owner.configure --json '{"agent":"codex"}' < /secure/account-password
```

The agent name selects a configured account/profile, not a second native
process. The owner uses `internal/agents/owner.Runner` and its existing channel
claims, history and tools. It runs against that profile's gateway, token and
model, and creates thread runs under the workspace owner's explicitly enabled
authority. Changing the profile or principal epoch requires configuring the
owner again. Disable with `{"agent":""}`. Enabled configuration survives server
restart, and the runner's existing channel recovery exposes unfinished work.

Group 3 enabled post, thread, form, finish, thread lookup and channel history.
Group 4 (FEN-1153) adds authorized previews, monitor supervision and
knowledge tools; see [operations-services.md](operations-services.md).
External actions, secret fields and autonomous agenda dispatch remain disabled.
The default resident owner still uses its existing loopback Magpie client.

## Validation boundary

Regression source fixtures are in `fenbase/board_test.go` and
`internal/agents/owner/service_magpie_test.go`. They use temporary stores and
mock inputs. They were not executed in this feature thread, as required by
the project policy. Client UI migration and live provider/worker acceptance
are not claimed by this server change.
