package tools

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// GrepFile 在文件中按正则查找内容。
// 参数:
//
//	pattern (string) 正则表达式
//	path    (string) 搜索目录或文件（默认当前目录）
//	glob    (string) 文件名模式（如 "*.go"），可选
func GrepFile(args map[string]any) ToolResult { return grepFileContext(context.Background(), args) }
func grepFileContext(ctx context.Context, args map[string]any) ToolResult {
	if ctx.Err() != nil {
		return ToolResult{Output: ctx.Err().Error()}
	}
	pattern, _ := args["pattern"].(string)
	if pattern == "" {
		return ToolResult{Output: "错误: pattern 参数为空", Success: false}
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("正则错误: %v", err), Success: false}
	}

	root, _ := args["path"].(string)
	if root == "" {
		root, _ = os.Getwd()
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return ToolResult{Output: fmt.Sprintf("路径错误: %v", err), Success: false}
	}

	glob, _ := args["glob"].(string)

	var sb strings.Builder
	maxResults := 200
	count := 0

	remaining := int64(maxScanBytes)
	buf := make([]byte, 64<<10)
	truncated := false
	err = scanFiles(ctx, absRoot, func(p string, info os.FileInfo) error {
		if p != absRoot && glob != "" {
			if ok, _ := filepath.Match(glob, info.Name()); !ok {
				return nil
			}
		}
		if remaining <= 0 {
			return errScanLimit
		}
		openPath := p
		if p == absRoot {
			// O_NOFOLLOW still protects the final open of the resolved file.
			resolved, e := filepath.EvalSymlinks(p)
			if e != nil {
				return e
			}
			openPath = resolved
		}
		f, e := os.OpenFile(openPath, os.O_RDONLY|batchOpenFlags, 0)
		if e != nil {
			return nil
		}
		defer f.Close()
		if opened, e := f.Stat(); e != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return nil
		}
		input := &io.LimitedReader{R: f, N: remaining}
		sc := bufio.NewScanner(input)
		sc.Buffer(buf, 1<<20)
		for lineNo := 1; sc.Scan(); lineNo++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !re.Match(sc.Bytes()) {
				continue
			}
			if count >= maxResults || sb.Len()+len(sc.Bytes())+len(p)+16 > maxScanOutput {
				return errScanLimit
			}
			fmt.Fprintf(&sb, "%s:%d:%s\n", p, lineNo, sc.Bytes())
			count++
		}
		if sc.Err() != nil {
			truncated = true
		}
		remaining = input.N
		if remaining == 0 {
			return errScanLimit
		}
		return nil
	})
	if count == 0 && err == nil && !truncated {
		sb.WriteString("无匹配")
	}
	if truncated {
		sb.WriteString("\n... 部分文件读取失败或单行超过 1 MiB，结果不完整")
	}
	return scanResult(ctx, &sb, err)
}
