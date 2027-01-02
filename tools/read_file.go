package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReadFile 读取文本文件。
// 参数:
//
//	path   (string)         文件路径
//	offset (int, 可选)      起始行号（从 1 开始）
//	limit  (int, 可选)      最多读取行数，默认 2000
func ReadFile(args map[string]any) ToolResult {
	return standalone.ReadFile(args)
}

func (v *FileVersions) ReadFile(args map[string]any) ToolResult {
	return v.readFile(context.Background(), args)
}

func (v *FileVersions) readFile(ctx context.Context, args map[string]any) ToolResult {
	path, _ := args["path"].(string)
	if path == "" {
		return ToolResult{Output: "错误: path 参数为空", Success: false}
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("路径错误: %v", err), Success: false}
	}

	target, err := physicalWritePath(absPath)
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	defer lockUpdate(target)()
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			v.record(ctx, path, target, fileVersion{})
		}
		return ToolResult{Output: fmt.Sprintf("文件不存在: %v", err), Success: false}
	}
	if info.IsDir() {
		return ToolResult{Output: "目标是目录,请使用 List 工具", Success: false}
	}
	// 非普通文件(FIFO/设备/socket)上 os.ReadFile 会永等写端 —— 而文件读取的
	// 系统调用没有 context 版本、看门狗超时只能丢弃 goroutine 不能真正取消,
	// 这一类会留永久孤儿 goroutine。源头直接拒掉,把"被丢弃 goroutine"封成有界。
	if !info.Mode().IsRegular() {
		return ToolResult{Output: "目标不是普通文件(管道/设备/符号链接环等),拒绝读取", Success: false}
	}
	info, data, err := fileTarget{name: target}.snapshot(maxFileBytes)
	if errors.Is(err, errSnapshotTooLarge) {
		return ToolResult{Output: errSnapshotTooLarge.Error(), Success: false}
	}

	if err != nil {
		return ToolResult{Output: fmt.Sprintf("读取失败: %v", err), Success: false}
	}

	output := formatReadOutput(data, args)
	if err := v.record(ctx, path, target, fingerprint(info, data)); err != nil {
		return ToolResult{Output: err.Error()}
	}
	return ToolResult{Output: output, Success: true}
}

func formatReadOutput(data []byte, args map[string]any) string {
	offset := toInt(args["offset"], 1)
	limit := toInt(args["limit"], 2000)
	if offset < 1 {
		offset = 1
	}

	text := string(data)
	count := strings.Count(text, "\n") + 1
	if limit <= 0 || offset > count {
		return "(空范围)"
	}
	end := offset - 1 + min(limit, count-offset+1)
	var sb strings.Builder
	i := 0
	for line := range strings.SplitSeq(text, "\n") {
		i++
		if i > end {
			break
		}
		if i >= offset {
			fmt.Fprintf(&sb, "%6d │ %s\n", i, line)
		}
	}
	if end < count {
		fmt.Fprintf(&sb, "... (共 %d 行，已显示 %d-%d)\n", count, offset, end)
	}
	return sb.String()
}

func toInt(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		var n int
		_, err := fmt.Sscanf(x, "%d", &n)
		if err == nil {
			return n
		}
	}
	return def
}
