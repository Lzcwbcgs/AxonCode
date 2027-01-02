package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GlobFile 按 glob 模式查找文件。
// 支持 ** 递归通配。
// 参数:
//
//	pattern (string) 匹配模式，如 "**/*.go"
//	path    (string) 搜索根目录（可选，默认当前目录）
func GlobFile(args map[string]any) ToolResult { return globFileContext(context.Background(), args) }
func globFileContext(ctx context.Context, args map[string]any) ToolResult {
	if ctx.Err() != nil {
		return ToolResult{Output: ctx.Err().Error()}
	}
	pattern, _ := args["pattern"].(string)
	if pattern == "" {
		return ToolResult{Output: "错误: pattern 参数为空", Success: false}
	}
	root, _ := args["path"].(string)
	if root == "" {
		root, _ = os.Getwd()
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("路径错误: %v", err), Success: false}
	}

	type match struct {
		path string
		mod  int64
	}
	const limit = 200
	var matches []match
	total := 0
	order := func() {
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].mod == matches[j].mod {
				return matches[i].path < matches[j].path
			}
			return matches[i].mod > matches[j].mod
		})
	}
	err = scanFiles(ctx, absRoot, func(p string, info os.FileInfo) error {
		rel, _ := filepath.Rel(absRoot, p)
		if globMatch(pattern, rel) {
			total++
			matches = append(matches, match{p, info.ModTime().UnixNano()})
			if len(matches) == 2*limit {
				order()
				matches = matches[:limit]
			}
		}
		return nil
	})
	order()
	var sb strings.Builder
	for _, m := range matches[:min(limit, len(matches))] {
		fmt.Fprintln(&sb, m.path)
		if sb.Len() >= maxScanOutput {
			break
		}
	}
	if total > limit {
		fmt.Fprintf(&sb, "... 还有 %d 个结果被截断\n", total-limit)
	}
	if total == 0 && err == nil {
		sb.WriteString("无匹配")
	}
	return scanResult(ctx, &sb, err)
}

// globMatch 支持 ** 递归通配的 glob 匹配。
func globMatch(pattern, name string) bool {
	pattern = filepath.ToSlash(pattern)
	name = filepath.ToSlash(name)

	if !strings.Contains(pattern, "**") {
		ok, _ := filepath.Match(pattern, name)
		if ok {
			return true
		}
		// 也允许仅匹配 basename
		ok2, _ := filepath.Match(pattern, filepath.Base(name))
		return ok2
	}
	return matchDoubleStar(pattern, name)
}

func matchDoubleStar(pattern, name string) bool {
	pp := strings.Split(pattern, "/")
	np := strings.Split(name, "/")
	return matchSegments(pp, np)
}

func matchSegments(pp, np []string) bool {
	// Backtrack only to the most recent **, avoiding exponential recursion.
	star, retry := -1, 0
	i, j := 0, 0
	for j < len(np) {
		if i < len(pp) {
			if pp[i] == "**" {
				star, retry = i, j
				i++
				continue
			}
			if ok, _ := filepath.Match(pp[i], np[j]); ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		retry++
		i, j = star+1, retry
	}
	for i < len(pp) && pp[i] == "**" {
		i++
	}
	return i == len(pp)
}
