<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**エージェントのための、常時稼働の拠点。**

Codex、Claude Code、Antigravity などのコーディングエージェントを、常時稼働のクラウドコンピューターで実行します。Mac を閉じてもエージェントは動き続け、手元の空いている Mac や Linux マシンに重いビルドを任せられます。iPhone からいつでも様子を確認できます。

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="最新リリース" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>macOS 版をダウンロード</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>セルフホスト</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>公式サイト</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <b>日本語</b> &nbsp;·&nbsp;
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
  <img src="images/hero-loop.gif" alt="Mac で起動した Codex、Claude Code、Antigravity のセッションを 24/7 クラウドコンピュータへ引き継ぎ、Mac のスリープ中も作業を続けながら iPhone で確認する様子" width="960" />
</p>

## 主な機能

<table>
<tr>
<td width="46%" valign="middle">

### お気に入りのツールはそのまま

Codex、Claude Code、Antigravity をいつもどおり起動できます。ターミナル、**tmux**、**cmux**、**Herdr**、**Rex**、エディターもそのまま使えます。移行は不要で、エージェントは今のアカウントをそのまま使います。macOS のメニューバーには実行中のすべてのセッションが表示されます。

[はじめる](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Fennec のメニューバーポップオーバーとクラウド Codex セッションを実行中のターミナル" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 常時稼働

エージェントは眠らないクラウドコンピューターで動きます。Mac を閉じても、Wi-Fi が切れても、ターミナルを閉じても作業は止まりません。Runta Cloud のほか、自分の Linux サーバーで動かすこともでき、その場合 Runta アカウントは不要です。

[セルフホストガイド](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Mac からエージェントのセッションを Runta Cloud または自分の Linux サーバーに引き継ぎ、そこで動かし続ける図" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 同じセッション、同じコンテキスト

`Ctrl+C` で離れても、エージェントはクラウドで作業を続けます。`fen` を実行すれば、中断したところから同じセッションに戻れます。

```sh
fen                    # 稼働中のセッションを選択
fen attach <name>      # 指定したセッションへ直接再接続
fen stop <name>        # セッションを停止
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="ターミナルで fen を実行し、稼働中のクラウド Codex セッションへ再接続する様子" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### iPhone から返信

iPhone からすべてのセッションを確認し、返信やコマンドを追いかけ、エージェントの質問にその場で答えられます。長いタスクがあなたの返事待ちで止まりません。

[App Store でダウンロード](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="稼働中のクラウド Codex セッションを表示する Fennec iOS コンパニオンアプリ" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Mac の権限はあなたが決める

エージェントが Mac のファイルやツールをどこまで使えるかは、あなたが決めます：**Ask for approval**、**Approve for me**、**Full access**。

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Ask for approval、Approve for me、Full access を選べる権限モードセレクター" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 空いているマシンをエージェント用に

余っている MacBook、Mac mini、Linux マシンを **コンピュータ** › **ワーカーコンピュータ** から追加できます。クラウドコンピューターはビルドや重い処理を空いているマシンに回します。Mac が必要な iOS / macOS のビルドも任せられます。

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="ワーカーコンピュータの一覧：Mac mini、Linux マシン、MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### モデルを選ぶ

通常は各エージェント自身のアカウントを使います。内蔵 **LLM gateway** を使うと、API キー、ほかのサブスクリプション、ローカルモデルも使えます。

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="コーディングエージェントを API キー、サブスクリプション、ローカルモデルへ接続する LLM gateway のルーティング構成図" width="100%" />
</td>
</tr>
</table>

---

## 対応エージェント

Fennec は次のエージェントに対応しています：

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

<sub>ChatGPT デスクトップアプリの Codex もクラウドで実行できます。</sub>

---

<a id="install"></a>

## インストール

### macOS（Apple Silicon）

1. [**Fennec をダウンロード**](https://runfennec.com/download/fennec/latest)して、メニューバーから開きます。[GitHub Releases](https://github.com/runta-dev/fennec/releases/latest) からも入手できます。
2. Runta でサインインするか、自分のサーバーを使います（下の「セルフホスト」を参照）。
3. **エージェント** で、使うエージェントを **クラウドコンピューター** に切り替えます。いま使っているアカウントがそのまま使われます。
4. いつも通りターミナルで `codex`、`claude`、`agy` などを実行します。

### iPhone

[App Store で Fennec をダウンロード](https://apps.apple.com/app/fennec-by-runta/id6836194568)すると、iPhone からクラウドセッションを確認・操作できます。

### `fen` CLI（Linux &amp; macOS）

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

sudo は不要です。インストール後、`fen login` でサインインします。

### For Agent（Grok Bot、Muse、Dots などのパーソナルエージェント）

下のプロンプトを、パーソナルエージェント（Grok Bot、Muse、Dots）やシェルコマンドを実行できるエージェントに送ってください。`fen` をインストールし、承認用のサインインリンクを送ってくれます。

<details>
<summary>プロンプトを表示</summary>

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

### セルフホスト（自前サーバー）

Docker と SSH が使える自分の Linux サーバーでクラウドコンピューターを動かせます。Runta アカウントは不要です。

```sh
fen cloud byoc deploy you@your-server
```

クラウドコンピューターの SSH ポート（2222）は、サーバーのすべてのネットワークインターフェースで開きます。サーバーにパブリックアドレスがある場合は、ファイアウォールかプライベートネットワークでポートを保護するか、`--bind <サーバーの IP>` を付けて 1 つのアドレスだけで開いてください。内蔵 LLM gateway には Runta Cloud が必要です。セルフホストのコンピューターでは、各エージェントが自分のアカウントを使います。

詳しくは[セルフホストガイド](https://runfennec.com/self-hosted/)をご覧ください。

---

## フィードバック

[バグ報告や要望はこちら](https://github.com/runta-dev/fennec/issues)。

<sub>開発者向け：<a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">ドキュメント</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">サードパーティ表記</a></sub>
