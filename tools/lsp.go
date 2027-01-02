package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"axoncode/internal/lsp"
)

// Like cgIndex, one workspace per process. A sandbox switch must not reuse
// a language server started with the previous mode's permissions.
var semantic struct {
	sync.Mutex
	root      string
	manager   *lsp.Manager
	inventory lsp.Inventory
}

func setLSPRoot(root string) {
	semantic.Lock()
	defer semantic.Unlock()
	closeServersLocked()
	semantic.root = root
	semantic.inventory = lsp.Inventory{}
	if root != "" && os.Getenv("AXONCODE_LSP") != "off" {
		semantic.inventory = lsp.Detect(root)
	}
}

func CloseLSP() { setLSPRoot("") }

func closeServersLocked() {
	if semantic.manager != nil {
		semantic.manager.Close()
		semantic.manager = nil
	}
}

func lspCommand(mode SandboxMode, root, exe string, args ...string) *exec.Cmd {
	return lspWorkspaceCommand(mode, sbWorkspace.Load(), root, exe, args...)
}

func lspWorkspaceCommand(mode SandboxMode, ws *workspaceConfig, root, exe string, args ...string) *exec.Cmd {
	if mode == SandboxNative && (runtime.GOOS == "linux" || runtime.GOOS == "darwin") {
		parts := append([]string{exe}, args...)
		for i, s := range parts {
			parts[i] = "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
		}
		cmd, err := nativeShellCmd("exec "+strings.Join(parts, " "), root, ws)
		if err != nil {
			// LSP 的命令工厂只返回 *exec.Cmd，由 Start 将启动错误交给调用方。
			return &exec.Cmd{Err: err}
		}
		return cmd
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && (strings.EqualFold(filepath.Ext(exe), ".cmd") || strings.EqualFold(filepath.Ext(exe), ".bat")) {
		// Windows npm and Eclipse launchers are often batch scripts.
		parts := append([]string{exe}, args...)
		for i, s := range parts {
			parts[i] = `"` + s + `"`
		}
		cmd = plainShellCmd(strings.Join(parts, " "), root)
	} else {
		cmd = exec.Command(exe, args...)
	}
	cmd.Dir = root
	return cmd
}

// ProbeLSP runs before workspace initialization. Never fall back to a host
// process in Docker mode or initialize CodeGraph for the current directory.
func ProbeLSP(out io.Writer, server string, mode SandboxMode) int {
	if mode == SandboxDocker || CurrentSandboxMode() == SandboxDocker || os.Getenv("AXONCODE_LSP") == "off" {
		fmt.Fprintln(out, "disabled: host LSP unavailable in Docker or with AXONCODE_LSP=off")
		return 1
	}
	if mode != SandboxOff {
		mode = SandboxNative
	}
	return lsp.Probe(out, server, func(root, exe string, args ...string) *exec.Cmd {
		// Probe 创建并清理独立临时项目，不改变进程的工作区授权。
		return lspWorkspaceCommand(mode, newWorkspaceConfig(root), root, exe, args...)
	}, nil)
}

type noInstallKey struct{}

// WithoutLSPInstall keeps read-only queries from bootstrapping a missing server.
func WithoutLSPInstall(ctx context.Context) context.Context {
	return context.WithValue(ctx, noInstallKey{}, true)
}

type installPromptKey struct{}

func WithLSPInstallPrompt(ctx context.Context, confirm lsp.ConfirmInstall) context.Context {
	return context.WithValue(ctx, installPromptKey{}, confirm)
}

func queryLSP(ctx context.Context, q lsp.Query) ([]lsp.Item, error) {
	semantic.Lock()
	if semantic.root == "" || cgIndex == nil || cgIndex.Disabled() || CurrentSandboxMode() == SandboxDocker || os.Getenv("AXONCODE_LSP") == "off" {
		semantic.Unlock()
		return nil, errors.New("LSP 未启用（检查工作区、Docker 模式和 AXONCODE_LSP）")
	}
	if semantic.manager == nil {
		mode := CurrentSandboxMode()
		semantic.manager = lsp.New(semantic.root, func(root, exe string, args ...string) *exec.Cmd {
			return lspCommand(mode, root, exe, args...)
		})
	}
	m := semantic.manager
	semantic.Unlock()
	if ctx.Value(noInstallKey{}) == true {
		return m.Query(ctx, q)
	}
	confirm, _ := ctx.Value(installPromptKey{}).(lsp.ConfirmInstall)
	return m.QueryWithInstall(ctx, q, confirm)
}

func semanticQuery(ctx context.Context, op, path, name string, args map[string]any, limit int) ToolResult {
	if path == "" {
		return ToolResult{Output: op + " 需要 path"}
	}
	if !filepath.IsLocal(path) {
		return ToolResult{Output: "path 必须是工作区内的相对路径"}
	}
	q := lsp.Query{Op: op, Path: path, Name: name, Line: toInt(args["line"], 0), Column: toInt(args["column"], 0)}
	if op != "diagnostics" {
		if args["line"] != nil && q.Line < 1 || args["column"] != nil && q.Column < 1 {
			return ToolResult{Output: "line 和 column 从 1 开始"}
		}
		if q.Line == 0 {
			if args["column"] != nil {
				return ToolResult{Output: "使用 column 时请给出 line"}
			}
			if name == "" {
				return ToolResult{Output: "请给出 name 或 line + column"}
			}
			// Reuse the graph as a symbol index; never silently pick one overload.
			g, err := cgIndex.Graph()
			if err != nil {
				return ToolResult{Output: err.Error()}
			}
			for _, s := range g.Def(name) {
				if filepath.Clean(s.File) != filepath.Clean(path) {
					continue
				}
				if q.Line != 0 {
					return ToolResult{Output: "文件内有多个同名定义，请给出 line 和 name 或 column"}
				}
				q.Line = s.Line
			}
			if q.Line == 0 {
				return ToolResult{Output: "图谱在该文件中未找到定义，请给出使用处的 line 和 name 或 column"}
			}
		}
	}
	hits, err := queryLSP(ctx, q)
	if err != nil {
		if op != "diagnostics" && name != "" && ctx.Err() == nil && !errors.Is(err, lsp.ErrInput) {
			res := graphQuery(op, name, "", "", limit, args)
			res.Output = fmt.Sprintf("LSP 查询失败 (%v)，已回退到全工作区按名称查询，可能混合同名符号。\n", err) + res.Output
			return res
		}
		return ToolResult{Output: "LSP: " + err.Error()}
	}
	return ToolResult{Success: true, Output: formatLSP(op, hits, limit)}
}

func formatLSP(op string, hits []lsp.Item, limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "LSP %s，返回 %d 条 (行列从 1 开始，UTF-16)\n", op, len(hits))
	for _, h := range hits[:min(len(hits), limit)] {
		fmt.Fprintf(&b, "%s:%d:%d", h.Path, h.Line, h.Column)
		if op == "diagnostics" {
			label := "diagnostic"
			if h.Severity >= 1 && h.Severity <= 4 {
				label = []string{"error", "warning", "info", "hint"}[h.Severity-1]
			}
			fmt.Fprintf(&b, " [%s] %s", label, h.Message)
		}
		b.WriteByte('\n')
	}
	if len(hits) > limit {
		fmt.Fprintf(&b, "…省略 %d 条", len(hits)-limit)
	}
	return b.String()
}

// EditDiagnostics is best-effort. Never undo or report failure for a successful
// edit, even if the server isn't installed, is busy or is still indexing.
func EditDiagnostics(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	hits, err := queryLSP(ctx, lsp.Query{Op: "diagnostics", Path: path, Automatic: true, ActiveOnly: os.Getenv("AXONCODE_LSP") != "on"})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, lsp.ErrPending) {
		return "\nLSP: " + lsp.ErrPending.Error()
	}
	if err != nil {
		return ""
	}
	var problems []lsp.Item
	for _, h := range hits {
		if h.Severity <= 2 {
			problems = append(problems, h)
		}
	}
	if len(problems) == 0 {
		return ""
	}
	return "\n" + formatLSP("diagnostics", problems, 8)
}

func lspProjects(ctx context.Context, path string, max int) ToolResult {
	semantic.Lock()
	root, inventory, manager := semantic.root, semantic.inventory, semantic.manager
	semantic.Unlock()
	if root == "" || os.Getenv("AXONCODE_LSP") == "off" {
		return ToolResult{Output: "LSP 未启用"}
	}
	if path == "" {
		var out strings.Builder
		out.WriteString(inventory.Report(max))
		if manager != nil {
			for i, s := range manager.Status() {
				if i >= max {
					fmt.Fprintln(&out, "另有运行状态，可增大 max 查看。")
					break
				}
				fmt.Fprintf(&out, "LSP %s %q %s queued=%d", s.Server, s.Root, s.Phase, s.Queued)
				if !s.RetryAt.IsZero() {
					fmt.Fprintf(&out, " retry=%s", s.RetryAt.Format(time.RFC3339))
				}
				out.WriteByte('\n')
			}
		}
		return ToolResult{Success: !inventory.Failed(), Output: out.String()}
	}
	result, err := lsp.Explain(ctx, root, path)
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	return ToolResult{Success: true, Output: result}
}

// ManageLSP uses the same process isolation as doctor, without opening a project.
func ManageLSP(ctx context.Context, mode SandboxMode, a lsp.Action) (string, error) {
	if mode == SandboxDocker || CurrentSandboxMode() == SandboxDocker || os.Getenv("AXONCODE_LSP") == "off" {
		return "", errors.New("Docker 或 AXONCODE_LSP=off 已禁用 LSP")
	}
	if mode != SandboxOff {
		mode = SandboxNative
	}
	m := lsp.New("", func(root, exe string, args ...string) *exec.Cmd {
		return lspCommand(mode, root, exe, args...)
	})
	defer m.Close()
	return m.Apply(ctx, a)
}
