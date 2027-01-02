<div align="center">

# AxonCode

**自带代码图谱、10 语言按需 LSP 与手动模型选择的 Go 单文件 AI 编程助手**

终端 TUI · 浏览器 Web 面板 · 管道 `exec` · 原生支持 DeepSeek / Kimi / 通义千问 / OpenAI 兼容接口

[快速开始](#30-秒快速开始) · [核心亮点](#为什么选择-axoncode) · [三种入口](#三种使用方式) · [命令速查](#常用命令) · [LSP 指南](docs/lsp.md) · [English](README.en.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

[![CI](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Lzcwbcgs/AxonCode?label=release)](https://github.com/Lzcwbcgs/AxonCode/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.0%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)

<img src="assets/demo.gif" alt="AxonCode 终端演示" width="840" />

</div>

---

## 为什么选择 AxonCode？

大多数终端 AI 编程工具靠反复 `grep` 猜代码、绑定单一昂贵模型、或者依赖臃肿的 Node/Python 运行时。**AxonCode 用 Go 构建为单个可执行文件，把 IDE 级代码理解与成本控制直接带进终端：**

- **真代码理解，而不是盲目 Grep**
  内置多语言代码图谱（Go 使用 `go/types`），直接查询定义、引用、调用链、接口实现与修改影响范围；同时支持 **10 种语言的按需托管 LSP**（Go / TS / Python / Rust / C / C++ / Java / C# / PHP / HTML / CSS），无需打开 IDE，修改文件后自动附带编译诊断。
- **自己选择模型**
  支持 **DeepSeek、Kimi、通义千问、小米 MiMo** 和自定义 OpenAI 兼容接口。用 `/config` 配置 `flash` 和 `pro`，两个位置可以使用不同供应商。
- **单文件跨平台，Windows 一等公民**
  Go 编译单二进制，零 Node/Python 依赖，原生支持 Windows / macOS / Linux（x64 & ARM64）。自带一键安装、SHA256 校验与 `axoncode update` 自更新。
- **可控、可并发、可复用的工程流**
  默认**审核模式**（写文件与 Shell 命令均需确认），内置 **Native / Docker 双沙箱**；支持 Todo 顺序执行、**Plan DAG 并行子 Agent**、可复用的 **JavaScript Workflow**、MCP、Skills 与离线本地 PaddleOCR。

| 能力维度 | AxonCode |
| --- | --- |
| **分发形态** | 单一 Go 二进制，无运行时依赖，内置自更新 |
| **代码导航与诊断** | 内置多语言 CodeGraph + 10 语言按需托管 LSP + 改后自动诊断 |
| **模型选择** | 用 `/model` 切换已配置的模型，按会话保存选择 |
| **交互入口** | 终端 TUI + 浏览器 Web 面板 + 脚本管道 `exec` 三合一 |
| **安全隔离** | Review / Auto / Plan 三模式 + Native / Docker 沙箱 |
| **扩展生态** | MCP Server + Skills（兼容 `~/.claude/skills/` 与 `~/.agents/skills/`）+ JS Workflow |

---

## 30 秒快速开始

### 1. 一键安装（无需 Go 环境）

支持 Windows、macOS、Linux（x64 / ARM64），安装脚本会自动校验发布包 SHA256 并写入 `PATH`（执行前可先审阅 [install.ps1](scripts/install.ps1) / [install.sh](scripts/install.sh)）：

**Windows (PowerShell)**

```powershell
& ([scriptblock]::Create((Invoke-RestMethod https://raw.githubusercontent.com/Lzcwbcgs/AxonCode/main/scripts/install.ps1)))
```

**macOS / Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/Lzcwbcgs/AxonCode/main/scripts/install.sh | bash
```

重新打开终端运行 `axoncode --version` 验证。后续可直接通过 `axoncode update` 升级，或 `axoncode uninstall` 卸载（保留 `~/.axoncode` 中的配置与会话）。

<details>
<summary>其他安装方式：从源码构建 / 手动下载 Release</summary>

- 直接前往 [GitHub Releases](https://github.com/Lzcwbcgs/AxonCode/releases/latest) 下载对应系统的预编译包。
- 或使用 Go 1.26.0+ 从源码构建：

```bash
git clone https://github.com/Lzcwbcgs/AxonCode.git
cd AxonCode
go build -o axoncode .   # Windows 使用: go build -o axoncode.exe .
```

> Windows 上若使用 OCR 时遇到 ONNX Runtime DLL 初始化失败，请安装对应架构的 [Microsoft Visual C++ 运行库](https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist)。

</details>

### 2. 在项目目录启动并配置模型

```bash
cd /path/to/your/project
axoncode
```

首次启动时选择供应商并填写 API Key。配置保存在 `~/.axoncode/model.yaml`，可通过 `/config` 修改。自定义供应商可分别填写两个模型的 `base_url`、`model` 和 `api_key`。

输入 `/model` 查看模型名称，或直接输入 `/model flash`、`/model pro`。Web 端使用“模型选择”下拉框。新会话沿用上次选择，已有会话恢复各自的选择。首次使用或旧设置为 `auto` 时默认选 `flash`，仅配置了 `pro` 时使用 `pro`。

主对话、计划子任务、探索和上下文压缩使用所选模型。工作流按脚本设置执行。权限命令 `/auto` 仍然有效。升级后不再读取旧的 `router.yaml` 或下载路由模型，OCR 仍按需下载所需文件。

例如，可以输入以下任务。

```text
梳理这个项目的架构，找出请求入口，并检查是否存在潜在的并发隐患。
```

> 输入 `@` 可快速引用项目文件或目录；输入 `/help` 查看全部命令。

---

## 三种使用方式

### 1. 终端交互（TUI）

直接运行 `axoncode`。支持流式输出、Diff 审核、会话恢复、上下文压缩与内置 LSP 版本管理界面。

### 2. 浏览器 Web 面板

在项目目录运行：

```bash
axoncode web
```

打开终端输出的带令牌链接即可在浏览器中管理会话与审批（普通 `axoncode` 启动时如已启用 Web 面板，会与终端共享任务队列和会话）。可通过 `/web-config` 调整绑定地址和端口。

> [!WARNING]
> Web 面板可控制本地工具且使用明文 HTTP，请妥善保管带令牌的地址，仅在可信网络中开放。

### 3. 脚本与管道（`exec`）

适合 CI、自动化脚本与日志分析，结果直接输出到标准输出：

```bash
axoncode exec "总结当前仓库的目录结构"
cat error.log | axoncode exec "定位这段错误日志的根因并给出修复建议"
```

> `exec` 使用独立的一次性会话且以**自动模式**运行（不弹出确认框），请在可信任务中使用。

---

## 核心能力速览

### 安全模式与沙箱

| 模式 | 命令 | 行为 |
| --- | --- | --- |
| 审核（默认） | `/review` | 写文件和执行 Shell 前必须经你确认 |
| 自动 | `/auto` | 自动执行工具调用 |
| 规划（只读） | `/plan` | 禁用写文件和 Shell，仅做代码分析与方案规划 |

通过 `/sandbox` 在 `native`（默认，调用系统级隔离机制）、`docker`（支持 `/sandbox docker <镜像>` 按工作区和镜像复用容器）与 `off` 之间切换。

Linux 和 macOS 的原生沙箱只允许命令写入工作区、临时目录和已有的工具缓存目录。切换命令启动目录不会增加写权限。首次使用工具时，如果缓存目录尚未创建，可将缓存路径指定到工作区内，或在启动命令前自行创建对应的缓存目录。工作区未初始化、指向的目录已变更或原生隔离初始化失败时，命令会停止并报告原因。

#### 宿主网络和图片权限

切换 `native`、`docker` 或 `off` 不会改变以下权限。

- `Fetch` 和 `Search` 默认直连公网 HTTP(S)，不使用环境代理。每次重定向都重新检查目标。只要一个解析地址未获授权，就不会向该目标发送 HTTP 请求。
- 需要访问企业内网时，在启动 AxonCode 前设置环境变量 `AXONCODE_WEB_PRIVATE_CIDRS`，例如 `10.20.30.0/24,fd12:3456::/48`。授权适用于网段内的所有主机和端口，仅对 IPv4 私网和 IPv6 ULA 生效。公网网段不会扩大授权范围，回环、链路本地地址仍禁止访问。格式错误的条目不生效，拒绝目标时会提示检查配置。
- 视觉附件和本地 OCR 只读取当前工作区及 `~/.axoncode/ocr/cache` 中的普通图片文件。支持 PNG、JPEG、GIF、WebP 和 BMP，扩展名须与内容一致。每张最多 10 MiB、2500 万像素。视觉模型会收到图片原始字节，非视觉模型会收到路径，调用 OCR 后可收到识别文字。
- 粘贴缓存从用户主目录下的 `.axoncode` 到 `ocr/cache` 各级目录都不能是符号链接或目录联接。保存、读取和清理使用相同的检查。
- 当前消息的附件校验失败时停止发送，并提示权限、读取或解析错误。重放历史时跳过已失效的图片，保留文字。

上述网络规则仅覆盖 `Fetch` 和 `Search`。模型 API、OCR 和 LSP 组件下载、MCP 等连接仍使用各自的网络配置。

### 任务编排：Todo、Plan DAG 与 Workflow

- **Todo / Plan DAG**：顺序任务用 Todo 跟踪，相互独立的子任务由 Plan DAG 按依赖并行调度子 Agent。
- **JavaScript Workflow**：将重复工程流程固化为 `.axoncode/workflows/` 下的 JS 脚本：
  ```text
  /ultracode <任务描述>   自动生成并保存 workflow
  /workflows             查看已有 workflow
  /workflow <名称>       确认后运行
  ```
- 通过 `/working-mode` 可切换 `karpathy`、`openspec`、`superpowers` 工作流方法论。

### 代码图谱与 10 语言按需 LSP

- 内置 CodeGraph 覆盖 Go、TypeScript/JavaScript、Python、Java、Rust、C/C++、C# 等语言，后台建索引，开箱即用。
- 运行 `axoncode lsp doctor` 检查当前项目可接入的语言服务器；在终端输入 `/lsp` 或运行 `axoncode lsp` 可交互式管理托管版本（升级、固定、回滚、校验握手）。
- 完整支持矩阵、按需安装策略、并发池与环境变量配置详见 **[代码图谱与 LSP 完整指南](docs/lsp.md)**。

### MCP、Skills 与本地 OCR

- **MCP**：使用 `/mcp-add`、`/mcp-list`、`/mcp-delete` 管理 MCP Server。
- **Skills**：自动发现工作区 `.axoncode/skills/` 以及用户目录 `~/.axoncode/skills/`、`~/.claude/skills/`、`~/.agents/skills/`（使用 `/skills` 查看）。
- **本地 OCR**：基于 PaddleOCR 提取图片文字，首次使用时按需下载模型，之后可离线运行。

---

## 常用命令

| 命令 | 说明 |
| --- | --- |
| `/config` / `/provider` | 配置或切换已保存的模型供应商 |
| `/model` / `/reasoning` | 手动选择 `flash` 或 `pro`，或调整推理参数 |
| `/new` / `/sessions` / `/compact` | 新建会话、切换历史会话或手动压缩长上下文 |
| `/lsp` | 管理托管的 LSP 语言服务器版本 |
| `/sandbox` | 切换 `native` / `docker` / `off` 沙箱 |
| `/lang` / `/status` | 切换中英文界面 / 显隐状态栏（`Ctrl+B`） |

---

## 文档与开发

- **[代码图谱与 LSP 完整指南](docs/lsp.md)**：10 语言支持矩阵、按需安装安全机制、`/lsp` 版本管理与进程池调优。
- **[开发、测试与发布指南](docs/development.md)**：目录架构、条件编译（`no_tui` / `no_web`）、CI 矩阵与发版流程。
- 配置、会话历史与模型缓存统一存放在 `~/.axoncode/`。

欢迎通过 [Issues](https://github.com/Lzcwbcgs/AxonCode/issues) 反馈 Bug 或提出想法，也欢迎提交 PR。如果 AxonCode 对你有帮助，欢迎点一个 Star 支持！

## 致谢与许可证

AxonCode 基于 itmisx 的 [deepx-code](https://github.com/itmisx/deepx-code) 二次开发，面向 Windows 做了深度适配并重构了终端界面与 LSP/工具体系。原项目版权声明保留在 [LICENSE](LICENSE) 中。

本项目基于 [MIT License](LICENSE) 开源。
