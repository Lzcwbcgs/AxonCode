<div align="center">

# AxonCode

**A single-binary Go AI coding agent with a built-in code graph, on-demand 10-language LSP, and manual model selection.**

Terminal TUI · Browser Web UI · Scriptable `exec` · DeepSeek, Kimi, Qwen & any OpenAI-compatible API

[Quick Start](#30-second-quick-start) · [Why AxonCode](#why-axoncode) · [Interfaces](#three-ways-to-use) · [Commands](#common-commands) · [LSP Guide](docs/lsp.en.md) · [简体中文](README.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

[![CI](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Lzcwbcgs/AxonCode?label=release)](https://github.com/Lzcwbcgs/AxonCode/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.0%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)

<img src="assets/demo.gif" alt="AxonCode TUI Demo" width="840" />

</div>

---

## Why AxonCode?

Most terminal coding agents rely on repeated `grep` guesses, lock you into a single expensive provider, or drag in heavy Node/Python runtimes. **AxonCode compiles to a single Go binary that brings IDE-grade code intelligence and local cost control straight to your terminal:**

- **Real Code Intelligence, Not Blind Grep**
  Ships with a built-in multi-language code graph (`go/types` for Go) to query definitions, references, call chains, interface implementations, and impact analysis. Optionally discovers and **manages LSP servers on demand across 10 languages** (Go, TS/JS, Python, Rust, C/C++, Java, C#, PHP, HTML, CSS) with automatic post-edit diagnostics—no IDE required.
- **Choose your model**
  Configure `flash` and `pro` independently with `/config`. Use **DeepSeek, Kimi, Qwen, Xiaomi MiMo** or a custom OpenAI-compatible endpoint.
- **Single Go Binary, First-Class Everywhere**
  Zero Node.js or Python runtime dependencies. Prebuilt binaries for Windows, macOS, and Linux (x64 & ARM64) with SHA256-verified one-line install and built-in `axoncode update`.
- **Safe, Parallel, Repeatable Engineering**
  Review mode by default (file edits and shell commands require approval), **Native & Docker sandboxes**, sequential **Todo**, parallel **Plan DAG** sub-agents, repeatable **JavaScript Workflows**, MCP, Skills, and offline PaddleOCR.

| Capability | AxonCode |
| --- | --- |
| **Distribution** | Single Go binary, zero runtime dependencies, built-in self-updater |
| **Code Navigation & Diagnostics** | Built-in CodeGraph + on-demand 10-language managed LSP + post-edit diagnostics |
| **Model selection** | Switch with `/model` and save your choice per conversation |
| **Interfaces** | Terminal TUI + browser Web panel + pipeline-friendly `exec` |
| **Safety & Isolation** | Review / Auto / Plan modes + Native / Docker sandboxes |
| **Extensibility** | MCP servers + Skills (compatible with `~/.claude/skills/` & `~/.agents/skills/`) + JS Workflows |

---

## 30-Second Quick Start

### 1. One-Line Install (No Go Required)

Prebuilt binaries for Windows, macOS, and Linux (x64 & ARM64). Installers verify SHA256 checksums and add `axoncode` to your `PATH` (review [install.ps1](scripts/install.ps1) / [install.sh](scripts/install.sh) before running):

**Windows (PowerShell)**

```powershell
& ([scriptblock]::Create((Invoke-RestMethod https://raw.githubusercontent.com/Lzcwbcgs/AxonCode/main/scripts/install.ps1)))
```

**macOS / Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/Lzcwbcgs/AxonCode/main/scripts/install.sh | bash
```

Reopen your terminal and verify with `axoncode --version`. Upgrade anytime via `axoncode update`, or remove the binary with `axoncode uninstall` (preserving config and sessions in `~/.axoncode`).

<details>
<summary>Alternative: Build from Source / Manual Download</summary>

- Download archives directly from [GitHub Releases](https://github.com/Lzcwbcgs/AxonCode/releases/latest).
- Or build from source with Go 1.26.0+:

```bash
git clone https://github.com/Lzcwbcgs/AxonCode.git
cd AxonCode
go build -o axoncode .   # On Windows: go build -o axoncode.exe .
```

> On Windows, if ONNX Runtime DLL initialization fails when using OCR, install the matching [Microsoft Visual C++ Redistributable](https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist).

</details>

### 2. Launch in Your Project & Configure a Model

```bash
cd /path/to/your/project
axoncode
```

Choose a provider and enter your API key on first launch. Use `/config` to edit `~/.axoncode/model.yaml`. Each slot can have its own `base_url`, `model` and `api_key`.

Use `/model` to see model IDs, enter `/model flash` or `/model pro`, or use the web model selector. New conversations inherit your last choice. Existing conversations keep their own. First use and legacy `auto` settings default to `flash`, falling back to `pro` if it is the only configured model.

Chat, plan subtasks, exploration and compression use your selection. Workflows follow their scripts. The `/auto` permission mode is unchanged. No routing model is downloaded. OCR still downloads its assets on demand.

Try this task:

```text
Map out this project's architecture, locate the request entrypoints, and flag potential concurrency issues.
```

> Type `@` to reference project files or directories; type `/help` for all commands.

---

## Three Ways to Use

### 1. Interactive Terminal (TUI)

Run `axoncode` in any project directory for streaming responses, interactive diff approvals, persistent sessions, context compaction, and built-in LSP management.

### 2. Browser Web Panel

```bash
axoncode web
```

Open the token-bearing local URL printed in the terminal to manage sessions and approvals from your browser. When enabled, standard `axoncode` shares the same task queue, approvals, and sessions with the Web panel. Use `/web-config` to adjust host/port binding.

> [!WARNING]
> The Web panel controls local tools over plain HTTP. Protect its tokenized URL and expose it only on trusted networks.

### 3. Scripts & Pipelines (`exec`)

Run one-off tasks with output printed directly to stdout:

```bash
axoncode exec "Summarize this repository's structure"
cat error.log | axoncode exec "Find the root cause of this error log and suggest a fix"
```

> `exec` runs in **automatic mode** without confirmation prompts using an isolated one-off session. Verify the task and workspace before running.

---

## Core Capabilities

### Modes & Sandboxing

| Mode | Command | Behavior |
| --- | --- | --- |
| Review (default) | `/review` | Requires confirmation before file writes and shell commands |
| Auto | `/auto` | Executes tool calls automatically |
| Plan (read-only) | `/plan` | Disables file writes and shell commands for safe analysis |

Switch sandboxes with `/sandbox` between `native` (OS-level isolation by default), `docker` (e.g. `/sandbox docker <image>`, reusing containers per workspace and image), and `off`.

### Orchestration: Todo, Plan DAG & Workflows

- **Todo & Plan DAG**: Track sequential steps with Todo, or run independent subtasks concurrently via dependency-aware Plan DAG sub-agents.
- **JavaScript Workflows**: Save repeatable engineering flows under `.axoncode/workflows/`:
  ```text
  /ultracode <description>   Generate and save a workflow
  /workflows                 List saved workflows
  /workflow <name>           Run after confirmation
  ```
- Switch methodologies (`karpathy`, `openspec`, `superpowers`) with `/working-mode`.

### Code Graph & 10-Language Managed LSP

- Built-in CodeGraph indexes Go, TypeScript/JavaScript, Python, Java, Rust, C/C++, C#, and more in the background with zero setup.
- Run `axoncode lsp doctor` to inspect discovered servers and project roots; type `/lsp` or run `axoncode lsp` to upgrade, pin, roll back, or verify managed servers.
- See the **[Code Graph & LSP Guide](docs/lsp.en.md)** for the full platform matrix, integrity checks, concurrency pool, and environment variables.

### MCP, Skills & Offline OCR

- **MCP**: Manage MCP servers with `/mcp-add`, `/mcp-list`, and `/mcp-delete`.
- **Skills**: Automatically discovered from `.axoncode/skills/`, `~/.axoncode/skills/`, `~/.claude/skills/`, and `~/.agents/skills/` (`/skills` to list).
- **Local OCR**: Extracts text from images using PaddleOCR (downloads models on first use, works offline thereafter).

---

## Common Commands

| Command | Purpose |
| --- | --- |
| `/config` / `/provider` | Configure or switch saved model providers |
| `/model` / `/reasoning` | Choose `flash` or `pro`, or tune reasoning parameters |
| `/new` / `/sessions` / `/compact` | Start/switch sessions or compact long context |
| `/lsp` | Manage installed LSP server versions |
| `/sandbox` | Switch `native` / `docker` / `off` sandbox |
| `/lang` / `/status` | Switch EN/ZH UI / toggle status bar (`Ctrl+B`) |

---

## Documentation & Development

- **[Code Graph & LSP Guide](docs/lsp.en.md)**: Full 10-language matrix, on-demand installation security, `/lsp` version manager, and pool tuning.
- **[Development, Testing & Releases](docs/development.en.md)**: Project layout, build tags (`no_tui` / `no_web`), CI matrix, and release workflow.
- Config, API keys, sessions, and model caches are stored under `~/.axoncode/`.

Bug reports, feature ideas, and pull requests are welcome in [Issues](https://github.com/Lzcwbcgs/AxonCode/issues). If AxonCode saves you time or tokens, consider giving it a Star!

## Acknowledgments & License

AxonCode is derived from itmisx's [deepx-code](https://github.com/itmisx/deepx-code), with extensive Windows adaptations, a redesigned TUI, and an expanded LSP and tooling architecture. The original copyright notice is retained in [LICENSE](LICENSE).

Licensed under the [MIT License](LICENSE).
