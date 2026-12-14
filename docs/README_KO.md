<div align="center">

<p align="center">
  <a href="https://runfennec.com/"><img src="images/fennec-logo.png" alt="Fennec" height="56" valign="middle" /></a>&nbsp;&nbsp;<a href="https://runfennec.com/"><picture><source media="(prefers-color-scheme: dark)" srcset="images/fennec-wordmark-dark.svg" /><img src="images/fennec-wordmark-light.svg" alt="Fennec" height="44" valign="middle" /></picture></a>
</p>

**에이전트를 위한, 항상 켜져 있는 집.**

Codex, Claude Code, Antigravity 같은 코딩 에이전트를 항상 켜져 있는 클라우드 컴퓨터에서 실행하세요. 노트북을 닫아도 에이전트는 계속 일하고, 이미 가진 여유 Mac과 Linux 머신에 무거운 빌드를 맡길 수 있으며, iPhone으로 언제든 확인할 수 있습니다.

<p align="center">
  <a href="https://github.com/runta-dev/fennec"><img src="images/badges/github-stars.svg" alt="GitHub stars" /></a>
  <a href="https://github.com/runta-dev/fennec/releases/latest"><img src="images/badges/latest-release.svg" alt="최신 릴리스" /></a>
  <img src="images/badges/macos-apple-silicon.svg" alt="macOS Apple Silicon" />
  <a href="https://apps.apple.com/app/fennec-by-runta/id6836194568"><img src="images/badges/ios-app-store.svg" alt="iOS App Store" /></a>
  <a href="https://runta.com/"><img src="images/badges/powered-by-runta.svg" alt="Powered by Runta" /></a>
</p>

<p align="center">
  <a href="https://runfennec.com/download/fennec/latest"><b>macOS용 다운로드</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/self-hosted/"><b>셀프 호스팅</b></a> &nbsp;·&nbsp;
  <a href="https://runfennec.com/"><b>웹사이트</b></a>
</p>

<p align="center">
  <sub>
    <a href="../README.md" lang="en">English</a> &nbsp;·&nbsp;
    <a href="README_ZH.md" lang="zh-CN">简体中文</a> &nbsp;·&nbsp;
    <a href="README_ZH_TW.md" lang="zh-TW">繁體中文</a> &nbsp;·&nbsp;
    <a href="README_JA.md" lang="ja">日本語</a> &nbsp;·&nbsp;
    <b>한국어</b> &nbsp;·&nbsp;
    <a href="README_ES.md" lang="es">Español</a> &nbsp;·&nbsp;
    <a href="README_FR.md" lang="fr">Français</a> &nbsp;·&nbsp;
    <a href="README_DE.md" lang="de">Deutsch</a> &nbsp;·&nbsp;
    <a href="README_PT.md" lang="pt">Português</a> &nbsp;·&nbsp;
    <a href="README_RU.md" lang="ru">Русский</a>
  </sub>
</p>

</div>

<p align="center">
  <img src="images/hero-loop.gif" alt="Mac에서 시작한 Codex, Claude Code, Antigravity 세션이 24/7 클라우드 컴퓨터로 이어져 Mac이 잠든 동안에도 계속 실행되고 iPhone에서 실시간으로 확인하는 모습" width="960" />
</p>

## 주요 기능

<table>
<tr>
<td width="46%" valign="middle">

### 좋아하는 도구 그대로

Codex, Claude Code, Antigravity를 평소처럼 실행하세요. 터미널, **tmux**, **cmux**, **Herdr**, **Rex**, 에디터도 그대로 씁니다. 옮길 것이 없습니다. 에이전트는 지금 쓰는 계정을 그대로 쓰고, macOS 메뉴 막대에서 실행 중인 모든 세션을 볼 수 있습니다.

[시작하기](#install)

</td>
<td width="54%">
  <img src="images/feature-demo.png" alt="클라우드 Codex 세션이 실행 중인 터미널과 나란히 열린 Fennec 메뉴 막대 팝오버" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 항상 켜져 있음

에이전트는 잠들지 않는 클라우드 컴퓨터에서 실행됩니다. 노트북을 닫거나 Wi-Fi가 끊기거나 터미널을 닫아도 작업은 계속됩니다. Runta Cloud를 쓰거나, 직접 운영하는 Linux 서버에 Runta 계정 없이 설치할 수 있습니다.

[셀프 호스팅 가이드](https://runfennec.com/self-hosted/)

</td>
<td width="54%">
  <img src="images/feature-cloud.png" alt="Mac의 에이전트 세션을 Runta Cloud 또는 직접 운영하는 Linux 서버로 넘겨 계속 실행하는 그림" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 같은 세션, 같은 맥락

`Ctrl+C`로 잠시 나가도 에이전트는 클라우드에서 계속 일합니다. `fen`을 실행하면 떠났던 그 자리, 같은 세션으로 돌아옵니다.

```sh
fen                    # 실행 중인 세션 선택
fen attach <name>      # 지정한 세션에 바로 재접속
fen stop <name>        # 세션 중지
```

</td>
<td width="54%">
  <img src="images/feature-reattach.png" alt="터미널에서 fen을 실행해 실행 중인 클라우드 Codex 세션에 다시 접속하는 모습" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### iPhone에서 답하기

iPhone에서 모든 세션을 보고, 답변과 명령을 따라가고, 에이전트의 질문에 바로 답하세요. 긴 작업이 내 답을 기다리느라 멈추지 않습니다.

[App Store에서 다운로드](https://apps.apple.com/app/fennec-by-runta/id6836194568)

</td>
<td width="54%" align="center">
  <img src="images/feature-mobile.png" alt="실시간 클라우드 Codex 세션을 표시하는 Fennec iOS 컴패니언 앱" width="260" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### Mac 권한은 내가 정한다

에이전트가 Mac의 파일과 도구를 어디까지 쓸지 직접 정하세요: **Ask for approval**, **Approve for me**, **Full access**.

</td>
<td width="54%">
  <img src="images/feature-permissions.png" alt="Ask for approval, Approve for me, Full access를 선택할 수 있는 권한 모드 선택기" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 놀고 있는 컴퓨터를 에이전트용으로

남는 MacBook, Mac mini, Linux 컴퓨터를 **컴퓨터** › **워커 컴퓨터**에서 추가하세요. 클라우드 컴퓨터가 빌드와 무거운 작업을 비어 있는 컴퓨터에 보냅니다. Mac이 필요한 iOS·macOS 빌드도 맡길 수 있습니다.

</td>
<td width="54%">
  <img src="images/feature-workers.png" alt="워커 컴퓨터 목록: Mac mini, Linux 컴퓨터, MacBook Pro" width="100%" />
</td>
</tr>
<tr>
<td width="46%" valign="middle">

### 모델 선택

기본적으로 각 에이전트의 자체 계정을 씁니다. 내장 **LLM gateway**를 쓰면 API 키, 다른 구독, 로컬 모델도 쓸 수 있습니다.

</td>
<td width="54%">
  <img src="images/feature-magpie.png" alt="코딩 에이전트를 API 키, 구독, 로컬 모델에 연결하는 LLM gateway 라우팅 다이어그램" width="100%" />
</td>
</tr>
</table>

---

## 지원 에이전트

Fennec은 다음 에이전트를 지원합니다:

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

<sub>ChatGPT 데스크톱 앱의 Codex도 클라우드에서 실행할 수 있습니다.</sub>

---

<a id="install"></a>

## 설치

### macOS (Apple Silicon)

1. [**Fennec 다운로드**](https://runfennec.com/download/fennec/latest) 후 메뉴 막대에서 여세요. [GitHub Releases](https://github.com/runta-dev/fennec/releases/latest)에서도 받을 수 있습니다.
2. Runta로 로그인하거나 직접 운영하는 서버를 쓰세요(아래 '셀프 호스팅' 참고).
3. **에이전트**에서 사용할 에이전트를 **클라우드 컴퓨터**로 바꾸세요. 지금 쓰는 계정이 그대로 쓰입니다.
4. 평소처럼 터미널에서 `codex`, `claude`, `agy` 등을 실행하세요.

### iPhone

[App Store에서 Fennec을 다운로드](https://apps.apple.com/app/fennec-by-runta/id6836194568)하면 iPhone에서 클라우드 세션을 확인하고 지시할 수 있습니다.

### `fen` CLI (Linux &amp; macOS)

```sh
curl -fsSL https://runfennec.com/install.sh | sh
```

sudo가 필요 없습니다. 설치 후 `fen login`으로 로그인하세요.

### For Agent (Grok Bot, Muse, Dots 등 개인 에이전트)

아래 프롬프트를 개인 에이전트(Grok Bot, Muse, Dots)나 셸 명령을 실행할 수 있는 에이전트에게 보내세요. `fen`을 설치하고 승인할 로그인 링크를 보내 줍니다.

<details>
<summary>프롬프트 보기</summary>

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

### 셀프 호스팅 (직접 서버 운영)

Docker와 SSH가 있는 Linux 서버에서 클라우드 컴퓨터를 직접 운영할 수 있습니다. Runta 계정이 필요 없습니다.

```sh
fen cloud byoc deploy you@your-server
```

클라우드 컴퓨터의 SSH 포트(2222)는 서버의 모든 네트워크 인터페이스에서 열립니다. 서버에 공인 주소가 있다면 방화벽이나 사설 네트워크로 포트를 보호하거나, `--bind <서버 IP>`를 붙여 한 주소에서만 여세요. 내장 LLM gateway는 Runta Cloud가 필요합니다. 직접 운영하는 컴퓨터에서는 각 에이전트가 자신의 계정을 사용합니다.

자세한 내용은 [셀프 호스팅 가이드](https://runfennec.com/self-hosted/)를 참고하세요.

---

## 피드백

[버그 제보 또는 의견 남기기](https://github.com/runta-dev/fennec/issues).

<sub>개발자용: <a href="../DEVELOP.md">DEVELOP.md</a> &nbsp;·&nbsp; <a href="README.md">문서</a> &nbsp;·&nbsp; <a href="../THIRD_PARTY_NOTICES.md">서드파티 고지</a></sub>
