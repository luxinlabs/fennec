# Owner agent (`internal/agents/owner`)

Each project's owner agent: it answers the person in the project's channel,
files and steers threads, and acts on thread events and ingestion findings.
Its model calls go through Magpie only (FEN-314). It is a module of its own
(FEN-443); the thread service hosts it but doesn't reach into it.

Login requests use `form.entry` or `thread action=ask entry`, with exactly one
`computer_message` (an active message in this project) or authorization `url`.
The board validates entries before writing, joins confirmation to the worker's
screen, and presents an older screen again at the end while retiring its previous
presentation and pending request. Updated authorization links likewise replace
older requests at the end. Repeating an unchanged request stays in place.
Retired presentations release their browser ID, so an already-running older
browser service can still complete the current presentation without restarting
the person's login browser during deployment.
The owner receives active screen IDs and states in its context and translates
worker instructions into the person's language. Login wording without an entry
or an inline HTTP(S) link is rejected for manual action requests; ordinary manual
steps and approval decisions retain their existing contract. Desktop renders
the screen and form or decision actions together. Language selection remains
model policy; the entry and screen checks run on the server for every caller.

Completion timestamps come from `board.Request.DoneAt`, recorded when Mark done,
Stop and mark done, or an authorized agent closure transitions the request to
done. Worker reports only enter review. Reopening clears this timestamp; later
comments and repeated completion actions preserve it. The field replicates with
the request and reaches board context, thread lookup/read tools, thread mirrors,
events and work sessions in the project's time zone, including
seconds and the UTC offset. Event notice times are labeled separately.

Older records may use an explicit `Closure.At`; otherwise completion time is
unavailable. Never substitute `Updated`, a worker's run end, the wake time, or a
card's creation time. This data and guidance are assembled by Fennec before the
Magpie call. Agenda card renderers display the model's stored text and do not
calculate acceptance times. Existing card text is not rewritten retroactively.

## The interface with the thread service

```go
// cmd/fennec-terminal, `thread-service run`:
owner.Start(ctx, owner.Deps{Board: store, Ingestions: supervisor})
supervisor := &ingestion.Supervisor{Sink: threadrunner.BoardSink{Store: store, Body: owner.HealthBody}}
```

- **In:** `Deps.Board` (`board.go`) lists every board read and action the
  owner agent uses, grouped as `ChannelBoard`, `ThreadBoard`, `WatcherBoard`, `KnowledgeBoard` and
  `IngestionBoard`. `board.Store` implements it. `Deps.Ingestions`
  (`IngestionControl`) is live control of the ingestions: status, restart,
  probe.
- **Events** reach it as channel messages on the board: the person's posts,
  thread events (`board.Store.NoteMainEvents`, called by the runner on every
  board change) and ingestion findings (`board.Store.WakeOwner`, from the
  supervisor's sink and the board patrol). The runner wakes on
  `board.MainChanged()`, inotify on the channels (`watch_linux.go`) and a
  1 s fallback poll.
- **Out:** `HealthBody`, the text of an ingestion health wake, which the thread
  service's sink posts.
- Settings come from the environment (`FENNEC_OWNER_REUSE`,
  `FENNEC_OWNER_CACHE_TTL`, `FENNEC_AGENDA*`, `FENNEC_OWNER_MAX_CONTEXT`, `FENNEC_OWNER_PRICES`;
  see `cost.go`).

`boundary_test.go` keeps it that way. This package imports only the board and
the ingestion types from Fennec. Only `cmd/fennec-terminal` imports this
package. A new board call means a new method on `Board`.

## Source files

| file | what |
|---|---|
| `service.go` | `Start`, `Deps`: the entry point |
| `board.go` | `Board`: what it needs from the board |
| `runner.go`, `prompt.go` | per-project loop, wake triggers, compact system policy, events and follow-ups |
| `direct.go` | one run: the model/tool loop, interrupts, usage accounting |
| `session.go`, `cost.go` | conversation reuse by cost (FEN-420) |
| `magpie.go` | the Magpie-only model client |
| `model.go` | which model a run takes: one per provider of Magpie's list (`board.ModelOptions`), in the order set in Settings (`board.Store.ModelOrder`, FEN-650; default `board.DefaultModelOrder`, Claude > Codex > others, #944), skipping a tight allowance, an unlisted or failing model (FEN-485); records the model in use for Settings (`noteModel`) |
| `tools.go` | `post`, `thread`, explicit `finish` |
| `threads.go` | `thread_search`, `thread_list`, `thread_read` |
| `history.go` | `history_list`, `history_read`, `history_grep` |
| `ingestions.go` | `ingestion` tool, findings and review prompts, `HealthBody` |
| `watchers.go` | `watcher` tool: watchers it declares, proposal cards (FEN-441) |
| `ledger.go` | watcher ledger accounting, wake helpers, and agenda/onboarding state |
| `knowledge.go` | `knowledge` tool: the project knowledge, the shared GLOBAL_TASTE (all projects), TASTE.md |
| `agenda.go` | work sessions paced by quota from open threads and channel history (FEN-471) |
| `usage.go` | the subscriptions' quota (level and Quota line) from the board's Magpie reading, `Board.SubscriptionUsage` (FEN-471, FEN-472) |
| `watch_*.go` | channel file watch |

## Checks

`finish` must be the last call in a final action batch. The loop retains every
tool response and stops without an otherwise redundant confirmation request.
Tool errors, refused review buttons and unread lookup results cancel it; the
model receives the results and can recover. Ordinary completion and interruption
handling are unchanged. Reusable sessions retain the pending tool responses;
their encoded byte length conservatively accounts for them in the context
estimate until the next provider usage reading. Pricing, TTL, model routing and
the Magpie warm pool are unchanged.

Knowledge continuations replace only changed fixed notes. `thread_read
view=latest` retains the original request, latest agent report and all subsequent
messages; full chronology remains the default and both views paginate complete
text. Tool-result telemetry measures new outputs separately from repeated prompt
input. See `docs/benchmarks/owner-wake-reductions.md` for matched replay results.

```sh
go test ./internal/agents/owner              # includes the quick token bench
scripts/owner-token-bench.sh                 # full token benchmark (docs/benchmarks/owner-agent-tokens.md)
FENNEC_LIVE_OWNER=1 go test ./internal/agents/owner -run Live -v   # real Magpie
```
