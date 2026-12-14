<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**始終在線的 Agent 之家。**

在一台始終在線的雲端電腦上執行 Codex、Claude Code、Antigravity 等程式 Agent。闔上筆電，Agent 照常工作；你已有的閒置 Mac 和 Linux 機器可以分擔繁重的建置；用 iPhone 隨時查看進度。

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="最新正式版" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="由 Runta 提供支援" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>下載 macOS 版</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>自架部署</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>官方網站</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <b>繁體中文</b> &nbsp;·&nbsp;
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
  <img src="images/hero-loop.gif" alt="在 Mac 上啟動 Codex、Claude Code 與 Antigravity 工作階段後交由雲端 24/7 持續執行，Mac 休眠時 Agent 繼續運作，iPhone 即時跟進" width="960" />
</p>

## 核心功能

<table>
<tr>
<td width="46%" valign="middle">

### 沿用你喜歡的工具

照舊啟動 Codex、Claude Code 或 Antigravity。你的終端機、**tmux**、**cmux**、**Herdr**、**Rex** 和編輯器都照常用。不用遷移：Agent 繼續用你原本登入的帳號，macOS 選單列裡能看到所有正在執行的工作階段。

[快速上手](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Fennec 選單列視窗與終端機中執行雲端 Codex 工作階段的畫面" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 始終在線

Agent 跑在一台從不休眠的雲端電腦上。闔上筆電、斷了 Wi-Fi 或關掉終端機，工作都不會停。可以用 Runta 雲端電腦，也可以部署在自己的 Linux 伺服器上，不需要 Runta 帳號。

[自架部署指南](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Mac 把 Agent 工作階段交給 Runta Cloud 或你自己的 Linux 伺服器，在那裡持續執行" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 同一個工作階段，同樣的脈絡

按 `Ctrl+C` 暫時離開，Agent 在雲端繼續工作。執行 `fen` 就能回到原來的工作階段，從離開的地方接著做。

```sh
fen                    # 選擇進行中的工作階段
fen attach <name>      # 直接重新連線指定工作階段
fen stop <name>        # 停止指定工作階段
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="在終端機執行 fen 立即重連雲端 Codex 工作階段" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 在 iPhone 上回覆

在 iPhone 上查看所有工作階段，跟進回覆和指令，直接回答 Agent 的提問，長任務不會因為等你而卡住。

[在 App Store 下載](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="Fennec iOS 伴侶 App 檢視雲端 Codex 即時工作階段" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Mac 的權限由你決定

Agent 能使用 Mac 上的哪些檔案和工具，由你決定：**Ask for approval**、**Approve for me** 或 **Full access**。

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="權限模式選擇器：Ask for approval、Approve for me 與 Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 閒置的機器變成 Agent 的電腦

在 **電腦** › **工作機** 裡加入閒置的 MacBook、Mac mini 或 Linux 機器。雲端電腦會把建置和繁重工作交給目前空閒的那台，包括必須在 Mac 上做的 iOS 和 macOS 建置。

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="工作機列表：Mac mini、Linux 機器和 MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 自選模型

預設使用各 Agent 自己的帳號。透過內建 **LLM gateway**，也能改用 API Key、其他訂閱或本機模型。

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="LLM gateway 模型路由架構圖：將程式開發 Agent 連接至 API Key、訂閱與本機模型" width="100%" />
</td>
</tr>
</table>

---

## 支援的 Agent

Fennec 支援以下 Agent：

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

<sub>ChatGPT 桌面版裡的 Codex 也能在雲端執行。</sub>

---

<a id="install"></a>

## 安裝方式

### macOS（Apple Silicon）

1. [**下載 Fennec**](https://runfennec.com/download/fennec/latest)，從選單列開啟。也可以從 [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest) 下載。
2. 登入 Runta 帳號，或使用自己的伺服器（見下方「自架部署」）。
3. 在 **智慧代理** 中把 Agent 設為 **雲端電腦**，它會繼續使用你原本登入的帳號。
4. 像平常一樣在終端機執行 `codex`、`claude`、`agy` 等指令。

### iPhone

[在 App Store 下載 Fennec](https://apps.apple.com/app/fennec-by-runta/id6836194568)，在 iPhone 上隨時查看並引導雲端工作階段。

### `fen` CLI（Linux 與 macOS）

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

不需要 sudo。安裝後執行 `fen login` 登入。

### For Agent（Grok Bot、Muse、Dots 等個人 Agent）

把下面的提示詞傳給你的個人 Agent（Grok Bot、Muse、Dots）或任何能執行 shell 指令的 Agent。它會安裝 `fen`，並把登入連結傳給你確認。

<details>
<summary>查看提示詞</summary>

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

### 自架部署（自有伺服器）

在裝有 Docker、可透過 SSH 連線的 Linux 伺服器上執行雲端電腦，不需要 Runta 帳號。

```sh
fen cloud byoc deploy you@your-server
```

雲端電腦的 SSH 連接埠（2222）預設在伺服器的所有網路介面上開放。伺服器有公網位址時，請用防火牆或私有網路保護這個連接埠，或加上 `--bind <伺服器 IP>` 只在一個位址上開放。內建 LLM gateway 需要 Runta Cloud：自託管的雲端電腦上，各 Agent 使用自己的帳號。

詳見[自架部署指南](https://runfennec.com/self-hosted/)。

---

## 意見回饋

[回報問題或提供建議](https://github.com/runta-dev/fennec/issues)。

<sub>開發者：<a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">文件</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">第三方聲明</a></sub>
