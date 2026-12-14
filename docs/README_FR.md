<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**Le foyer toujours actif de vos agents.**

Exécutez Codex, Claude Code, Antigravity et d'autres agents de code sur un ordinateur cloud toujours allumé. Fermez votre portable, ils continuent de travailler ; les Mac et machines Linux que vous possédez déjà peuvent prendre en charge les compilations lourdes, et vous pouvez les suivre depuis votre iPhone quand vous voulez.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="Dernière version" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Télécharger pour macOS</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Auto-hébergé</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Site web</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <a href="README_KO.md" lang="ko">한국어</a> &nbsp;·&nbsp;
    <a href="README_ES.md" lang="es">Español</a> &nbsp;·&nbsp;
    <b>Français</b> &nbsp;·&nbsp;
    <a href="README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Des sessions Codex, Claude Code et Antigravity lancées sur votre Mac basculent vers un ordinateur cloud 24/7 et poursuivent leur exécution pendant la veille, avec suivi sur votre iPhone" width="960" />
</p>

## Fonctionnalités

<table>
<tr>
<td width="46%" valign="middle">

### Gardez vos outils préférés

Lancez Codex, Claude Code ou Antigravity comme d'habitude. Gardez votre terminal, **tmux**, **cmux**, **Herdr**, **Rex** et votre éditeur. Rien à migrer : les agents gardent vos comptes, et la barre des menus de macOS affiche toutes les sessions en cours.

[Bien démarrer](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Menu déroulant Fennec dans la barre des menus à côté d'un terminal exécutant une session Codex dans le cloud" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Toujours actif

Vos agents tournent sur un ordinateur cloud qui ne dort jamais. Fermez votre portable, perdez le Wi-Fi ou quittez le terminal : le travail continue. Utilisez Runta Cloud, ou hébergez-le sur votre propre serveur Linux, sans compte Runta.

[Guide d'auto-hébergement](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Votre Mac confie les sessions d'agents à Runta Cloud ou à votre propre serveur Linux, où elles continuent de tourner" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Même session, même contexte

Appuyez sur `Ctrl+C` pour vous éloigner pendant que l'agent continue. Lancez `fen` pour revenir à la même session, là où vous l'aviez laissée.

```sh
fen                    # Choisir une session active
fen attach <name>      # Se rattacher directement
fen stop <name>        # Arrêter une session
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="Exécution de fen dans le terminal pour rejoindre une session Codex cloud active" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Répondez depuis votre iPhone

Suivez toutes les sessions, les réponses et les commandes, et répondez aux questions de l'agent depuis votre iPhone, pour que les longues tâches ne restent pas bloquées à vous attendre.

[Télécharger dans l'App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="Application compagnon Fennec iOS affichant une session Codex cloud en direct" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Votre Mac, vos autorisations

Vous décidez jusqu'où les agents peuvent utiliser les fichiers et outils de votre Mac : **Ask for approval**, **Approve for me** ou **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Sélecteur de mode d'autorisation affichant Ask for approval, Approve for me et Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Vos machines libres travaillent pour vos agents

Ajoutez un MacBook, un Mac mini ou une machine Linux inutilisés dans **Computers** › **Worker computers**. L'ordinateur cloud confie les compilations et les tâches lourdes à celle qui est libre, y compris les compilations iOS et macOS qui exigent un Mac.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="Liste des Worker computers avec un Mac mini, une machine Linux et un MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Choisissez vos modèles

Par défaut, chaque agent utilise son propre compte. Utilisez la **passerelle LLM** intégrée pour utiliser des clés API, d'autres abonnements ou des modèles locaux.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="Schéma de routage de la passerelle LLM reliant des agents de code aux clés API, abonnements et modèles locaux" width="100%" />
</td>
</tr>
</table>

---

## Agents pris en charge

Fennec fonctionne avec ces agents :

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

<sub>Codex dans l'app de bureau ChatGPT peut aussi tourner dans le cloud.</sub>

---

<a id="install"></a>

## Installation

### macOS (Apple Silicon)

1. [**Téléchargez Fennec**](https://runfennec.com/download/fennec/latest) et ouvrez-le depuis la barre des menus. Aussi disponible sur [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Connectez-vous avec Runta ou utilisez votre propre serveur (voir Auto-hébergé plus bas).
3. Dans **Agents**, passez votre agent sur **Cloud computer**. Il garde le compte que vous utilisez déjà.
4. Lancez l'agent dans votre terminal comme d'habitude : `codex`, `claude`, `agy`, etc.

### iPhone

[Téléchargez Fennec dans l'App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568) pour suivre et piloter vos sessions cloud depuis votre iPhone.

### CLI `fen` (Linux et macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

Pas besoin de sudo. Lancez ensuite `fen login` pour vous connecter.

### Pour les agents (Grok Bot, Muse, Dots et autres agents personnels)

Envoyez le prompt ci-dessous à votre agent personnel (Grok Bot, Muse, Dots) ou à tout agent capable d'exécuter des commandes shell. Il installe `fen` et vous envoie un lien de connexion à approuver.

<details>
<summary>Afficher le prompt</summary>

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

### Auto-hébergé (votre propre serveur)

Faites tourner l'ordinateur cloud sur votre propre serveur Linux avec Docker et SSH. Aucun compte Runta requis.

```sh
fen cloud byoc deploy you@your-server
```

Le port SSH de l'ordinateur (2222) est ouvert sur toutes les interfaces réseau du serveur. Si le serveur a une adresse publique, protégez le port par un pare-feu ou un réseau privé, ou ajoutez `--bind <ip-du-serveur>` pour ne l'ouvrir que sur une adresse. La passerelle LLM intégrée nécessite Runta Cloud : sur un ordinateur auto-hébergé, les agents utilisent leurs propres comptes.

Voir le [guide d'auto-hébergement](https://runfennec.com/self-hosted/) pour les détails.

---

## Retours

[Signaler un bug ou proposer une idée](https://github.com/runta-dev/fennec/issues).

<sub>Pour les développeurs : <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">Documentation</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">Mentions tierces</a></sub>
