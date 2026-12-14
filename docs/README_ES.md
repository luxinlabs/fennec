<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**El hogar siempre activo de tus agentes.**

Ejecuta Codex, Claude Code, Antigravity y otros agentes de programación en una computadora en la nube siempre encendida. Cierra el portátil y siguen trabajando; los Mac y equipos Linux que ya tienes pueden encargarse de las compilaciones pesadas, y puedes consultar su progreso desde tu iPhone cuando quieras.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="Última versión" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Descargar para macOS</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Autoalojado</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Sitio web</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <a href="README_KO.md" lang="ko">한국어</a> &nbsp;·&nbsp;
    <b>Español</b> &nbsp;·&nbsp;
    <a href="README_FR.md" lang="fr">Français</a> &nbsp;·&nbsp;
    <a href="README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Sesiones de Codex, Claude Code y Antigravity iniciadas en tu portátil pasan a una computadora en la nube 24/7 y siguen ejecutándose mientras tu Mac duerme, con seguimiento en tu iPhone" width="960" />
</p>

## Características

<table>
<tr>
<td width="46%" valign="middle">

### Conserva tus herramientas favoritas

Inicia Codex, Claude Code o Antigravity como siempre. Sigue usando tu terminal, **tmux**, **cmux**, **Herdr**, **Rex** y tu editor. Nada que migrar: los agentes siguen usando tus cuentas, y la barra de menús de macOS muestra todas las sesiones activas.

[Primeros pasos](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Menú desplegable de Fennec en la barra de menús junto a una terminal ejecutando una sesión de Codex en la nube" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Siempre activo

Tus agentes se ejecutan en una computadora en la nube que nunca se apaga. Cierra el portátil, pierde el Wi-Fi o cierra la terminal y el trabajo sigue. Usa Runta Cloud o alójalo en tu propio servidor Linux, sin cuenta de Runta.

[Guía de autoalojamiento](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Tu Mac pasa las sesiones de agentes a Runta Cloud o a tu propio servidor Linux, donde siguen funcionando" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### La misma sesión, el mismo contexto

Pulsa `Ctrl+C` para salir mientras el agente sigue trabajando. Ejecuta `fen` para volver a la misma sesión, justo donde la dejaste.

```sh
fen                    # Elegir una sesión activa
fen attach <name>      # Reconectar directamente
fen stop <name>        # Detener una sesión
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="Ejecutando fen en la terminal para volver a entrar en una sesión activa de Codex en la nube" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Responde desde tu iPhone

Consulta todas las sesiones, sigue respuestas y comandos, y contesta las preguntas del agente desde tu iPhone, para que las tareas largas no se queden esperándote.

[Descargar en el App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="App complementaria Fennec para iOS mostrando una sesión de Codex en la nube en tiempo real" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Tu Mac, tus permisos

Tú decides hasta dónde pueden usar los agentes los archivos y herramientas de tu Mac: **Ask for approval**, **Approve for me** o **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Selector de modo de permisos que muestra Ask for approval, Approve for me y Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Equipos libres que trabajan para tus agentes

Añade un MacBook, un Mac mini o un equipo Linux que no uses en **Computers** › **Worker computers**. La computadora en la nube envía compilaciones y trabajos pesados al que esté libre, incluidas las compilaciones de iOS y macOS que necesitan un Mac.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="Lista de Worker computers con un Mac mini, un equipo Linux y un MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Elige tus modelos

Por defecto, cada agente usa su propia cuenta. Usa el **LLM gateway** integrado para conectar claves de API, otras suscripciones o modelos locales.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="Diagrama de enrutamiento del LLM gateway conectando agentes de programación con claves API, suscripciones y modelos locales" width="100%" />
</td>
</tr>
</table>

---

## Agentes compatibles

Fennec funciona con estos agentes:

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

<sub>Codex en la app de escritorio de ChatGPT también puede ejecutarse en la nube.</sub>

---

<a id="install"></a>

## Instalación

### macOS (Apple Silicon)

1. [**Descarga Fennec**](https://runfennec.com/download/fennec/latest) y ábrelo desde la barra de menús. También está en [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Inicia sesión con Runta o usa tu propio servidor (consulta Autoalojado más abajo).
3. En **Agents**, cambia tu agente a **Cloud computer**. Seguirá usando la cuenta que ya tienes.
4. Ejecuta el agente en tu terminal como siempre: `codex`, `claude`, `agy`, etc.

### iPhone

[Descarga Fennec en el App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568) para seguir y dirigir tus sesiones en la nube desde tu iPhone.

### CLI `fen` (Linux y macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

No necesita sudo. Después, ejecuta `fen login` para iniciar sesión.

### Para agentes (Grok Bot, Muse, Dots y otros agentes personales)

Envía el prompt de abajo a tu agente personal (Grok Bot, Muse, Dots) o a cualquier agente que pueda ejecutar comandos de shell. Instalará `fen` y te enviará un enlace de inicio de sesión para que lo apruebes.

<details>
<summary>Ver el prompt</summary>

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

### Autoalojado (tu propio servidor)

Ejecuta la computadora en la nube en tu propio servidor Linux con Docker y SSH. No necesitas cuenta de Runta.

```sh
fen cloud byoc deploy you@your-server
```

El puerto SSH de la computadora (2222) queda abierto en todas las interfaces de red del servidor. Si el servidor tiene una dirección pública, protege el puerto con un firewall o una red privada, o añade `--bind <ip-del-servidor>` para abrirlo en una sola dirección. El LLM gateway integrado necesita Runta Cloud: en una computadora autoalojada, los agentes usan sus propias cuentas.

Consulta la [guía de autoalojamiento](https://runfennec.com/self-hosted/) para más detalles.

---

## Comentarios

[Reporta un error o comparte una idea](https://github.com/runta-dev/fennec/issues).

<sub>Para desarrolladores: <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">Documentación</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">Avisos de terceros</a></sub>
