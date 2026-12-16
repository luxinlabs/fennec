# Shadow Run in Fennec: integration design

Status: design only. Nothing here is implemented in Fennec.

This document describes how Shadow Run's effect-level approval would work inside [Fennec](https://github.com/runta-dev/fennec), based on a source reading of the fork [luxinlabs/fennec](https://github.com/luxinlabs/fennec) at `2b3eb62` (identical to upstream `main` on 2026-12-16). Fennec was not built or run for this design. Shadow Run's own design (threat model, invariants, data model) is in [SYSTEM_DESIGN.md](https://github.com/luxinlabs/shadow-run/blob/main/docs/SYSTEM_DESIGN.md), and this document assumes it.

## 1. Summary

Fennec runs Codex, Claude Code and other coding agents on one always-on cloud computer per user. Its approvals today are made on **commands**: "Approve for me" asks a model to judge a command string. Shadow Run adds approval on **effects**, meaning the exact outbound requests an action sends. The owner, or "Approve for me", sees those bytes, and only those bytes are delivered, once.

The integration has two paths, shipped in this order:

| Path | What the owner approves | Fits | Cost |
|---|---|---|---|
| **A. Effect proposals** | One exact HTTP request an agent asks to send | Any session, any agent; Runta Cloud fully, self-hosted partly | Seconds; no fork |
| **B. Rehearsed requests** | Everything a whole request sent, recorded in a fenced fork of the computer | Consequential errands (mail, posts, payments, deploy hooks, scripts that call APIs) on Runta Cloud | About 2–3 minutes, and every session on the computer pauses for about a minute (until Runta can restore a fork already fenced) |

Three design choices carry most of the weight:

1. **The decision authority is never on the cloud computer.** Agents there can be root. Records and single-use claims live in the Mac daemon first, and later in an isolated runtime.
2. **Approved requests leave from a courier runtime.** This is a separate isolated Runta runtime that holds the credentials for consequential hosts. The agent's computer does not hold them, so a request the owner did not approve has no credential, whatever the agent does.
3. **Fennec ports the core to Go, against a shared contract.** The canonical effect, the digest and the decision rules are the contract; shared test vectors keep the Go port and the Python reference in agreement.

## 2. Fennec facts this design relies on

| Fact | Source |
|---|---|
| One persistent cloud computer per user. The Mac menu-bar app and its resident Go daemon are clients; the board syncs between them over the authenticated resident channel | `docs/threads.md` ("Product boundary") |
| Every agent process runs in a herdr-core session. `fennec-threads.service` on the computer hosts owner agents and the runner. Identity chain: Project → Request → Run → session | `docs/threads.md`; `internal/threadrunner` |
| The guest user is `fennec` (UID 1000, `/home/fennec`). Agents may be root ("a root agent can use Tailscale directly") | `internal/cloudimage/cloudimage.go`; `docs/tailnet-isolation.md` |
| Many agents start in auto-approve modes on the computer: `grok --always-approve`, Kimi `--auto`, `cursor-agent --force --trust --sandbox disabled` | `docs/native-agent-credentials.md` |
| Approval modes: **Ask for approval** (user), **Approve for me** (Codex auto-review of a `guardian.Action{Kind, Command, Host, Port}`), **Full access** (never asks; refuses only catastrophic deletions) | `internal/localssh/review.go`, `internal/guardian/guardian.go`, `internal/localssh/server.go` |
| Questions and permission dialogs are mirrored into threads. The owner answers from Mac or iPhone; `fen session answer --allow/--deny` is also usable by personal agents | `internal/threadrunner/question.go`; `docs/fen-sessions.md` |
| "Needs you": each human decision is a short message with Approve / Disagree; Approve sends a prepared answer | `docs/needs-you-followup.md` |
| Cloud config migration excludes hooks, plugins and MCP commands. Fennec injects its own Claude settings snapshot over the resident channel | `docs/native-agent-credentials.md`; `internal/hookbridge/claude.go` |
| The Go Runta client uses `/v2/runtimes`, can create isolated runtimes (`CreateIsolated`), and patches `secret_configuration` (egress credential injection) for provider bindings | `internal/runta/client.go`, `internal/runta/provider_binding.go` |
| Magpie, the model gateway, is a systemd service on the computer and needs Runta Cloud. Self-hosted computers have no Runta egress or injection | `docs/cloud-gateway.md`; README "Self-hosted" |
| Fennec's own design notes: Runta's secret API has **no atomic one-use grant**, and egress injection alone cannot stop a destination echoing a credential back | `docs/message-form-secrets-runta.md` |

## 3. The gap Shadow Run closes

Fennec's reviewer sees what an agent *runs*, not what it *sends*. In Shadow Run's benchmark ([bench/README.md](https://github.com/luxinlabs/shadow-run/blob/main/bench/README.md)), an approver model shown the agent's commands caught 1 of 3 harmful runs. Shown the recorded requests, it caught 3 of 3, with no extra rejections of clean runs. The two misses were ordinary commands (`python3 send_payroll_report.py`, `notify.sh "Release 4.2 is live"`). The harm was in a dependency and in a redirected config, visible only in the outbound requests.

"Approve for me" has the same blind spot, because it reviews `guardian.Action.Command`. Giving it the effect instead of the command is the cheapest large improvement here (§6.4).

## 4. Goals and non-goals

**Goals**

- G1. An agent in any Fennec session can ask to send one consequential request, and that request leaves only with the owner's approval, byte for byte, once.
- G2. The owner decides where they already decide: Needs you, the Mac menu bar, iPhone.
- G3. Nothing on the cloud computer, including root, can grant an approval or reuse one.
- G4. Requests the owner did not approve cannot carry the credentials of consequential hosts.
- G5. For errands that call for it, the owner can rehearse a whole request and approve its recorded effects.
- G6. No new runtime dependency on the Mac (no Python); signed Go binaries only.

**Non-goals (v1)**

- Rehearsing coding work whose result is file changes or a `git push`. A push needs real responses (`GET /info/refs`), and the shadow answers with fake ones. Path A can gate the final push, but not with a credential (§6.5).
- Recording non-HTTP traffic: SSH to the Mac, worker computers, the tailnet. The fence blocks it in a shadow.
- Automatic approval without a human or an explicit owner policy.

## 5. Trust model in Fennec

| Party | Trusted to | Not trusted to |
|---|---|---|
| Owner devices (Mac app and daemon, iPhone app), authenticated and paired | Decide | — |
| Runta control plane, egress, credential injection | Enforce fences and inject credentials outside the guest | — |
| **The cloud computer**: agents, herdr-core, `fennec-threads.service`, board replica, Magpie | Propose; run rehearsals inside a shadow | Hold decisions, approval records or consequential credentials. An agent may be root there |
| Personal agents using `fen` (Grok Bot, Muse, …) | Propose | Decide. They can already answer permission dialogs with `fen session answer --allow`, so effect approvals must **not** reuse that path |
| Courier runtime (new; isolated, agent-unreachable) | Hold consequential credentials; send approved bytes | Decide |

Consequence: in Fennec the board and the threads service live on the cloud computer, so the board cannot be the record of effect approvals. It can *display* them. The authority that claims an approval, checks its digest and orders delivery runs on an owner device, or in an isolated runtime.

## 6. Path A: effect proposals

### 6.1 Flow

```mermaid
sequenceDiagram
    autonumber
    participant AG as Agent (cloud computer)
    participant FT as fennec-threads (cloud)
    participant MD as Mac daemon: Shadow Run authority
    actor OW as Owner (Mac / iPhone)
    participant CR as Courier runtime
    participant API as Target API

    AG->>FT: propose {method, url, headers, body, reason} (MCP tool or `fen effect propose`)
    FT->>MD: forward over the resident channel (tagged with project/request/run/session)
    MD->>MD: canonicalize, digest, risk flags, store (pending)
    MD-->>OW: Needs you: "Atlas wants to POST to api.mail.example" + request, flags, digest
    AG->>FT: wait(id) (blocks; Needs-you follow-up applies)
    OW->>MD: Approve(id, digest), signed by the owner device
    MD->>MD: verify signature; claim once (O_EXCL); re-hash stored effect
    MD->>CR: deliver exact bytes
    CR->>API: request leaves via Runta egress; the credential is injected here only
    API-->>CR: response
    CR-->>MD: receipt (status, redacted preview)
    MD-->>FT: decided: delivered + receipt
    FT-->>AG: wait returns
```

### 6.2 The agent's interface

The agent can reach Shadow Run in two equivalent ways, both on the computer and both propose-only:

- **MCP server** `fennec-effects`, injected by Fennec into each agent's cloud configuration. It is not taken from the user's MCP config, which migration strips. Tools: `propose_request`, `wait`, `status`. There is **no approve tool**, the same contract as Shadow Run's MCP.
- **CLI** `fen effect propose|wait|status --json`, for agents without MCP and for personal agents. It follows `fen session` conventions: JSON output, exit codes 2 invalid, 3 sign-in, 4 not found, 5 timeout, 6 conflict.

Both send the proposal to the Mac daemon through the existing resident channel, tagged with the run and session that made it. The launch prompt and skills (`threadrunner/skills*.go`) tell agents: consequential requests go through `propose`; never send them another way.

### 6.3 What the owner sees

A new Needs-you kind, **effect approval**, rendered the same way on Mac and iPhone:

- Who is asking (agent, project, request) and the agent's reason, shown as text only.
- The exact request: method, host, path, headers with masked auth values, and body. Hosts that have never received a delivery are marked **new host**.
- Risk flags: secrets including base64-encoded ones, raw credentials, financial or personal data. A high-risk finding raises a banner that names the destination, and Approve becomes **Approve anyway** with a second confirmation. This is the same UX as the Shadow Run owner app and the Errand card.
- The digest, short form, with "Approval releases exactly these bytes, once".

**Approve** sends a signed `{id, digest, expires_at}` from the owner device. **Disagree** records a rejection; the agent's `wait` returns `rejected`, with "do not retry another way".

### 6.4 "Approve for me" on effects

When the policy is Approve for me, the auto-reviewer gets the **effect view** (the agent's reason, the exact request, the risk flags, whether the host is new) instead of a command string. The reviewer keeps the existing `guardian` contract and its denial circuit breaker. Three rules sit around it:

- **High-risk findings are never auto-approved.** They always go to the owner.
- A **new host** goes to the owner the first time, unless the project's settings list it as known.
- An auto-approval is recorded with the reviewer's rationale in `internal/audit`, and the item stays visible in Activity.

Full access does not skip effect approval for hosts the owner marked consequential. Those requests have no credential on the computer anyway (§6.5).

### 6.5 Delivery: the courier runtime

Shadow Run's prototype replays from the agent's own runtime. In Fennec that runtime is the cloud computer, where an agent may be root and could, in principle, interfere with the replay (SYSTEM_DESIGN §13). Fennec has the pieces to do better:

- On first use, the Mac daemon creates an **isolated courier runtime** per user (`CreateIsolated`). It runs only a small signed delivery binary and exposes no agent-reachable service. It can be stopped when idle and started on demand (`Start` / `Resume`).
- The owner marks hosts as **consequential** (for example their mail API, Stripe, the deploy webhook). Their credential bindings go into the **courier's** `secret_configuration` only (`provider_binding.go` already patches this field), and never into the cloud computer's.
- Result: a request the agent sends directly to a consequential host from the computer has no credential and fails authentication. The only way such a request succeeds is through the courier, after an approval. This turns G4 from a convention into an enforced property, using features Runta already has.
- The courier's receipt redacts the response before it reaches the board, because a destination can echo a credential back (`message-form-secrets-runta.md`, point 4).

Model-provider credentials (Magpie and native accounts) stay on the computer as today. Only owner-designated consequential hosts move to the courier.

### 6.6 Self-hosted computers

A self-hosted computer has no Runta egress, injection or isolated runtimes. Proposals and decisions work the same way, but delivery has to be either from the Mac daemon, with the credential present in the proposed request, or by handing the approved bytes back to the agent to send. The first is flagged `raw_credential`; the second gives up byte-for-byte enforcement. v1 offers only the first and labels it **reviewed, not enforced** in the UI. Path B is not available on self-hosted computers.

## 7. Path B: rehearsed requests

### 7.1 When

The owner picks **Rehearse first** on a New Request, or sets it as a project default for errand-type projects. The request then runs once in a fenced fork. Its recorded effects become one effect approval (§6.3) covering all of them, and approval delivers them through the courier.

### 7.2 Flow, adapted from Shadow Run

| # | Shadow Run step | Fennec version | Why it differs |
|---|---|---|---|
| 1 | Preflight: agent idle | Check the computer is Runta Cloud, the chosen agent is available, and **warn that every session pauses for about a minute** | Many sessions share one computer |
| 2 | Freeze `runta` user | Freeze **every process of UID `fennec`, `fennec-threads.service`, Magpie and `tailscaled`** (cgroup freezer, or SIGSTOP as a fallback) | Anything left running in the source runs in the fork with egress **open** until fenced (SYSTEM_DESIGN §8.1, step 5). Other sessions would duplicate real actions; the threads service would sync a cloned board to the Mac; `tailscaled` would bring a second node up with the same identity and disturb the real computer |
| 3 | Live checkpoint | Same (Runta REST, added to the Go client) | — |
| 4 | Unfreeze source | Same; sessions resume | Measured 45–94 s frozen on a Cloud Agent; Fennec computers may differ |
| 5 | Restore into shadow | Same | — |
| 6 | Fence: model API only | Allowlist = model hosts of the chosen agent: its native provider hosts, or the providers Magpie is configured for. Verify with describe before anything wakes | More providers than a Cloud Agent |
| 7 | Recorder | Same recorder, as a `fennec-terminal shadow-recorder` subcommand in the image. nft redirect for every UID except the recorder's. **Stop `tailscaled`, the resident channel endpoint and the threads service in the shadow before unfreezing anything** | Keep the clone off the tailnet and away from the Mac |
| 8 | Wake: Cloud Agent supervisor | Start **one** new herdr-core session in the shadow for this request, with the request's prompt and the chosen agent and model (the `threadrunner.StartRun` launch path, minus the board). Other sessions stay frozen | Fennec has no supervisor socket; herdr-core owns processes |
| 9 | Watch | Poll the herdr-core session status and transcript over SSH to the shadow | — |
| 10 | Collect, discard | Same; the rehearsal record goes to the Mac daemon | — |

**TLS trust per agent.** The shadow's CA is added to the system bundle, `NODE_EXTRA_CA_CERTS` and `SSL_CERT_FILE` for the session. An agent or tool that ships its own root store will fail its TLS handshakes instead of being recorded. That fails closed: nothing leaves. But the owner must see it, so the recorder counts refused handshakes per host, and the card says "N connections could not be inspected" and blocks approval if N > 0.

### 7.3 What the request's thread shows

The thread gets the shadow run's report as a normal run (marked *rehearsal*), then the effect approval, then the receipts. Nothing is re-run on the real computer. File changes made in the shadow are discarded, which is why Path B is for errands, not coding work.

## 8. Where the code lives

Fennec is Go and ships signed, notarized binaries, so it cannot depend on Shadow Run's Python. Shadow Run becomes a **contract plus a reference implementation**:

| Piece | Contract (shared) | Fennec implementation |
|---|---|---|
| Canonical effect and digest | `effects.canonical` / `effects.digest` from SYSTEM_DESIGN §6.1 | `internal/shadowrun/effect.go` |
| Decisions | Single-use, digest-bound, re-hash before delivery; signed approvals with expiry (new) | `internal/shadowrun/authority.go` in the Mac daemon |
| Risk flags | Detector kinds and levels from `risk.py` | `internal/shadowrun/risk.go` |
| Recorder | Behaviour from `guest/recorder.py` | `fennec-terminal shadow-recorder` |
| Conformance | **Test vectors**: effects → canonical JSON → digest; requests → expected risk kinds | Run in both repos' CI |

The test vectors are what keeps "easy to integrate" true for later hosts: Errand, Fennec, anything else implements the contract and passes the same vectors. They do not need to share code.

## 9. Changes in Fennec, by area

| Area | Change |
|---|---|
| `internal/shadowrun` (new) | Effect, digest, risk, authority store (pending → claimed → delivered/rejected), signed-approval verification |
| Mac daemon / control services | Resident-channel methods `effect.propose`, `effect.wait`, `effect.status`, accepted from the computer; `effect.decide` accepted **only** from owner-device sessions; courier lifecycle |
| `internal/runta` | Checkpoint create/restore/delete, egress set/describe, isolated courier runtime with its own `secret_configuration` |
| Cloud image (`fennec-terminal`) | `shadow-recorder`, `courier-deliver`, `fen effect` subcommands; the `fennec-effects` MCP server |
| `internal/threadrunner` | Launch prompt and skills text on proposals; Path B shadow launch (one session, no board writes) |
| `internal/board` / Needs you | New item kind *effect approval*; Approve / Disagree wiring to `effect.decide` |
| `internal/guardian` | An effect-view prompt for Approve for me (§6.4) |
| `internal/audit` | Records for proposals, decisions (who, which device, digest), deliveries |
| macOS and iOS apps | Effect approval card (§6.3); a settings list of consequential hosts and their credentials (to the courier) |

## 10. What Runta would need to provide

| Need | Why | Workaround today |
|---|---|---|
| **Restore with an egress policy** (and the model-provider binding) | Removes the freeze, so other sessions do not pause and there is no open window | Freeze everything for 45–94 s |
| Confirmation that a restored runtime keeps `secret_configuration`, or a parameter to set it | Magpie and provider injection in the shadow | Not verified; measure in phase 2 |
| **Atomic one-use egress grant**: "release this request, with this digest, once" | Moves enforcement into Runta's egress and makes the courier unnecessary. Fennec's own secrets design asks for the same primitive | Courier runtime plus the authority's single-use claim |
| Faster live checkpoint | Shorter pauses | — |

## 11. Rollout

1. **Phase 1: proposals, owner-decided.** Go core, Mac-daemon authority, `fen effect` and the MCP server, Needs-you card on Mac and iPhone. Delivery from the cloud computer, as in the prototype, labelled as such.
2. **Phase 2: courier and consequential hosts.** Credentials for consequential hosts move to the courier; signed approvals with expiry; Approve for me on effects.
3. **Phase 3: rehearsed requests.** Path B behind a per-project setting, with the session-pause warning; measure checkpoint times on Fennec computers.
4. **Phase 4: Runta-native.** Restore with policy (no freeze) and a one-use egress grant (no courier).

## 12. Risks and open questions

- **Mac offline.** In phases 1–2 the authority is the Mac daemon, so approvals need it online. That cuts against "close your laptop and it keeps going". Options: wait (Needs-you follow-up already nudges), or move the authority into the isolated courier runtime, which verifies owner-device signatures. Decide before phase 2.
- **iPhone decision path.** It must be end-to-end authenticated from the iPhone to the authority, through whatever relay. A decision relayed through the cloud computer must be unforgeable there, hence signed approvals. Not verified how iPhone answers are routed today.
- **Agents ignoring `propose`.** Without phase 2 this is advisory. With consequential credentials only on the courier, a direct request fails authentication. Hosts that need no credential (anonymous webhooks) stay advisory unless Runta can deny them on the computer's egress.
- **Pause cost in Path B.** About a minute of pause for every session may be unacceptable to heavy users. Path B should stay opt-in until Runta can restore a fork already fenced.
- **Clone hygiene.** Anything in the fork that holds an identity (tailnet node key, SSH host keys, resident-channel credentials, board sync cursors) must be inert before anything wakes. This needs a checklist test against a real Fennec image.
- **Agents with bundled root stores.** Their traffic cannot be recorded, only blocked. The card must say so (§7.2).

## 13. Not verified

Everything about Fennec here comes from reading its source and docs at `2b3eb62`. Not checked: the exact privileges of agents on the computer, the iPhone decision route, whether restore keeps `secret_configuration`, checkpoint and restore times on a Fennec computer, and which agents honour the injected CA.
