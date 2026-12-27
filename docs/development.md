# 开发、测试与发布指南

## 目录结构

| 目录 | 职责 |
| --- | --- |
| `agent/` | 模型交互、工具循环、本地路由和任务调度 |
| `app/`、`cli/`、`tui/`、`web/` | 应用核心及终端 / Web / CLI 入口 |
| `tools/`、`codegraph/`、`ocr/` | 工具集、代码图谱及本地 PaddleOCR |
| `internal/lsp/` | LSP 发现、按需安装、版本托管与进程池 |
| `config/`、`session/` | 模型配置与会话持久化 |
| `mcp/`、`skill/`、`workflow/` | MCP、技能与 JavaScript 工作流 |

## ONNX Runtime 完整性与恢复

OCR 和语义路由共用 `~/.axoncode/ocr/` 中的 ONNX Runtime。Linux 和 macOS 首次安装时先核对官方归档的 SHA-256，再按归档内的完整路径提取动态库，核对字节数和 SHA-256 后才发布。复用缓存时无需联网。Windows 加载前仍验证 Microsoft Authenticode 签名。

加载前会再次校验实际交给加载器的副本。Linux 使用密封的内存文件，需要支持 `memfd_create` 并能访问 `/proc/self/fd`。macOS 使用私有临时目录中的只读副本，加载结束后清理。无法创建或校验副本时停止加载。

如果提示缓存校验失败，先检查错误中的路径和读取权限。确认文件损坏或版本不符后，只移除提示中的动态库，联网重试 OCR 或重启 AxonCode 以重新初始化语义路由。无需删除模型和字典。若提示缺少可信摘要，请更新 AxonCode。

升级时在 `ocr/ort_<系统>_<架构>.go` 同步更新下载地址、归档成员路径、归档摘要、库大小和库摘要。先用微软发布页的摘要核对归档，再计算归档内目标库的大小和摘要，不要用本机已有缓存生成可信值。Linux amd64/arm64 与 macOS arm64 使用 [1.24.4 发布包](https://github.com/microsoft/onnxruntime/releases/expanded_assets/v1.24.4)。该版本没有 Intel Mac 包，macOS amd64 使用提供 API 23 的 [1.23.2 发布包](https://github.com/microsoft/onnxruntime/releases/expanded_assets/v1.23.2)。

## 文件版本与写入冲突

主 Agent 在同一工作区和会话中跨轮保留内存快照。子 Agent 各自独立。重启或切换到其他会话执行后，旧快照不再可用。

- `Read` 即使只返回部分行，也记录整份文件的身份、权限、修改时间和 SHA-256。成功的批量预览和写入也会更新版本。审核在显示确认请求前固定版本，拒绝审核不会更新记录。
- 没有版本记录时，`Write` 只能新建文件，`Update` 可以在当前文件上定位并替换。若文件在读取后被删除、替换或修改，先重新 `Read` 并合并外部改动。批量编辑也可重新执行 `dry_run` 核对差异。
- 同进程按物理路径串行提交。新建使用排他创建。覆盖时在同目录暂存，提交前复核原文件身份、元数据和全部内容的 SHA-256 摘要，再重命名。无法安全保留硬链接或权限等属性时拒绝替换。
- 其他进程不受进程内锁约束。最终校验与重命名之间仍有竞争窗口，父目录也可能被外部替换。此机制不提供跨进程的原子比较并交换。

## 会话压缩与兼容接口

- 冷压缩、热压缩和影子摘要共用 `ValidateSummary`。校验时忽略 Markdown 引用、列表、标题和强调标记，保留原始排版。支持 `1.`、`１．`、`一.`、`一．`、`1)`、`十一、`、`第一、`、`1，`、`(一)`、`（1）`、`【一】`、`〔１〕` 等编号。编号后可不加空格。半角或全角句点、全角逗号后紧跟数字时保留小数、版本号和千分位数字。
- 模板标签、模式说明和空编号不计入正文。`总结` 和 `摘要` 无论是纯文本、加粗还是 Markdown 标题，都只检查冒号后的内容。字段值或独立行仅为 `无`、`暂无`、`N/A` 或 `None` 时视为空，英文不区分大小写。`**总结**：通过`、`## 已修复` 和 `暂无风险` 等仍可通过。
- 已有模式行时不重复追加模式。没有冒号时，仅将整行的 `最后模式 auto` 或 `最后模式 plan` 识别为模式说明，`最后模式 auto 已验证` 仍算正文。
- 缺少正文时返回 `ErrInvalidSummary`，不裁切历史、不覆盖已有检查点，也不发送压缩成功通知。
- 非流式摘要请求接受 `finish_reason` 为 `stop`、`end_turn`、`stop_sequence` 或空值，也兼容省略该字段的端点。工具调用、截断及未知结束原因都会使本次摘要失效。
- 热压缩保留工具定义并指定 `tool_choice=none`。若 HTTP 400 的错误信息指向 `tool_choice`，客户端会移除工具定义与该参数后再请求一次。适配代理时可运行 `go test ./agent -run 'TestCompressionRequiresSummaryBody|TestSummaryToolChoiceFallback'` 验证响应处理。

## MCP 连接和重试

工作区关闭时，MCP 管理器撤销工具、取消 HTTP 请求并回收本地子进程。删除或替换服务时，旧连接即使稍后完成握手也不能重新注册工具。

请求确认尚未发送时，管理器可以重连后发送。若请求已入队或响应丢失，默认不自动重放。看到“执行结果未知”时，请先核对服务端记录。只有重连前后工具都声明 `readOnlyHint: true` 或 `idempotentHint: true`，才允许自动重试一次。这些声明由服务端提供，不会降低工具的审核权限。工具业务错误和 JSON-RPC 错误不触发重试。

HTTP MCP 客户端不跟随重定向，以免 307 或 308 导致 POST 被再次发送。请在 MCP 配置中直接填写最终 URL，确认协议（如 HTTPS）和路径末尾的斜杠与服务端一致。

工具成功但没有输出时，应返回 `{"content":[]}`。只返回 `{}` 时，客户端会将结果视为未知。

## 工作流断点续跑

工作流中断后，在同一工作区用相同的脚本名和参数重跑，可复用已完成的步骤。工作区以物理绝对路径为准，通过符号链接或 Windows 目录联接进入同一目录也能续跑。若无法确认工作区路径，本次进度只保存在内存中。

父子工作流共用一份 `~/.axoncode/workflows/.journal/v2/` 下的日志。顶层脚本的不同内容版本各有独立日志，切回原版本时仍可续跑。子调用按调用顺序、子脚本名、内容和参数区分。顶层成功后只删除当前版本的日志。

中断时若末行不完整，下次加载时保留完整记录并修复行尾。运行中若日志被删除或追加失败，后续步骤只保存在内存中，运行结束时会提示重试可能重新执行部分步骤。

旧版 `.journal/` 下的日志无法确认所属工作区，升级后保留原文件，不迁移也不复用。首次重跑会从头执行，请先核对旧任务已产生的外部变更。

## 条件编译

默认构建同时包含终端和 Web 入口，也可以按需裁剪：

```bash
go build -tags no_tui .   # 排除终端界面
go build -tags no_web .   # 排除 Web 界面
```

## 提交前验证

在仓库根目录运行以下命令。基础测试使用本地模拟服务，无需 API Key、IDE 或语言服务器：

```bash
gofmt -l .
go mod verify
go vet ./...
go build ./...
go test -short -count=1 -timeout 5m ./...
```

`gofmt -l` 应无输出（可用 `gofmt -w <文件>` 格式化）。在 Linux 上可进一步运行竞态检测与覆盖率（需启用 CGO 并安装 C 编译器）：

```bash
GORACE=atexit_sleep_ms=0 go test -race -short -count=1 -timeout 10m ./...
go test -short -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

- 去掉 `-short` 可运行本机模型和真实 LSP 集成测试（可能下载模型），加 `-v` 查看跳过原因。
- 真实 API 测试需单独启用：配置模型后设置 `AXON_LIVE_GOAL=1`，运行 `go test -v ./app -run TestLiveGoal`（会消耗模型额度）。

## Agent 端到端回放

运行 `go test -count=1 -v ./agent -run '^TestAgentReplay$'`，或用 `-run '^TestAgentReplay$/^edit_conflict$'` 单独复现编辑冲突。回放包含在 `-short` 测试中，无需 API Key。真实模型评估沿用上面的独立入口。

每项任务在临时目录运行。回放服务检查上一条工具结果、调用 ID 和历史参数，再返回下一段模型响应。跨文件修复通过 Bash 运行临时项目的 Go 测试，验证失败断言得到修复。`diagnostic_repair` 使用 `go test` 返回的 Go 编译器诊断，回放期间关闭 LSP。语言服务器诊断由下文的真实 LSP 矩阵单独验证。

工具参数场景覆盖字段类型错误、截断 JSON 补全和无法修复的原文保留。长上下文场景核对摘要请求和保留区的全部工具调用与结果。脚本在工具步骤之间显式插入 `replayCompress` 或 `replayCancelChild`，分别表示摘要请求和要取消的子 Agent 请求。取消后使用原历史续跑。

在 `agent/replay_test.go` 的 `replayTasks` 中添加任务。用相对路径和合成数据，避免放入真实会话、密钥或本机路径。`files` 提供初始文件，`want` 只列出预期改动，其余文件必须保持原样。CI 摘要按任务列出模型请求数（含压缩和子请求）、工具调用数、耗时和首个失败步骤。设置 `AXONCODE_REPLAY_REPORT` 可以把同一份 Markdown 报告写到指定文件。

## 持续集成（CI）

- [CI](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml) 在分支推送和 PR 事件时自动运行；仅修改根目录 README、文档目录 Markdown 或 Issue 模板时只运行范围判断和汇总（内嵌 Skill 变更仍执行完整检查）。

| 检查项 | 范围 |
| --- | --- |
| 原生测试与构建 | Linux、Windows、macOS 执行静态分析、基础测试、完整版及纯 `exec` 构建（Linux 另测 `no_tui` / `no_web`） |
| Linux 专项 | 格式校验、依赖校验、竞态检测、覆盖率 |
| 交叉编译 | 关闭 CGO，验证 Linux / Windows / macOS 的 amd64 与 arm64 编译链接 |

### 真实 LSP 运行时矩阵

在 GitHub Actions 手动运行 [LSP runtime matrix](../.github/workflows/lsp.yml) 可验证真实语言服务器：

- **Go / Java / TypeScript**：Linux amd64、Windows amd64、macOS arm64。
- **Rust / C / C++ / C#**：Linux amd64（C# 使用 `.NET SDK 8.0.408`）。
- 每项使用错误代码和正确代码分别验证诊断；服务缺失或跳过均视为失败。

本地单项复现（Bash）：

```bash
AXON_TEST_LSP_MATRIX=go go test -count=1 -v -run '^TestLSPMatrix$' ./internal/lsp
```

可选值：`go`、`java`、`typescript`、`rust`、`c`、`cpp`、`csharp`。

## 发布版本

- 预览验证：在 [Actions → release](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/release.yml) 手动触发 **Run workflow**，下载 `axoncode-preview` 试用（不会创建 Release）。
- 正式发布（以 `v0.2.0` 为例）：

```bash
git push origin main
git tag -a v0.2.0 -m "AxonCode v0.2.0"
git push origin v0.2.0
```

推送标签后会复用 Linux / Windows / macOS 原生检查，通过后由 GoReleaser 自动发布 6 个平台压缩包与 `checksums.txt`。预发布标签（如 `v0.2.0-rc.1`）不会被默认安装器拉取，可通过 `bash scripts/install.sh --version v0.2.0-rc.1` 或 `.\scripts\install.ps1 -Version v0.2.0-rc.1` 指定安装。
