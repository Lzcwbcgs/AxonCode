package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FileTree 以树状结构显示目录。
// 参数:
//
//	path  (string)      根目录（默认当前目录）
//	depth (int, 可选)   最大深度，默认 3
func FileTree(args map[string]any) ToolResult { return fileTreeContext(context.Background(), args) }
func fileTreeContext(ctx context.Context, args map[string]any) ToolResult {
	if ctx.Err() != nil {
		return ToolResult{Output: ctx.Err().Error()}
	}
	root, _ := args["path"].(string)
	if root == "" {
		root, _ = os.Getwd()
	}
	depth := toInt(args["depth"], 3)
	if depth < 1 {
		depth = 1
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("路径错误: %v", err), Success: false}
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("路径不存在: %v", err), Success: false}
	}
	if !info.IsDir() {
		return ToolResult{Output: "路径不是目录", Success: false}
	}

	var sb strings.Builder
	sb.WriteString(absRoot + "\n")
	err = walk(ctx, new(scanBudget), &sb, absRoot, "", 1, min(depth, maxScanDepth))
	return scanResult(ctx, &sb, err)
}

func walk(ctx context.Context, b *scanBudget, sb *strings.Builder, dir, prefix string, cur, max int) error {
	entries, err := b.readDir(ctx, dir)
	if err != nil {
		return err
	}
	visible := entries[:0]
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
			continue
		}
		visible = append(visible, e)
	}
	sort.Slice(visible, func(i, j int) bool {
		if visible[i].IsDir() != visible[j].IsDir() {
			return visible[i].IsDir()
		}
		return visible[i].Name() < visible[j].Name()
	})

	for i, e := range visible {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sb.Len() >= maxScanOutput {
			return errScanLimit
		}
		last := i == len(visible)-1
		branch := "├── "
		nextPrefix := prefix + "│   "
		if last {
			branch = "└── "
			nextPrefix = prefix + "    "
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		fmt.Fprintf(sb, "%s%s%s\n", prefix, branch, name)
		if e.IsDir() && cur < max {
			if err := walk(ctx, b, sb, filepath.Join(dir, e.Name()), nextPrefix, cur+1, max); err != nil {
				return err
			}
		}
	}
	return nil
}
