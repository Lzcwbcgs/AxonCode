<div align="center">

# AxonCode

**터미널에서 코드를 이해하고 작업을 계획하며 수정하는 AI 코딩 어시스턴트.**

DeepSeek 및 OpenAI 호환 API · 내장 코드 그래프와 로컬 OCR · Go로 제작

[빠른 시작](#빠른-시작) · [사용법](#사용법) · [설정과 확장](#설정과-확장) · [개발](#개발) · [简体中文](README.md) · [English](README.en.md) · [日本語](README.ja.md)

[![Go](https://img.shields.io/badge/Go-1.26.0%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/) [![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE) ![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)

<img src="assets/demo.gif" alt="AxonCode 터미널 데모" width="840" />

</div>

AxonCode는 프로젝트 디렉터리에서 실행됩니다. 자연어로 코드 설명, 호출 관계 검색, 파일 수정 또는 작업 수행을 요청하면 필요에 따라 프로젝트를 읽고 도구를 호출합니다. 기본 검토 모드에서는 파일 쓰기와 셸 명령 실행 전에 사용자 확인을 받습니다.

## 주요 기능

- **코드 탐색**: 내장 코드 그래프로 정의, 참조, 호출 관계, 구현 및 변경 영향 범위를 검색합니다. Go는 `go/types`로 분석합니다.
- **모델 선택**: DeepSeek, Xiaomi MiMo, Kimi, Qwen 및 사용자 지정 OpenAI 호환 API를 지원합니다. flash와 pro를 각각 설정하고 직접 선택합니다.
- **작업 실행**: Todo로 순차 작업을 추적하고 Plan DAG로 독립 작업을 병렬 실행하며 JavaScript Workflow로 반복할 절차를 저장합니다.
- **세 가지 인터페이스**: 대화형 터미널, 브라우저 Web 패널, 스크립트와 파이프라인을 위한 `exec`를 제공합니다.
- **세션 저장**: 대화와 도구 호출을 복구하고 여러 세션을 전환하며 긴 컨텍스트를 압축합니다.
- **확장**: MCP, Skills, 파일 참조 및 로컬 OCR을 지원합니다. OCR 모델은 처음 사용할 때 다운로드합니다.
- **작업 제어**: 읽기 전용, 자동, 검토 모드와 native / Docker 샌드박스를 제공합니다.

## 빠른 시작

### 요구 사항

- Windows, macOS 또는 Linux. 소스 빌드에는 [Go 1.26.0 이상](https://go.dev/dl/)이 필요합니다.
- 지원되는 모델 서비스와 API 키. OCR은 처음 사용할 때 모델을 다운로드합니다.
- Windows에서 ONNX Runtime DLL 초기화에 실패하면 아키텍처에 맞는 [Microsoft Visual C++ 런타임](https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist)을 확인하세요.

### 1. 가져오기 및 빌드

```bash
git clone https://github.com/Lzcwbcgs/AxonCode.git
cd AxonCode
```

Windows PowerShell:

```powershell
go build -o axoncode.exe .
```

macOS / Linux:

```bash
go build -o axoncode .
```

[GitHub Releases](https://github.com/Lzcwbcgs/AxonCode/releases)에서 운영체제와 아키텍처에 맞는 패키지를 다운로드할 수도 있습니다.

### 2. 프로젝트 디렉터리에서 시작

실행 파일은 AxonCode 소스 디렉터리에 생성됩니다. `PATH`에 추가한 후 작업할 프로젝트 디렉터리에서 실행합니다.

```bash
cd /path/to/your/project
axoncode
```

Windows PowerShell에서는 `cd C:\path\to\your\project`처럼 입력합니다. `PATH`에 추가하지 않았다면 `& "C:\path\to\AxonCode\axoncode.exe"`처럼 전체 경로로 실행하세요. 현재 디렉터리가 작업 공간이므로 예시 경로를 실제 경로로 바꾸세요.

### 3. 모델 설정 및 시작

처음 실행할 때 공급자를 선택하고 API 키를 입력합니다. 설정은 `~/.axoncode/model.yaml`에 저장되며 나중에 `/config`로 변경할 수 있습니다. 예를 들어 다음 작업을 입력하세요.

```text
이 프로젝트의 구조를 설명하고 사용자 입력을 처리하는 위치를 찾아 주세요.
```

`/help`로 도움말을 보고 `/exit`로 종료합니다. 입력란에 `@`를 입력하면 프로젝트의 파일이나 디렉터리를 선택하여 모델이 필요할 때 읽도록 할 수 있습니다.

## 사용법

### 작업 모드 선택

| 모드 | 명령 | 동작 |
| --- | --- | --- |
| 검토 | `/review` | 기본 모드. 파일 쓰기와 셸 실행 전에 확인 |
| 자동 | `/auto` | 도구 호출 자동 실행 |
| 계획 | `/plan` | 파일 쓰기와 셸 실행을 비활성화하여 읽기 전용 분석 |

`/sandbox`로 `native`, `docker`, `off`를 선택합니다. 기본 native 모드는 운영체제에서 사용 가능한 격리 기능을 사용하며 지원 기능이 없으면 소프트웨어 정책으로 대체합니다. `/sandbox docker <image>`로 Docker 이미지를 지정할 수 있습니다.

### 브라우저에서 사용

대화형 화면에서 모델을 설정한 다음 프로젝트 디렉터리에서 실행합니다.

```bash
axoncode web
```

터미널에 출력된 토큰 포함 주소를 열고 `Ctrl+C`로 종료합니다. 기본적으로 로컬의 임의 포트에서 수신하며 `/web-config`로 바인딩 주소와 포트를 변경할 수 있습니다. Web 패널은 세션과 로컬 도구를 제어하고 평문 HTTP를 사용하므로 주소를 보호하고 신뢰할 수 있는 네트워크에만 공개하세요.

일반 `axoncode`는 터미널과 활성화된 Web 패널을 시작하며 작업 큐, 승인 및 세션을 공유합니다. `axoncode web`은 터미널 화면 없이 독립적으로 실행됩니다.

### 스크립트에서 사용

모델 설정 후 일회성 작업을 실행할 수 있습니다.

```bash
axoncode exec "이 프로젝트의 구조를 설명해 주세요"
cat error.log | axoncode exec "이 오류 로그를 분석해 주세요"
```

`exec`는 결과를 표준 출력으로 내보냅니다. **자동 모드를 사용하며 도구 작업에 대한 확인을 요청하지 않습니다.** 실행 전에 작업과 작업 공간을 확인하세요. 독립적인 일회성 작업으로 실행되며 다른 프로세스의 세션을 이어받지 않습니다.

### 모델과 세션 관리

| 명령 | 용도 |
| --- | --- |
| `/config` | 모델 공급자와 API 키 설정 |
| `/provider` | 설정된 공급자 전환 |
| `/model` | `/model flash` 또는 `/model pro`로 전환 |
| `/reasoning` | flash / pro의 추론 매개변수를 각각 설정 |
| `/new` / `/sessions` | 새 대화 생성 / 기존 대화 전환 |
| `/compact` | 컨텍스트 수동 압축 |
| `/status` | 상태 표시줄 전환. `Ctrl+B`도 사용 가능 |
| `/lang` | 인터페이스 중국어 / 영어 전환 |

### 작업 구성

**Todo**는 순차 작업의 진행 상황을 표시하고 **Plan DAG**는 의존 관계에 따라 독립적인 하위 에이전트를 병렬 실행합니다. 반복할 작업은 Workflow로 저장할 수 있습니다.

```text
/ultracode <설명>    workflow 생성 및 저장
/workflows           workflow 목록 표시
/workflow <이름>     확인 후 workflow 실행
```

Workflow는 JavaScript로 작성하며 `.axoncode/workflows/`에 저장할 수 있습니다. `/working-mode`로 `karpathy`, `openspec`, `superpowers` 방법론을 전환합니다.

## 설정과 확장

### 모델

초기 설정은 DeepSeek, Xiaomi MiMo, Kimi, Qwen 및 사용자 지정 공급자를 지원합니다. `~/.axoncode/model.yaml`에서 flash와 pro에 각각 `base_url`, `model`, `api_key`, `max_tokens`, `context_window`를 지정할 수 있으며 서로 다른 공급자도 사용 가능합니다. `/config`로 설정한 공급자는 `~/.axoncode/provider.yaml`에 저장되어 `/provider`로 전환할 수 있습니다.

`/model` 또는 웹 선택 메뉴에서 모델을 선택합니다. 새 대화는 마지막 선택을 따르고 기존 대화는 각자 선택한 모델을 유지합니다. 처음 사용하거나 이전 설정이 `auto`이면 `flash`를 사용하며, `pro`만 설정한 경우에는 `pro`를 사용합니다.

### MCP와 Skills

`/mcp-add`, `/mcp-list`, `/mcp-delete`로 MCP 서버를 관리합니다. Skills는 작업 공간의 `.axoncode/skills/` 또는 사용자 디렉터리의 `~/.agents/skills/`, `~/.claude/skills/`, `~/.axoncode/skills/`에 둘 수 있습니다. `/skills`로 검색된 스킬을 확인합니다.

### 코드 그래프와 OCR

코드 그래프는 정의, 참조, 호출자, 피호출자, 구현 및 영향 범위를 검색합니다. Go 외에 TypeScript, JavaScript, Python, Java, Rust, C, C++, C# 등도 지원합니다. 인덱스는 백그라운드에서 생성되며 파일 변경 후 필요할 때 갱신됩니다.

내장 코드 그래프는 편집기나 언어 서버 없이 사용할 수 있습니다. `axoncode lsp doctor`로 실행 파일의 검색 결과를 확인하고 필요하면 표시된 환경 변수에 절대 경로를 설정하세요.

선택적으로 LSP를 사용하려면 `gopls`, `typescript-language-server`(TypeScript 필요), `pyright-langserver`, `rust-analyzer`, `clangd`, `jdtls`(Java), `csharp-ls`(C#), `intelephense`(PHP), `vscode-html-language-server`, `vscode-css-language-server`(CSS / SCSS / Less) 중 필요한 서버를 PATH에 추가하세요. 서버가 빌드 도구를 실행할 수 있으므로 신뢰하는 프로젝트에서만 사용하세요. Docker 모드에서는 비활성화됩니다.

`CodeGraph`의 `def` / `refs`에 `path`, `line`과 함께 `name` 또는 `column`을 지정하세요. 행과 UTF-16 열은 1부터 시작합니다. `diagnostics`와 `path`로 파일을 검사할 수 있습니다. 기본적으로 첫 LSP 조회 이후 편집 시 진단합니다. 첫 편집부터 검사하려면 `AXONCODE_LSP=on`, LSP를 끄려면 `AXONCODE_LSP=off`를 설정하세요.

워크스페이스당 서버를 최대 4개(`AXONCODE_LSP_MAX_SERVERS`)까지 실행하며, 10분 동안 사용하지 않으면 종료합니다(`AXONCODE_LSP_IDLE_TIMEOUT`, 예시 `90s`, `5m`). 한도에 도달하면 대기 요청이 없는 유휴 서버 중 가장 오래 사용하지 않은 서버부터 종료합니다. 모든 유휴 서버에 대기 요청이 있어도 먼저 대기한 다른 프로젝트에 자리를 내줍니다. 모두 사용 중이면 요청이 대기합니다. 시작 실패, 연결 종료 또는 통신 시간 초과로 인한 강제 종료 후 같은 서버와 프로젝트 루트의 재시도는 5초간 대기합니다. CodeGraph의 `op=projects`에서 상태, 대기 요청 수와 재시도 시각을 확인할 수 있습니다.

OCR은 PaddleOCR로 이미지의 텍스트를 추출합니다. 처음 사용할 때 모델과 사전을 다운로드하며 이후 오프라인으로 사용할 수 있습니다. ONNX Runtime도 필요에 따라 다운로드될 수 있습니다. OCR은 텍스트 추출 기능이며 완전한 멀티모달 이미지 이해를 대체하지 않습니다.

## 데이터 저장

설정, API 키, MCP 설정, 대화 기록 및 모델 캐시는 `~/.axoncode/`에 저장됩니다. 세션은 작업 공간별로 저장되며 복구용 전체 기록과 검색용 텍스트 로그를 포함합니다. 긴 대화는 압축됩니다. 설정 파일에 있는 키를 안전하게 보호하세요.

제거하려면 실행 파일을 삭제합니다. 설정과 기록도 삭제하려면 필요한 데이터를 백업한 후 `~/.axoncode/`를 삭제하세요.

## 개발

PR에서는 IDE나 언어 서버 없이 `go test -short ./...`를 오프라인으로 실행합니다. [LSP 실행 테스트](.github/workflows/lsp.yml)를 수동으로 시작하면 Linux amd64, Windows amd64, macOS arm64에서 Go, Java, TypeScript를 검증합니다. Linux amd64에서는 Rust, C, C++, C#도 검증합니다. 필수 테스트가 누락되거나 건너뛰면 실패로 처리하며 크로스 빌드 결과는 별도로 보고합니다.

```bash
go test ./...
```

기본 빌드에는 터미널과 Web 진입점이 포함됩니다. `go build -tags no_tui .`로 터미널을, `go build -tags no_web .`로 Web을 제외할 수 있습니다.

| 디렉터리 | 역할 |
| --- | --- |
| `agent/` | 모델 통신, 도구 루프, 작업 스케줄링 |
| `app/`, `cli/`, `tui/`, `web/` | 애플리케이션 코어와 인터페이스 |
| `tools/`, `codegraph/`, `ocr/` | 도구, 코드 그래프 및 로컬 OCR |
| `config/`, `session/` | 모델 설정 및 세션 저장 |
| `mcp/`, `skill/`, `workflow/` | MCP, Skills 및 워크플로 |

버그와 제안은 [Issues](https://github.com/Lzcwbcgs/AxonCode/issues)에 남겨 주세요. Pull Request도 환영합니다. 가능하면 운영체제, 버전, 재현 절차 및 오류를 포함하고 API 키 등 민감한 정보는 제거해 주세요.

## 감사의 말과 라이선스

AxonCode는 itmisx의 [deepx-code](https://github.com/itmisx/deepx-code)를 기반으로 Windows에 맞게 개선하고 터미널 UI를 재설계한 프로젝트입니다. 원본 저작권 표시는 [LICENSE](LICENSE)에 유지되어 있습니다.

[MIT License](LICENSE)로 배포됩니다.
