package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// Keep the configured directory identity even if a workspace alias is redirected.
type workspaceConfig struct {
	path string
	info os.FileInfo
	err  error
}

var sbWorkspace atomic.Pointer[workspaceConfig]

func sandboxWorkspace() string {
	if ws := sbWorkspace.Load(); ws != nil {
		return ws.path
	}
	return ""
}

// CanonicalWorkspace 返回已存在工作区的物理绝对路径，供按工作区隔离的缓存使用。
// 与文件工具共用路径解析，Windows 下也能识别目录联接和短路径。
func CanonicalWorkspace(dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("工作区为空")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	path, err := physicalExistingPath(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("工作区不是目录: %s", dir)
	}
	// macOS 的 EvalSymlinks 可能保留传入的大小写。同一系统上也可能挂载
	// 区分大小写的卷，只在两种拼写确实指向同一目录时采用小写键。
	if runtime.GOOS == "darwin" {
		folded := strings.ToLower(path)
		if other, err := os.Stat(folded); err == nil && os.SameFile(info, other) {
			return folded, nil
		}
	}
	return path, nil
}

// SetSandboxWorkspace configures both the command sandbox and host file tools.
func SetSandboxWorkspace(dir string) {
	if strings.TrimSpace(dir) == "" {
		sbWorkspace.Store(nil)
		return
	}
	sbWorkspace.Store(newWorkspaceConfig(dir))
}

func newWorkspaceConfig(dir string) *workspaceConfig {
	ws := &workspaceConfig{}
	ws.path, ws.err = filepath.Abs(dir)
	if ws.err == nil {
		// Stat through a handle so Windows captures the file ID immediately.
		var root *os.Root
		root, ws.err = os.OpenRoot(ws.path)
		if ws.err == nil {
			ws.info, ws.err = root.Stat(".")
			root.Close()
		}
	}
	return ws
}

// A redirected workspace must never become a grant for the next command.
func (ws *workspaceConfig) nativeRoot() (string, error) {
	if ws == nil {
		return "", fmt.Errorf("原生沙箱 workspace 未初始化，拒绝执行")
	}
	if ws.err != nil {
		return "", fmt.Errorf("原生沙箱工作区不可用: %w", ws.err)
	}
	path, err := physicalExistingPath(ws.path)
	if err != nil {
		return "", fmt.Errorf("原生沙箱工作区不可用: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("原生沙箱工作区不可用: %w", err)
	}
	if !os.SameFile(ws.info, info) {
		return "", fmt.Errorf("原生沙箱 workspace 已变更，拒绝执行")
	}
	return path, nil
}
