<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**Дом для ваших агентов, который всегда онлайн.**

Запускайте Codex, Claude Code, Antigravity и других агентов для программирования на облачном компьютере, который всегда включён. Закройте ноутбук — они продолжат работу; свободные Mac и Linux-машины, которые у вас уже есть, могут взять на себя тяжёлые сборки, а следить за всем можно с iPhone.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="Последний релиз" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Скачать для macOS</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Свой сервер</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Сайт</b></a>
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
    <a href="README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <b>Русский</b>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Сессии Codex, Claude Code и Antigravity, запущенные на Mac, переходят на облачный компьютер 24/7 и продолжают выполняться во время сна Mac, пока вы следите за ними с iPhone" width="960" />
</p>

## Возможности

<table>
<tr>
<td width="46%" valign="middle">

### Любимые инструменты остаются

Запускайте Codex, Claude Code или Antigravity как обычно. Ваш терминал, **tmux**, **cmux**, **Herdr**, **Rex** и редактор остаются с вами. Ничего не нужно переносить: агенты используют ваши прежние аккаунты, а в строке меню macOS видны все активные сессии.

[Быстрый старт](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Окно Fennec в строке меню рядом с терминалом, в котором работает облачная сессия Codex" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Всегда онлайн

Агенты работают на облачном компьютере, который никогда не спит. Закройте ноутбук, потеряйте Wi-Fi или закройте терминал — работа продолжится. Используйте Runta Cloud или разверните всё на своём Linux-сервере без аккаунта Runta.

[Руководство по своему серверу](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Ваш Mac передаёт сессии агентов в Runta Cloud или на ваш собственный Linux-сервер, где они продолжают работать" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Та же сессия, тот же контекст

Нажмите `Ctrl+C`, чтобы отойти, пока агент продолжает работу. Запустите `fen`, чтобы вернуться в ту же сессию, с того места, где вы остановились.

```sh
fen                    # Выбрать активную сессию
fen attach <name>      # Подключиться напрямую
fen stop <name>        # Остановить сессию
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="Запуск fen в терминале для быстрого возврата в активную облачную сессию Codex" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Отвечайте с iPhone

Следите за всеми сессиями, ответами и командами и отвечайте на вопросы агента с iPhone, чтобы долгие задачи не простаивали в ожидании вас.

[Загрузить в App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="Приложение-компаньон Fennec для iOS с активной облачной сессией Codex" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Ваш Mac — ваши правила

Вы решаете, насколько агенты могут пользоваться файлами и инструментами на вашем Mac: **Ask for approval**, **Approve for me** или **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Переключатель режимов разрешений: Ask for approval, Approve for me и Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Свободные машины работают на агентов

Добавьте свободный MacBook, Mac mini или Linux-машину в **Computers** › **Worker computers**. Облачный компьютер отправляет сборки и тяжёлые задачи на ту, что свободна, включая сборки iOS и macOS, которым нужен Mac.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="Список Worker computers: Mac mini, Linux-машина и MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Выбирайте модели

По умолчанию каждый агент использует свой аккаунт. Встроенный **LLM gateway** позволяет подключать API-ключи, другие подписки и локальные модели.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="Схема маршрутизации LLM gateway, соединяющая агентов с API-ключами, подписками и локальными моделями" width="100%" />
</td>
</tr>
</table>

---

## Поддерживаемые агенты

Fennec работает с этими агентами:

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

<sub>Codex в настольном приложении ChatGPT тоже может работать в облаке.</sub>

---

<a id="install"></a>

## Установка

### macOS (Apple Silicon)

1. [**Скачайте Fennec**](https://runfennec.com/download/fennec/latest) и откройте его из строки меню. Также доступен на [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Войдите через Runta или используйте свой сервер (см. «Свой сервер» ниже).
3. В разделе **Agents** переключите агента на **Cloud computer**. Он продолжит пользоваться вашим текущим аккаунтом.
4. Запускайте агента в терминале как обычно: `codex`, `claude`, `agy` и т. д.

### iPhone

[Загрузите Fennec в App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568), чтобы следить за облачными сессиями и управлять ими с iPhone.

### CLI `fen` (Linux и macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

sudo не нужен. Затем выполните `fen login`, чтобы войти.

### Для агентов (Grok Bot, Muse, Dots и другие персональные агенты)

Отправьте промпт ниже своему персональному агенту (Grok Bot, Muse, Dots) или любому агенту, который умеет выполнять команды shell. Он установит `fen` и пришлёт вам ссылку для подтверждения входа.

<details>
<summary>Показать промпт</summary>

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

### Свой сервер

Запускайте облачный компьютер на своём Linux-сервере с Docker и SSH. Аккаунт Runta не нужен.

```sh
fen cloud byoc deploy you@your-server
```

SSH-порт компьютера (2222) открыт на всех сетевых интерфейсах сервера. Если у сервера есть публичный адрес, закройте порт файрволом или частной сетью либо добавьте `--bind <ip-сервера>`, чтобы открыть его только на одном адресе. Встроенный LLM gateway требует Runta Cloud: на своём сервере агенты используют собственные аккаунты.

Подробнее — в [руководстве по своему серверу](https://runfennec.com/self-hosted/).

---

## Обратная связь

[Сообщить об ошибке или предложить идею](https://github.com/runta-dev/fennec/issues).

<sub>Для разработчиков: <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">Документация</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">Уведомления о стороннем ПО</a></sub>
