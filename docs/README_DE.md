<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**Das immer aktive Zuhause für deine Agents.**

Führe Codex, Claude Code, Antigravity und andere Coding-Agents auf einem Cloud-Computer aus, der immer läuft. Klapp den Laptop zu, sie arbeiten weiter; freie Macs und Linux-Rechner, die du schon hast, können die schweren Builds übernehmen, und auf dem iPhone siehst du jederzeit, wie es läuft.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="Aktuelles Release" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Für macOS herunterladen</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Self-Hosted</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Website</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <a href="README_KO.md" lang="ko">한국어</a> &nbsp;·&nbsp;
    <a href="README_ES.md" lang="es">Español</a> &nbsp;·&nbsp;
    <a href="README_FR.md" lang="fr">Français</a> &nbsp;·&nbsp;
    <b>Deutsch</b> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Auf dem Mac gestartete Codex-, Claude-Code- und Antigravity-Sessions laufen auf einem 24/7-Cloud-Computer weiter, während der Mac schläft und das iPhone den Fortschritt verfolgt" width="960" />
</p>

## Funktionen

<table>
<tr>
<td width="46%" valign="middle">

### Behalte deine Lieblingswerkzeuge

Starte Codex, Claude Code oder Antigravity wie gewohnt. Dein Terminal, **tmux**, **cmux**, **Herdr**, **Rex** und dein Editor bleiben. Nichts zu migrieren: Die Agents behalten deine Konten, und die macOS-Menüleiste zeigt alle laufenden Sitzungen.

[Erste Schritte](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Fennec-Menüleisten-Popover neben einem Terminal mit laufender Cloud-Codex-Session" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Immer aktiv

Deine Agents laufen auf einem Cloud-Computer, der nie schläft. Klapp den Laptop zu, verlier das WLAN oder schließ das Terminal: Die Arbeit läuft weiter. Nutze Runta Cloud oder betreib es auf deinem eigenen Linux-Server, ohne Runta-Konto.

[Self-Hosting-Anleitung](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Dein Mac übergibt Agent-Sessions an Runta Cloud oder deinen eigenen Linux-Server, wo sie weiterlaufen" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Gleiche Sitzung, gleicher Kontext

Mit `Ctrl+C` gehst du raus, während der Agent weiterarbeitet. Mit `fen` kommst du zurück in dieselbe Sitzung, genau dort, wo du aufgehört hast.

```sh
fen                    # Laufende Session auswählen
fen attach <name>      # Direkt wiederverbinden
fen stop <name>        # Session beenden
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="Ausführung von fen im Terminal zum direkten Wiederverbinden mit einer laufenden Cloud-Codex-Session" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Antworten vom iPhone

Sieh alle Sitzungen, verfolge Antworten und Befehle und beantworte Fragen des Agents vom iPhone aus, damit lange Aufgaben nicht auf dich warten.

[Im App Store laden](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="Fennec iOS-Companion-App mit einer laufenden Cloud-Codex-Session" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Dein Mac, deine Erlaubnis

Du bestimmst, wie weit Agents die Dateien und Tools auf deinem Mac nutzen dürfen: **Ask for approval**, **Approve for me** oder **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Auswahl für Berechtigungsmodi mit Ask for approval, Approve for me und Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Freie Rechner werden Agent-Computer

Füge ein ungenutztes MacBook, einen Mac mini oder einen Linux-Rechner unter **Computers** › **Worker computers** hinzu. Der Cloud-Computer schickt Builds und schwere Aufgaben an den Rechner, der gerade frei ist, auch iOS- und macOS-Builds, die einen Mac brauchen.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="Liste der Worker computers mit einem Mac mini, einem Linux-Rechner und einem MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Wähle deine Modelle

Standardmäßig nutzt jeder Agent sein eigenes Konto. Über das integrierte **LLM-Gateway** lassen sich auch API-Keys, andere Abos oder lokale Modelle nutzen.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="LLM-Gateway-Routing-Diagramm zwischen Coding-Agents und API-Keys, Abonnements sowie lokalen Modellen" width="100%" />
</td>
</tr>
</table>

---

## Unterstützte Agents

Fennec funktioniert mit diesen Agents:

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

<sub>Auch Codex in der ChatGPT-Desktop-App kann in der Cloud laufen.</sub>

---

<a id="install"></a>

## Installation

### macOS (Apple Silicon)

1. [**Fennec herunterladen**](https://runfennec.com/download/fennec/latest) und über die Menüleiste öffnen. Auch auf [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Melde dich mit Runta an oder nutze deinen eigenen Server (siehe Self-Hosted unten).
3. Stelle deinen Agent unter **Agents** auf **Cloud computer**. Er behält das Konto, das du schon nutzt.
4. Starte den Agent wie gewohnt im Terminal: `codex`, `claude`, `agy` usw.

### iPhone

[Lade Fennec im App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568), um deine Cloud-Sessions vom iPhone aus zu verfolgen und zu steuern.

### `fen` CLI (Linux &amp; macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

Kein sudo nötig. Danach meldest du dich mit `fen login` an.

### Für Agents (Grok Bot, Muse, Dots &amp; andere persönliche Agents)

Schick den Prompt unten an deinen persönlichen Agent (Grok Bot, Muse, Dots) oder an jeden Agent, der Shell-Befehle ausführen kann. Er installiert `fen` und schickt dir einen Anmeldelink zum Bestätigen.

<details>
<summary>Prompt anzeigen</summary>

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

### Self-Hosted (eigener Server)

Betreibe den Cloud-Computer auf deinem eigenen Linux-Server mit Docker und SSH. Kein Runta-Konto nötig.

```sh
fen cloud byoc deploy you@your-server
```

Der SSH-Port des Computers (2222) ist auf allen Netzwerkschnittstellen des Servers offen. Hat der Server eine öffentliche Adresse, schütze den Port mit einer Firewall oder einem privaten Netzwerk, oder gib `--bind <server-ip>` an, um ihn nur auf einer Adresse zu öffnen. Das integrierte LLM-Gateway braucht Runta Cloud: Auf einem selbst gehosteten Computer nutzen die Agenten ihre eigenen Konten.

Details in der [Self-Hosting-Anleitung](https://runfennec.com/self-hosted/).

---

## Feedback

[Fehler melden oder Idee teilen](https://github.com/runta-dev/fennec/issues).

<sub>Für Entwickler: <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">Dokumentation</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">Drittanbieter-Hinweise</a></sub>
