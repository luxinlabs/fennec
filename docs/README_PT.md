<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**A casa sempre ativa dos seus agentes.**

Execute Codex, Claude Code, Antigravity e outros agentes de programação em um computador na nuvem sempre ligado. Feche o notebook e eles continuam trabalhando; os Macs e máquinas Linux que você já tem podem assumir os builds pesados, e você acompanha pelo iPhone quando quiser.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="Versão mais recente" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>Baixar para macOS</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>Auto-hospedado</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>Site oficial</b></a>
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
    <b>Português</b> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Sessões do Codex, Claude Code e Antigravity iniciadas no seu Mac passam para um computador na nuvem 24/7 e continuam rodando enquanto o Mac hiberna, com acompanhamento no iPhone" width="960" />
</p>

## Recursos

<table>
<tr>
<td width="46%" valign="middle">

### Mantenha suas ferramentas favoritas

Inicie Codex, Claude Code ou Antigravity como sempre. Continue com seu terminal, **tmux**, **cmux**, **Herdr**, **Rex** e seu editor. Nada para migrar: os agentes continuam usando suas contas, e a barra de menus do macOS mostra todas as sessões ativas.

[Primeiros passos](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="Popover da barra de menus do Fennec ao lado de um terminal executando uma sessão do Codex na nuvem" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Sempre ligado

Seus agentes rodam em um computador na nuvem que nunca dorme. Feche o notebook, perca o Wi-Fi ou feche o terminal, e o trabalho continua. Use a Runta Cloud ou hospede no seu próprio servidor Linux, sem conta Runta.

[Guia de auto-hospedagem](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Seu Mac passa as sessões de agentes para a Runta Cloud ou para o seu próprio servidor Linux, onde continuam rodando" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Mesma sessão, mesmo contexto

Pressione `Ctrl+C` para sair enquanto o agente continua trabalhando. Rode `fen` para voltar à mesma sessão, exatamente de onde parou.

```sh
fen                    # Escolher uma sessão ativa
fen attach <name>      # Reconectar diretamente
fen stop <name>        # Parar uma sessão
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="Executando fen no terminal para voltar a uma sessão ativa do Codex na nuvem" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Responda pelo iPhone

Veja todas as sessões, acompanhe respostas e comandos e responda às perguntas do agente pelo iPhone, para que tarefas longas não fiquem paradas esperando por você.

[Baixar na App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="App complementar Fennec para iOS exibindo uma sessão do Codex na nuvem ao vivo" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Seu Mac, suas permissões

Você decide até onde os agentes podem usar os arquivos e ferramentas do seu Mac: **Ask for approval**, **Approve for me** ou **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Seletor de modo de permissão exibindo Ask for approval, Approve for me e Full access" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Máquinas paradas viram computadores dos agentes

Adicione um MacBook, um Mac mini ou uma máquina Linux sem uso em **Computers** › **Worker computers**. O computador na nuvem envia builds e tarefas pesadas para a que estiver livre, incluindo builds de iOS e macOS que precisam de um Mac.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="Lista de Worker computers com um Mac mini, uma máquina Linux e um MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Escolha seus modelos

Por padrão, cada agente usa a própria conta. Use o **LLM gateway** integrado para conectar chaves de API, outras assinaturas ou modelos locais.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="Diagrama de roteamento do LLM gateway conectando agentes de código a chaves de API, assinaturas e modelos locais" width="100%" />
</td>
</tr>
</table>

---

## Agentes compatíveis

O Fennec funciona com estes agentes:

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

<sub>O Codex no app de desktop do ChatGPT também pode rodar na nuvem.</sub>

---

<a id="install"></a>

## Instalação

### macOS (Apple Silicon)

1. [**Baixe o Fennec**](https://runfennec.com/download/fennec/latest) e abra pela barra de menus. Também disponível no [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest).
2. Entre com a Runta ou use seu próprio servidor (veja Auto-hospedado abaixo).
3. Em **Agents**, mude seu agente para **Cloud computer**. Ele continua usando a conta que você já usa.
4. Execute o agente no terminal como sempre: `codex`, `claude`, `agy` etc.

### iPhone

[Baixe o Fennec na App Store](https://apps.apple.com/app/fennec-by-runta/id6836194568) para acompanhar e orientar suas sessões na nuvem pelo iPhone.

### CLI `fen` (Linux e macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

Não precisa de sudo. Depois, execute `fen login` para entrar.

### Para agentes (Grok Bot, Muse, Dots e outros agentes pessoais)

Envie o prompt abaixo para seu agente pessoal (Grok Bot, Muse, Dots) ou qualquer agente que execute comandos de shell. Ele instala o `fen` e envia a você um link de login para aprovar.

<details>
<summary>Mostrar o prompt</summary>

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

### Auto-hospedado (seu próprio servidor)

Rode o computador na nuvem no seu próprio servidor Linux com Docker e SSH. Não precisa de conta Runta.

```sh
fen cloud byoc deploy you@your-server
```

A porta SSH do computador (2222) fica aberta em todas as interfaces de rede do servidor. Se o servidor tiver um endereço público, proteja a porta com um firewall ou uma rede privada, ou adicione `--bind <ip-do-servidor>` para abri-la em um único endereço. O LLM gateway integrado precisa do Runta Cloud: em um computador auto-hospedado, os agentes usam as próprias contas.

Veja o [guia de auto-hospedagem](https://runfennec.com/self-hosted/) para detalhes.

---

## Feedback

[Relate um bug ou compartilhe uma ideia](https://github.com/runta-dev/fennec/issues).

<sub>Para desenvolvedores: <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">Documentação</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">Avisos de terceiros</a></sub>
