package tools

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
)

// 同一路径的 Write、Update 与批量提交互斥。分桶避免长期保存每个文件名。
var updateLocks [256]sync.Mutex
var updateSeed = maphash.MakeSeed()

func lockUpdate(path string) func() {
	mu := &updateLocks[byte(maphash.String(updateSeed, versionKey(path)))]
	mu.Lock()
	return mu.Unlock
}

type batchMatch struct {
	udiff.Edit
	index, line, column int
	old                 string
}

func (v *FileVersions) batchUpdate(ctx context.Context, path string, args map[string]any, preview bool) ToolResult {
	for _, key := range []string{"old_string", "new_string", "replace_all"} {
		if _, ok := args[key]; ok {
			return ToolResult{Output: "错误: edits 不能与 " + key + " 混用"}
		}
	}
	items, _ := args["edits"].([]any)
	if len(items) == 0 {
		return ToolResult{Output: "错误: edits 必须是非空数组"}
	}
	if len(items) > maxBatchEdits {
		return ToolResult{Output: fmt.Sprintf("批量编辑超过 %d 项上限", maxBatchEdits)}
	}
	target, err := confineToWorkspace(path)
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	defer target.close()
	var version fileVersion
	var data []byte
	if preview {
		defer lockUpdate(target.abs)()
		var info os.FileInfo
		info, data, err = target.snapshot(-1)
		version = fingerprint(info, data)
	} else {
		version, data, err = v.snapshot(path, target, false)
	}
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	raw := string(data)
	content, crlf := toLF(raw)
	// Unified diff materializes per-line records in both versions.
	const maxDiffLines = 256 * 1024
	if strings.Count(content, "\n") >= maxDiffLines {
		return ToolResult{Output: "批量差异行数超过上限，请分次使用单项编辑"}
	}
	matches := make([]batchMatch, len(items))
	remaining := maxFileBytes
	for i, item := range items {
		pair, _ := item.(map[string]any)
		old, _ := pair["old_string"].(string)
		replacement, ok := pair["new_string"].(string)
		if len(old) > maxFileBytes || len(replacement) > remaining {
			return ToolResult{Output: errEditSize.Error()}
		}
		remaining -= len(replacement)
		search, _ := toLF(old)
		replacement, _ = toLF(replacement)
		if !ok || len(pair) != 2 || search == "" || search == replacement {
			return ToolResult{Output: fmt.Sprintf("错误: edits[%d] 仅允许不同的字符串 old_string 和 new_string，old_string 不能为空", i)}
		}
		hits := exactEditHits(content, search, false)
		if hits.count != 1 {
			return ToolResult{Output: fmt.Sprintf("错误: edits[%d] %s。批量编辑仅统一换行，不容忍空白或缩进差异，也不还原字面量转义", i, hits.failure(content, search, false))}
		}
		start := hits.edits[0].Start
		prefix := content[:start]
		matches[i] = batchMatch{Edit: udiff.Edit{Start: start, End: start + len(search), New: replacement}, index: i, old: old,
			line: 1 + strings.Count(prefix, "\n"), column: 1 + utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:])}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].Start < matches[j].Start })
	edits := make([]udiff.Edit, len(matches))
	var report strings.Builder
	for i, m := range matches {
		if i > 0 && m.Start < matches[i-1].End {
			return ToolResult{Output: fmt.Sprintf("错误: edits[%d] 与 edits[%d] 范围重叠", m.index, matches[i-1].index)}
		}
		edits[i] = m.Edit
		fmt.Fprintf(&report, "edits[%d] 原文第 %d 行第 %d 列\n", m.index, m.line, m.column)
	}
	updated, err := applyFileEdits(raw, crlf, edits)
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	if updated == raw {
		return ToolResult{Output: "错误: 整批替换后内容未变"}
	}
	if strings.Count(updated, "\n") >= maxDiffLines {
		return ToolResult{Output: "批量差异行数超过上限，请分次使用单项编辑"}
	}
	diff, err := udiff.ToUnifiedDiff(path, path, content, edits, 3)
	if err != nil {
		return ToolResult{Output: err.Error()}
	}
	report.WriteString(diff.String())
	if preview {
		if err := v.record(ctx, path, target.abs, version); err != nil {
			return ToolResult{Output: err.Error()}
		}
		return ToolResult{Success: true, Output: "预览（未写入）\n" + report.String()}
	}
	if err := v.commit(ctx, path, target, version, updated); err != nil {
		return ToolResult{Output: fmt.Sprintf("整批写入失败，本批次未提交任何修改 (%s): %v", path, err)}
	}

	for _, m := range matches {
		editLineCache.Store(editLineKey(path, m.old), m.line)
	}
	return ToolResult{Success: true, Output: fmt.Sprintf("已替换 %d 处\n", len(items)) + report.String()}
}

// Windows 上 os.Stat 可能直到 SameFile 才按路径获取文件 ID。
// 从同一个句柄获取身份和内容，确保两者属于同一份快照。
func (t fileTarget) openSnapshot() (*os.File, os.FileInfo, error) {
	info, err := t.lstat(t.name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("错误: 仅支持普通文件")
	}
	return t.openBatchFile(os.O_RDONLY)
}

func (t fileTarget) snapshot(limit int64) (os.FileInfo, []byte, error) {
	f, info, err := t.openSnapshot()
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	data, err := readSnapshot(f, info, limit)
	return info, data, err
}

var errSnapshotTooLarge = errors.New("文件过大，超过 10 MiB 上限")

func readSnapshot(r io.Reader, info os.FileInfo, limit int64) ([]byte, error) {
	if limit < 0 || limit > maxFileBytes {
		limit = maxFileBytes
	}
	if info.Size() > limit {
		return nil, errSnapshotTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errSnapshotTooLarge
	}
	return data, err
}

// Lstat 仅用于快速拒绝。打开后以实际句柄为准，防止检查期间文件被替换。
func (t fileTarget) openBatchFile(flags int) (*os.File, os.FileInfo, error) {
	f, err := t.open(flags|batchOpenFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("错误: 仅支持普通文件")
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// LocateBatchEditLine 按批量编辑的精确规则定位，歧义或无匹配时不显示行号。
func LocateBatchEditLine(content, old string) int {
	content, _ = toLF(content)
	old, _ = toLF(old)
	hits := exactEditHits(content, old, false)
	if hits.count != 1 {
		return 0
	}
	return strings.Count(content[:hits.edits[0].Start], "\n") + 1
}

// 先在同目录完整写入，提交前重新核对文件身份、权限和原始字节。
// 外部进程仍可能在最后检查与 rename 之间改变路径、内容、权限或其他元数据。
func (t fileTarget) replaceFile(ctx context.Context, original fileVersion, updated string) (os.FileInfo, error) {
	info := original.info
	if info.Mode().Perm()&0222 == 0 {
		return nil, os.ErrPermission
	}
	// rename 会替换 inode。不能安全保留的属性应拒绝提交，尤其不能把
	// 原文件的 setuid/setgid 权限直接赋给修改后的可执行内容。
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return nil, fmt.Errorf("文件含特殊权限位，无法安全替换")
	}
	if err := checkBatchAttributes(info); err != nil {
		return nil, err
	}
	tmp, name, err := t.temp()
	if err != nil {
		return nil, err
	}
	defer t.remove(name)
	closed := false
	defer func() {
		if !closed {
			tmp.Close()
		}
	}()
	if _, err = tmp.WriteString(updated); err != nil {
		return nil, err
	}
	if err = tmp.Chmod(info.Mode().Perm()); err != nil {
		return nil, err
	}

	current, err := t.lstat(t.name)
	if err != nil {
		return nil, err
	}
	if !sameFileVersion(info, current) {
		return nil, conflict(t.abs)
	}
	f, opened, err := t.openBatchFile(os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if !sameFileVersion(info, opened) {
		f.Close()
		return nil, conflict(t.abs)
	}
	err = t.verifyBatch(f, original, tmp)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	// 关闭前确认即将重命名的路径仍指向刚才验证过的临时文件。
	candidate, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	named, err := t.lstat(name)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(candidate, named) {
		return nil, fmt.Errorf("临时文件已替换")
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return candidate, t.rename(name)
}

func (t fileTarget) verifyBatch(f *os.File, original fileVersion, temp *os.File) error {
	if err := original.verify(f); err != nil {
		return err
	}
	current, err := t.lstat(t.name)
	if err != nil {
		return err
	}
	if !sameFileVersion(original.info, current) {
		return conflict(t.abs)
	}
	if err := checkBatchAttributes(current); err != nil {
		return err
	}
	return checkBatchMetadata(f, temp)
}
