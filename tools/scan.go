package tools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxScanEntries = 100000
	maxScanBytes   = 256 << 20
	maxScanOutput  = 96 << 10
	maxScanDepth   = 128
)

var errScanDepth = errors.New("已跳过超过最大扫描深度的子目录")
var errScanLimit = errors.New("扫描达到资源上限，请缩小目录或搜索范围")

// Bound the directory listing itself, not just the number of matches.
type scanBudget struct{ entries int }

func (b *scanBudget) readDir(ctx context.Context, path string) ([]os.DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var list []os.DirEntry
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chunk, err := f.ReadDir(256)
		b.entries += len(chunk)
		if b.entries > maxScanEntries {
			return nil, errScanLimit
		}
		list = append(list, chunk...)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name() < list[j].Name() })
	return list, nil
}

func scanFiles(ctx context.Context, root string, visit func(string, os.FileInfo) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Follow only the explicitly requested root. Never descend into child links.
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return errors.New("仅支持普通文件和目录")
		}
		return visit(root, info)
	}
	var budget scanBudget
	skippedDeep := false
	var scan func(string, int) error
	scan = func(dir string, depth int) error {
		if depth > maxScanDepth {
			skippedDeep = true
			return nil
		}
		entries, err := budget.readDir(ctx, dir)
		if err != nil {
			if depth > 0 && ctx.Err() == nil && err != errScanLimit {
				return nil
			}
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := filepath.Join(dir, e.Name())
			if e.IsDir() {
				switch e.Name() {
				case ".git", "node_modules", "vendor":
					continue
				}
				if err := scan(path, depth+1); err != nil {
					return err
				}
			} else if e.Type().IsRegular() {
				info, err := e.Info()
				if err == nil && info.Mode().IsRegular() {
					if err := visit(path, info); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := scan(root, 0); err != nil {
		return err
	}
	if skippedDeep {
		return errScanDepth
	}
	return nil
}
func scanResult(ctx context.Context, s *strings.Builder, err error) ToolResult {
	if ctx.Err() != nil {
		return ToolResult{Output: ctx.Err().Error()}
	}
	if err == errScanDepth {
		s.WriteString("\n... " + err.Error())
		err = nil
	}
	if err == errScanLimit || s.Len() > maxScanOutput {
		text := s.String()
		if len(text) > maxScanOutput {
			text = strings.ToValidUTF8(text[:maxScanOutput], "")
		}
		return ToolResult{Output: text + "\n... 结果被截断，" + errScanLimit.Error(), Success: s.Len() > 0}
	}
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	return ToolResult{Output: s.String(), Success: true}
}
