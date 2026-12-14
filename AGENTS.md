# Fennec agent rules

`make check` enforces the conventions a program can catch (`cmd/check-english`, `cmd/check-agent-rules`); their errors name the fix. This file keeps what no check can catch.

## Delivery

- Work directly on `main` and push to `origin/main` unless the user asks for another workflow. Refresh `origin/main` before editing and again before pushing, integrate concurrent commits without overwriting them, commit only task-relevant changes, push fast-forward, and verify the remote commit matches yours. Keep the matching cloud and Mac worktrees in sync.
- Run `make hooks` once per clone so the pre-push hook (gofmt on all pushes, `make check` on pushes to `main`) is active.
- Do not compile or run tests in a feature or bug-fix thread, and do not wait for CI. Compilation belongs to the shared main batch build and complete tests to nightly (FEN-789, #3299). If your change breaks main or nightly, fix it promptly.
- After pushing, stay active until the batch build is installed on the user's MacBook: `scripts/wait-delivered.sh <sha>`. Confirm the installed commit contains yours, then report resolved with the installed version and both commits. If the batch build fails, read its log and fix it. Resource or offline waits are progress, not failure (FEN-907, #4062). Documentation-only changes need no install. `ios/` changes upload to TestFlight from the thread without waiting for App Store processing.
- There is no agent-side acceptance step: do not wait for screenshots, Jarvis capacity or nightly, and do not add screenshot, acceptance, delivery-status or follow-up scripts (FEN-847, #3533).
- Report the pushed branch and commit, remaining validation failures, and any blocked push or pending sync.

## Machines and resources

- Edit and use Git on Linux. Native macOS, Desktop, signing and iOS/Xcode work runs on Jarvis (`shiqis-jarvis`) through `fennec-terminal build-exec --platform linux|macos|any -- <command>`; exit 75 means wait, never bypass admission or build-pool locks.
- Heavy work keeps resource admission, machine-local locks and Linux memory limits. Low CPU is not capacity; preserve active builds and unpushed work before reclaiming disk. No new paid resources, foreground-window changes or network changes.
- Shut down only the iOS simulators your task booted, from an EXIT handler.

## Safety

- Preserve uncommitted changes, existing credentials and cloud sessions. Never put secrets in argv, logs, RPC responses, prompts or the repository.
- Tests, QA and external-client checks use an independent machine and cloud computer (a dedicated test account or `FENNEC_PURPOSE=isolated-v1`) with `FENNEC_TEST_MODE=1`, never the user's production account, `shared-v1` cloud computer, settings, device list or MacBook windows (FEN-697).
- A session you create on the user's own Fenbase context (`fenbase-dev`) to check something is yours to remove: stop and delete it (`session.stop`, `session.delete`) before you report, and list any you could not remove. Never delete a session you did not create (FEN-1388).
- An external user's cloud computer is read-only unless separately authorized: do not modify or restart it or contact the user (FEN-844).
- Performance results carry the provenance listed in `docs/benchmarks/README.md`.
- New implementation, tools and tests are Go. Swift/AppKit, WebView JavaScript and build shell keep their existing roles.
- Before changing builds, signing, installation, setup or Magpie, credentials, sessions or transport, permissions, or the menu-bar UI, read `skills/fennec-macos-development/SKILL.md`. Before using a service tool, read its `.agent/skills/<name>/SKILL.md`.
