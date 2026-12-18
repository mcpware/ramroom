# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · **한국어** · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

## Claude Code와 Codex가 RAM을 다 써서 컴퓨터가 멈춘다면?

Ramroom은 Claude Code와 Codex가 메모리를 나눠 쓰도록 돕습니다. 여러 작업을 동시에 실행하다가 메모리가 부족해지면 용량이 큰 작업이 순서를 기다립니다.

[한국어 · Ramroom ↗](https://mcpware.github.io/ramroom/ko/) · [English](README.md)

한 에이전트는 브라우저를 닫지 않고 다른 에이전트는 이전 세션을 열어 둡니다. 둘이 동시에 데이터 분석을 시작하면 같은 여유 메모리를 각자 쓸 수 있다고 판단합니다.

Ramroom은 공용 대기열에서 작업이 시작될 때 필요한 메모리를 예약합니다. 이전 실행 기록으로 필요한 양을 추정하고 사용량이 안정되면 여분의 예약을 풀어 줍니다.

### 메모리 16GB인 컴퓨터의 예

| Ramroom 사용 전 | Ramroom 사용 후 |
| --- | --- |
| ![Ramroom 사용 전](docs/img/without.jpg) | ![Ramroom 사용 후](docs/img/with.jpg) |
| 테스트에 3GB, 백테스트에 7GB, 빌드에 4GB가 필요합니다. 열어 둔 브라우저도 3GB를 쓰고 있어 총 17GB가 필요합니다. 메모리가 16GB인 컴퓨터는 멈출 수 있습니다. | 테스트와 빌드는 동시에 실행하고 7GB가 필요한 백테스트는 기다립니다. 메모리가 부족할 때 에이전트가 열어 둔 브라우저부터 닫도록 설정할 수 있습니다. |

## 시작하기

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

그다음 Claude에게 “`set up ramroom`”이라고 입력하세요.

### Codex · Linux / macOS / Windows

[다운로드 · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

운영체제에 맞는 실행 파일을 PATH에 등록된 폴더에 넣고 아래 명령을 실행하세요. analysis.py는 실제 사용할 스크립트 이름으로 바꾸세요.

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

`ramroom setup`이 안내하는 훅을 `~/.codex/hooks.json`에 추가하세요.

### Git worktree마다 따로 설정해야 하나요?

아니요. 같은 컴퓨터에서 같은 사용자 계정으로 쓰는 worktree는 기본적으로 하나의 대기열을 공유합니다. 무거운 작업은 `ramroom run -- <명령어>`로 실행하세요. RAM이 충분하면 동시에 실행할 수 있습니다. 어느 worktree에서든 `ramroom board`로 대기열을 확인할 수 있습니다.

### 작은 작업도 기다려야 하나요?

메모리가 충분하면 여러 작업이 동시에 실행됩니다. 가벼운 명령은 먼저 실행할 수 있습니다. 8 GiB를 요청한 작업이 2분 동안 2 GiB만 사용하면 대기열에서 예약량을 3 GiB로 줄일 수 있습니다.

### 세션이 종료될 수 있나요?

설정에 따라 사용하지 않는 Claude 세션이나 자동화 브라우저를 닫을 수 있습니다. 저장된 대화는 다시 열 수 있지만 보내지 않은 글은 사라질 수 있습니다.

[작동 원리 ↗](docs/how-it-works.md) · [다른 도구와 비교 ↗](docs/similar-tools.md) · [MIT](LICENSE)
