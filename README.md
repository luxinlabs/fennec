<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="docs/images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/fennec-wordmark-dark.svg" /><img src="docs/images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**Always-on home for your agents.**

Run Codex, Claude Code, Antigravity and other coding agents on a cloud computer that stays on. Close your laptop and they keep working. Spare Macs and Linux machines you already own can take the heavy builds, and you can check in from your iPhone anytime.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="docs/images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="docs/images/badges/latest-release.svg" alt="Latest release" /></a>
  <img src="docs/images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="docs/images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="docs/images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Download for macOS</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Self-hosted</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Website</b></a>
</p>

<p align="center">
  <sub>
    <b>English</b> &nbsp;·&nbsp;
    <a href="docs/README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="docs/README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="docs/README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <a href="docs/README_KO.md" lang="ko">한국어</a> &nbsp;·&nbsp;
    <a href="docs/README_ES.md" lang="es">Español</a> &nbsp;·&nbsp;
    <a href="docs/README_FR.md" lang="fr">Français</a> &nbsp;·&nbsp;
    <a href="docs/README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="docs/README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="docs/README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="docs/images/hero-loop.gif" alt="Codex, Claude Code, and Antigravity sessions launched on your laptop hand off to a 24/7 cloud computer and keep running while your Mac sleeps, with your iPhone following along" width="960" />
</p>

## Features

<table>
<tr>
<td width="46%" valign="middle">

### Keep Your Favorite Tools

Start Codex, Claude Code or Antigravity the way you already do. Keep your terminal, **tmux**, **cmux**, **Herdr**, **Rex** and your editor. Nothing to migrate: agents keep the accounts you already use, and the macOS menu bar shows every live session.

[Get started](#install)

</td>
<td width="54%">
  <img src="docs/images/feature-demo.png" alt="Fennec menu-bar popover alongside a terminal running a cloud Codex session" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Always On

Your agents run on a cloud computer that never sleeps. Close your laptop, lose Wi-Fi or quit the terminal, and the work keeps going. Use Runta Cloud, or host it on your own Linux server with no Runta account.

[Self-hosting guide](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="docs/images/feature-cloud.png" alt="Your Mac hands agent sessions to Runta Cloud or your own Linux server, where they keep running" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Same Session, Same Context

Press `Ctrl+C` to step away while the agent keeps working. Run `fen` to come back to the same session, right where you left it.

```sh
fen                    # Pick a live session
fen attach <name>      # Reattach directly
fen stop <name>        # Stop a session
```

</td>
<td width="54%">
  <img src="docs/images/feature-reattach.png" alt="Running fen in the terminal to jump back into a live Codex cloud session" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Answer From Your iPhone

See every session, follow replies and commands, and answer an agent's question from your iPhone, so long tasks don't stall waiting on you.

[Download on the App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="docs/images/feature-mobile.png" alt="Fennec iOS companion app showing a live Codex cloud session" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Your Mac, On Your Terms

Agents use the files and tools on your Mac only as far as you allow: **Ask for approval**, **Approve for me** or **Full access**.

</td>
<td width="54%">
  <img src="docs/images/feature-permissions.png" alt="Permission mode selector showing Ask for approval, Approve for me, and Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Idle Machines Become Agent Computers

Add a spare MacBook, Mac mini or Linux box under **Computers** › **Worker computers**. The cloud computer sends builds and heavy jobs to whichever one is free, including iOS and macOS builds that need a Mac.

</td>
<td width="54%">
  <img src="docs/images/feature-workers.png" alt="Worker computers list with a Mac mini, a Linux box and a MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Choose Your Models

Agents use their own accounts by default. Use the built-in **LLM gateway** to connect API keys, other subscriptions or local models.

</td>
<td width="54%">
  <img src="docs/images/feature-magpie.png" alt="LLM gateway routing diagram connecting coding agents to API keys, subscriptions, and local models" width="100%" />
</td>
</tr>
</table>

---

## Supported Agents

Fennec works with these agents:

<p>
  <a href="https://github.com/openai/codex"><kbd><img src="native/macos/UI/icons/codex-color.svg" alt="Codex" width="16" valign="middle" /> Codex</kbd></a> &nbsp;
  <a href="https://docs.anthropic.com/en/docs/claude-code"><kbd><img src="native/macos/UI/icons/claudecode-color.svg" alt="Claude Code" width="16" valign="middle" /> Claude Code</kbd></a> &nbsp;
  <a href="https://antigravity.google/docs/getting-started?tab=cli"><kbd><img src="native/macos/UI/icons/antigravity-color.svg" alt="Antigravity CLI" width="16" valign="middle" /> Antigravity CLI</kbd></a> &nbsp;
  <a href="https://pi.dev"><kbd><img src="native/macos/UI/icons/pi.svg" alt="Pi" width="16" valign="middle" /> Pi</kbd></a> &nbsp;
  <a href="https://cursor.com/cli"><kbd><img src="native/macos/UI/icons/cursor.svg" alt="Cursor CLI" width="16" valign="middle" /> Cursor CLI</kbd></a> &nbsp;
  <a href="https://x.ai/cli"><kbd><img src="native/macos/UI/icons/xai.svg" alt="Grok Build" width="16" valign="middle" /> Grok Build</kbd></a> &nbsp;
  <a href="https://runfennec.com/#for-agent"><kbd><img src="native/macos/UI/icons/grok-bot.svg" alt="Grok Bot" width="16" valign="middle" /> Grok Bot</kbd></a> &nbsp;
  <a href="https://opencode.ai"><kbd><img src="native/macos/UI/icons/opencode.svg" alt="OpenCode" width="16" valign="middle" /> OpenCode</kbd></a> &nbsp;
  <a href="https://github.com/zai-org/ZCode"><kbd><img src="native/macos/UI/icons/zcode-color.svg" alt="ZCode" width="16" valign="middle" /> ZCode</kbd></a> &nbsp;
  <a href="https://www.kimi.com/code"><kbd><img src="native/macos/UI/icons/kimi-color.svg" alt="Kimi Code" width="16" valign="middle" /> Kimi Code</kbd></a>
</p>

<sub>Codex in the ChatGPT desktop app can run in the cloud too.</sub>

---

<a id="install"></a>

## Install

### macOS (Apple Silicon)

1. [**Download Fennec**](https://runfennec.com/download/fennec/latest) and open it from the menu bar. Also on [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Sign in with Runta, or use your own server (see Self-hosted below).
3. In **Agents**, set your agent to **Cloud computer**. It keeps the account you already use with it.
4. Run the agent in your terminal as usual: `codex`, `claude`, `agy` and so on.

### iPhone

[Download Fennec from the App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568) to follow and steer your cloud sessions from your iPhone.

### `fen` CLI (Linux &amp; macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

No sudo needed. Then run `fen login` to sign in.

<details>
<summary>Previewing or manually undoing <code>fen takeover</code></summary>

Before enabling takeover for an agent, you can preview which files will be replaced without modifying anything:

```sh
fen takeover <agent> on --dry-run
```

To turn takeover off normally, run `fen takeover <agent> off`. If you need to undo takeover manually (for example after removing `fen`), these are the files `fen takeover` writes and where originals are stored:

- **Takeover config:** `~/.config/fennec/takeover.json`
- **Per-user shims &amp; shell integration:** `~/.local/share/fennec/shims/`, `~/.local/share/fennec/shell-init.sh` (and `env-init.sh` for zsh), plus a `# >>> Fennec CLI integration >>>` ... `# <<< Fennec CLI integration <<<` block in your shell startup files (`~/.bashrc` / `~/.bash_profile` / `~/.profile`, `~/.zshenv` / `~/.zshrc`, or `~/.config/fish/conf.d/fennec.fish`).
- **Wrapped PATH entry (only when inside `$HOME` and not self-updating):**
  - If the entry (for example `~/.local/bin/codex`) was a regular executable, the original binary is kept alongside it as `.<name>.fennec-original` (e.g. `~/.local/bin/.codex.fennec-original`) and its metadata is written to `<name>.fennec-original.json` (e.g. `~/.local/bin/codex.fennec-original.json`).
  - If the entry was a symlink inside `$HOME`, its target stays in place and the original link target is recorded in `<name>.fennec-original.json` under `"link"`. Entries accessed through symlinks outside `$HOME` (such as `/usr/local/bin` or `/usr/bin`) are left untouched and handled by per-user shims instead.

To restore a wrapped entry manually:

```sh
# If the original was a regular executable (.<name>.fennec-original exists):
mv ~/.local/bin/.codex.fennec-original ~/.local/bin/codex
rm -f ~/.local/bin/codex.fennec-original.json ~/.local/bin/codex.fennec-lock

# If the original was a symlink (check "link" in <path>.fennec-original.json):
ln -sfn <original-link-target> <entry-path>
rm -f <entry-path>.fennec-original.json <entry-path>.fennec-lock
```

Then remove the `# >>> Fennec CLI integration >>>` block from your shell startup files, delete `~/.local/share/fennec/shims`, `~/.local/share/fennec/shell-init.sh`, `~/.local/share/fennec/env-init.sh`, and `~/.config/fennec/takeover.json`, and open a new shell (or run `hash -r`).

</details>

### For Agent (Grok Bot, Muse, Dots &amp; other personal agents)

Send the prompt below to your personal agent (Grok Bot, Muse, Dots) or any agent that can run shell commands. It installs `fen` and sends you a sign-in link to approve.

<details>
<summary>Show the prompt</summary>

```text
Install and sign in to Fennec (`fen` CLI):
1. If `fen` is not in PATH, install it: `curl -fsSL https://runfennec.com/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"` (Linux or macOS, amd64 or arm64; needs no Go or sudo).
2. Run `fen login` (it auto-starts the local daemon and outputs JSON with `verification_url` and `user_code`).
3. Send me the `verification_url` and `user_code` so I can approve sign-in in my browser. Never print tokens or credentials.
4. After I approve, run `fen status`, `fen projects`, and `fen threads <project-id>` to confirm access.
5. Create work: `fen session create --project <project-id> --title "Task title" --body - --json` (requirement on stdin; optionally `--agent codex`, and `--model <model>` with it). Keep the returned `number`.
6. Send instructions with `fen session steer --project <project-id> --number <number> --body - --json`. Read `fen session status --project <project-id> --number <number> --json` for state, questions and reports; use `output` for terminal output.
7. Answer with `fen session answer --project <project-id> --number <number> --question <question-id> --text - --json`; use `--picks '[[0]]'` for zero-based choices or `--allow` / `--deny` for authorized permission decisions.
8. Use `fen session stop|retry|done --project <project-id> --number <number> --json`. Poll status after stopping. Run `fen session --help` for details. Errors go to stderr: exit 2 invalid input, 3 sign-in required, 4 not found, 5 unavailable/timeout, 6 conflict, 1 other failure. Inspect status after a timeout before repeating a mutation.
```

</details>

### Self-hosted (Bring Your Own Server)

Run the cloud computer on your own Linux server with Docker and SSH. No Runta account needed.

```sh
fen cloud byoc deploy you@your-server
```

The computer's SSH port (2222) is open on every network interface of the server. If the server has a public address, keep the port behind a firewall or on a private network, or add `--bind <server-ip>` to open it on one address only. The built-in LLM gateway needs Runta Cloud: on a self-hosted computer, agents use their own accounts.

See the [self-hosting guide](https://runfennec.com/self-hosted/) for details.

---

## Privacy

Fennec sends analytics (how long sign-in, cloud computer preparation and
other key steps take, and whether they fail) so we can find where it is slow
or gets stuck. After sign-in, events are linked to your Fennec account ID (no
email or name). It never includes your code, files, prompts or messages. [docs/telemetry.md](docs/telemetry.md) lists every event
and field and how long they are kept; turn it off in Settings or with
`fen telemetry off`.

## Feedback

[Report a bug or share an idea](https://github.com/runta-dev/fennec/issues).

External contributions are accepted through Issues only. Pull requests are
restricted to repository collaborators. See [Contributing](CONTRIBUTING.md).

## License

Fennec source code is licensed under the [Apache License 2.0](LICENSE).
Third-party components retain their respective licenses as described in
[Third-party notices](THIRD_PARTY_NOTICES.md).

<sub>For developers: <a href="DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="docs/README.md">Docs</a> &nbsp;·&nbsp; <a href="THIRD_PARTY_NOTICES.md">Third-party notices</a></sub>
