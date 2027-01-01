package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/aymanbagabas/go-udiff"
)

// editLineCache:编辑时(文件还是改前)记下「(path, old_string) → 命中段精确起始行」,
// 供 UI 渲染 diff 行号时直接取——这样不论改前/改后、内容多常见,都有准确行号,
// 不再依赖渲染时回读当前文件 grep(改后 old_string 没了 / 短串歧义都会丢行号)。
var editLineCache sync.Map // key: path\x00old_string  → int(1-indexed)

func editLineKey(path, old string) string { return path + "\x00" + old }

// RecordedEditLine 取出某次编辑在文件里的真实起始行(编辑时记的);没有返回 (0,false)。
func RecordedEditLine(path, old string) (int, bool) {
	if v, ok := editLineCache.Load(editLineKey(path, old)); ok {
		return v.(int), true
	}
	return 0, false
}

// EditFile 字符串模式替换:
//
//	old_string  (string) 要替换的内容
//	new_string  (string) 替换为
//	replace_all (bool)   是否替换所有匹配，默认 false
//
// 匹配采用多级回退(对齐 codex/aider 等业界做法),把模型常见的空白漂移吸收掉,
// 大幅降低「old_string 找不到」:
//  1. 精确匹配;
//  2. 控制符 unescape 回退(模型把 \n/\t 当字面量发过来);
//  3. 行对齐 + 每行空白容差(先容行尾空白、再容首尾缩进),命中文件里【真实那段】文本后替换。
//
// 关键:始终靠【内容】定位、替换文件真实文本(不靠行号),所以不会错改无关行;命中必须唯一,
// 否则报错要求补上下文。CRLF 文件先归一为 LF 处理、写回时保留未编辑区域的原始换行。
func EditFile(args map[string]any) ToolResult {
	return standalone.EditFile(args)
}

func (v *FileVersions) EditFile(args map[string]any) ToolResult {
	return v.editFile(context.Background(), args)
}

func (v *FileVersions) editFile(ctx context.Context, args map[string]any) ToolResult {
	path, _ := args["path"].(string)
	if path == "" {
		return ToolResult{Output: "错误: path 参数为空", Success: false}
	}
	effect, err := updateEffect(args)
	if err != nil {
		return ToolResult{Output: "错误: " + err.Error()}
	}
	if _, ok := args["edits"]; ok {
		return v.batchUpdate(ctx, path, args, effect == Query)
	}
	oldStr, _ := args["old_string"].(string)
	newStr, ok := args["new_string"].(string)
	if !ok {
		return ToolResult{Output: "错误: 请提供字符串 new_string，删除时传空字符串"}
	}
	if oldStr == "" {
		return ToolResult{Output: "错误: old_string 不能为空", Success: false}
	}
	if oldStr == newStr {
		return ToolResult{Output: "错误: new_string 必须与 old_string 不同", Success: false}
	}
	replaceAll, _ := args["replace_all"].(bool)

	target, err := confineToWorkspace(path)
	if err != nil {
		return ToolResult{Output: err.Error(), Success: false}
	}
	defer target.close()
	version, data, err := v.snapshot(path, target, false)
	if err != nil {
		if errors.Is(err, errFileConflict) {
			return ToolResult{Output: err.Error()}
		}
		return ToolResult{Output: fmt.Sprintf("读取失败: %v", err)}
	}

	content, crlf := toLF(string(data))
	replacement, _ := toLF(newStr)
	match := resolveEditTarget(content, oldStr, replaceAll)
	if match.Line == 0 {
		return ToolResult{Output: "错误: " + match.Message}
	}
	for i := range match.edits {
		match.edits[i].New = replacement
	}
	var out string
	if crlf {
		out = applyEditsCRLF(string(data), match.edits)
	} else {
		out, err = udiff.Apply(content, match.edits)
		if err != nil {
			return ToolResult{Output: err.Error()}
		}
	}
	if out == string(data) {
		return ToolResult{Output: "错误: 替换后内容未变，请重新 Read 并检查 new_string"}
	}
	if err := v.commit(ctx, path, target, version, out); err != nil {
		return ToolResult{Output: fmt.Sprintf("写入失败: %v", err)}
	}
	editLineCache.Store(editLineKey(path, oldStr), match.Line)

	return ToolResult{
		Output:  fmt.Sprintf("已替换 %d 处（%s） -> %s", len(match.edits), match.Message, target.abs),
		Success: true,
	}
}

// unescapeLiteralControls 把字面量的 \n \t \r(反斜杠+字母)还原成真实控制符。仅作回退用。
func unescapeLiteralControls(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\r`, "\r").Replace(s)
}

// toLF 把内容归一为 LF;返回是否原本是 CRLF(用于写回还原)。
func toLF(s string) (string, bool) {
	if strings.Contains(s, "\r\n") {
		return strings.ReplaceAll(s, "\r\n", "\n"), true
	}
	return s, false
}
