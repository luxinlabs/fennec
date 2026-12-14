<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**始终在线的 Agent 之家。**

在一台始终在线的云电脑上运行 Codex、Claude Code、Antigravity 等编程 Agent。合上笔记本，Agent 照常干活；你已有的闲置 Mac 和 Linux 机器可以分担繁重的构建；用 iPhone 随时查看进度。

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="最新正式版" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="由 Runta 提供支持" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>下载 macOS 正式版</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>自托管部署</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>官方网站</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <b>简体中文</b> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <a href="README_KO.md" lang="ko">한국어</a> &nbsp;·&nbsp;
    <a href="README_ES.md" lang="es">Español</a> &nbsp;·&nbsp;
    <a href="README_FR.md" lang="fr">Français</a> &nbsp;·&nbsp;
    <a href="README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="在 Mac 上启动 Codex、Claude Code 与 Antigravity 会话后交由云端 24/7 持续运行，Mac 休眠时 Agent 继续工作，iPhone 实时跟进" width="960" />
</p>

## 核心特性

<table>
<tr>
<td width="46%" valign="middle">

### 沿用你喜欢的工具

照旧启动 Codex、Claude Code 或 Antigravity。你的终端、**tmux**、**cmux**、**Herdr**、**Rex** 和编辑器都照常用。不用迁移：Agent 继续用你原来登录的账号，macOS 菜单栏里能看到所有正在运行的会话。

[快速上手](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Fennec 菜单栏面板与终端中运行云端 Codex 会话的界面" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 始终在线

Agent 跑在一台从不休眠的云电脑上。合上笔记本、断了 Wi-Fi 或关掉终端，工作都不会停。可以用 Runta 云电脑，也可以部署在自己的 Linux 服务器上，无需 Runta 账号。

[自托管指南](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Mac 把 Agent 会话交给 Runta 云端或你自己的 Linux 服务器，在那里持续运行" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 同一个会话，同样的上下文

按 `Ctrl+C` 暂时离开，Agent 在云端继续干活。运行 `fen` 就能回到原来的会话，从离开的地方接着来。

```sh
fen                    # 选择活跃会话
fen attach <name>      # 直接重连指定会话
fen stop <name>        # 停止指定会话
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="在终端运行 fen 快速重连云端 Codex 会话" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 在 iPhone 上回复

在 iPhone 上查看所有会话，跟进回复和命令，直接回答 Agent 的提问，长任务不会因为等你而卡住。

[在 App Store 下载](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="Fennec iOS 伴侣应用查看云端 Codex 实时会话" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Mac 的权限由你决定

Agent 能用 Mac 上的哪些文件和工具，由你决定：**Ask for approval**、**Approve for me** 或 **Full access**。

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="权限模式选择器：Ask for approval、Approve for me 与 Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 闲置的机器变成 Agent 的电脑

在 **电脑** › **工作机** 里加入闲置的 MacBook、Mac mini 或 Linux 机器。云电脑会把构建和繁重任务交给当前空闲的那台，包括必须在 Mac 上做的 iOS 和 macOS 构建。

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="工作机列表：Mac mini、Linux 机器和 MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 自选模型

默认使用各 Agent 自己的账号。通过内置 **LLM gateway**，也能改用 API Key、其他订阅或本地模型。

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="LLM gateway 模型路由架构图：将编程 Agent 连接到 API Key、订阅和本地模型" width="100%" />
</td>
</tr>
</table>

---

## 支持的 Agent

Fennec 支持以下 Agent：

<p>
  <a href="https://github.com/openai/codex"><kbd><img src="../native/macos/UI/icons/codex-color.svg" alt="Codex" width="16" valign="middle" /> Codex</kbd></a> &nbsp;
  <a href="https://docs.anthropic.com/en/docs/claude-code"><kbd><img src="../native/macos/UI/icons/claudecode-color.svg" alt="Claude Code" width="16" valign="middle" /> Claude Code</kbd></a> &nbsp;
  <a href="https://antigravity.google/docs/getting-started?tab=cli"><kbd><img src="../native/macos/UI/icons/antigravity-color.svg" alt="Antigravity CLI" width="16" valign="middle" /> Antigravity CLI</kbd></a> &nbsp;
  <a href="https://pi.dev"><kbd><img src="../native/macos/UI/icons/pi.svg" alt="Pi" width="16" valign="middle" /> Pi</kbd></a> &nbsp;
  <a href="https://cursor.com/cli"><kbd><img src="../native/macos/UI/icons/cursor.svg" alt="Cursor CLI" width="16" valign="middle" /> Cursor CLI</kbd></a> &nbsp;
  <a href="https://x.ai/cli"><kbd><img src="../native/macos/UI/icons/xai.svg" alt="Grok Build" width="16" valign="middle" /> Grok Build</kbd></a> &nbsp;
  <a href="https://runfennec.com/#for-agent"><kbd><img src="../native/macos/UI/icons/grok-bot.svg" alt="Grok Bot" width="16" valign="middle" /> Grok Bot</kbd></a> &nbsp;
  <a href="https://opencode.ai"><kbd><img src="../native/macos/UI/icons/opencode.svg" alt="OpenCode" width="16" valign="middle" /> OpenCode</kbd></a> &nbsp;
  <a href="https://github.com/zai-org/ZCode"><kbd><img src="../native/macos/UI/icons/zcode-color.svg" alt="ZCode" width="16" valign="middle" /> ZCode</kbd></a> &nbsp;
  <a href="https://www.kimi.com/code"><kbd><img src="../native/macos/UI/icons/kimi-color.svg" alt="Kimi Code" width="16" valign="middle" /> Kimi Code</kbd></a>
</p>

<sub>ChatGPT 桌面版里的 Codex 也能在云端运行。</sub>

---

<a id="install"></a>

## 安装

### macOS（Apple Silicon）

1. [**下载 Fennec**](https://runfennec.com/download/fennec/latest)，从菜单栏打开。也可以从 [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest) 下载。
2. 登录 Runta 账号，或者使用自己的服务器（见下方「自托管部署」）。
3. 在 **智能体** 里把 Agent 设为 **云电脑**，它会继续用你原来登录的账号。
4. 像平常一样在终端运行 `codex`、`claude`、`agy` 等命令。

### iPhone

[在 App Store 下载 Fennec](https://apps.apple.com/app/fennec-by-runta/id6836194568)，在 iPhone 上随时查看和指挥云端会话。

### `fen` 命令行（Linux 与 macOS）

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

不需要 sudo。装好后运行 `fen login` 登录。

### For Agent（Grok Bot、Muse、Dots 等个人 Agent）

把下面的提示词发给你的个人 Agent（Grok Bot、Muse、Dots）或任何能运行 shell 命令的 Agent。它会安装 `fen`，并把登录链接发给你确认。

<details>
<summary>查看提示词</summary>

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

### 自托管部署（自有服务器）

在装有 Docker、能通过 SSH 连接的 Linux 服务器上运行云电脑，不需要 Runta 账号。

```sh
fen cloud byoc deploy you@your-server
```

云电脑的 SSH 端口（2222）默认在服务器的所有网卡上开放。服务器有公网地址时，请用防火墙或私有网络保护这个端口，或加上 `--bind <服务器 IP>` 只在一个地址上开放。内置 LLM gateway 需要 Runta Cloud：自托管的云电脑上，各 Agent 使用自己的账号。

详见[自托管指南](https://runfennec.com/self-hosted/)。

---

## 反馈

[报告问题或提建议](https://github.com/runta-dev/fennec/issues)。

## 许可证

Fennec 源代码采用 [Apache License 2.0](../LICENSE)。
第三方组件继续适用各自的许可证，详见[第三方声明](../THIRD_PARTY_NOTICES.md)。

<sub>开发者：<a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">文档</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">第三方声明</a></sub>
