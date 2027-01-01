# Development, Testing & Releases

## Project Layout

| Directory | Responsibility |
| --- | --- |
| `agent/` | Model interaction, tool loop, model selection, and task scheduling |
| `app/`, `cli/`, `tui/`, `web/` | Application core and terminal / Web / CLI interfaces |
| `tools/`, `codegraph/`, `ocr/` | Tools, code graph, and local PaddleOCR |
| `internal/lsp/` | LSP discovery, on-demand installation, version management, and process pool |
| `config/`, `session/` | Model configuration and session persistence |
| `mcp/`, `skill/`, `workflow/` | MCP, Skills, and JavaScript workflows |

## File versions and write conflicts

The main agent keeps versions in memory across turns in the same workspace and conversation. Each child agent has its own versions. Restarting or running a different conversation discards the previous versions.

- Even a partial `Read` records the whole file’s identity, mode, modification time and SHA-256 digest. Successful batch previews and writes refresh the version. Review pins the version before requesting approval. Rejection leaves the agent’s records unchanged.
- Without a version, `Write` can only create a new file. `Update` may match against the current contents. After a deletion, replacement or change, use `Read` again and merge external changes. For a batch edit, a fresh `dry_run` also lets you review the revised diff.
- Commits to a physical path are serialized within the process. Creation uses exclusive open. Replacements are staged in the same directory and renamed after checking identity, metadata and the SHA-256 digest of the entire original file. Replacement fails if hard links or permissions cannot be preserved safely.
- External processes can still change the file between verification and rename or replace a parent directory. The lock provides no cross-process atomic compare-and-swap guarantee.

## Build Tags

The default build includes both terminal and Web interfaces. You can omit either:

```bash
go build -tags no_tui .   # Omit terminal UI
go build -tags no_web .   # Omit Web panel
```

## Pre-Commit Verification

Run the following from the repository root. Short tests run offline using local mocks with no API key, IDE, or language servers required:

```bash
gofmt -l .
go mod verify
go vet ./...
go build ./...
go test -short -count=1 -timeout 5m ./...
```

On Linux (with CGO and a C compiler), you can also run race detection and coverage:

```bash
GORACE=atexit_sleep_ms=0 go test -race -short -count=1 -timeout 10m ./...
go test -short -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

- Omit `-short` to run local model and real LSP integration tests (may download models).
- To run live API tests (consumes model credits), set `AXON_LIVE_GOAL=1` and run `go test -v ./app -run TestLiveGoal`.

## Agent end-to-end replay

Run `go test -count=1 -v ./agent -run '^TestAgentReplay$'` or select a single task with `-run '^TestAgentReplay$/^edit_conflict$'`. Replay runs under `-short` without API credentials. Live model evaluation uses the separate command above.

Each task runs in a temporary project. The local provider checks the previous tool result, call ID and arguments in history before sending the next response. The cross-file task runs Go tests through Bash to verify recovery from a failing assertion. The `diagnostic_repair` task uses Go compiler diagnostics from `go test` with LSP disabled. The separate LSP runtime matrix below covers language server diagnostics.

The argument task checks a wrong field type, completion of truncated JSON and preservation of irreparable input. The compression task checks every tool call and result in the summarized and retained portions. Insert `replayCompress` or `replayCancelChild` between tool steps to script a summary request or cancel an active child request. The cancellation task resumes from the existing history.

Add cases to `replayTasks` in `agent/replay_test.go`. Use relative paths and synthetic data. Keep personal paths, credentials and real conversations out of fixtures. Supply initial files in `files` and only expected changes in `want`. All other files must remain unchanged. The CI summary shows model requests (including compression and child requests), tool calls, elapsed time and the first failing step per task. Set `AXONCODE_REPLAY_REPORT` to a file path to save the same Markdown report locally.

## Continuous Integration

- [CI](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/ci.yml) runs on pushes and PRs. Docs-only PRs run path filtering and summary checks only (embedded skill changes still trigger full checks).
- Native builds & tests run across Linux, Windows, and macOS (plus `no_tui` / `no_web` on Linux), alongside Linux race/coverage checks and 6-target CGO-disabled cross-compilation.

### Real LSP Runtime Matrix

Manually trigger [LSP runtime matrix](../.github/workflows/lsp.yml) in GitHub Actions to verify real diagnostics for Go, Java, and TypeScript across Linux amd64, Windows amd64, and macOS arm64 (plus Rust, C, C++, and C# on Linux amd64).

Reproduce a single language locally in Bash:

```bash
AXON_TEST_LSP_MATRIX=go go test -count=1 -v -run '^TestLSPMatrix$' ./internal/lsp
```

Supported values: `go`, `java`, `typescript`, `rust`, `c`, `cpp`, `csharp`.

## Releases

- **Preview builds**: Trigger [Actions → release](https://github.com/Lzcwbcgs/AxonCode/actions/workflows/release.yml) manually to download `axoncode-preview` without publishing a release.
- **Official releases** (example `v0.2.0`):

```bash
git push origin main
git tag -a v0.2.0 -m "AxonCode v0.2.0"
git push origin v0.2.0
```

Tag pushes run native CI checks across Linux, Windows, and macOS before GoReleaser publishes 6 archives and `checksums.txt`. Pre-release tags (e.g. `v0.2.0-rc.1`) can be installed explicitly via `--version` / `-Version`.
